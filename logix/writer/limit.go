package writer

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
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
	var out [3]string
	for i, a := range ops {
		if !numRe.MatchString(a) && !isRef(a) {
			return "", false
		}
		o, ok := c.operand(a, e.Legs[0][0])
		if !ok {
			return "", false
		}
		out[i] = o
	}
	return "LIMIT(" + out[0] + "," + out[1] + "," + out[2] + ")", true
}
