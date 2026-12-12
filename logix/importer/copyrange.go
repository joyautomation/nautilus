package importer

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A byte-range COP: COP(par.qos, Hndl.qos, 610) copies 610 bytes, the
// length being in elements of the operand's own type (SINT here), starting
// at one member of one structure and running through the members after it,
// into another structure (or the same type in an array element). nautilus
// copies values, not memory, so the import spells it member by member, but
// only when the Logix memory layout of both ranges lines up byte for byte:
// the same members, at the same offsets from the start, of the same size
// and type, each range ending on a member's end (or on the padding after
// it) and staying inside its structure. Anything else stays refused.
//
// Spelled `{ d.a := s.a; d.b := s.b (* @logix COPRANGE k n *) }`, k being
// the assignments and n the COP's length, the writer folds them back into
// the one COP(first source, first target, n); it refuses a run an edit
// broke. The padding between members, which a COP also moves, is never
// written by a program, so it is equal on both sides.
//
// One thing the member form cannot carry: a COP of a STRING copies all of
// its DATA bytes, past LEN too, where nautilus's assignment copies the
// characters up to LEN. A program can only see those bytes through
// .DATA[n]; an export that reads .DATA anywhere is refused here, and
// otherwise the writer's fold gives the controller the very COP it had.
//
// The layout follows Logix's data table, checked against a controller
// (a 5580 emulator; only SINT, INT, DINT, BOOL bits and the built-in STRING are measured, others are refused): a scalar is aligned to its own size, a BOOL is a
// bit of its hidden host member, a STRING is a DINT LEN and its DATA,
// aligned to 4, and every structure is padded to a multiple of 4.

// lfield is one copyable leaf of a type's memory: a scalar, a bit of a host
// byte, or a whole STRING.
type lfield struct {
	path string // from the type's start: ".qos", ".a[2].b"
	off  int
	size int
	typ  string // the member's type; "BOOL" for a bit
	bit  int    // the bit's number, -1 for any other
	meas bool   // the layout of this member is checked on a controller (SINT, INT, DINT, a BOOL bit, the built-in STRING)
}

// maxLayoutFields caps a type's leaves; a COP into a type this wide is
// refused rather than unrolled.
const maxLayoutFields = 512

// layout is a type's memory: its leaves in order, its size and alignment.
type layout struct {
	fields []lfield
	size   int
	align  int
}

var scalarSize = map[string]int{"SINT": 1, "INT": 2, "DINT": 4, "LINT": 8, "REAL": 4, "LREAL": 8}

func alignUp(n, a int) int {
	if a <= 1 {
		return n
	}
	return (n + a - 1) / a * a
}

// layoutOf computes a type's layout, or says why it cannot.
func (im *importer) layoutOf(dtype string, depth int) (*layout, error) {
	if depth > 8 {
		return nil, fmt.Errorf("nested too deep")
	}
	up := strings.ToUpper(dtype)
	if n, ok := scalarSize[up]; ok {
		return &layout{fields: []lfield{{off: 0, size: n, typ: up, bit: -1, meas: up == "SINT" || up == "INT" || up == "DINT"}}, size: n, align: n}, nil
	}
	if up == "STRING" {
		return &layout{fields: []lfield{{off: 0, size: 88, typ: "STRING", bit: -1, meas: true}}, size: 88, align: 4}, nil
	}
	dt := im.dataType(dtype)
	if dt == nil {
		return nil, fmt.Errorf("type %s is not in the export", dtype)
	}
	if n, ok := l5x.StringLength(dt); ok {
		sz := alignUp(4+n, 4)
		return &layout{fields: []lfield{{off: 0, size: sz, typ: dt.Name, bit: -1}}, size: sz, align: 4}, nil
	}
	l := &layout{align: 4}
	off := 0
	hosts := map[string]int{} // hidden host name -> offset
	hostSz := map[string]int{}
	for _, m := range dt.Members {
		if strings.EqualFold(m.DataType, "BIT") {
			h, ok := hosts[strings.ToLower(m.Target)]
			if !ok {
				return nil, fmt.Errorf("bit %s has no host %s", m.Name, m.Target)
			}
			l.fields = append(l.fields, lfield{path: "." + m.Name, off: h, size: hostSz[strings.ToLower(m.Target)], typ: "BOOL", bit: m.BitNumber, meas: true})
			continue
		}
		ml, err := im.layoutOf(m.DataType, depth+1)
		if err != nil {
			return nil, fmt.Errorf("member %s: %v", m.Name, err)
		}
		count := m.Dimension
		if count <= 0 {
			count = 1
		}
		off = alignUp(off, ml.align)
		if ml.align > l.align {
			l.align = ml.align
		}
		if m.Hidden {
			hosts[strings.ToLower(m.Name)] = off
			hostSz[strings.ToLower(m.Name)] = ml.size
			off += ml.size * count
			continue
		}
		for k := 0; k < count; k++ {
			for _, f := range ml.fields {
				// A scalar member is measured; an array of them, a
				// nested structure or a custom string type is not.
				if m.Dimension > 0 || ml.fields[0].path != "" || len(ml.fields) > 1 || strings.EqualFold(m.DataType, "BOOL") {
					f.meas = false
				}
				p := "." + m.Name
				if m.Dimension > 0 {
					p += "[" + strconv.Itoa(k) + "]"
				}
				f.path = p + f.path
				f.off += off
				l.fields = append(l.fields, f)
			}
			off += ml.size
			if len(l.fields) > maxLayoutFields {
				return nil, fmt.Errorf("more than %d members", maxLayoutFields)
			}
		}
	}
	l.size = alignUp(off, l.align)
	return l, nil
}

