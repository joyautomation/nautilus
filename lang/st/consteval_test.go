package st

import (
	"reflect"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// foldVsLower folds the initial value of variable name, declared in pou
// (a FUNCTION_BLOCK's name, or "" for the PROGRAM), with ConstInit, and
// lowers lib + src as a project does (the library joined ahead): it
// returns both, so a test compares ConstInit against nautilus's own value
// rather than a number written by hand.
func foldVsLower(t *testing.T, lib, src, pou, name string) (got ir.Value, foldErr error, want ir.Value, lowerErr error) {
	t.Helper()
	prog, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	var libs []*Program
	if lib != "" {
		lp, err := Parse(lib)
		if err != nil {
			t.Fatal(err)
		}
		libs = append(libs, lp)
	}
	blocks := prog.VarBlocks
	if pou != "" {
		for _, fb := range prog.FBDecls {
			if fb.Name == pou {
				blocks = FBVarBlocks(fb)
			}
		}
	}
	var vd VarDecl
	for _, vb := range blocks {
		for _, v := range vb.Variables {
			if v.Name == name {
				vd = v
			}
		}
	}
	got, foldErr = ConstInit(prog, blocks, vd, libs...)
	combined, err := Parse(lib + src)
	if err != nil {
		t.Fatal(err)
	}
	lowered, lowerErr := Lower(combined)
	if lowerErr != nil {
		return got, foldErr, ir.Value{}, lowerErr
	}
	if pou == "" {
		return got, foldErr, lowered.Slots[lowered.SlotIndex[name]].Init, nil
	}
	for _, def := range lowered.UserFBs {
		if def.Name == pou {
			for _, sl := range def.AllSlots() {
				if sl.Name == name {
					return got, foldErr, ir.SlotInitial(sl), nil
				}
			}
		}
	}
	t.Fatalf("%s.%s not lowered", pou, name)
	return
}

// TestConstInitIsLowering (#1816): ConstInit folds a declaration's
// initial value to exactly the value lowering starts the variable at, and
// refuses what lowering refuses: each row is checked against st.Lower of
// the same source (a library joined ahead, as a project composes it).
func TestConstInitIsLowering(t *testing.T) {
	const gvl = "VAR_GLOBAL CONSTANT LC : DINT := 7; END_VAR\n"
	for _, c := range []struct {
		name, lib, decl, after string
		refused                bool
	}{
		{"sum", "", "y : DINT := 2 + 3;", "", false},
		{"literal", "", "y : DINT := 7;", "", false},
		{"hex", "", "y : DINT := 16#FF;", "", false},
		{"conversion", "", "y : DINT := TIME_TO_DINT(T#5s);", "", false},
		{"negated sum", "", "y : DINT := -(2 + 3);", "", false},
		{"not", "", "y : BOOL := NOT TRUE;", "", false},
		{"real", "", "y : REAL := 1.5 * 2;", "", false},
		{"int into real", "", "y : REAL := 7 / 2;", "", false},
		{"real precision", "", "y : REAL := 1.2345678 * 1.0;", "", false},
		{"time sum", "", "y : TIME := T#1s + T#500ms;", "", false},
		{"zero time", "", "y : TIME := T#5s - T#5s;", "", false},
		{"negative time", "", "y : TIME := T#1s - T#5s;", "", false},
		{"local constant", "", "y : DINT := N * 2;", "", false},
		{"global constant", "", "y : DINT := G + 1;", "", false},
		{"local shadows global", "", "y : DINT := S;", "", false},
		{"to_time", "", "y : TIME := TO_TIME(-5000);", "", false},
		{"enum member", "", "y : Color := Green;", "", false},
		{"library constant", gvl, "y : DINT := LC + 1;", "", false},
		{"local shadows library", gvl, "y : DINT := LC;", "VAR CONSTANT LC : DINT := 1; END_VAR", false},
		{"library constant twice", gvl + "VAR_GLOBAL CONSTANT G : DINT := 42; END_VAR\n", "y : DINT := G;", "", true},
		{"past INT", "", "y : INT := 30000 + 30000;", "", true},
		{"INT literal past INT", "", "y : INT := 40000;", "", true},
		{"SINT literal", "", "y : SINT := 200;", "", true},
		{"DINT hex past DINT", "", "y : DINT := 16#FFFFFFFF;", "", true},
		{"integer into enum", "", "y : Color := 1;", "", true},
		{"reads a variable", "", "y : DINT := x + 1;", "", true},
		{"reads an array", "", "y : DINT := a[1];", "", true},
		{"reads a member", "", "y : TIME := t.ET;", "", true},
		{"constant declared after", "", "y : DINT := L;", "", true},
		{"same-line later constant", "", "y : DINT := M; END_VAR VAR CONSTANT M : DINT := 2;", "", true},
		{"Inf is no constant", "", "y : REAL := Inf;", "", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := "TYPE Color : (Red, Green); END_TYPE\nVAR_GLOBAL CONSTANT G : DINT := 10; S : DINT := 20; END_VAR\nPROGRAM P\nVAR CONSTANT N : DINT := 4; S : DINT := 3; END_VAR\n" + c.after + "\nVAR x : DINT; a : ARRAY [0..1] OF DINT; t : TON; Inf : REAL; " + c.decl + " END_VAR\nVAR CONSTANT L : DINT := 9; END_VAR\nx := x;\nEND_PROGRAM\n"
			got, foldErr, want, lowerErr := foldVsLower(t, c.lib, src, "", "y")
			if c.refused {
				if foldErr == nil || lowerErr == nil {
					t.Fatalf("want both refused: fold=%v %v, lower=%v", got, foldErr, lowerErr)
				}
				return
			}
			if foldErr != nil || lowerErr != nil {
				t.Fatalf("fold=%v lower=%v", foldErr, lowerErr)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("ConstInit = %+v, lowering starts y at %+v", got, want)
			}
			if got.Kind == ir.TypeVoid {
				t.Errorf("no value folded")
			}
		})
	}
}

