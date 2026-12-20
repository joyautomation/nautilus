package writer

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/logix/stmap"
)

// Strings (#1842). A nautilus STRING is a Logix STRING, and a string type
// of the project's own length is declared as an alias of STRING with its
// length in a pragma, as `naut logix import` writes it:
//
//	TYPE STRING12 : STRING; (* @logix STRING 12 *) END_TYPE
//
// which the writer gives back as the StringFamily <DataType> it was. A
// string is a structure on Logix: a tag, local or UDT member of one
// starts empty (an initial value is refused), an Add-On Instruction takes
// one only as VAR_IN_OUT, and an array of them is not in the subset.
//
// In ST the string functions are written as the Logix instructions
// logix/stmap maps them to, and only where Logix has that instruction's
// form: the whole right-hand side of an assignment, each operand a
// reference of the instruction's type.
//
//	d := CONCAT(a, b);           CONCAT(a, b, d);
//	d := DINT_TO_STRING(n);      DTOS(n, d);
//	n := STRING_TO_DINT(s);      STOD(s, n);   (STRING_TO_INT into an INT)
//	r := STRING_TO_REAL(s);      STOR(s, r);
//	LEN(s)                       s.LEN
//	a = b, a <> b                as written
//
// Anything else with a string in it is refused, naming #1842: a call
// nested in an expression (no temporary tag is made for it: a new local
// changes the AOI's definition, which an online edit cannot carry), a
// string literal, a string copy, CONCAT of more than two. Where the
// controller's behaviour is not measured, each instruction warns, once
// per write: logix/string-unmeasured.

// StringUnmeasuredRule warns that a string instruction's edge behaviour
// on the controller is not measured (stmap).
const StringUnmeasuredRule = "logix/string-unmeasured"

// strType is a string type the libraries declare: an alias of STRING.
type strType struct {
	Name string
	Len  int // 0: the alias has no @logix STRING n pragma
	Line int
}

var stringPragma = regexp.MustCompile(`\(\*\s*@logix\s+STRING\s+(\d+)\s*\*\)`)

// loadStringType records td when it is an alias of STRING.
func (lw *lowered) loadStringType(td *st.TypeDecl, lib string) {
	if td.Type == nil || !strings.EqualFold(td.Type.String(), "STRING") {
		return
	}
	t := &strType{Name: td.Name, Line: td.Pos.Line}
	lines := strings.Split(lib, "\n")
	if td.Pos.Line >= 1 && td.Pos.Line <= len(lines) {
		if m := stringPragma.FindStringSubmatch(lines[td.Pos.Line-1]); m != nil {
			t.Len, _ = strconv.Atoi(m[1])
		}
	}
	lw.strTypes[strings.ToLower(td.Name)] = t
}

// stringType says whether typ is STRING or a string type the libraries
// declare, and the Logix data type it is written as.
func (lw *lowered) stringType(typ string) (dataType string, ok bool) {
	typ = strings.TrimSpace(typ)
	if strings.EqualFold(typ, "STRING") {
		return "STRING", true
	}
	t := lw.strTypes[strings.ToLower(typ)]
	if t == nil {
		return "", false
	}
	return t.Name, true
}

// useStringType checks a declaration of a string type, and marks a string
// type of the project's own for its <DataType>. use names the declaration
// for the diagnostic.
func (lw *lowered) useStringType(typ string, dim int, line int, use string) (string, bool) {
	dt, _ := lw.stringType(typ)
	if dim > 0 {
		lw.diag(ruleArrayShape, line, "", "%s: an array of %s is not in the Logix subset yet (#1842); declare one string per element", use, typ)
		return "", false
	}
	if t := lw.strTypes[strings.ToLower(strings.TrimSpace(typ))]; t != nil {
		if t.Len <= 0 {
			lw.diag(ruleType, line, "", "%s: %s is an alias of STRING with no length; declare it as `%s : STRING; (* @logix STRING n *)`, n the Logix string type's length", use, typ, t.Name)
			return "", false
		}
		lw.usedStr[strings.ToLower(t.Name)] = t
	}
	return dt, true
}