// span is the members of one structure a range covers.
type span struct {
	parent string // the operand's path up to its last member: "arr[index]", "par"
	typ    string // the parent's type
	fields []lfield
	elem   string // the operand's element type
}

// rangeFields resolves one COP operand to the members its range covers:
// the operand must be a scalar or STRING member of a structure, and the
// range n elements of its type long must start at it, end on a member's
// end or in the padding after one, and stay inside the structure.
func (rt *routine) rangeFields(m string, o copyOp, n int) (*span, *refusal) {
	a := strings.TrimSpace(o.arg)
	cut := strings.LastIndexByte(a, '.')
	if cut < 0 || strings.HasSuffix(a, "]") {
		return nil, refuse(m, "%s(%s): a length of %d from or into a single %s runs into the memory after it", m, a, n, o.elem)
	}
	parent, member := a[:cut], a[cut:]
	po, bad := rt.copyOperand(m, parent)
	if bad != nil {
		return nil, bad
	}
	ptype := po.elem
	lay, err := rt.im.layoutOf(ptype, 0)
	if err != nil {
		return nil, refuse(m, "%s: the memory layout of %s is not known: %v", a, ptype, err)
	}
	unit, ok := scalarSize[strings.ToUpper(o.elem)]
	if !ok {
		if strings.EqualFold(o.elem, "STRING") || rt.im.isStringType(o.elem) {
			unit = 88
			if l, err := rt.im.layoutOf(o.elem, 0); err == nil {
				unit = l.size
			}
		} else {
			return nil, refuse(m, "%s(%s): a length of %d from or into a single %s runs into the memory after it", m, a, n, o.elem)
		}
	}
	var start *lfield
	for i := range lay.fields {
		if strings.EqualFold(lay.fields[i].path, member) {
			start = &lay.fields[i]
		}
	}
	if start == nil || start.bit >= 0 {
		return nil, refuse(m, "%s: not a member a byte-range copy can start at", a)
	}
	lo, hi := start.off, start.off+n*unit
	if hi > lay.size {
		return nil, refuse(m, "%s: a length of %d runs past the end of %s (%d bytes)", a, n, ptype, lay.size)
	}
	for _, f := range lay.fields {
		if f.off < hi && !f.meas {
			return nil, refuse(m, "%s: the memory layout of %s%s (%s) is not measured on a controller yet; only SINT, INT, DINT, BOOL bits and STRING members are carried", a, ptype, f.path, f.typ)
		}
	}
	sp := &span{parent: parent, typ: ptype, elem: o.elem}
	for _, f := range lay.fields {
		if f.off+f.size <= lo || f.off >= hi {
			continue
		}
		if f.off < lo || f.off+f.size > hi {
			return nil, refuse(m, "%s: the range of %d bytes ends inside the member %s", a, n*unit, strings.TrimPrefix(f.path, "."))
		}
		sp.fields = append(sp.fields, f)
	}
	// Whatever the members do not cover is padding, which is never written.
	return sp, nil
}

