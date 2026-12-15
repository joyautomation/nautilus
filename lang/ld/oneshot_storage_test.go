package ld

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A Logix OSR(st,q) imports as ( P q ) ( st ) (logix/pragma OneShots): q
// is TRUE for the one scan the rung condition rises, and st holds the rung
// condition after it, every scan, which is what the OSR's storage bit
// holds. OSF is ( N q ) ( st ).
//
// One known difference, the first execution after prescan: Logix's prescan
// sets the storage bit of every OSR, in every routine, scanned or not, so a
// rung already TRUE when its routine first runs (at the change to Run, or
// minutes later behind a conditional JSR) does not pulse; the edge coil's
// memory starts FALSE (IEC R_TRIG), so it pulses that first time. The OSF
// agrees (its prescan clears the bit).
func TestEdgeCoilWithStorageCoil(t *testing.T) {
	scan, h := runLD(t, `PROGRAM p
VAR_EXTERNAL X : BOOL; Q : BOOL; S : BOOL; F : BOOL; T : BOOL; END_VAR
LD
  RUNG rise
    X ( P Q ) ( S )
  RUNG fall
    X ( N F ) ( T )
END_LD
END_PROGRAM`)
	b := ir.BoolVal
	// first scan with X already TRUE: nautilus pulses Q (Logix would not)
	scan(map[string]ir.Value{"X": b(true)})
	if !h.vals["Q"].B || !h.vals["S"].B || h.vals["F"].B || !h.vals["T"].B {
		t.Fatalf("first scan, X=1: Q=%v S=%v F=%v T=%v, want Q=1 S=1 F=0 T=1", h.vals["Q"].B, h.vals["S"].B, h.vals["F"].B, h.vals["T"].B)
	}
	for i, step := range []struct{ x, q, s, f bool }{
		{true, false, true, false},  // held: no pulse, storage holds X
		{false, false, false, true}, // falls: F pulses
		{false, false, false, false},
		{true, true, true, false}, // rises: Q pulses
		{true, false, true, false},
	} {
		scan(map[string]ir.Value{"X": b(step.x)})
		if h.vals["Q"].B != step.q || h.vals["S"].B != step.s || h.vals["F"].B != step.f || h.vals["T"].B != step.s {
			t.Errorf("scan %d, X=%v: Q=%v S=%v F=%v T=%v, want Q=%v S=%v F=%v T=%v", i+2, step.x,
				h.vals["Q"].B, h.vals["S"].B, h.vals["F"].B, h.vals["T"].B, step.q, step.s, step.f, step.s)
		}
	}
}