// emitStringTypes writes the <DataType> of each string type of the
// project's own a declaration used, by name.
func (lw *lowered) emitStringTypes(w func(string, ...any)) {
	keys := make([]string, 0, len(lw.usedStr))
	for k := range lw.usedStr {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t := lw.usedStr[k]
		w(`<DataType Name="%s" Family="StringFamily" Class="User">`, attr(t.Name))
		w(`<Members>`)
		w(`<Member Name="LEN" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>`)
		w(`<Member Name="DATA" DataType="SINT" Dimension="%d" Radix="ASCII" Hidden="false" ExternalAccess="Read/Write"/>`, t.Len)
		w(`</Members>`)
		w(`</DataType>`)
	}
}

// emptyStringValue writes a string member's Decorated value: empty, as
// every string starts on this target.
func emptyStringValue(name, dataType string, w func(string, ...any)) {
	w(`<StructureMember Name="%s" DataType="%s">`, attr(name), dataType)
	w(`<DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="0"/>`)
	w(`<DataValueMember Name="DATA" DataType="%s" Radix="ASCII">`, dataType)
	w(`%s`, cdata("''"))
	w(`</DataValueMember>`)
	w(`</StructureMember>`)
}

// isStringExpr says whether e is a reference of a string type.
func (w *stWriter) isStringExpr(e st.Expression) bool {
	switch e.(type) {
	case *st.IdentExpr, *st.MemberExpr, *st.IndexExpr:
		_, ok := w.lw.stringType(w.rawType(e))
		return ok
	}
	return false
}

// stringAssign writes an assignment that stores a string function's value,
// or into a string, and reports whether it was one (refused or written).
func (w *stWriter) stringAssign(lhs string, target, value st.Expression, depth int) bool {
	c, isCall := value.(*st.CallExpr)
	var p stmap.Proc
	var to string
	mapped := false
	if isCall && c.Callee == nil {
		p, to, mapped = stmap.ByFn(c.Name)
	}
	if !mapped {
		if lit, ok := value.(*st.StringLit); ok && w.isStringExpr(target) {
			w.diag(ruleType, w.line, "'%s': a string literal is not in the Logix ST subset; give the text a string tag (#1842)", lit.Value)
			return true
		}
		if isRefExpr(value) && w.isStringExpr(value) {
			return false // a copy: a COP of the whole string (copy.go)
		}
		if _, call := value.(*st.CallExpr); !call && w.isStringExpr(target) {
			w.diag(ruleST, w.line, "%s := …: a string is stored by a copy of another string of its type or by the string instructions on this target, CONCAT, DINT_TO_STRING (#1842)", lhs)
			return true
		}
		return false // another call says why itself (expr)
	}
	// A conversion's refusal is a conversion rule's, as every other
	// conversion's (convert.go); CONCAT's an ST rule's.
	rule := ruleConversion
	if p.Name == "CONCAT" {
		rule = ruleST
	}
	if len(c.NamedArgs) > 0 || len(c.OutputBindings) > 0 {
		w.diag(rule, w.line, "%s(): write it with positional arguments, as the Logix %s instruction takes them (#1842)", c.Name, p.Name)
		return true
	}
	if len(c.Args) != p.Args-1 {
		w.diag(rule, w.line, "%s(): Logix's %s takes %d operands and the destination; this call has %d (#1842)", c.Name, p.Name, p.Args-1, len(c.Args))
		return true
	}
	destType := w.rawType(target)
	if to == "STRING" {
		if _, ok := w.lw.stringType(destType); !ok {
			w.diag(rule, w.line, "%s := %s(): Logix's %s writes a string; %s is not one (#1842)", lhs, c.Name, p.Name, lhs)
			return true
		}
	} else if !strings.EqualFold(w.elementary(destType), to) {
		w.diag(rule, w.line, "%s := %s(): Logix's %s is written only into a %s tag; %s is %s (#1842)", lhs, c.Name, p.Name, to, lhs, orUnknown(destType))
		return true
	}
	args := make([]string, 0, p.Args)
	for _, a := range c.Args {
		if !isLeaf(a) || !w.sourceIs(a, p.Source) {
			w.diag(rule, w.line, "%s(%s): each operand of Logix's %s is a %s tag, member or element; give this one a tag of its own (#1842: no temporary tag is made for it)", c.Name, exprText(a), p.Name, p.Source)
			return true
		}
		args = append(args, w.expr(a))
	}
	same := func(a, b string) bool {
		return strings.EqualFold(strings.Join(strings.Fields(a), ""), strings.Join(strings.Fields(b), ""))
	}
	appends, ok := stmap.Appends(p.Name, args, lhs, same)
	if !ok {
		w.diag(rule, w.line, "%s := %s(): %s is both the destination and an operand other than CONCAT's first (the append form, %s := CONCAT(%s, x), is the one mapped); what Logix does when they overlap that way is not measured on a controller (#1842); give the result a tag of its own", lhs, c.Name, lhs, lhs, lhs)
		return true
	}
	if appends {
		w.stringWarnOn("CONCAT's append form", stmap.AppendUnmeasured)
	}
	args = append(args, lhs)
	w.stringWarn(p)
	w.emitf(depth, "%s(%s);", p.Name, strings.Join(args, ", "))
	return true
}

