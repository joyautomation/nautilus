package importer

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/stmap"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The Logix dialect of an ST routine that nautilus ST says otherwise
// (#1842). Logix calls its string instructions as statements whose last
// operand is the destination; nautilus assigns an IEC function's value:
//
//	CONCAT(a, b, d);          d := CONCAT(a, b);
//	DTOS(n, d);               d := DINT_TO_STRING(n);
//	STOD(s, d);               d := STRING_TO_DINT(s);
//	STOR(s, d);               d := STRING_TO_REAL(s);
//	SIZE(arr, 0, d);          d := 8;   (arr a declared ARRAY [0..7])
//	s.LEN                     LEN(s)    (read only)
//	n := r * 1000;            n := REAL_TO_DINT(r * 1000);
//	b := 1;                   b := TRUE;  (0: FALSE; only these literals)
//
// The operands keep their text and order (logix/stmap is the table both
// directions read), and the routine keeps its lines, so the import's
// report and `naut check` still point at the line the export has. The
// REAL store is the implicit conversion Logix makes as it stores a REAL
// into an integer, halves to even, as REAL_TO_DINT does (verified on a
// v38 controller, logix/writer/convert.go); the writer writes the
// conversion back as that plain store.
//
// What has no IEC form yet is refused by name: the routine is incomplete
// and its file says so (the instructions in stmap.Refused, a call that is
// not a statement of its own, a write to .LEN, a .DATA access).

// stRewrite is one routine's rewrite: the text, and what the import notes.
type stRewrite struct {
	im *importer
	sc *scope
	// used names each mapped instruction the routine calls (and "SIZE").
	used    map[string]bool
	refused []string
}

// rewriteST rewrites a Logix ST routine's text into nautilus ST. On a text
// the lexer refuses it changes nothing: `naut check` reports that text.
func (im *importer) rewriteST(sc *scope, text string) (string, *stRewrite) {
	rw := &stRewrite{im: im, sc: sc, used: map[string]bool{}}
	for _, pass := range []func(string) string{rw.lenPass, rw.procPass, rw.realPass, rw.cmpPass, rw.intRealPass} {
		text = pass(text)
	}
	return text, rw
}

func (rw *stRewrite) refuse(format string, args ...any) {
	rw.refused = append(rw.refused, fmt.Sprintf(format, args...))
}

// tokens lexes text with each token's byte offset; nil when it does not
// lex.
func tokens(text string) ([]st.Token, []int) {
	toks, errs := st.LexErrors(text)
	if len(errs) > 0 {
		return nil, nil
	}
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	offs := make([]int, len(toks))
	for i, t := range toks {
		if t.Type == st.TokenEOF || t.Line < 1 || t.Line > len(starts) {
			offs[i] = len(text)
			continue
		}
		offs[i] = starts[t.Line-1] + t.Col - 1
	}
	return toks, offs
}

// splice applies non-overlapping edits, given in text order.
type textEdit struct {
	from, to int
	text     string
}

func splice(text string, edits []textEdit) string {
	if len(edits) == 0 {
		return text
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].from < edits[j].from })
	var b strings.Builder
	at := 0
	for _, e := range edits {
		if e.from < at {
			continue
		}
		b.WriteString(text[at:e.from])
		b.WriteString(e.text)
		at = e.to
	}
	b.WriteString(text[at:])
	return b.String()
}

// statementStart says whether the token after toks[i] begins a statement.
func statementStart(toks []st.Token, i int) bool {
	if i < 0 {
		return true
	}
	switch toks[i].Type {
	case st.TokenSemicolon, st.TokenThen, st.TokenElse, st.TokenDo, st.TokenRepeat, st.TokenColon:
		return true
	}
	return false
}

