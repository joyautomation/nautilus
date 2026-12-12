package writer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/ld"
)

// SET_CLOCK sets the controller's calendar from seven DINTs, as
// SSV(WallClockTime,,LocalDateTime,x) does every scan its rung is true.
// The import of such an SSV is a SET_CLOCK call fed from x[k..k+6]; it
// folds back into the one SSV. Logix's SSV has no error output and no
// other input, so a call that binds ERR (or whose instance is read
// anywhere), or whose inputs are not that contiguous run, is refused.

const setClockType = "SET_CLOCK"

var setClockPins = []string{"YEAR", "MONTH", "DAY", "HOUR", "MINUTE", "SECOND", "MICROSECOND"}

var setClockElemRe = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\[(\d+)\]$`)

// setClockSource is the SSV's source operand, x[k], when binds are exactly
// the seven pins on x[k..k+6] in order. why says what is wrong otherwise.
func setClockSource(args string) (src, why string) {
	vals := map[string]string{}
	for _, a := range splitArgs(args) {
		pin, val, isOut, ok := splitBinding(a)
		if !ok {
			return "", fmt.Sprintf("cannot read the binding %q", a)
		}
		up := strings.ToUpper(pin)
		switch {
		case isOut || up == "ERR":
			return "", "Logix's SSV has no error output (" + pin + " is bound)"
		case up == "LEVEL":
			return "", "the rung's power is the SSV's condition; don't bind LEVEL"
		}
		known := false
		for _, p := range setClockPins {
			known = known || p == up
		}
		if !known {
			return "", "pin " + pin + " has no SSV equivalent"
		}
		if _, dup := vals[up]; dup {
			return "", "pin " + pin + " is bound twice"
		}
		vals[up] = strings.Join(strings.Fields(val), "")
	}
	var arr string
	base := 0
	for i, p := range setClockPins {
		v, ok := vals[p]
		if !ok {
			return "", "pin " + p + " is not bound: the SSV takes all seven of x[k..k+6]"
		}
		m := setClockElemRe.FindStringSubmatch(v)
		if m == nil {
			return "", fmt.Sprintf("%s := %s is not an element of an array; the SSV takes the run x[k..k+6]", p, v)
		}
		k, _ := strconv.Atoi(m[2])
		if i == 0 {
			arr, base = m[1], k
		} else if !strings.EqualFold(m[1], arr) || k != base+i {
			return "", fmt.Sprintf("%s := %s is not %s[%d]: the seven inputs must be one contiguous run, in order", p, v, arr, base+i)
		}
	}
	return arr + "[" + strconv.Itoa(base) + "]", ""
}

// setClock writes a SET_CLOCK call as its SSV.
func (c *rungCtx) setClock(e ld.Element) (string, bool) {
	src, why := setClockSource(e.Args)
	if why != "" {
		c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:SET_CLOCK: %s", e.Inst, why)
		return "", false
	}
	arr, _ := splitRef(src)
	v, declared := c.lw.vars[strings.ToLower(arr)]
	if !declared {
		c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:SET_CLOCK: %s is not declared in this program; declare it (VAR_EXTERNAL x : ARRAY [0..6] OF DINT) so the SSV can be checked", e.Inst, arr)
		return "", false
	}
	{
		if !strings.EqualFold(elemType(v.Type), "DINT") {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:SET_CLOCK: %s is %s; an SSV's LocalDateTime is seven DINTs", e.Inst, arr, v.Type)
			return "", false
		}
		_, idx := splitRef(src)
		k, _ := strconv.Atoi(strings.Trim(idx, "[]"))
		if n := arrayLen(v.Type); arrayLo(v.Type) != 0 || n < k+7 {
			c.lw.diag(ruleFBPin, c.r.Line, c.r.Name, "%s:SET_CLOCK: %s[%d..%d] is not inside %s (an array of %d from 0); the SSV reads seven DINTs from %s", e.Inst, arr, k, k+6, v.Type, n, src)
			return "", false
		}
	}
	if v, declared := c.lw.vars[strings.ToLower(e.Inst)]; !declared || !strings.EqualFold(strings.TrimSpace(v.Type), setClockType) {
		return "", false
	}
	return "SSV(WallClockTime,,LocalDateTime," + src + ")", true
}
