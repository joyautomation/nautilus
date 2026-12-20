package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A counter's reset and a TND. The write puts the reset ahead of the rung
// that holds the TND, so the controller resets where nautilus does, and the
// import takes that order back as the reset pin of a counter with a ( RETURN ):
// the untouched import gives the same rungs. A reset behind the TND does not
// run on the controller once the counter is done; an R pin would, so the import
// does not fold it (it used to, and a write moved it ahead of the TND).
func TestLogixCounterResetBeforeTheTNDRoundTrips(t *testing.T) {
	const rungs = "XIC(Go)CTU(Ts,?,?);|XIC(Out)RES(Ts);|XIC(Ts.DN)TND();"
	proj, up, said := progScopeImport(t, lostL5X(true, lostPlain("Ts", "COUNTER", 3, 0), rungs))
	if strings.Contains(said, "not carried") {
		t.Errorf("a rung is not carried:\n%s", said)
	}
	ld, _ := os.ReadFile(filepath.Join(proj, "Main.ld"))
	if !strings.Contains(string(ld), "Ts:CTU(PV := 3, R := Out)") || !strings.Contains(string(ld), "( RETURN )") {
		t.Errorf("the import lacks the reset pin and the RETURN:\n%s", ld)
	}
	if out, _ := diffAll(t, proj, up); !strings.Contains(out, "SAME            routine Main/MainRoutine") {
		t.Errorf("the routine differs:\n%s", out)
	}
}

func TestLogixCounterResetBehindTheTNDIsNotFolded(t *testing.T) {
	const rungs = "XIC(Go)CTU(Ts,?,?);|XIC(Ts.DN)TND();|XIC(Out)RES(Ts);"
	proj, _, said := progScopeImport(t, lostL5X(true, lostPlain("Ts", "COUNTER", 3, 0), rungs))
	ld, _ := os.ReadFile(filepath.Join(proj, "Main.ld"))
	if strings.Contains(string(ld), "R := Out") {
		t.Errorf("the reset behind the TND became a reset pin:\n%s", ld)
	}
	if !strings.Contains(said, "rungs not carried, by reason: RES 1") {
		t.Errorf("the reset is not reported:\n%s", said)
	}
}

// The TND may sit in a branch, at any depth: the write puts one beside another
// output (`( Y ) ( RETURN )` is XIC(k.DN)[OTE(Y) ,TND() ]). That text imports
// back as the same rungs, with the reset pin; a reset behind such a rung, or
// behind any rung after the counter's, is not folded.
func TestLogixCounterResetAndATNDInABranch(t *testing.T) {
	for name, c := range map[string]struct {
		rungs string
		same  bool // the reset is a pin and the routine round-trips
	}{
		"branch, reset ahead":           {"XIC(Go)CTU(Ts,?,?);|XIC(Out)RES(Ts);|XIC(Ts.DN)[OTE(Go) ,TND() ];", true},
		"branch, reset behind":          {"XIC(Go)CTU(Ts,?,?);|XIC(Ts.DN)[OTE(Go) ,TND() ];|XIC(Out)RES(Ts);", false},
		"contact and TND, reset behind": {"XIC(Go)CTU(Ts,?,?);|XIC(Ts.DN)XIC(Go)TND();|XIC(Out)RES(Ts);", false},
		"contact and TND, reset ahead":  {"XIC(Go)CTU(Ts,?,?);|XIC(Out)RES(Ts);|XIC(Ts.DN)XIC(Go)TND();", true},
		"leg with a condition, behind":  {"XIC(Go)CTU(Ts,?,?);|XIC(Ts.DN)[XIC(Ix)TND() ,OTE(Go) ];|XIC(Out)RES(Ts);", false},
		"nested branch, behind":         {"XIC(Go)CTU(Ts,?,?);|XIC(Ts.DN)[OTE(Go) ,[XIC(Ix)TND() ,OTE(Out2) ] ];|XIC(Out)RES(Ts);", false},
		"another rung after, ahead":     {"XIC(Go)CTU(Ts,?,?);|XIC(Out)RES(Ts);|XIC(Ts.DN)OTE(Out2);|XIC(Ts.DN)[OTE(Go) ,TND() ];", true},
		"another rung between, ahead":   {"XIC(Go)CTU(Ts,?,?);|XIC(Ts.DN)OTE(Out2);|XIC(Out)RES(Ts);|XIC(Ts.DN)[OTE(Go) ,TND() ];", false},
		"another rung between, behind":  {"XIC(Go)CTU(Ts,?,?);|XIC(Ts.DN)OTE(Out2);|XIC(Ts.DN)[OTE(Go) ,TND() ];|XIC(Out)RES(Ts);", false},
	} {
		c := c
		t.Run(name, func(t *testing.T) {
			proj, up, said := progScopeImport(t, lostL5X(true, lostPlain("Ts", "COUNTER", 3, 0), c.rungs))
			ld, _ := os.ReadFile(filepath.Join(proj, "Main.ld"))
			pin := strings.Contains(string(ld), "R := Out")
			out, _ := diffAll(t, proj, up)
			if c.same {
				if !pin || strings.Contains(said, "not carried") || !strings.Contains(out, "SAME            routine Main/MainRoutine") {
					t.Errorf("not the reset pin and the same routine (pin %v):\n%s\n%s\n%s", pin, ld, said, out)
				}
			} else if pin || !strings.Contains(said, "RES 1") {
				t.Errorf("the reset behind the TND is folded or not reported (pin %v):\n%s\n%s", pin, ld, said)
			}
		})
	}
}