// closing is the index of the bracket that closes the one at open, or -1.
func closing(toks []st.Token, open int) int {
	depth := 0
	for i := open; i < len(toks); i++ {
		switch toks[i].Type {
		case st.TokenLParen, st.TokenLBracket:
			depth++
		case st.TokenRParen, st.TokenRBracket:
			depth--
			if depth == 0 {
				return i
			}
		case st.TokenEOF:
			return -1
		}
	}
	return -1
}

// lenPass rewrites a string's .LEN read as LEN(s), and refuses a write
// to it or a .DATA access.
func (rw *stRewrite) lenPass(text string) string {
	toks, offs := tokens(text)
	var edits []textEdit
	for i := 1; i+1 < len(toks); i++ {
		if toks[i].Type != st.TokenDot || toks[i+1].Type != st.TokenIdent {
			continue
		}
		member := strings.ToUpper(toks[i+1].Literal)
		if member != "LEN" && member != "DATA" {
			continue
		}
		start := refStart(toks, i-1)
		if start < 0 {
			continue
		}
		base := strings.TrimSpace(text[offs[start]:offs[i]])
		e, err := st.ParseExpr(base)
		if err != nil {
			continue
		}
		if dt, dim, ok := rw.refType(e); !ok || dim > 0 || !rw.isString(dt) {
			continue
		}
		line := toks[i].Line
		if member == "DATA" {
			rw.refuse("line %d: %s.DATA: a string's characters as SINTs have no nautilus form", line, base)
			continue
		}
		if toks[i+2].Type == st.TokenAssign {
			rw.refuse("line %d: %s.LEN := …: a string's length is written by the instruction that writes the string; nautilus has no form that sets it", line, base)
			continue
		}
		edits = append(edits, textEdit{offs[start], offs[i+1] + len(toks[i+1].Literal), "LEN(" + base + ")"})
	}
	return splice(text, edits)
}

