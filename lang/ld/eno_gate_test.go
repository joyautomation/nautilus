package ld

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A block that declares ENO and no EN takes the rung's power as its
// execution control: with the rung off the body does not run (a counter
// in it holds), and the power that leaves it is false even when its ENO
// still holds TRUE from the last run. ENO is the block's to clear.
func TestENOBlockIsGatedByTheRung(t *testing.T) {
	lib := `FUNCTION_BLOCK Count
VAR_INPUT  Limit : DINT; END_VAR
VAR_OUTPUT N : DINT; ENO : BOOL; END_VAR
ENO := TRUE;
N := N + 1;
IF N > Limit THEN ENO := FALSE; END_IF;
END_FUNCTION_BLOCK`
	src := `PROGRAM p
VAR_EXTERNAL A : BOOL; Y : BOOL; Cnt : DINT; Eno : BOOL; END_VAR
VAR c1 : Count; END_VAR
LD
  RUNG r  A c1:Count(Limit := 2, N => Cnt) ( Y )
  RUNG q  { Eno := c1.ENO }
END_LD
END_PROGRAM`
	got := toST(t, src, lib)
	h, scan := cScanner(t, lib+"\n"+got)
	step := func(a bool, wantN int64, wantY bool) {
		t.Helper()
		h.vals["A"] = ir.BoolVal(a)
		scan()
		// the instance's own ENO is FALSE while the rung is off
		if !a && h.vals["Eno"].B {
			t.Fatalf("A=%v: the instance's ENO = %v\n%s", a, h.vals["Eno"].B, got)
		}
		if h.vals["Cnt"].I != wantN || h.vals["Y"].B != wantY {
			t.Fatalf("A=%v: Cnt=%d Y=%v, want %d %v\n%s", a, h.vals["Cnt"].I, h.vals["Y"].B, wantN, wantY, got)
		}
	}
	step(false, 0, false)
	step(true, 1, true)
	step(false, 1, false) // rung off: body skipped, count holds, power out false
	step(true, 2, true)
	step(true, 3, false) // the body cleared ENO
}

// What the block writes (a `=>` binding on a tag a contact ahead of it
// reads) does not change the power that entered it: the coil after the
// block sees the rung's power as it was, ANDed with ENO.
func TestENOBlockKeepsThePowerThatEntered(t *testing.T) {
	lib := `FUNCTION_BLOCK Eat
VAR_OUTPUT Done : BOOL; ENO : BOOL; END_VAR
ENO := TRUE;
Done := FALSE;
END_FUNCTION_BLOCK`
	src := `PROGRAM p
VAR_EXTERNAL Go : BOOL; Y : BOOL; END_VAR
VAR e1 : Eat; END_VAR
LD
  RUNG r  Go e1:Eat(Done => Go) ( Y )
END_LD
END_PROGRAM`
	got := toST(t, src, lib)
	h, scan := cScanner(t, lib+"\n"+got)
	h.vals["Go"] = ir.BoolVal(true)
	scan()
	if !h.vals["Y"].B {
		t.Fatalf("Y is false: the power that entered the block was read again after it wrote Go\n%s", got)
	}
}
