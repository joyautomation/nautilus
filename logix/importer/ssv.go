package importer

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// ssvClock imports SSV(WallClockTime,,LocalDateTime,x[k]), the controller's
// calendar set from seven DINTs, as the runtime's SET_CLOCK block: the
// rung-in is its LEVEL (an SSV acts every scan its rung is true), and the
// seven inputs are x[k..k+6] in the GSV order (year to microsecond). The
// writer folds the block back into the one SSV. Any other SSV class or
// attribute has no nautilus form and is refused as before.
func (rt *routine) ssvClock(in *l5x.Instr) (string, *refusal) {
	if len(in.Args) != 4 || !strings.EqualFold(strings.TrimSpace(in.Args[0]), "WallClockTime") ||
		strings.TrimSpace(in.Args[1]) != "" || !strings.EqualFold(strings.TrimSpace(in.Args[2]), "LocalDateTime") {
		return "", noForm(in)
	}
	src := strings.TrimSpace(in.Args[3])
	m := gsvDestRe.FindStringSubmatch(src)
	if m == nil {
		return "", refuse("SSV", "the source %s is not an element of a DINT array (write SSV(WallClockTime,,LocalDateTime,x[0]))", src)
	}
	base := baseOf(m[1])
	if base != m[1] {
		return "", refuse("SSV", "the source %s is a member, not a DINT array", m[1])
	}
	f := rt.sc.lookup(base)
	if f == nil {
		return "", refuse("undefined", "tag %s is not in scope", base)
	}
	if !strings.EqualFold(f.dtype, "DINT") {
		return "", refuse("SSV", "%s is a %s: LocalDateTime is seven DINTs", m[1], f.dtype)
	}
	k, _ := strconv.Atoi(m[2])
	n, err := strconv.Atoi(strings.TrimSpace(f.dims))
	if err != nil || n < 1 {
		return "", refuse("SSV", "%s is not a one-dimensional DINT array", m[1])
	}
	if k+7 > n {
		return "", refuse("SSV", "%s[%d] starts a run of seven DINTs, but the array has %d", m[1], k, n)
	}
	arr, rerr := rt.ref(m[1], "")
	if rerr != nil {
		return "", rerr
	}
	inst := rt.setClockInstance()
	ins := []string{"YEAR", "MONTH", "DAY", "HOUR", "MINUTE", "SECOND", "MICROSECOND"}
	binds := make([]string, len(ins))
	for i, p := range ins {
		binds[i] = fmt.Sprintf("%s := %s[%d]", p, arr, k+i)
	}
	return inst + ":SET_CLOCK(" + strings.Join(binds, ", ") + ")", nil
}

// setClockInstance is the POU's SET_CLOCK instance, declared on first use;
// every SSV of the wall clock calls the same one.
func (rt *routine) setClockInstance() string {
	name := "setClock"
	for n := 2; rt.sc.lookup(name) != nil; n++ {
		name = fmt.Sprintf("setClock%d", n)
	}
	rt.p.declare(decl{Name: name, Type: "SET_CLOCK", Section: "VAR", Comment: "sets the controller's calendar (Logix SSV WallClockTime LocalDateTime)"})
	return name
}
