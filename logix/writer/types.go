package writer

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
)

// User-defined types. A nautilus project declares them in ST (`TYPE X :
// STRUCT … END_STRUCT; END_TYPE`, in a library file), a program takes a
// tag of that type, and a rung names a member (`Line_Status.Alarm`). On
// Logix the type is a UDT and the tag a structure; the member path is the
// same text. The writer reads the TYPE declarations out of the library
// sources it is given, emits a <DataType> for every type a tag uses
// (nested types first), and checks every member path a rung names.
//
// v1 UDT members: BOOL, SINT, INT, DINT, REAL, LREAL, another UDT, and
// one-dimensional arrays of those starting at 0 (BOOL arrays a multiple
// of 32, as everywhere in Logix), and strings (strings.go). TIME and block
// instances inside a type are refused, with the type and member named.

//
// A type's or member's description is its declaration's trailing comment,
// `LineStatus : STRUCT (* … *)` and `Mode : DINT; (* … *)` — the IEC
// habit for documenting a declaration, and what `naut logix import`
// writes for a UDT's and its members' Logix descriptions (#373). It is
// written as the <DataType>'s and <Member>'s <Description>.

type udt struct {
	Name    string
	Desc    string
	Members []udtMember
	Line    int
	// NotCarried names the members the controller's type has and this one
	// is without ("Hm : Hidden1"): the import had no declaration for their
	// type. A write that sends the type is refused (refuseUnsendable).
	NotCarried string
	// Start is a value of the type as the runtime starts it (ir.Zero:
	// every member's declared initial value, `SpeedSP : REAL := 50.0;`,
	// else its type's zero), for the data of every tag of the type.
	Start ir.Value
}

type udtMember struct {
	Name string
	// Key is the member's name in the project, which an init: and the
	// type's start value go by; Name becomes the controller's
	// (namesForLogix).
	Key      string
	DataType string // Logix atomic, or a UDT name
	Dim      int
	Struct   *udt // set for a UDT member
	Str      bool // a string member (strings.go)
	Desc     string
	Line     int
	// ext, radixOv and hidden are the member's @logix pragma ("" and false
	// are Logix's defaults: Read/Write, the type's usual radix, shown).
	ext, radixOv string
	hidden       bool
	// host and bit are the hidden SINT a BOOL member is a bit of, as its
	// @logix bit says; host is "" for none (hostBits).
	host string
	bit  int
}

// loadTypes parses every library source for TYPE declarations. Problems
// are reported only for types a tag actually uses (resolveType).
func (lw *lowered) loadTypes() {
	lw.types = map[string]*udt{}
	lw.strTypes, lw.usedStr = map[string]*strType{}, map[string]*strType{}
	lw.rawTypes = map[string]*st.TypeDecl{}
	lw.typeSrc = map[string]*commentSrc{}
	lw.allDecls = nil
	for _, lib := range lw.opts.Libs {
		prog, err := st.Parse(lib)
		if err != nil {
			continue // the compiler reports a broken library; not ours
		}
		var cs *commentSrc
		for i := range prog.TypeDecls {
			td := &prog.TypeDecls[i]
			lw.allDecls = append(lw.allDecls, *td)
			lw.loadStringType(td, lib)
			if _, ok := td.Type.(*st.StructType); ok {
				lw.rawTypes[strings.ToLower(td.Name)] = td
				if cs == nil {
					cs = newCommentSrc(lib)
				}
				lw.typeSrc[strings.ToLower(td.Name)] = cs
			}
		}
	}
	lw.loadEnums()
}

