package writer

import (
	"strings"
	"testing"
)

// A pin a built-in block's call leaves out keeps its last value in
// nautilus: `t.IN := x; t(PT := T#1S);` runs the timer. The writer wrote
// the pin as 0 after the call's own statement, so the Logix timer never ran.
func TestLeftOutPinKeepsItsLastValue(t *testing.T) {
	doc, diags, err := WriteST(`PROGRAM Main
VAR
  t : TON;
  c : CTU;
  u : TON;
  d : CTU;
  X : BOOL;
  Y : BOOL;
END_VAR
t.IN := X;
t(PT := T#1S);
c.CU := X;
c(PV := 3);
u(PT := T#1S);
d(PV := 2);
Y := t.Q;
END_PROGRAM
`, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	s := string(doc)
	for _, bad := range []string{"t.TimerEnable := 0;", "c.CUEnable := 0;"} {
		if strings.Contains(s, bad) {
			t.Errorf("the call writes %q over the pin's last value", bad)
		}
	}
	for _, want := range []string{"t.TimerEnable := X;", "t.Reset := NOT (t.TimerEnable);", "c.CUEnable := X;"} {
		if !strings.Contains(s, want) {
			t.Errorf("lacks %q", want)
		}
	}
	// A call that never sets the pin: the member is still at its start, 0.
	for _, bad := range []string{"u.TimerEnable :=", "d.CUEnable :="} {
		if strings.Contains(s, bad) {
			t.Errorf("a pin nothing sets is written: %q", bad)
		}
	}
}

// A TIME literal bound to a block's input is refused, and the message says
// what is wrong and what to write, not that a compare is at fault.
func TestTimeLiteralOperandSaysWhat(t *testing.T) {
	_, diags, err := Write(`PROGRAM Main
VAR
  c : Hold;
  Y : BOOL;
END_VAR
LD
  RUNG r (* x *)
    c:Hold(Wait := T#0S) ( Y )
END_LD
END_PROGRAM
`, Options{Libs: []string{unboundLib}})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "TIME literal") || !strings.Contains(diags[0].Message, "inst : Block := (") || strings.Contains(diags[0].Message, "compares") {
		t.Errorf("diags = %+v", diags)
	}
}

// The order of a call whose IN is left out: the enable the program set, then
// the Reset computed from it, then the block's own instruction. A TOF has no
// Reset line, only the enable and TOFR; TONR is not a type an ST program can
// declare, so its branch is reached by no call.
func TestLeftOutPinLineOrder(t *testing.T) {
	doc, diags, err := WriteST(`PROGRAM Main
VAR
  u : TON;
  f : TOF;
  X : BOOL;
END_VAR
u.IN := X;
u(PT := T#1S);
f.IN := X;
f(PT := T#1S);
END_PROGRAM
`, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	s := string(doc)
	order := func(lines ...string) {
		at := -1
		for _, l := range lines {
			i := strings.Index(s, l)
			if i < 0 || i < at {
				t.Errorf("%q is missing or out of order", l)
				return
			}
			at = i
		}
	}
	order("u.TimerEnable := X;", "u.Reset := NOT (u.TimerEnable);", "TONR(u);")
	order("f.TimerEnable := X;", "TOFR(f);")
	if strings.Contains(s, "f.Reset") {
		t.Error("a TOF call has a Reset line")
	}
}
