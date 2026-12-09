package writer

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// Nested calls (#1374). TIA refuses a statement whose calls nest more than
// 7 deep ("Maximum number of nested block calls reached."), whatever the
// calls are (string functions, SEL, LIMIT, the conversions the writer
// adds). The writer measures the text it would write, and hoists the
// deepest arguments of a too-deep call into temps (naut_nc<N>) assigned
// by statements ahead of the one that uses them (lift, arrays.go), in
// nautilus's order of evaluation.
//
// Only what the statement evaluates on every run is hoisted: under the
// right side of AND, OR or XOR, TIA may or may not short-circuit, and a
// string function evaluated when it was not before can set ENO. That is
// refused by line. So is a call that reads or follows a FUNCTION that
// writes a tag (the order cannot be kept), and a value whose type nautilus
// names differently from the writer (exactType): the temp is a new store.
//
// The measure ahead of writing can fall short (the conversions integer
// arithmetic adds, an FB's inputs): the written body is measured again,
// line by line (gateDepth), and a statement still past 7 is refused, so
// none reaches TIA.

// maxCallNest is the most calls TIA takes nested in one statement.
const maxCallNest = 7

// textCallDepth is how deep calls nest in written text: a "(" straight
// after a name (#inst, LEFT, "naut_STR_LINT") is a call, any other is
// grouping, and so is one after a keyword (NOT, AND, …). STRING literals
// ($' and $$ inside them included) and // comments are skipped.
func textCallDepth(s string) int {
	var c callScan
	for _, l := range strings.SplitAfter(s, "\n") {
		c.line(l)
	}
	return c.max
}

// callScan measures call depth line by line, its state carried from one
// line to the next: a statement written over several lines is measured
// whole.
type callScan struct {
	depth, max int
	stack      []bool
}

// line scans one line and answers the deepest the calls open in it
// reach.
func (c *callScan) line(s string) int {
	deepest := c.depth
	called := false // the byte before is the end of a name
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case b == '\'':
			// A literal: $ escapes the byte after it.
			for i++; i < len(s) && s[i] != '\''; i++ {
				if s[i] == '$' {
					i++
				}
			}
			called = false
			continue
		case b == '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
			}
			called = true
			continue
		case b == '/' && i+1 < len(s) && s[i+1] == '/':
			return deepest
		case b == '(':
			call := called && !keywordBefore(s[:i])
			c.stack = append(c.stack, call)
			if call {
				c.depth++
				deepest = max(deepest, c.depth)
				c.max = max(c.max, c.depth)
			}
		case b == ')':
			if n := len(c.stack); n > 0 {
				if c.stack[n-1] {
					c.depth--
				}
				c.stack = c.stack[:n-1]
			}
		}
		called = isNameByte(b)
	}
	return deepest
}

// gateDepth refuses, at its source line, each written line whose calls
// nest past TIA's limit: whatever the hoist did not bring under it
// (calls it measures short, FB inputs, user FUNCTIONs that fault) never
// reaches TIA. lines is the body's line map (emit).
func (pw *progWriter) gateDepth(body string, lines []int) {
	var c callScan
	seen := map[int]bool{}
	for i, l := range strings.SplitAfter(body, "\n") {
		if c.line(l) <= maxCallNest || i >= len(lines) || seen[lines[i]] {
			continue
		}
		seen[lines[i]] = true
		pw.gap("siemens/call", lines[i], gapOther, "calls nested more than 7 deep, which TIA refuses", "compute the inner call into a variable first")
	}
}

// callKeywords are the words a "(" may follow with no space that are not
// calls.
var callKeywords = map[string]bool{"NOT": true, "AND": true, "OR": true, "XOR": true, "MOD": true,
	"IF": true, "ELSIF": true, "THEN": true, "WHILE": true, "DO": true, "UNTIL": true, "CASE": true, "OF": true, "TO": true, "BY": true, "RETURN": true}

func isNameByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// keywordBefore reports whether s ends in a keyword (not a #local).
func keywordBefore(s string) bool {
	i := len(s)
	for i > 0 && isNameByte(s[i-1]) {
		i--
	}
	if i > 0 && (s[i-1] == '#' || s[i-1] == '.') {
		return false
	}
	return callKeywords[strings.ToUpper(s[i:])]
}

// depthOf is the call depth of e as the writer would write it. Printing
// can warn or refuse; a probe keeps none of that.
func (pw *progWriter) depthOf(e st.Expression) int {
	d, w, pair := len(pw.w.diags), len(pw.w.warnings), pw.w.pairWarned
	s := pw.expr(e, 0)
	pw.w.diags, pw.w.warnings, pw.w.pairWarned = pw.w.diags[:d], pw.w.warnings[:w], pair
	return textCallDepth(s)
}

// tooDeep reports whether e would be written with calls nested past TIA's
// limit. Only a call can: it is checked on each, so a tree is walked once.
func (pw *progWriter) tooDeep(e st.Expression) bool {
	found := false
	walkExpr(e, func(x st.Expression) {
		if _, ok := x.(*st.CallExpr); ok && !found && pw.depthOf(x) > maxCallNest {
			found = true
		}
	})
	return found
}