// resolveType returns the UDT a name declares, building it (and the UDTs
// it nests) on first use. ok is false, with a diagnostic already raised,
// when the type is unknown or outside the v1 subset.
func (lw *lowered) resolveType(name string, line int, use string) (*udt, bool) {
	key := strings.ToLower(name)
	if u, ok := lw.types[key]; ok {
		return u, u != nil
	}
	td, ok := lw.rawTypes[key]
	if !ok {
		lw.types[key] = nil
		return nil, false
	}
	lw.types[key] = nil // guards recursion
	src := lw.typeSrc[key]
	u := &udt{Name: td.Name, Line: td.Pos.Line, Desc: src.trailingComment(td.Pos.Line)}
	if pf, has := lw.pragmaAt(src.src, td.Pos.Line); has && pf.Kind == "type" {
		u.NotCarried = pf.NotCarried
	}
	// STRUCT EXTENDS is flattened: a Logix UDT has no inheritance, so it
	// gets the base's members first, then its own. A chain that cannot be
	// flattened (a missing or non-struct base, a cycle, a member that repeats
	// the base's) is refused here too, so no UDT with a member missing is
	// ever written, whether or not the compiler ran first.
	fields, ferr := st.FlattenStruct(lw.allDecls, *td)
	if ferr != nil {
		lw.diag(ruleType, td.Pos.Line, "", "%s: %v", use, ferr)
		return nil, false
	}
	if t := lw.structTypes[ir.NameKey(td.Name)]; t != nil {
		u.Start = ir.Zero(t)
	} else {
		// The compiler could not resolve the type (it reports why when the
		// project compiles); without its start value a declared initial
		// would be written as zero, so say so rather than write it.
		for _, f := range fields {
			if f.Initial != nil {
				lw.diag(ruleInit, f.Pos.Line, "", "type %s member %s: the initial value could not be resolved, so the tag would start at zero; check the TYPE compiles (naut check)", td.Name, f.Name)
				return nil, false
			}
		}
	}
	good := true
	for _, f := range fields {
		m, ok := lw.udtMember(td.Name, f)
		if !ok {
			good = false
			continue
		}
		if s, isLit := f.Initial.(*st.StringLit); m.Str && f.Initial != nil && (!isLit || s.Value != "") {
			lw.top().strInits++
			lw.diag(ruleInit, f.Pos.Line, "", "type %s member %s: a string starts empty on this target (#1842); an initial value is not written", td.Name, f.Name)
			good = false
			continue
		}
		m.Desc = src.trailingComment(f.Pos.Line)
		if src != nil {
			if pf, has := lw.pragmaAt(src.src, f.Pos.Line); has {
				if !lw.checkPragmaFor(pf, m.DataType, "type "+td.Name+" member "+f.Name, m.Struct != nil || m.Str, true, "external-access", "radix", "hidden", "bit") {
					good = false
					continue
				}
				m.ext, m.radixOv = pf.ExternalAccess, pf.Radix
				m.hidden = pf.Hidden != nil && *pf.Hidden
				if pf.Bit != "" && (m.DataType != "BOOL" || m.Dim > 0) {
					lw.diag(rulePragma, pf.Line, "", "type %s member %s: @logix bit is for a BOOL member, and this one is not (line %d of the file that declares it): remove it", td.Name, f.Name, pf.Line)
					good = false
					continue
				}
				if i := strings.LastIndexByte(pf.Bit, '.'); i > 0 {
					m.host = pf.Bit[:i]
					m.bit = int(pf.Bit[i+1] - '0') // one digit, 0 to 7 (logix/pragma)
					if !lw.checkName(m.host, pf.Line, "") {
						good = false
						continue
					}
				}
			}
		}
		u.Members = append(u.Members, m)
	}
	if !good || len(u.Members) == 0 {
		if len(u.Members) == 0 && good {
			lw.diag(ruleType, line, "", "%s: type %s declares no members; a Logix UDT needs at least one", use, td.Name)
		}
		return nil, false
	}
	hostBits(u.Members)
	lw.types[key] = u
	return u, true
}

// hostBits keeps the hosts an import's @logix bit states where they still
// are the shape Studio makes of a type's BOOLs: every BOOL is a bit of a
// host, each host's bits stand together and in order, and no member has a
// host's name. Once an edit has made another shape of them (a BOOL added, a
// bit used twice), none is kept: they are written as BOOLs, as those of a
// type nobody imported are, and Studio packs them itself. Logix reads names
// without case, so a host spelled two ways is one host, by its first spelling.
func hostBits(ms []udtMember) {
	taken := map[string]bool{}
	for _, m := range ms {
		taken[strings.ToLower(l5x.LogixName(m.Name))] = true
	}
	host, first, next, ok := "", "", 0, true
	for i, m := range ms {
		if m.DataType != "BOOL" || m.Dim > 0 {
			host = ""
			continue
		}
		if k := strings.ToLower(m.host); k == "" || k != host {
			ok = ok && k != "" && !taken[k]
			host, first, next = k, m.host, 0
			taken[k] = true
		}
		ms[i].host = first
		ok = ok && m.bit >= next
		next = m.bit + 1
	}
	if ok {
		return
	}
	for i := range ms {
		ms[i].host = ""
	}
}

