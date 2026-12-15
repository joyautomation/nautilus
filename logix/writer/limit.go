package writer

import (
	"regexp"
	"strconv"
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

// limitBudget is the LIMITs a rung's header names, each hash as often as
// the header lists it: a LIMIT and an authored pair of the same operands in
// one rung fold once, not twice.
type limitBudget map[string]int

func newLimitBudget(comment string) limitBudget {
	b := limitBudget{}
	for _, h := range pragma.LimitHashes(comment) {
		b[h]++
	}
	return b
}

// take spends one listing of the LIMIT, reporting whether there was one.
func (b limitBudget) take(shape string, ops [3]string) bool {
	h := pragma.LimitSig(shape, ops[0], ops[1], ops[2])
	if b[h] <= 0 {
		return false
	}
	b[h]--
	return true
}

// limits is the rung's budget, read from its header on first use.
func (c *rungCtx) limits() limitBudget {
	if c.limitLeft == nil {
		c.limitLeft = newLimitBudget(c.r.Comment)
	}
	return c.limitLeft
}

// litNumber reads a literal bound the importer takes for a LIMIT: a number,
// a radix literal, or a typed one.
func litNumber(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if m := typedNumRe.FindStringSubmatch(s); m != nil {
		s = m[1]
	}
	if !limitLit.MatchString(s) {
		return 0, false
	}
	if base, digits, ok := strings.Cut(s, "#"); ok {
		neg := strings.HasPrefix(base, "-")
		b, err := strconv.Atoi(strings.TrimLeft(base, "+-"))
		if err != nil {
			return 0, false
		}
		v, err := strconv.ParseInt(strings.ReplaceAll(digits, "_", ""), b, 64)
		if err != nil {
			return 0, false
		}
		if neg {
			v = -v
		}
		return float64(v), true
	}
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

// pairShape reads `GE(T,lo) LE(T,hi)` with literal bounds in order: the
// pair the importer writes for a LIMIT. Anything else is not the shape.
func pairShape(a, b ld.Element) (ops [3]string, ok bool) {
	if a.Kind != "fn" || b.Kind != "fn" || a.Neg || b.Neg || !strings.EqualFold(a.Fn, "GE") || !strings.EqualFold(b.Fn, "LE") {
		return ops, false
	}
	x, y := splitArgs(a.Args), splitArgs(b.Args)
	if len(x) != 2 || len(y) != 2 {
		return ops, false
	}
	t, lo, hi := unconv(x[0]), unconv(x[1]), unconv(y[1])
	if t != unconv(y[0]) {
		return ops, false
	}
	l, ok1 := litNumber(lo)
	h, ok2 := litNumber(hi)
	if !ok1 || !ok2 || l > h {
		return ops, false
	}
	return [3]string{lo, t, hi}, true
}

// limitPair folds the pair when the header names it. a is the GE, b the
// compare after it.
func (c *rungCtx) limitPair(a, b ld.Element) (string, bool) {
	ops, ok := pairShape(a, b)
	if !ok || !c.limits().take("pair", ops) {
		return "", false
	}
	return c.limitOperands(ops, a)
}

// branchShape reads the three-leg branch of limitFold's doc.
func branchShape(e ld.Element) (ops [3]string, ok bool) {
	if len(e.Legs) != 3 {
		return ops, false
	}
	want := [3][]struct {
		fn   string
		a, b int // operand indices into [L, T, H]
	}{
		{{"LE", 0, 2}, {"GE", 1, 0}, {"LE", 1, 2}},
		{{"GT", 0, 2}, {"GE", 1, 0}},
		{{"GT", 0, 2}, {"LE", 1, 2}},
	}
	var set [3]bool
	for i, leg := range e.Legs {
		if len(leg) != len(want[i]) {
			return ops, false
		}
		for j, el := range leg {
			w := want[i][j]
			if el.Kind != "fn" || el.Neg || strings.ToUpper(el.Fn) != w.fn {
				return ops, false
			}
			args := splitArgs(el.Args)
			if len(args) != 2 {
				return ops, false
			}
			for k, idx := range [2]int{w.a, w.b} {
				a := unconv(args[k])
				if set[idx] {
					if ops[idx] != a {
						return ops, false
					}
					continue
				}
				ops[idx], set[idx] = a, true
			}
		}
	}
	return ops, true
}

func (c *rungCtx) limitFold(e ld.Element) (string, bool) {
	ops, ok := branchShape(e)
	if !ok || !c.limits().take("branch", ops) {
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

// unconv reads an operand of an imported LIMIT's compares as the operand
// the header names: DINT_TO_REAL(x), which the import writes beside a REAL
// (logix/importer/realcmp.go), is x.
func unconv(s string) string {
	s = strings.TrimSpace(s)
	if x, err := ld.ParseExpr(s); err == nil {
		if call, ok := x.(*ld.Call); ok {
			if inner, ok := intToRealOperand(call); ok {
				return inner.IEC()
			}
		}
	}
	return s
}
