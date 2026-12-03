package ld

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A ladder block whose VAR_IN_OUT is a block instance (IEC 61131-3 ed.3,
// a Logix AOI InOut of an AOI type): the ladder PROGRAM passes its own
// instance, which the ladder block calls and reads through the pin.
func TestLadderInOutBlockInstancePin(t *testing.T) {
	src := `FUNCTION_BLOCK Level
VAR_INPUT Raw : REAL; END_VAR
VAR_OUTPUT High : BOOL; END_VAR
VAR calls : DINT; END_VAR
High := Raw > 50.0;
calls := calls + 1;
END_FUNCTION_BLOCK

FUNCTION_BLOCK FB_Watch
VAR_IN_OUT L : Level; END_VAR
VAR_INPUT Permit : BOOL; END_VAR
VAR_OUTPUT Trip : BOOL; END_VAR
LD
  RUNG step   L:Level(Raw := 80.0)
  RUNG trip   L.High ( Trip )
END_LD
END_FUNCTION_BLOCK

PROGRAM Main
VAR_EXTERNAL Permissive : BOOL; Alarm : BOOL; END_VAR
VAR lvl : Level; w : FB_Watch; END_VAR
LD
  RUNG watch  w:FB_Watch(L := lvl, Permit := Permissive, Trip => Alarm)
END_LD
END_PROGRAM`
	got := toST(t, src)
	if !strings.Contains(got, "w(L := lvl, Permit := Permissive") {
		t.Fatalf("in-out instance binding wrong:\n%s", got)
	}
	prog := compileST(t, got)
	h := newHost()
	h.vals["Permissive"] = ir.BoolVal(true)
	frame := ir.NewFrame(prog)
	for range 2 {
		if err := ir.Run(prog, frame, h); err != nil {
			t.Fatalf("run: %v", err)
		}
	}
	if !h.vals["Alarm"].B {
		t.Error("Alarm FALSE: the ladder block read High through its in-out pin")
	}
	for i, s := range prog.Slots {
		if s.Name == "lvl" {
			j, _ := frame.Slots[i].FB.Def.SlotOf("calls")
			if n := frame.Slots[i].FB.Slots[j].I; n != 2 {
				t.Errorf("lvl.calls %d after 2 scans, want 2: the ladder block's call stepped the caller's instance", n)
			}
		}
	}
}