func (lw *lowered) udtMember(typeName string, f st.VarDecl) (udtMember, bool) {
	m := udtMember{Name: f.Name, Key: f.Name, Line: f.Pos.Line}
	if !lw.checkName(f.Name, f.Pos.Line, "") {
		return m, false
	}
	te := f.Type
	if arr, ok := te.(*st.ArrayType); ok {
		if len(arr.Dims) != 1 {
			lw.diag(ruleArrayShape, f.Pos.Line, "", "type %s member %s: multi-dimensional arrays are not in the v1 subset; declare one array per dimension", typeName, f.Name)
			return m, false
		}
		lo, hi, ok := literalBounds(arr.Dims[0])
		if !ok || lo != 0 {
			lw.diag(ruleArrayShape, f.Pos.Line, "", "type %s member %s: a Logix array starts at 0 with literal bounds; declare ARRAY [0..n]", typeName, f.Name)
			return m, false
		}
		m.Dim = hi + 1
		te = arr.Elem
	}
	if _, isStr := lw.stringType(te.String()); isStr {
		dt, ok := lw.useStringType(te.String(), m.Dim, f.Pos.Line, "type "+typeName+" member "+f.Name)
		if !ok {
			return m, false
		}
		m.DataType, m.Str = dt, true
		return m, true
	}
	switch t := te.(type) {
	case *st.ScalarType:
		u := strings.ToUpper(t.Name)
		if scalarTypes[u] == "" {
			lw.diag(ruleType, f.Pos.Line, "", "type %s member %s: %s is not a Logix UDT member type in v1 (BOOL, SINT, INT, DINT, REAL, LREAL or another type)", typeName, f.Name, t.Name)
			return m, false
		}
		if u == "BOOL" && m.Dim > 0 && m.Dim%32 != 0 {
			lw.diag(ruleArrayShape, f.Pos.Line, "", "type %s member %s: a BOOL array's size must be a multiple of 32; declare ARRAY [0..%d] OF BOOL", typeName, f.Name, (m.Dim+31)/32*32-1)
			return m, false
		}
		m.DataType = scalarTypes[u]
	case *st.NamedType:
		if strings.EqualFold(t.Name, typeName) {
			lw.diag(ruleType, f.Pos.Line, "", "type %s member %s: a type cannot contain itself", typeName, f.Name)
			return m, false
		}
		sub, ok := lw.resolveType(t.Name, f.Pos.Line, "type "+typeName+" member "+f.Name)
		if !ok {
			if _, declared := lw.rawTypes[strings.ToLower(t.Name)]; !declared {
				lw.diag(ruleType, f.Pos.Line, "", "type %s member %s: %s is not a declared STRUCT type (block instances and unknown types cannot be UDT members)", typeName, f.Name, t.Name)
			}
			return m, false
		}
		m.DataType, m.Struct = sub.Name, sub
	default:
		lw.diag(ruleType, f.Pos.Line, "", "type %s member %s: %s is not a Logix UDT member type; use BOOL, SINT, INT, DINT, REAL, LREAL, a declared STRUCT, or a one-dimensional array of those", typeName, f.Name, te.String())
		return m, false
	}
	return m, true
}

func literalBounds(d st.ArrayDim) (lo, hi int, ok bool) {
	l, ok1 := literalInt(d.Lo)
	h, ok2 := literalInt(d.Hi)
	return l, h, ok1 && ok2
}

func literalInt(e st.Expression) (int, bool) {
	switch v := e.(type) {
	case *st.NumberLit:
		n, err := strconv.Atoi(strings.ReplaceAll(v.Value, "_", ""))
		return n, err == nil
	case *st.UnaryExpr:
		if v.Op == "-" {
			if n, ok := literalInt(v.Operand); ok {
				return -n, true
			}
		}
	}
	return 0, false
}