// hoistNested answers call (whose arguments are lifted) as it is when it
// is shallow enough, else with its deepest arguments in temps.
func (pw *progWriter) hoistNested(b *strings.Builder, call *st.CallExpr, in string, at int, sc *liftScope) (st.Expression, bool) {
	if pw.depthOf(call) <= maxCallNest {
		return call, true
	}
	var args []*st.Expression
	for i := range call.Args {
		args = append(args, &call.Args[i])
	}
	for i := range call.NamedArgs {
		args = append(args, &call.NamedArgs[i].Value)
	}
	for pw.depthOf(call) > maxCallNest {
		best, bd := -1, 0
		for i, a := range args {
			if d := pw.depthOf(*a); d > bd {
				best, bd = i, d
			}
		}
		if best < 0 {
			pw.gap("siemens/call", at, gapOther, "calls nested more than 7 deep, which TIA refuses", "compute the inner call into a variable first")
			return nil, false
		}
		if sc.cond {
			pw.gap("siemens/call", at, gapOther, "calls nested more than 7 deep on the right of AND, OR or XOR, which TIA may or may not skip", "compute the inner call into a variable first")
			return nil, false
		}
		if sc.impure {
			pw.gap("siemens/call", at, gapOther, "calls nested more than 7 deep after a FUNCTION that writes a tag, in one statement", "nautilus calls the FUNCTION first; compute the inner call into a variable first")
			return nil, false
		}
		a := *args[best]
		t := pw.exactType(a)
		if t == "" || t == tWide || t == tAnyInt || t == tAnyReal {
			pw.gap("siemens/call", at, gapOther, "calls nested more than 7 deep, with an inner value whose type the writer cannot name as nautilus types it (mixed types, or a literal outside them)", "compute the inner call into a variable of the type you want first")
			return nil, false
		}
		v := pw.store(a, t, at)
		if v == "" {
			return nil, false
		}
		tmp := pw.hoistTemp("naut_nc", t)
		pw.emit(b, at, "%s#%s := %s;\n", in, tmp, v)
		*args[best] = &st.IdentExpr{Name: tmp, Pos: call.Pos}
	}
	return call, true
}

// exactType is the type nautilus gives e, for a temp that holds e: the
// temp is a new store, so it must hold every value nautilus computes.
// The writer's typ names MIN, MAX, LIMIT, SEL and MUX by the widest
// operand, and real arithmetic as REAL; nautilus's is the common type
// (lang/ir: CommonInt, never cut to a width, and RealResult, LREAL with a
// DINT). Where the two could differ the answer is "" (refused): nothing
// here is measured on TIA, so the writer does not convert operands to a
// wider type of its own.
func (pw *progWriter) exactType(e st.Expression) string {
	t := pw.typ(e)
	switch x := e.(type) {
	case *st.CallExpr:
		if pw.w.userFC(x.Name) != nil {
			return t
		}
		args, ok := pw.positional(x)
		if !ok {
			return ""
		}
		switch strings.ToUpper(x.Name) {
		case "SHL", "SHR", "ROL", "ROR":
			// The type of what is shifted.
			if len(args) == 0 || pw.exactType(args[0]) != t {
				return ""
			}
			return t
		case "MIN", "MAX", "LIMIT":
		case "SEL", "MUX":
			if len(args) < 2 {
				return ""
			}
			args = args[1:]
		default:
			return t
		}
		if pw.sameType(args) != t {
			return ""
		}
	case *st.BinaryExpr:
		if t != "REAL" && t != "LREAL" {
			return t
		}
		var ts []*ir.Type
		for _, s := range []st.Expression{x.Left, x.Right} {
			switch u := pw.exactType(s); {
			case u == "REAL" || u == tAnyReal:
				ts = append(ts, ir.RealT)
			case u == "LREAL":
				ts = append(ts, &ir.Type{Kind: ir.TypeReal, Name: "LREAL"})
			case u == tAnyInt:
				ts = append(ts, ir.IntT)
			case intOrBits(u):
				ts = append(ts, &ir.Type{Kind: ir.TypeInt, Name: u})
			default:
				return ""
			}
		}
		r, err := ir.RealResult(ts)
		if err != nil || (r.Name == "LREAL") != (t == "LREAL") {
			return ""
		}
	case *st.UnaryExpr:
		if isReal(t) {
			if pw.exactType(x.Operand) != t {
				return ""
			}
		}
	}
	return t
}

// sameType is the one type of the values MIN, MAX, LIMIT, SEL or MUX
// choose among, as nautilus types them, or "" when they differ: then
// nautilus's common type is one the writer does not name (INT with UINT
// is DINT). A literal takes the others' type: any beside an LREAL, an
// integer one beside integers when it is a value of their type (MAX(i,
// 0)); one outside it widens nautilus's result (MAX(i, 40000) is 40000),
// and is refused, as is one beside a REAL (0.1 is not a REAL's value). A
// negative literal is arithmetic to the writer (typ): refused too.
func (pw *progWriter) sameType(vals []st.Expression) string {
	common := ""
	var lits []st.Expression
	for _, v := range vals {
		t := pw.exactType(v)
		switch {
		case t == tAnyInt || t == tAnyReal:
			lits = append(lits, v)
			continue
		case t == "" || t == tWide:
			return ""
		case common == "":
			common = t
		case t != common:
			return ""
		}
	}
	for _, l := range lits {
		if common == "LREAL" {
			continue // nautilus's result is the LREAL, the literal's float64
		}
		if n, ok := litInt(l); !ok || !intOrBits(common) || !fits(n, common) {
			return ""
		}
	}
	return common
}
