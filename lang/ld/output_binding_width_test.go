package ld

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A ladder block's output with no width of its own (LOCAL_TIME's YEAR, a
// counter's CV) bound with `=>` stores at the target's width, as the same
// output assigned does (#782).
func TestLadderOutputBindingKeepsTheTargetsWidth(t *testing.T) {
	for _, tc := range []struct {
		typ  string
		want int64 // 2023 (the host clock's year) cut to the type
	}{{"SINT", -25}, {"USINT", 231}, {"INT", 2023}} {
		src := "PROGRAM P\nVAR_EXTERNAL Go : BOOL; A : " + tc.typ + "; B : " + tc.typ + "; END_VAR\nVAR lt : LOCAL_TIME; END_VAR\nLD\n" +
			"  RUNG bound lt:LOCAL_TIME(YEAR => B) ( Go )\n" +
			"  RUNG assigned Go { A := lt.YEAR }\nEND_LD\nEND_PROGRAM\n"
		prog := compileST(t, toST(t, src))
		h := newHost()
		h.vals["Go"] = ir.BoolVal(true)
		if err := ir.Run(prog, ir.NewFrame(prog), h); err != nil {
			t.Fatal(err)
		}
		if a, b := h.vals["A"].I, h.vals["B"].I; a != tc.want || b != tc.want {
			t.Errorf("%s: assignment %d, binding %d, want both %d", tc.typ, a, b, tc.want)
		}
	}
}