// memberPath checks a dotted path against a type, so `P.Status.Alarm` and
// `P.Hist[3]` are known to exist before Logix is asked. It returns the
// member reached, or a message naming the segment that failed.
func (u *udt) memberPath(path string) (*udtMember, string) {
	cur := u
	var last *udtMember
	for _, seg := range strings.Split(path, ".") {
		name, idx := seg, ""
		if i := strings.Index(seg, "["); i >= 0 {
			name, idx = seg[:i], seg[i:]
		}
		if cur == nil {
			return nil, fmt.Sprintf("%s is not a structure, so it has no member %s", last.Name, name)
		}
		var m *udtMember
		for i := range cur.Members {
			if strings.EqualFold(cur.Members[i].Name, name) {
				m = &cur.Members[i]
			}
		}
		if m == nil {
			return nil, fmt.Sprintf("type %s has no member %s (members: %s)", cur.Name, name, cur.memberNames())
		}
		if idx != "" && m.Dim == 0 {
			return nil, fmt.Sprintf("%s.%s is not an array", cur.Name, name)
		}
		last = m
		cur = m.Struct
	}
	return last, ""
}

func (u *udt) memberNames() string {
	names := make([]string, 0, len(u.Members))
	for _, m := range u.Members {
		names = append(names, m.Name)
	}
	return strings.Join(names, ", ")
}

// usedTypesInOrder lists the UDTs the tags use, nested types before the
// types that contain them, each once.
func (lw *lowered) usedTypesInOrder() []*udt {
	var used []*udt
	for _, t := range append(append([]tagDef{}, lw.ctrlTags...), lw.progTags...) {
		used = append(used, t.Struct)
	}
	return typesInOrder(used)
}

// writtenTypes are the UDTs a whole project is written with: the ones its
// tags use, and the ones its Add-On Instructions' parameters and local tags
// do.
func (lw *lowered) writtenTypes() []*udt {
	used := lw.usedTypesInOrder()
	for _, a := range lw.aoiOrder {
		for _, p := range a.Params {
			used = append(used, p.Struct)
		}
		for _, t := range a.Locals {
			used = append(used, t.Struct)
		}
	}
	return typesInOrder(used)
}

// typesInOrder is the given UDTs (nil is none) and the ones they are made
// of, by name, nested types before the types that contain them, each once.
func typesInOrder(used []*udt) []*udt {
	var out []*udt
	seen := map[string]bool{}
	var visit func(u *udt)
	visit = func(u *udt) {
		if u == nil || seen[strings.ToLower(u.Name)] {
			return
		}
		seen[strings.ToLower(u.Name)] = true
		for _, m := range u.Members {
			visit(m.Struct)
		}
		out = append(out, u)
	}
	roots := map[string]*udt{}
	for _, u := range used {
		if u != nil {
			roots[strings.ToLower(u.Name)] = u
		}
	}
	for _, k := range sortedKeysUDT(roots) {
		visit(roots[k])
	}
	return out
}

func sortedKeysUDT(m map[string]*udt) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// structValue renders a structure's Decorated value: start is the value
// the runtime starts it at (udt.Start, or the enclosing value's member),
// and init the manifest's initial values over it (member name → value,
// nested maps for nested types, a list for an array), as nautilus seeds a
// tag: what init: names wins, every other member keeps its start value.
// checkStructInit has already refused an init it cannot spell. Returns
// the inner XML lines.
func structValue(u *udt, init any, start ir.Value, w func(string, ...any)) {
	vals, _ := init.(map[string]any)
	for _, m := range u.Members {
		v := memberInit(vals, m.Key)
		sv := fieldStart(start, m.Key)
		list, _ := v.([]any)
		switch {
		case m.Dim > 0 && m.Struct == nil:
			rx := m.radix()
			w(`<ArrayMember Name="%s" DataType="%s" Dimensions="%d" Radix="%s">`, attr(m.Name), m.DataType, m.Dim, attr(rx))
			for i := 0; i < m.Dim; i++ {
				w(`<Element Index="[%d]" Value="%s"/>`, i, spellInRadix(m.DataType, rx, memberValue(m.DataType, listAt(list, i), elemStart(sv, i))))
			}
			w(`</ArrayMember>`)
		case m.Dim > 0:
			w(`<ArrayMember Name="%s" DataType="%s" Dimensions="%d">`, attr(m.Name), m.DataType, m.Dim)
			for i := 0; i < m.Dim; i++ {
				w(`<Element Index="[%d]">`, i)
				w(`<Structure DataType="%s">`, m.DataType)
				structValue(m.Struct, listAt(list, i), elemStart(sv, i), w)
				w(`</Structure>`)
				w(`</Element>`)
			}
			w(`</ArrayMember>`)
		case m.Str:
			emptyStringValue(m.Name, m.DataType, w)
		case m.Struct != nil:
			w(`<StructureMember Name="%s" DataType="%s">`, attr(m.Name), m.DataType)
			structValue(m.Struct, v, sv, w)
			w(`</StructureMember>`)
		case m.DataType == "BOOL":
			w(`<DataValueMember Name="%s" DataType="BOOL" Value="%s"/>`, attr(m.Name), memberValue(m.DataType, v, sv))
		default:
			rx := m.radix()
			w(`<DataValueMember Name="%s" DataType="%s" Radix="%s" Value="%s"/>`, attr(m.Name), m.DataType, attr(rx), spellInRadix(m.DataType, rx, memberValue(m.DataType, v, sv)))
		}
	}
}

