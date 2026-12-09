package writer

import (
	"strings"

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
// writes a tag (the order cannot be kept).

// maxCallNest is the most calls TIA takes nested in one statement.
const maxCallNest = 7

// textCallDepth is how deep calls nest in written text: a "(" straight
// after a name is a call, any other is grouping. STRING literals are
// skipped.
func textCallDepth(s string) int {
	depth, max := 0, 0
	var stack []bool
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if c == '\'' {
				inStr = false
			}
			continue
		}
		switch c {
		case '\'':
			inStr = true
		case '(':
			call := i > 0 && (isNameByte(s[i-1]))
			stack = append(stack, call)
			if call {
				depth++
				if depth > max {
					max = depth
				}
			}
		case ')':
			if n := len(stack); n > 0 {
				if stack[n-1] {
					depth--
				}
				stack = stack[:n-1]
			}
		}
	}
	return max
}

func isNameByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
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
		t := pw.typ(a)
		if t == "" || t == tWide || t == tAnyInt {
			pw.gap("siemens/call", at, gapOther, "calls nested more than 7 deep, with an inner call whose type the writer cannot name", "compute the inner call into a variable first")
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