// sourceIs says whether a leaf operand is a reference of the
// instruction's source type. A literal is none: what a controller builds
// there is not measured (#1842).
func (w *stWriter) sourceIs(e st.Expression, want string) bool {
	if want == "STRING" {
		return w.isStringExpr(e)
	}
	return strings.EqualFold(w.elementary(w.rawType(e)), want)
}

func orUnknown(t string) string {
	if strings.TrimSpace(t) == "" {
		return "a tag the writer cannot type"
	}
	return t
}

// lenOf writes LEN(s) as s.LEN.
func (w *stWriter) lenOf(c *st.CallExpr) string {
	if len(c.Args) != 1 || len(c.NamedArgs) > 0 || !w.isStringExpr(c.Args[0]) {
		w.diag(ruleST, w.line, "LEN(): written as the .LEN of a string tag, member or element; give the string a tag of its own (#1842)")
		return "0"
	}
	return w.expr(c.Args[0]) + ".LEN"
}

// stringWarn warns, once per write and instruction, what the controller
// does that is not measured, unless switched off.
func (w *stWriter) stringWarn(p stmap.Proc) {
	w.stringWarnOn(p.Name, p.Unmeasured)
}

// stringCompare writes an = or <> of two strings of one type as it is,
// warning that its rules are not measured, and refuses an ordering
// compare or one across string types (#1842).
func (w *stWriter) stringCompare(v *st.BinaryExpr) string {
	lt, lok := w.lw.stringType(w.rawType(v.Left))
	rt, rok := w.lw.stringType(w.rawType(v.Right))
	switch {
	case !lok || !rok || !w.isStringExpr(v.Left) || !w.isStringExpr(v.Right):
		w.diag(ruleST, w.line, "%s: a string is compared only with another string tag, member or element (#1842)", v.Op)
	case v.Op != "=" && v.Op != "<>":
		w.diag(ruleST, w.line, "%s of two strings: an ordering compare of strings is not mapped until measured on a controller (#1842)", v.Op)
	case lt != rt:
		w.diag(ruleST, w.line, "%s of a %s and a %s: a compare across string types is not mapped until measured on a controller (#1842)", v.Op, lt, rt)
	default:
		w.stringWarnOn("a string = or <>", stmap.CompareUnmeasured)
		return "(" + w.expr(v.Left) + " " + v.Op + " " + w.expr(v.Right) + ")"
	}
	return "0"
}

// stringWarnOn warns logix/string-unmeasured once per write for key.
func (w *stWriter) stringWarnOn(key, unmeasured string) {
	if w.lw.opts.Quiet[StringUnmeasuredRule] || allowed(w.lw.allows, StringUnmeasuredRule, w.line) {
		return
	}
	lw := w.lw.top()
	if lw.strWarned == nil {
		lw.strWarned = map[string]bool{}
	}
	if lw.strWarned[key] {
		return
	}
	lw.strWarned[key] = true
	msg := fmt.Sprintf("%s: on %s; %s", key, unmeasured, stmap.NotMeasured)
	line := w.line
	if w.lw != lw {
		// A block's body: its line is in the block's own source, not
		// the program's the warning is reported on.
		msg = fmt.Sprintf("block %s, line %d of its source: %s", w.lw.opts.Program, w.line, msg)
		line = 0
	}
	lw.warns = append(lw.warns, Diag{Rule: StringUnmeasuredRule, Line: line, Message: msg})
	if lw.opts.Warn != nil {
		lw.opts.Warn(tagged(StringUnmeasuredRule, msg))
	}
}

// top is the program's lowering: lw, or the one a block body's is a child
// of.
func (lw *lowered) top() *lowered {
	if lw.root != nil {
		return lw.root
	}
	return lw
}

