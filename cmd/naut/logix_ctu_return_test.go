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
