package writer

import (
	"fmt"
	"strings"
	"testing"
)

func coilBlockProg(rung string) string {
	return "PROGRAM Main\nVAR_EXTERNAL\n  go : BOOL;\n  bad : BOOL;\n  x : ARRAY [0..6] OF DINT;\nEND_VAR\nVAR\n  t : TON;\n  sc : SET_CLOCK;\nEND_VAR\nLD\nRUNG r0\n" + rung + "\nEND_LD\nEND_PROGRAM\n"
}

// nautilus LD keeps coils at the rung's right end, so a coil ahead of a
// block is refused by name; it used to vanish from the written rung with no
// diagnostic (#1844). The editor download and the online session skip the
// pre-write check, so this refusal is their guard.
func TestCoilAheadOfABlockIsRefused(t *testing.T) {
	setclock := "sc:SET_CLOCK(YEAR := x[0], MONTH := x[1], DAY := x[2], HOUR := x[3], MINUTE := x[4], SECOND := x[5], MICROSECOND := x[6])"
	cases := map[string]string{
		"plain": "go ( bad ) t:TON(PT := T#1S)",
		"set":   "go ( S bad ) t:TON(PT := T#1S)",
		"reset": "go ( R bad ) t:TON(PT := T#1S)",
		"edge":  "go ( P bad ) t:TON(PT := T#1S)",
		"ssv":   "go ( bad ) " + setclock,
	}
	for name, rung := range cases {
		_, diags, err := Write(coilBlockProg(rung), Options{Controller: "Mini"})
		if err != nil {
			t.Errorf("%s: want diagnostics, got error %v", name, err)
			continue
		}
		got := fmt.Sprint(diags)
		if !strings.Contains(got, ruleCoilPosition) || !strings.Contains(got, "coils must sit at the rung's right end") {
			t.Errorf("%s: want rule %s and its text, got %v", name, ruleCoilPosition, diags)
		}
	}
}

// The SET_CLOCK fold needs to see its array: an undeclared one is refused by
// the fold itself, not by something earlier.
func TestSetClockFoldRefusesAnUndeclaredArray(t *testing.T) {
	src := coilBlockProg("sc:SET_CLOCK(YEAR := y[0], MONTH := y[1], DAY := y[2], HOUR := y[3], MINUTE := y[4], SECOND := y[5], MICROSECOND := y[6])")
	_, diags, err := Write(src, Options{Controller: "Mini"})
	if err != nil {
		t.Fatalf("want diagnostics, got error %v", err)
	}
	if got := fmt.Sprint(diags); !strings.Contains(got, "SET_CLOCK: y is not declared") {
		t.Errorf("want the fold's refusal, got %v", diags)
	}
}