// usedStrNames are the project's string types a declaration uses.
func (lw *lowered) usedStrNames() map[string]bool {
	out := map[string]bool{}
	for _, t := range lw.top().usedStr {
		out[t.Name] = true
	}
	return out
}

// stringLitRe is one '…' STRING literal, escapes and all.
var stringLitRe = regexp.MustCompile(`^'((?:[^'$]|\$.)*)'$`)

// stringLiteralText is the text of a declaration's '…' string literal
// initial value; ok is false for anything else (an expression, a "…"
// WSTRING, a typed literal).
func stringLiteralText(init string) (string, bool) {
	m := stringLitRe.FindStringSubmatch(strings.TrimSpace(init))
	if m == nil {
		return "", false
	}
	return st.UnquoteString(m[1], '\''), true
}

// stringInitFits says why text cannot be typ's initial value on a Logix
// tag, "" when it can: printable ASCII, a carriage return or a line feed
// (what was measured on an emulator, #1842; a Logix STRING is SINTs), no
// longer than the type (82 for STRING, n for a STRING n of the project's
// own).
func (lw *lowered) stringInitFits(typ, text string) string {
	n := 82
	if t := lw.strTypes[strings.ToLower(strings.TrimSpace(typ))]; t != nil {
		n = t.Len
	}
	return StringValueRefused(strings.TrimSpace(typ), n, text)
}

// StringValueRefused says why the writer refuses text as the initial
// value of a string tag of type typ, n characters long, "" when it writes
// it. The importer notes by name a value it would refuse.
func StringValueRefused(typ string, n int, text string) string {
	for i := 0; i < len(text); i++ {
		if c := text[i]; c >= 0x80 {
			return "a Logix string holds ASCII only; this text has a character outside it"
		} else if (c < 0x20 || c == 0x7f) && c != '\r' && c != '\n' {
			return fmt.Sprintf("byte $%02X: a control character other than a carriage return or a line feed is not measured on a controller (#1842)", c)
		}
	}
	if len(text) > n {
		return fmt.Sprintf("%d characters, longer than %s's %d", len(text), typ, n)
	}
	return ""
}

// logixStringLit spells text (which stringInitFits passed) as a Logix
// String-form value: quoted, with $' and $$, and $R and $L for a carriage
// return and a line feed (each measured on an emulator, #1842).
func logixStringLit(text string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for i := 0; i < len(text); i++ {
		switch c := text[i]; c {
		case '\'':
			b.WriteString("$'")
		case '$':
			b.WriteString("$$")
		case '\r':
			b.WriteString("$R")
		case '\n':
			b.WriteString("$L")
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('\'')
	return b.String()
}

// clipText quotes text for a diagnostic, cut short when long.
func clipText(text string) string {
	if len(text) > 40 {
		text = text[:40] + "…"
	}
	return strconv.Quote(text)
}

// warnSTSource warns logix/st-source: the routine named is written from the
// tree, without its comments (stcheck.go).
func (lw *lowered) warnSTSource(name string, line int, hadComments bool, src string) {
	bad := unwritableLine(src)
	if !hadComments || lw.opts.Quiet[STSourceRule] || allowed(lw.allows, STSourceRule, line) {
		return
	}
	if lw.opts.Program != "" && lw.opts.Routine != "" && !lw.inAOI {
		name = lw.opts.Program + "/" + lw.opts.Routine
	}
	renamed := "the program tags in it are renamed"
	if lw.inAOI {
		renamed = "its names are renamed"
	}
	msg := fmt.Sprintf("routine %s: its own text, once "+renamed+", no longer reads as the statements the tree says (a member written with spaces round the dot, as in `s . Name`, is read as another name), so it is written from the tree, without its comments and layout; write the member without spaces or switch the warning off", name)
	if bad > 0 {
		msg = fmt.Sprintf("routine %s: line %d holds a character an L5X file cannot hold (a control character or invalid UTF-8), so the routine is written from the tree, without its comments and layout; take the character out or switch the warning off", name, bad)
	}
	top := lw.top()
	if lw != top {
		// A block's body: its line is in the block's own source, not the
		// program's the warning is reported on.
		msg = fmt.Sprintf("block %s, line %d of its source: %s", lw.opts.Program, line, msg)
		line = 0
	}
	top.warns = append(top.warns, Diag{Rule: STSourceRule, Line: line, Message: msg})
	if top.opts.Warn != nil {
		top.opts.Warn(tagged(STSourceRule, msg))
	}
}