// radix is the radix the member is shown in: its @logix pragma's, else the
// type's usual. The member's values in a tag's data are spelled in it, as
// Studio exports them.
func (m udtMember) radix() string {
	if m.radixOv != "" {
		return m.radixOv
	}
	return radixOf(m.DataType)
}

func memberInit(vals map[string]any, name string) any {
	if vals == nil {
		return nil
	}
	for k, v := range vals {
		if strings.EqualFold(k, name) {
			return v
		}
	}
	return nil
}

func listAt(list []any, i int) any {
	if i < len(list) {
		return list[i]
	}
	return nil
}

// fieldStart is a struct value's member by name; a zero Value when the
// value carries none (the member then starts at its type's zero).
func fieldStart(v ir.Value, name string) ir.Value {
	if v.Kind != ir.TypeStruct || v.Struct == nil {
		return ir.Value{}
	}
	for i, f := range v.Struct.Fields {
		if strings.EqualFold(f.Name, name) && i < len(v.Fld) {
			return v.Fld[i]
		}
	}
	return ir.Value{}
}

func elemStart(v ir.Value, i int) ir.Value {
	if v.Kind == ir.TypeArray && i < len(v.Arr) {
		return v.Arr[i]
	}
	return ir.Value{}
}

// memberValue spells a scalar member's value: the manifest's when given
// (checkStructInit proved it spells), else its start value, else zero.
func memberValue(dt string, v any, start ir.Value) string {
	if v != nil {
		if s, ok := literal(dt, fmt.Sprint(v)); ok && s != "" {
			return s
		}
	}
	switch start.Kind {
	case ir.TypeBool:
		if start.B {
			return "1"
		}
		return "0"
	case ir.TypeInt:
		return strconv.FormatInt(start.I, 10)
	case ir.TypeReal:
		return formatReal(start.F)
	}
	return zeroOf(dt)
}

// checkStructInit refuses a manifest init: for a structure tag (dim > 0:
// an array of them) that the writer could not write as nautilus seeds it:
// a value no Logix literal of the member's type spells, a list for a
// member that is no array or longer than it, a map for a scalar. Written
// as zero, it would start the controller at a value nobody chose.
func (lw *lowered) checkStructInit(name string, u *udt, dim int, init any, line int) bool {
	if init == nil {
		return true
	}
	bad := func(path, why string) bool {
		lw.diag(ruleInit, line, "", "%s: init: %s %s; give a value of the member's type, or leave it out to start at the TYPE's initial value", name, path, why)
		return false
	}
	var walk func(path string, u *udt, v any) bool
	walk = func(path string, u *udt, v any) bool {
		vals, ok := v.(map[string]any)
		if !ok {
			return bad(path, fmt.Sprintf("is %v, not a structure's members (a map)", v))
		}
		good := true
		for _, m := range u.Members {
			mv := memberInit(vals, m.Key)
			if mv == nil {
				continue
			}
			p := path + "." + m.Name
			if m.Str {
				if s := fmt.Sprint(mv); s != "" {
					lw.top().strInits++
					lw.diag(ruleInit, line, "", "%s: init: %s is %q: a string starts empty on this target (#1842); an initial value is not written", name, p, s)
					good = false
				}
				continue
			}
			if m.Dim > 0 {
				list, isList := mv.([]any)
				if !isList {
					good = bad(p, fmt.Sprintf("is %v, not a list for an array of %d", mv, m.Dim)) && good
					continue
				}
				if len(list) > m.Dim {
					good = bad(p, fmt.Sprintf("has %d values for an array of %d", len(list), m.Dim)) && good
					continue
				}
				for i, e := range list {
					if e == nil {
						continue
					}
					ep := fmt.Sprintf("%s[%d]", p, i)
					if m.Struct != nil {
						good = walk(ep, m.Struct, e) && good
					} else if s, ok := literal(m.DataType, fmt.Sprint(e)); !ok || s == "" || isComposite(e) {
						good = bad(ep, fmt.Sprintf("is %v, not a literal a Logix %s carries", e, m.DataType)) && good
					}
				}
				continue
			}
			if m.Struct != nil {
				good = walk(p, m.Struct, mv) && good
				continue
			}
			if s, ok := literal(m.DataType, fmt.Sprint(mv)); !ok || s == "" || isComposite(mv) {
				good = bad(p, fmt.Sprintf("is %v, not a literal a Logix %s carries", mv, m.DataType)) && good
			}
		}
		return good
	}
	if dim > 0 {
		list, ok := init.([]any)
		if !ok {
			return bad(name, fmt.Sprintf("is %v, not a list for an array of %d", init, dim))
		}
		if len(list) > dim {
			return bad(name, fmt.Sprintf("has %d values for an array of %d", len(list), dim))
		}
		good := true
		for i, e := range list {
			if e != nil {
				good = walk(fmt.Sprintf("%s[%d]", name, i), u, e) && good
			}
		}
		return good
	}
	return walk(name, u, init)
}