// TestConstInitBlock (#1816): a FUNCTION_BLOCK's declaration folds as
// lowering declares the block (FBVarBlocks: inputs and outputs ahead of
// the block's own VARs), checked against the lowered FBDef's slot. A
// VAR_INPUT that names a VAR CONSTANT is refused, as lowering refuses it
// today wherever the constant is written; a VAR after it folds.
func TestConstInitBlock(t *testing.T) {
	const gvl = "VAR_GLOBAL CONSTANT LC : DINT := 7; END_VAR\n"
	const head = "FUNCTION_BLOCK B\nVAR CONSTANT K : DINT := 3; END_VAR\n"
	for _, c := range []struct {
		name, lib, decls, slot string
		refused                bool
	}{
		{"local after constant", "", "VAR x : DINT := K * 3; END_VAR", "x", false},
		{"input names library constant", gvl, "VAR_INPUT p : DINT := LC * 2; END_VAR", "p", false},
		{"input literal", "", "VAR_INPUT p : REAL := 2.5; END_VAR", "p", false},
		{"input names block constant", "", "VAR_INPUT p : DINT := K * 2; END_VAR", "p", true},
		{"in_out", "", "VAR_IN_OUT io : DINT := 1; END_VAR", "io", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := head + c.decls + "\nEND_FUNCTION_BLOCK\n"
			got, foldErr, want, lowerErr := foldVsLower(t, c.lib, src, "B", c.slot)
			if c.refused {
				if foldErr == nil || lowerErr == nil {
					t.Fatalf("want both refused: fold=%v %v, lower=%v", got, foldErr, lowerErr)
				}
				return
			}
			if foldErr != nil || lowerErr != nil {
				t.Fatalf("fold=%v lower=%v", foldErr, lowerErr)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("ConstInit = %+v, lowering starts %s at %+v", got, c.slot, want)
			}
		})
	}
}

// TestConstInitExternal (#1816): an initial value on a tag the POU binds
// (VAR_EXTERNAL) is refused as lowering refuses it.
func TestConstInitExternal(t *testing.T) {
	got, foldErr, _, lowerErr := foldVsLower(t, "", "PROGRAM P\nVAR_EXTERNAL y : DINT := 2 + 3; END_VAR\ny := y;\nEND_PROGRAM\n", "", "y")
	if foldErr == nil || lowerErr == nil {
		t.Fatalf("want both refused: fold=%v %v, lower=%v", got, foldErr, lowerErr)
	}
}

// TestConstExpr (#1817): an expression a body reads folds to lowering's
// value when it is a constant; one that reads a variable is the run
// time's (not folded, no error); one that is all constants but does not
// lower is refused with lowering's reason.
func TestConstExpr(t *testing.T) {
	prog, err := Parse("PROGRAM P\nVAR CONSTANT N : TIME := T#3s; END_VAR\nVAR d : TIME; END_VAR\nd := d;\nEND_PROGRAM\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		src     string
		want    ir.Value
		folded  bool
		refused bool
	}{
		{"T#1s - T#5s", ir.TimeVal(-4000), true, false},
		{"TO_TIME(-5000)", ir.TimeVal(-5000), true, false},
		{"-T#5s", ir.TimeVal(-5000), true, false},
		{"N + T#1s", ir.TimeVal(4000), true, false},
		{"(T#20d + T#20d) - T#30d", ir.TimeVal(864000000), true, false},
		{"d - T#1s", ir.Value{}, false, false},
		{"tag_from_manifest + T#1s", ir.Value{}, false, false},
		{"T#5s * -1", ir.Value{}, false, true},
	} {
		e, err := ParseExpr(c.src)
		if err != nil {
			t.Fatal(err)
		}
		v, folded, err := ConstExpr(prog, prog.VarBlocks, e, "TIME")
		if (err != nil) != c.refused || folded != c.folded || folded && !reflect.DeepEqual(v, c.want) {
			t.Errorf("%s: %+v folded=%v err=%v", c.src, v, folded, err)
		}
	}
}
