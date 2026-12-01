package st

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// IEC 61131-3 lets a numeric literal carry single underscores between
// digits (16#FFFF_FFFF, 1_000, DINT#16#FF_FF). #1568: they used to fail
// (based) or lex as two tokens (decimal).
func TestNumericLiteralUnderscores(t *testing.T) {
	src := `
PROGRAM P
VAR_EXTERNAL A : DINT; B : LWORD; C : DINT; D : DINT; E : LREAL; F : DINT; W : WORD; G : BOOL; END_VAR
VAR K : DINT := 2#1010_1010; END_VAR
A := 1_000;
B := 16#FFFF_FFFF;
C := DINT#16#FF_FF;
D := K;
E := 1_000.5;
F := DINT#1_000;
W := 16#8000;
G := W.1_5;
END_PROGRAM`
	h, _, _ := scanN(t, src, 1, map[string]ir.Value{})
	want := map[string]int64{"A": 1000, "B": 0xFFFFFFFF, "C": 0xFFFF, "D": 0xAA, "F": 1000}
	for k, w := range want {
		if got := h.globals[k].I; got != w {
			t.Errorf("%s = %d, want %d", k, got, w)
		}
	}
	if !h.globals["G"].B {
		t.Errorf("W.1_5 is bit 15 of 16#8000, want TRUE")
	}
	if got := h.globals["E"].F; got != 1000.5 {
		t.Errorf("E = %v, want 1000.5", got)
	}
}