func isComposite(v any) bool {
	switch v.(type) {
	case map[string]any, []any:
		return true
	}
	return false
}

// commentSrc is a library source prepared for trailingComment: its text,
// the same text with every comment blanked (fbcatalog.StripComments), and
// the offset each line starts at — computed once per library, not per
// declaration.
type commentSrc struct {
	src, code string
	starts    []int
}

func newCommentSrc(src string) *commentSrc {
	c := &commentSrc{src: src, code: fbcatalog.StripComments(src), starts: []int{0}}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			c.starts = append(c.starts, i+1)
		}
	}
	return c
}

// trailingComment is the comment that follows code on a source line (1-based)
// — `Mode : DINT; (* the skid's mode *)` — or "" when the line has none.
// A (* … *) comment may run onto the lines after it (a multi-line
// description); each of its lines is trimmed, and the lines are joined
// with "\n". A (* @… *) pragma is not prose and gives "". A comment on a
// line of its own documents nothing here: it is not trailing.
func (c *commentSrc) trailingComment(line int) string {
	if c == nil || line < 1 || line > len(c.starts) {
		return ""
	}
	src, code := c.src, c.code
	start, end := c.starts[line-1], len(src)
	if line < len(c.starts) {
		end = c.starts[line] - 1
	}
	open := -1
	for i := start; i < end; i++ {
		if src[i] != code[i] {
			open = i
			break
		}
	}
	if open < 0 || strings.TrimSpace(code[start:open]) == "" {
		return ""
	}
	var text string
	if strings.HasPrefix(src[open:], "//") {
		text = src[open+2 : end]
	} else {
		text = closeBlock(src[open:])
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	text = strings.Join(lines, "\n")
	if strings.HasPrefix(text, "@") {
		return ""
	}
	return text
}

// closeBlock is the text inside the (* … *) comment s starts with, nested
// comments included; an unclosed comment runs to the end of s.
func closeBlock(s string) string {
	depth := 0
	for i := 0; i+1 < len(s); i++ {
		switch {
		case s[i] == '(' && s[i+1] == '*':
			depth++
			i++
		case s[i] == '*' && s[i+1] == ')':
			depth--
			i++
			if depth == 0 {
				return s[2 : i-1]
			}
		}
	}
	return s[2:]
}

// declDescription is the description a program variable's declaration gives
// its tag: its trailing comment, the same rule as a UDT member's, less what
// `naut logix import` says there by itself (l5x.DescriptionOf). A line that
// declares several variables has one comment for none of them.
func (lw *lowered) declDescription(cs *commentSrc, vars []ld.VarDecl, v ld.VarDecl) string {
	for _, o := range vars {
		if o.POU == "" && o.Line == v.Line && !strings.EqualFold(o.Name, v.Name) {
			return ""
		}
	}
	return l5x.DescriptionOf(cs.trailingComment(v.Line))
}
