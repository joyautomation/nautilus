package importer

import (
	"strings"
	"testing"
)

// A MOVE that sets a preset is folded into the block rung that takes it
// only where it is the one write of the preset and that the one block rung
// on the instance: the controller keeps a preset from one call to the next,
// and the writer gives a folded preset back once. Otherwise each MOVE stays
// a rung that sets the instance's preset variable, and every call runs on
// it, so nothing is counted twice, carried and not, or lost. A MOVE whose
// one block rung was refused is still given back.
func TestPresetMoveIsGivenBackOnlyWhenNoBlockRungTookIt(t *testing.T) {
	tags := []string{"a:BOOL", "y:BOOL", "z:BOOL", "st:BOOL", "st2:BOOL", "t1:TIMER", "c1:COUNTER"}
	for _, tc := range []struct {
		name            string
		rungs           []string
		imported, total int
		kept            []string // in the program text
		gone            []string
		moveNotes       int // rungs given back as "preset-move"
	}{
		{"two TONs, the second refused",
			[]string{"MOVE(500,t1.PRE);", "XIC(a)TON(t1,?,?);", "XIC(a)ONS(st)TON(t1,?,?);", "XIC(st)OTE(y);"},
			3, 4, []string{"{ t1_PRE := 500 }", "a t1:TON(PT := TO_TIME(t1_PRE))", "// not imported (ONS:"}, []string{"MOVE(500,t1.PRE)"}, 0},
		{"two CTUs, the second refused",
			[]string{"MOVE(5,c1.PRE);", "XIC(a)CTU(c1,?,?);", "XIC(a)ONS(st)CTU(c1,?,?);", "XIC(st)OTE(y);"},
			3, 4, []string{"{ c1_PRE := 5 }", "a c1:CTU(PV := c1_PRE)", "// not imported (ONS:"}, []string{"MOVE(5,c1.PRE)"}, 0},
		{"two TONs, the first refused",
			[]string{"MOVE(500,t1.PRE);", "XIC(a)ONS(st)TON(t1,?,?);", "XIC(z)TON(t1,?,?);", "XIC(st)OTE(y);"},
			3, 4, []string{"{ t1_PRE := 500 }", "z t1:TON(PT := TO_TIME(t1_PRE))", "// not imported (ONS:"}, []string{"MOVE(500,t1.PRE)", "T#500MS"}, 0},
		{"two TONs, both fine",
			[]string{"MOVE(500,t1.PRE);", "XIC(a)TON(t1,?,?);", "XIC(z)TON(t1,?,?);", "XIC(st)OTE(y);"},
			4, 4, []string{"{ t1_PRE := 500 }", "a t1:TON(PT := TO_TIME(t1_PRE))", "z t1:TON(PT := TO_TIME(t1_PRE))"}, []string{"not imported"}, 0},
		{"one TON, refused: the MOVE is given back",
			[]string{"MOVE(500,t1.PRE);", "XIC(a)ONS(st)TON(t1,?,?);", "XIC(st)OTE(y);"},
			2, 3, []string{"{ t1_PRE := 500 }", "// not imported (ONS:"}, nil, 0},
		{"two MOVEs to one preset",
			[]string{"MOVE(500,t1.PRE);", "MOVE(700,t1.PRE);", "XIC(a)TON(t1,?,?);", "XIC(st)OTE(y);"},
			4, 4, []string{"{ t1_PRE := 500 }", "{ t1_PRE := 700 }", "a t1:TON(PT := TO_TIME(t1_PRE))"}, []string{"not imported", "T#700MS"}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, tc.rungs...))
			src := string(p.Files["Main.ld"])
			if p.Imported != tc.imported || p.Rungs != tc.total {
				t.Errorf("%d of %d carried, want %d of %d\n%s", p.Imported, p.Rungs, tc.imported, tc.total, src)
			}
			for _, w := range tc.kept {
				if !strings.Contains(src, w) {
					t.Errorf("missing %q in\n%s", w, src)
				}
			}
			for _, g := range tc.gone {
				if strings.Contains(src, g) {
					t.Errorf("%q should not be in\n%s", g, src)
				}
			}
			if n := strings.Count(src, "// not imported (preset-move"); n != tc.moveNotes {
				t.Errorf("%d preset-move comments, want %d\n%s", n, tc.moveNotes, src)
			}
		})
	}
}
