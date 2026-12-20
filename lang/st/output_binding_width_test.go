package st

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A builtin's integer output has no width of its own (LOCAL_TIME's YEAR, a
// counter's CV). `out => v` stores it as `v := fb.out` does: at v's width,
// not the whole value (a year in a SINT was 2023, which a SINT cannot hold).
func TestOutputBindingOfAnUnsizedOutputKeepsTheTargetsWidth(t *testing.T) {
	for _, tc := range []struct {
		typ  string
		want int64 // 2023 (the host clock's year) cut to the type
	}{{"SINT", -25}, {"USINT", 231}, {"INT", 2023}, {"DINT", 2023}} {
		host := newFakeHost()
		host.now = 1_700_000_000_000
		src := "PROGRAM p\nVAR_GLOBAL a : " + tc.typ + "; b : " + tc.typ + "; END_VAR\nVAR lt : LOCAL_TIME; END_VAR\n" +
			"lt(YEAR => b);\na := lt.YEAR;\nEND_PROGRAM"
		compileAndRun(t, src, host)
		if a, b := host.vals["a"].I, host.vals["b"].I; a != tc.want || b != tc.want {
			t.Errorf("%s: assignment %d, binding %d, want both %d", tc.typ, a, b, tc.want)
		}
	}
	// A counter's CV: 300 counts into a SINT keep 300 mod 256 either way.
	host := newFakeHost()
	src := `PROGRAM p
VAR_GLOBAL a : SINT; b : SINT; c : INT; END_VAR
VAR cu : CTU; i : INT; END_VAR
FOR i := 1 TO 300 DO
  cu(CU := FALSE, PV := 1000);
  cu(CU := TRUE, PV := 1000, CV => b);
  a := cu.CV;
END_FOR;
cu(CU := FALSE, PV := 1000, CV => c);
END_PROGRAM`
	compileAndRun(t, src, host)
	if a, b := host.vals["a"].I, host.vals["b"].I; a != 44 || b != 44 || host.vals["c"].I != 300 {
		t.Errorf("CTU CV after 300 counts: SINT assignment %d, binding %d, INT %d; want 44, 44, 300", a, b, host.vals["c"].I)
	}
}

// A builtin's integer output bound into a REAL or LREAL is stored as the
// assignment stores it: a REAL. It was stored as an integer, so the divide
// after it was an integer divide (300 / 7 is 42, not 42.857).
func TestOutputBindingOfAnIntegerOutputIntoARealIsAReal(t *testing.T) {
	for _, typ := range []string{"REAL", "LREAL"} {
		host := newFakeHost()
		src := `PROGRAM p
VAR_GLOBAL r : ` + typ + `; x : ` + typ + `; qr : ` + typ + `; qx : ` + typ + `; END_VAR
VAR cu : CTU; i : INT; END_VAR
FOR i := 1 TO 300 DO
  cu(CU := FALSE, PV := 1000);
  cu(CU := TRUE, PV := 1000, CV => r);
END_FOR;
x := cu.CV;
qr := r / 7;
qx := x / 7;
END_PROGRAM`
		compileAndRun(t, src, host)
		r, x, qr, qx := host.vals["r"], host.vals["x"], host.vals["qr"], host.vals["qx"]
		if x.Kind != ir.TypeReal || r.Kind != x.Kind || r.F != 300 || x.F != 300 {
			t.Errorf("%s: binding stored %+v, assignment %+v; want a REAL 300 both", typ, r, x)
		}
		if qr.Kind != qx.Kind || qr.F != qx.F || qx.F < 42.8 || qx.F > 42.9 {
			t.Errorf("%s: r / 7 = %+v, x / 7 = %+v", typ, qr, qx)
		}
	}
}
