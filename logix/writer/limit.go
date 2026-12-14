package writer

import (
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// limitFold recognises the three-leg branch the importer writes for a
// Logix LIMIT whose bounds are not both literals in order
// (logix/importer/data.go, limitInstr):
//
//	[ LE(L,H) GE(T,L) LE(T,H) | GT(L,H) GE(T,L) | GT(L,H) LE(T,H) ]
//
// which is (L <= H AND L <= T AND T <= H) OR (L > H AND (T >= L OR T <= H)),
// exactly Logix's LIMIT (it tests outside the band when low > high). The
// writer gives it back as one LIMIT(L,T,H). Any other branch is written as
// the branch it is.
// limitLit is the literal set the importer takes as a LIMIT bound
// (logix/importer/rung.go numLit); the writer gives each back as spelled.
var limitLit = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?([eE][+-]?\d+)?|\d+#[0-9A-Fa-f_]+)$`)

var limitNumeric = map[string]bool{"SINT": true, "INT": true, "DINT": true, "LINT": true, "REAL": true, "LREAL": true,
	// a timer's ET/PT (its ACC/PRE) and a counter's CV/PV read as the DINT they are
	"TIME": true, anyInt: true}

// limitNamed reports whether the rung's header names this LIMIT (pragma
// LimitMarker): only a shape the importer made from a LIMIT folds back.
func (c *rungCtx) limitNamed(shape, low, test, high string) bool {
	return pragma.LimitSet(c.r.Comment)[pragma.LimitSig(shape, low, test, high)]
}

// limitPair folds `GE(T,lo) LE(T,hi)`, the pair the importer writes for a
// LIMIT with literal bounds in order, when the header names it. a is the
// GE, b the compare after it.
func (c *rungCtx) limitPair(a, b ld.Element) (string, bool) {
	if a.Kind != "fn" || b.Kind != "fn" || a.Neg || b.Neg || !strings.EqualFold(a.Fn, "GE") || !strings.EqualFold(b.Fn, "LE") {
		return "", false
	}
	x, y := splitArgs(a.Args), splitArgs(b.Args)
	if len(x) != 2 || len(y) != 2 {
		return "", false
	}
	t, lo, hi := strings.TrimSpace(x[0]), strings.TrimSpace(x[1]), strings.TrimSpace(y[1])
	if t != strings.TrimSpace(y[0]) || !c.limitNamed("pair", lo, t, hi) {
		return "", false
	}
	return c.limitOperands([3]string{lo, t, hi}, a)
}

func (c *rungCtx) limitFold(e ld.Element) (string, bool) {
	if len(e.Legs) != 3 {
		return "", false
	}
	want := [3][]struct {
		fn   string
		a, b int // operand indices into [L, T, H]
	}{
		{{"LE", 0, 2}, {"GE", 1, 0}, {"LE", 1, 2}},
		{{"GT", 0, 2}, {"GE", 1, 0}},
		{{"GT", 0, 2}, {"LE", 1, 2}},
	}
	var ops [3]string
	var set [3]bool
	for i, leg := range e.Legs {
		if len(leg) != len(want[i]) {
			return "", false
		}
		for j, el := range leg {
			w := want[i][j]
			if el.Kind != "fn" || el.Neg || strings.ToUpper(el.Fn) != w.fn {
				return "", false
			}
			args := splitArgs(el.Args)
			if len(args) != 2 {
				return "", false
			}
			for k, idx := range [2]int{w.a, w.b} {
				a := strings.TrimSpace(args[k])
				if set[idx] {
					if ops[idx] != a {
						return "", false
					}
					continue
				}
				ops[idx], set[idx] = a, true
			}
		}
	}
	if !c.limitNamed("branch", ops[0], ops[1], ops[2]) {
		return "", false
	}
	return c.limitOperands(ops, e.Legs[0][0])
}

// limitOperands spells LIMIT(low,test,high) from the three operands as the
// compares named them.
func (c *rungCtx) limitOperands(ops [3]string, at ld.Element) (string, bool) {
	var out [3]string
	for i, a := range ops {
		if limitLit.MatchString(a) {
			out[i] = a
			continue
		}
		if m := typedNumRe.FindStringSubmatch(a); m != nil {
			out[i] = m[1] // the importer's DINT#-1 for a negative bound
			continue
		}
		// Only a tag of a known number type: a branch over strings or
		// anything else is a branch.
		w := &stWriter{lw: c.lw}
		if !isRef(a) || !limitNumeric[strings.ToUpper(strings.TrimSpace(w.rawType(parseSTExpr(a))))] {
			return "", false
		}
		o, ok := c.operand(a, at)
		if !ok {
			return "", false
		}
		out[i] = o
	}
	return "LIMIT(" + out[0] + "," + out[1] + "," + out[2] + ")", true
}