// refStart walks back from toks[end] over a reference (a.b[i].c) and
// returns the index of its first token, or -1.
func refStart(toks []st.Token, end int) int {
	i := end
	for i >= 0 {
		switch toks[i].Type {
		case st.TokenRBracket:
			depth := 0
			for ; i >= 0; i-- {
				if toks[i].Type == st.TokenRBracket {
					depth++
				} else if toks[i].Type == st.TokenLBracket {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			i--
			continue
		case st.TokenIdent:
			if i > 0 && toks[i-1].Type == st.TokenDot {
				i -= 2
				continue
			}
			return i
		}
		return -1
	}
	return -1
}

// procPass rewrites each string instruction's statement into assignment
// form, SIZE into its literal, and refuses the rest by name.
func (rw *stRewrite) procPass(text string) string {
	toks, offs := tokens(text)
	var edits []textEdit
	for i := 0; i+1 < len(toks); i++ {
		if toks[i].Type != st.TokenIdent || toks[i+1].Type != st.TokenLParen {
			continue
		}
		if i > 0 && toks[i-1].Type == st.TokenDot {
			continue // a member that happens to be called so
		}
		name := strings.ToUpper(toks[i].Literal)
		p, mapped := stmap.Procs[name]
		why, refused := stmap.Refused[name]
		if !mapped && !refused && name != "SIZE" {
			continue
		}
		line := toks[i].Line
		if refused {
			rw.refuse("line %d: %s: %s", line, name, why)
			continue
		}
		end := closing(toks, i+1)
		if !statementStart(toks, i-1) || end < 0 || toks[end+1].Type != st.TokenSemicolon {
			rw.refuse("line %d: %s is a Logix instruction, called as a statement of its own; here it is not, which Logix has no form for", line, name)
			continue
		}
		args := splitArgs(text, toks, offs, i+1, end)
		var out string
		var ok bool
		if name == "SIZE" {
			out, ok = rw.size(line, args)
		} else {
			out, ok = rw.proc(line, p, args)
		}
		if ok {
			edits = append(edits, textEdit{offs[i], offs[end+1] + 1, out})
		}
	}
	return splice(text, edits)
}

// splitArgs is the text of each operand between the brackets at open and
// end, trimmed.
func splitArgs(text string, toks []st.Token, offs []int, open, end int) []string {
	var args []string
	from := offs[open] + 1
	depth := 0
	for k := open + 1; k < end; k++ {
		switch toks[k].Type {
		case st.TokenLParen, st.TokenLBracket:
			depth++
		case st.TokenRParen, st.TokenRBracket:
			depth--
		case st.TokenComma:
			if depth == 0 {
				args = append(args, strings.TrimSpace(text[from:offs[k]]))
				from = offs[k] + 1
			}
		}
	}
	return append(args, strings.TrimSpace(text[from:offs[end]]))
}

// proc writes one mapped instruction in assignment form.
func (rw *stRewrite) proc(line int, p stmap.Proc, args []string) (string, bool) {
	if len(args) != p.Args {
		rw.refuse("line %d: %s takes %d operands, not %d", line, p.Name, p.Args, len(args))
		return "", false
	}
	dest := args[len(args)-1]
	srcs := args[:len(args)-1]
	appends, ok := stmap.Appends(p.Name, srcs, dest, sameRef)
	if !ok {
		rw.refuse("line %d: %s(%s): the destination %s is also an operand other than CONCAT's first (the append form, the one mapped); what Logix does when they overlap that way is not measured", line, p.Name, strings.Join(args, ", "), dest)
		return "", false
	}
	for _, s := range srcs {
		if !rw.hasType(s, p.Source) {
			rw.refuse("line %d: %s(%s): the operand %s is not a %s, which is the only %s this import maps", line, p.Name, strings.Join(args, ", "), s, p.Source, p.Name)
			return "", false
		}
	}
	to := ""
	for _, d := range p.Dests {
		if rw.hasType(dest, d) {
			to = d
		}
	}
	if to == "" {
		rw.refuse("line %d: %s(%s): the destination %s is not a %s, which are the %s destinations this import maps", line, p.Name, strings.Join(args, ", "), dest, strings.Join(p.Dests, " or "), p.Name)
		return "", false
	}
	rw.used[p.Name] = true
	if appends {
		rw.used["append"] = true
	}
	return fmt.Sprintf("%s := %s(%s);", dest, p.FnFor(to), strings.Join(srcs, ", ")), true
}

// size writes SIZE of a declared fixed array's first dimension as that
// dimension's length.
func (rw *stRewrite) size(line int, args []string) (string, bool) {
	if len(args) != 3 {
		rw.refuse("line %d: SIZE takes 3 operands, not %d", line, len(args))
		return "", false
	}
	if args[1] != "0" {
		rw.refuse("line %d: SIZE(%s): only dimension 0 of a one-dimensional array maps", line, strings.Join(args, ", "))
		return "", false
	}
	e, err := st.ParseExpr(args[0])
	n := 0
	if err == nil {
		_, n, _ = rw.refType(e)
	}
	// An Add-On Instruction's array parameter is the caller's array, of
	// whatever size the caller passes: SIZE is how the block learns it,
	// and the definition's size is not it. A member array of a structure
	// is the type's own size, and folds.
	if id, isIdent := e.(*st.IdentExpr); isIdent && rw.sc.params[strings.ToLower(id.Name)] != nil {
		rw.refuse("line %d: SIZE(%s): %s is an array parameter, whose size is the caller's array's, not the definition's", line, strings.Join(args, ", "), args[0])
		return "", false
	}
	if n <= 0 {
		rw.refuse("line %d: SIZE(%s): %s is not an array of a size the export declares", line, strings.Join(args, ", "), args[0])
		return "", false
	}
	if !rw.hasType(args[2], "DINT") {
		rw.refuse("line %d: SIZE(%s): the destination %s is not a DINT", line, strings.Join(args, ", "), args[2])
		return "", false
	}
	rw.used["SIZE"] = true
	return fmt.Sprintf("%s := %d;", args[2], n), true
}

// realPass wraps the right-hand side of an assignment of a REAL to an
// integer in REAL_TO_<int>, the conversion Logix makes as it stores, and
// spells the literal 1 or 0 stored into a BOOL as TRUE or FALSE.
func (rw *stRewrite) realPass(text string) string {
	toks, offs := tokens(text)
	var edits []textEdit
	for i := 0; i < len(toks); i++ {
		if toks[i].Type == st.TokenEOF || !statementStart(toks, i-1) || toks[i].Type != st.TokenIdent {
			continue
		}
		assign, semi := -1, -1
		depth := 0
	scan:
		for k := i; k < len(toks); k++ {
			switch toks[k].Type {
			case st.TokenLParen, st.TokenLBracket:
				depth++
			case st.TokenRParen, st.TokenRBracket:
				depth--
			case st.TokenAssign:
				if depth == 0 && assign < 0 {
					assign = k
				}
			case st.TokenSemicolon, st.TokenEOF:
				semi = k
				break scan
			}
		}
		if assign < 0 || semi < 0 || toks[semi].Type != st.TokenSemicolon {
			continue
		}
		lhs, err := st.ParseExpr(text[offs[i]:offs[assign]])
		if err != nil {
			continue
		}
		dt, dim, ok := rw.refType(lhs)
		to := strings.ToUpper(dt)
		if !ok || dim > 0 {
			continue
		}
		rhsText := strings.TrimSpace(text[offs[assign]+2 : offs[semi]])
		rhs, err := st.ParseExpr(rhsText)
		if err != nil {
			continue
		}
		from := offs[assign] + 2
		for from < offs[semi] && (text[from] == ' ' || text[from] == '\t') {
			from++
		}
		end := from + len(strings.TrimRight(text[from:offs[semi]], " \t"))
		switch {
		case to == "BOOL":
			// Logix stores the literal 1 or 0 into a BOOL; nautilus
			// spells them TRUE and FALSE, which the writer writes back
			// as 1 and 0. Any other integer stays what it was: an error.
			if n, isNum := rhs.(*st.NumberLit); isNum && n.Base == 10 && (n.Value == "0" || n.Value == "1") {
				lit := "FALSE"
				if n.Value == "1" {
					lit = "TRUE"
				}
				edits = append(edits, textEdit{from, end, lit})
			}
		case (to == "REAL" || to == "LREAL") && rw.dintRef(rhsText, nil):
			edits = append(edits, textEdit{from, end, "DINT_TO_" + to + "(" + text[from:end] + ")"})
		case to == "SINT" || to == "INT" || to == "DINT":
			if rw.exprType(rhs) == "REAL" {
				edits = append(edits, textEdit{from, end, "REAL_TO_" + to + "(" + text[from:end] + ")"})
			}
		}
		i = semi
	}
	return splice(text, edits)
}

// hasType says whether operand text is a reference of type want ("STRING"
// matches a string type of the project's own length too). A literal is
// none: what a controller builds there is not measured (#1842).
func (rw *stRewrite) hasType(text, want string) bool {
	e, err := st.ParseExpr(text)
	if err != nil {
		return false
	}
	dt, dim, ok := rw.refType(e)
	if !ok || dim > 0 {
		return false
	}
	if want == "STRING" {
		return rw.isString(dt)
	}
	return strings.EqualFold(dt, want)
}

// isString says whether a Logix type is STRING or a string type the
// project declares.
func (rw *stRewrite) isString(dtype string) bool {
	if strings.EqualFold(dtype, "STRING") {
		return true
	}
	_, ok := l5x.StringLength(rw.im.dataType(dtype))
	return ok
}

// exprType is the Logix type an expression computes in, as far as the
// import can tell: "REAL", an integer, "BOOL", or "" when it cannot.
func (rw *stRewrite) exprType(e st.Expression) string {
	switch x := e.(type) {
	case *st.NumberLit:
		if x.Base == 10 && strings.ContainsAny(x.Value, ".eE") {
			return "REAL"
		}
		return "DINT"
	case *st.IdentExpr, *st.MemberExpr, *st.IndexExpr:
		dt, dim, ok := rw.refType(e)
		if !ok || dim > 0 {
			return ""
		}
		return strings.ToUpper(dt)
	case *st.UnaryExpr:
		if strings.EqualFold(x.Op, "NOT") {
			return "BOOL"
		}
		return rw.exprType(x.Operand)
	case *st.BinaryExpr:
		switch strings.ToUpper(x.Op) {
		case "+", "-", "*", "/", "**":
			l, r := rw.exprType(x.Left), rw.exprType(x.Right)
			if l == "" || r == "" {
				return ""
			}
			if l == "REAL" || r == "REAL" {
				return "REAL"
			}
			return "DINT"
		case "MOD":
			return "DINT"
		}
		return "BOOL"
	case *st.CallExpr:
		switch strings.ToUpper(x.Name) {
		case "SQRT", "LN", "LOG", "EXP", "SIN", "COS", "TAN", "ASIN", "ACOS", "ATAN":
			return "REAL"
		case "ABS":
			if len(x.Args) == 1 {
				return rw.exprType(x.Args[0])
			}
		}
	}
	return ""
}

// refType is a reference's Logix type, and its array length (0 for a
// scalar).
func (rw *stRewrite) refType(e st.Expression) (dtype string, dim int, ok bool) {
	switch x := e.(type) {
	case *st.IdentExpr:
		f := rw.sc.lookup(x.Name)
		if f == nil || f.refused != nil {
			return "", 0, false
		}
		if strings.TrimSpace(f.dims) != "" {
			n, err := strconv.Atoi(strings.TrimSpace(f.dims))
			if err != nil || n <= 0 {
				return "", 0, false // more than one dimension
			}
			return f.dtype, n, true
		}
		return f.dtype, 0, true
	case *st.IndexExpr:
		dt, n, ok := rw.refType(x.Array)
		if !ok || n == 0 || len(x.Indices) != 1 {
			return "", 0, false
		}
		return dt, 0, true
	case *st.MemberExpr:
		dt, n, ok := rw.refType(x.Object)
		if !ok || n > 0 {
			return "", 0, false
		}
		if a := rw.im.aois[strings.ToLower(dt)]; a != nil {
			for _, p := range a.Parameters {
				if strings.EqualFold(p.Name, x.Member) {
					return p.DataType, p.Dimension, true
				}
			}
			return "", 0, false
		}
		d := rw.im.dataType(dt)
		if d == nil {
			return "", 0, false
		}
		if _, isStr := l5x.StringLength(d); isStr {
			return "", 0, false
		}
		for _, m := range d.Members {
			if strings.EqualFold(m.Name, x.Member) {
				t := m.DataType
				if strings.EqualFold(t, "BIT") {
					t = "BOOL"
				}
				return t, m.Dimension, true
			}
		}
	}
	return "", 0, false
}

// dataType is the export's user-defined type of that name, or nil.
func (im *importer) dataType(name string) *l5x.DataType {
	if im.file == nil || im.file.Controller == nil {
		return nil
	}
	for _, d := range im.file.Controller.DataTypes {
		if strings.EqualFold(d.Name, name) {
			return d
		}
	}
	return nil
}

// notes records what the rewrite did and refused: one note per mapped
// instruction the routine uses (what nautilus does where the controller
// is not measured), SIZE's literal, and each refusal.
func (rw *stRewrite) notes(owner string) (complete bool) {
	names := make([]string, 0, len(rw.used))
	for n := range rw.used {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if n == "SIZE" {
			rw.im.proj.note(owner, -1, "st-size", "SIZE of a fixed array is written as its length, a literal; a write-back writes the literal, not SIZE (#1842)")
			continue
		}
		if n == "append" {
			rw.im.proj.note(owner, -1, "st-string", fmt.Sprintf("CONCAT's append form is written as Buf := CONCAT(Buf, x). On %s; %s", stmap.AppendUnmeasured, stmap.NotMeasured))
			continue
		}
		p := stmap.Procs[n]
		rw.im.proj.note(owner, -1, "st-string", fmt.Sprintf("%s is written as %s. On %s; %s", n, strings.ReplaceAll(p.Fn, "%s", "<type>"), p.Unmeasured, stmap.NotMeasured))
	}
	for _, r := range rw.refused {
		rw.im.proj.note(owner, -1, "st-string-refused", r)
	}
	return len(rw.refused) == 0
}

// isStringType reports a Logix STRING or a string type of the project's
// own (a StringFamily DataType).
func (im *importer) isStringType(dtype string) bool {
	if strings.EqualFold(dtype, "STRING") {
		return true
	}
	d := im.dataType(dtype)
	if d == nil {
		return false
	}
	_, ok := l5x.StringLength(d)
	return ok
}

// stringRefused is why the Logix writer would refuse v, a string tag's
// value of Logix type dtype (writer.StringValueRefused), "" when it
// writes it or v is no string value.
func (im *importer) stringRefused(dtype string, v any) string {
	s, ok := v.(string)
	if !ok || s == "" || !im.isStringType(dtype) {
		return ""
	}
	n := 82
	if d := im.dataType(dtype); d != nil {
		n, _ = l5x.StringLength(d)
	}
	return writer.StringValueRefused(dtype, n, s)
}

// stringMember names the member of a string a rung or sheet reference
// reaches into (its LEN or DATA), "" when it reaches none. In ST a .LEN
// read is LEN(s) (lenPass); outside ST it is refused, never carried as a
// member nautilus's STRING does not have.
func (rt *routine) stringMember(a string) string {
	f := rt.sc.lookup(baseOf(a))
	if f == nil || f.refused != nil {
		return ""
	}
	dtype, dims, rest := f.dtype, f.dims, a[len(baseOf(a)):]
	for rest != "" {
		switch rest[0] {
		case '[':
			j := strings.IndexByte(rest, ']')
			if j < 0 {
				return ""
			}
			dims, rest = "", rest[j+1:]
		case '.':
			j := 1
			for j < len(rest) && rest[j] != '.' && rest[j] != '[' {
				j++
			}
			name := rest[1:j]
			rest = rest[j:]
			if dims == "" && rt.im.isStringType(dtype) {
				return strings.ToUpper(name)
			}
			dt, dm, ok := rt.im.memberType(dtype, name)
			if !ok {
				return ""
			}
			dtype, dims = dt, dm
		default:
			return ""
		}
	}
	return ""
}

// stringValueIn names the first string member of a structure value that
// holds text ("member tag", "member slots[2].tag"), "" when none does.
func (im *importer) stringValueIn(dtype string, v any) string {
	var walk func(dtype, path string, v any) string
	walk = func(dtype, path string, v any) string {
		switch x := v.(type) {
		case string:
			if x != "" && im.isStringType(dtype) && path != "" {
				return "member " + path
			}
		case []any:
			for i, e := range x {
				if p := walk(dtype, fmt.Sprintf("%s[%d]", path, i), e); p != "" {
					return p
				}
			}
		case map[string]any:
			d := im.dataType(dtype)
			if d == nil {
				return ""
			}
			for _, m := range d.Members {
				for k, mv := range x {
					if strings.EqualFold(k, m.Name) {
						p := m.Name
						if path != "" {
							p = path + "." + m.Name
						}
						if r := walk(m.DataType, p, mv); r != "" {
							return r
						}
					}
				}
			}
		}
		return ""
	}
	return walk(dtype, "", v)
}

// sameRef reports two operand texts naming the same reference, spelled
// alike but for case and spacing (`Buf` and `buf`, `a[ 1 ]` and `a[1]`).
// A computed index that happens to equal another is not seen (#1842).
func sameRef(a, b string) bool {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), "")) }
	return norm(a) == norm(b)
}