// rangeCopy lowers COP/CPS(src, dst, n) of two byte ranges to member
// assignments, or refuses when the layouts do not line up.
func (rt *routine) rangeCopy(m string, in *l5x.Instr, src, dst copyOp, n int) (string, *refusal) {
	ss, bad := rt.rangeFields(m, src, n)
	if bad != nil {
		return "", bad
	}
	ds, bad := rt.rangeFields(m, dst, n)
	if bad != nil {
		return "", bad
	}
	if strings.EqualFold(baseOf(ss.parent), baseOf(ds.parent)) {
		return "", refuse(m, "%s(%s, %s, %d): source and destination share %s; the result depends on the direction Logix copies in", m, in.Args[0], in.Args[1], n, baseOf(ss.parent))
	}
	if len(ss.fields) != len(ds.fields) || len(ss.fields) == 0 {
		return "", refuse(m, "%s(%s, %s, %d): %s and %s hold different members in those %d elements", m, in.Args[0], in.Args[1], n, ss.typ, ds.typ, n)
	}
	so := ss.fields[0].off
	do := ds.fields[0].off
	var stmts []string
	hasString := false
	for i := range ss.fields {
		s, d := ss.fields[i], ds.fields[i]
		if s.off-so != d.off-do || s.size != d.size || !strings.EqualFold(s.typ, d.typ) || s.bit != d.bit {
			return "", refuse(m, "%s(%s, %s, %d): %s%s and %s%s do not line up byte for byte (offset %d, %d bytes, %s against offset %d, %d bytes, %s)", m, in.Args[0], in.Args[1], n, ss.typ, s.path, ds.typ, d.path, s.off-so, s.size, s.typ, d.off-do, d.size, d.typ)
		}
		if strings.EqualFold(s.typ, "STRING") || rt.im.isStringType(s.typ) {
			hasString = true
		}
		sr, bad := rt.ref(ss.parent+s.path, "")
		if bad != nil {
			return "", bad
		}
		dr, bad := rt.ref(ds.parent+d.path, "")
		if bad != nil {
			return "", bad
		}
		stmts = append(stmts, dr+" := "+sr)
	}
	if hasString && rt.im.readsStringData() {
		return "", refuse(m, "%s(%s, %s, %d): the copy moves STRINGs whole, DATA bytes past LEN included, and this export reads .DATA, so nautilus's assignment (which copies only up to LEN) would differ", m, in.Args[0], in.Args[1], n)
	}
	rt.markWritten(in.Args[1])
	// The signature binds the pragma to these assignments, this length and
	// these two types' members, so the writer folds nothing an edit (or a
	// member added to a type) has changed.
	sig := RangeSig(m, n, rt.memberNames(ss.parent, ss.typ), rt.memberNames(ds.parent, ds.typ), stmts)
	return "{ " + strings.Join(stmts, "; ") + " (* @logix " + m + "RANGE " + strconv.Itoa(len(stmts)) + " " + strconv.Itoa(n) + " " + sig + " *) }", nil
}

// memberNames is the nautilus-side names of a structure's visible members,
// in order.
func (rt *routine) memberNames(parent, typ string) []string {
	var out []string
	dt := rt.im.dataType(typ)
	if dt == nil {
		return nil
	}
	for _, m := range dt.Members {
		if m.Hidden {
			continue
		}
		r, bad := rt.ref(parent+"."+m.Name, "")
		if bad != nil {
			r = m.Name
		}
		out = append(out, r[strings.LastIndexByte(r, '.')+1:]+":"+rt.im.memberClass(&m, 0))
	}
	return out
}

// memberClass is what the memory layout of a member depends on, spelled the
// way the writer spells it from the nautilus types (logix/writer/copyrange.go):
// the scalar type, STRING, or a nested structure's own member classes, and
// the dimension. A retyped member changes it, so the signature does.
func (im *importer) memberClass(m *l5x.Member, depth int) string {
	dim := ""
	if m.Dimension > 0 {
		dim = "[" + strconv.Itoa(m.Dimension) + "]"
	}
	up := strings.ToUpper(m.DataType)
	switch {
	case up == "BIT" || up == "BOOL":
		return "BOOL" + dim
	case scalarSize[up] != 0:
		return up + dim
	case up == "STRING" || im.isStringType(m.DataType):
		return "STRING" + dim
	}
	dt := im.dataType(m.DataType)
	if dt == nil || depth > 8 {
		return strings.ToLower(m.DataType) + dim
	}
	var parts []string
	for i := range dt.Members {
		if !dt.Members[i].Hidden {
			parts = append(parts, im.memberClass(&dt.Members[i], depth+1))
		}
	}
	return "{" + strings.Join(parts, ",") + "}" + dim
}

// RangeSig is the pragma's signature: a hash of the copy's length, both
// structures' member names and types and the member assignments. The writer
// (logix/writer/copyrange.go) computes the same from what it reads.
func RangeSig(instr string, n int, src, dst []string, stmts []string) string {
	h := fnv.New32a()
	fmt.Fprintf(h, "%s|", strings.ToUpper(instr))
	norm := func(s string) string { return strings.ToLower(strings.ReplaceAll(s, " ", "")) }
	fmt.Fprintf(h, "%d|%s|%s|%s", n, norm(strings.Join(src, ",")), norm(strings.Join(dst, ",")), norm(strings.Join(stmts, ";")))
	return fmt.Sprintf("%08x", h.Sum32())
}

// readsStringData reports an export whose logic names a string's .DATA
// anywhere, the one way a program sees the bytes past LEN.
func (im *importer) readsStringData() bool {
	tags := append([]*l5x.Tag{}, im.file.Controller.Tags...)
	for _, p := range im.file.Controller.Programs {
		tags = append(tags, p.Tags...)
	}
	for _, t := range tags {
		if strings.Contains(strings.ToLower(t.AliasFor), ".data") {
			return true // an alias reaches a string's bytes
		}
	}
	for _, r := range im.allRoutines() {
		if strings.Contains(im.textOf(r), ".data") {
			return true
		}
	}
	return false
}
