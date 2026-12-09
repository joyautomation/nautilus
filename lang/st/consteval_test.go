package st

import (
	"reflect"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// TestConstInitIsLowering (#1816): ConstInit folds a declaration's
// initial value to exactly the value lowering starts the variable at, and
// refuses what lowering refuses. Each row is checked against st.Lower of
// the same source, so the value is nautilus's own, not a number written
// here.
func TestConstInitIsLowering(t *testing.T) {
	for _, c := range []struct {
		name, decl string
		refused    bool
	}{
		{"sum", "y : DINT := 2 + 3;", false},
		{"conversion", "y : DINT := TIME_TO_DINT(T#5s);", false},
		{"negated sum", "y : DINT := -(2 + 3);", false},
		{"not", "y : BOOL := NOT TRUE;", false},
		{"real", "y : REAL := 1.5 * 2;", false},
		{"int into real", "y : REAL := 7 / 2;", false},
		{"time sum", "y : TIME := T#1s + T#500ms;", false},
		{"negative time", "y : TIME := T#1s - T#5s;", false},
		{"local constant", "y : DINT := N * 2;", false},
		{"global constant", "y : DINT := G + 1;", false},
		{"to_time", "y : TIME := TO_TIME(-5000);", false},
		{"past INT", "y : INT := 30000 + 30000;", true},
		{"reads a variable", "y : DINT := x + 1;", true},
		{"constant declared after", "y : DINT := L;", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "VAR_GLOBAL CONSTANT G : DINT := 10; END_VAR\nPROGRAM P\nVAR CONSTANT N : DINT := 4; END_VAR\nVAR x : DINT; " + c.decl + " END_VAR\nVAR CONSTANT L : DINT := 9; END_VAR\nx := x;\nEND_PROGRAM\n"
			prog, err := Parse(src)
			if err != nil {
				t.Fatal(err)
			}
			var vd VarDecl
			for _, vb := range prog.VarBlocks {
				for _, v := range vb.Variables {
					if v.Name == "y" {
						vd = v
					}
				}
			}
			got, foldErr := ConstInit(prog, prog.VarBlocks, vd)
			lowered, lowerErr := Lower(prog)
			if c.refused {
				if foldErr == nil || lowerErr == nil {
					t.Fatalf("want both refused: fold=%v %v, lower=%v", got, foldErr, lowerErr)
				}
				return
			}
			if foldErr != nil || lowerErr != nil {
				t.Fatalf("fold=%v lower=%v", foldErr, lowerErr)
			}
			want := lowered.Slots[lowered.SlotIndex["y"]].Init
			if !reflect.DeepEqual(got, want) {
				t.Errorf("ConstInit = %+v, lowering starts y at %+v", got, want)
			}
			if got.Kind == ir.TypeVoid {
				t.Errorf("no value folded")
			}
		})
	}
}

// TestConstInitBlock (#1816): a FUNCTION_BLOCK's declaration folds with
// the block's own VAR CONSTANT in scope, as populateFBSignature lowers it.
func TestConstInitBlock(t *testing.T) {
	prog, err := Parse("FUNCTION_BLOCK B\nVAR CONSTANT K : DINT := 3; END_VAR\nVAR_INPUT p : DINT := K * 2; END_VAR\nEND_FUNCTION_BLOCK\n")
	if err != nil {
		t.Fatal(err)
	}
	fb := prog.FBDecls[0]
	got, err := ConstInit(prog, fb.VarBlocks, fb.VarBlocks[1].Variables[0])
	if err != nil || !reflect.DeepEqual(got, ir.IntVal(6)) {
		t.Fatalf("ConstInit = %+v, %v; want 6", got, err)
	}
}
