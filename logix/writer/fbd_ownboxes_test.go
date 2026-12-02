package writer_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// X reads A twice (one chip), and R's coil reads R back (drawn on the
// coil's own wire): Studio drew the second A and the R read as boxes of
// their own, which the (* @own-boxes *) block keeps.
const ownBoxesSrc = `PROGRAM P
VAR_EXTERNAL A : BOOL; Q : BOOL; R : BOOL; END_VAR
FBD
  X = XOR(A, A)
  Q := X
  R := AND(A, R)
END_FBD
%OWN%END_PROGRAM`

func withOwnBoxes(entries string) string {
	block := ""
	if entries != "" {
		block = "  (* @own-boxes\n" + entries + "  *)\n"
	}
	return strings.Replace(ownBoxesSrc, "%OWN%", block, 1)
}

// wiresInto is each wire into a block's pin, as "IRef <operand> @x,y" (or
// "IRef <operand>" for an unplaced one), by "<block type>.<pin>".
func wiresInto(sh l5x.FBDSheet) map[string][]string {
	byID := map[string]l5x.FBDElement{}
	for _, el := range sh.Elements {
		byID[el.ID] = el
	}
	out := map[string][]string{}
	for _, w := range sh.Wires {
		from, to := byID[w.FromID], byID[w.ToID]
		if from.Kind != "IRef" || to.Kind != "Block" {
			continue
		}
		out[to.Type+"."+w.ToParam] = append(out[to.Type+"."+w.ToParam], fmt.Sprintf("IRef %s @%d,%d", from.Operand, from.X, from.Y))
	}
	return out
}

// Each read the block lists is drawn from an IRef of its own at Studio's
// position; the rest still share their tag's one IRef.
func TestFBDOwnBoxesAreDrawnAgain(t *testing.T) {
	f, diags := writeFBD(t, withOwnBoxes("    r:w.X.1 100,300\n    r:c.R.1 100,400\n"))
	if len(diags) > 0 {
		t.Fatalf("refused: %v", diags)
	}
	sh := onlySheet(t, f)
	in := wiresInto(sh)
	want := map[string]string{"BXOR.In2": "IRef A @100,300", "BAND.In2": "IRef R @100,400"}
	for pin, w := range want {
		if len(in[pin]) != 1 || in[pin][0] != w {
			t.Errorf("%s fed by %v, want %s", pin, in[pin], w)
		}
	}
	for _, pin := range []string{"BXOR.In1", "BAND.In1"} {
		if len(in[pin]) != 1 || strings.Contains(in[pin][0], "@100,300") {
			t.Errorf("%s fed by %v, want A's shared IRef", pin, in[pin])
		}
	}
	if in["BXOR.In1"][0] != in["BAND.In1"][0] {
		t.Errorf("A's other reads are not one IRef: %v, %v", in["BXOR.In1"], in["BAND.In1"])
	}
	// Without the block: one IRef per tag, as before.
	f, diags = writeFBD(t, withOwnBoxes(""))
	if len(diags) > 0 {
		t.Fatalf("refused: %v", diags)
	}
	in = wiresInto(onlySheet(t, f))
	if in["BXOR.In1"][0] != in["BXOR.In2"][0] {
		t.Errorf("without the block, A's two reads into BXOR are two IRefs: %v %v", in["BXOR.In1"], in["BXOR.In2"])
	}
}

// An entry nothing reads at any more would drop Studio's box without a
// word: check and write refuse it (an error, not a warning), naming it.
func TestFBDRefusesAnOwnBoxNothingReads(t *testing.T) {
	src := withOwnBoxes("    r:w.X.1 100,300\n    r:w.X.5 100,500\n")
	_, diags, err := writer.WriteRoutine("P.fbd", src, writer.Options{Controller: "C", Program: "P", Routine: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	checked, err := writer.CheckProgram("P.fbd", src)
	if err != nil {
		t.Fatal(err)
	}
	for name, ds := range map[string][]writer.Diag{"write": diags, "check": checked} {
		if len(ds) != 1 || !strings.Contains(ds[0].Message, "r:w.X.5: nothing at that place reads a tag any more") || !strings.Contains(ds[0].Message, "100,500") {
			t.Errorf("%s: %v", name, ds)
			continue
		}
		if line := strings.Split(src, "\n")[ds[0].Line-1]; !strings.Contains(line, "r:w.X.5") {
			t.Errorf("%s: line %d is %q", name, ds[0].Line, line)
		}
	}
}

// Studio's drawing comes back whole where the import kept own boxes: a
// second IRef of a tag into one call (XOR(Permit, Permit), XOR(Cmd, Cmd)
// with no chip for the second) and a read of a tag the network also
// writes (SETD's Set reads the Latched it writes), also when that IRef
// feeds a chip too. Every element, at its
// position, and every line between them, as the export has them.
func TestFBDOwnBoxesWriteBackTheExport(t *testing.T) {
	doc, _ := fbdExport(t)
	addIRef := func(op string) [2]string {
		return [2]string{`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
			`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>` + "\n" + `<IRef ID="48" X="60" Y="900" Operand="` + op + `" HideDesc="false"/>`}
	}
	for name, edits := range map[string][][2]string{
		"merged chip": {addIRef("Permit"), {`<Wire FromID="43" ToID="78" ToParam="In1"/>`, `<Wire FromID="48" ToID="78" ToParam="In1"/>`}},
		"merged, no chip": {addIRef("Cmd"),
			{`<Wire FromID="43" ToID="76" ToParam="Set"/>`, `<Wire FromID="40" ToID="76" ToParam="Set"/>`},
			{`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="48" ToID="78" ToParam="In2"/>`}},
		"read on the coil's wire": {addIRef("Latched"), {`<Wire FromID="43" ToID="76" ToParam="Set"/>`, `<Wire FromID="48" ToID="76" ToParam="Set"/>`}},
		"two literal IRefs of 1 into BOOL pins": {{`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
			`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>` + "\n" + `<IRef ID="48" X="60" Y="900" Operand="1" HideDesc="false"/>` + "\n" + `<IRef ID="49" X="60" Y="940" Operand="1" HideDesc="false"/>`},
			{`<Wire FromID="43" ToID="78" ToParam="In1"/>`, `<Wire FromID="48" ToID="78" ToParam="In1"/>`},
			{`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="49" ToID="78" ToParam="In2"/>`}},
		"a read beside one through a NOT wire": {addIRef("Stop"), {`<Wire FromID="44" ToID="81" ToParam="In"/>`, `<Wire FromID="48" ToID="81" ToParam="In"/>`}},
		"one IRef, a chip and a read on the coil's wire": {addIRef("Latched"),
			{`<Wire FromID="43" ToID="76" ToParam="Set"/>`, `<Wire FromID="48" ToID="76" ToParam="Set"/>`},
			{`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="48" ToID="78" ToParam="In2"/>`}},
	} {
		t.Run(name, func(t *testing.T) {
			src := string(doc)
			for _, e := range edits {
				if !strings.Contains(src, e[0]) {
					t.Fatalf("fixture edit %q does not apply", e[0])
				}
				src = strings.Replace(src, e[0], e[1], 1)
			}
			f, err := l5x.Parse([]byte(src))
			if err != nil {
				t.Fatal(err)
			}
			written := writeImported(t, f)
			wf := written["Line/Logic"]
			if wf == nil {
				t.Fatalf("Line/Logic not written: %v", written)
			}
			op, or := routineOf(f, "Line", "Logic")
			_, wr := routineOf(wf, "Line", "Logic")
			rename := map[string]string{}
			for _, tg := range op.Tags {
				rename[strings.ToLower("Line_"+tg.Name)] = tg.Name
			}
			want, got := viewOf(t, or, rename), viewOf(t, wr, rename)
			for n, ws := range want {
				diffSorted(t, fmt.Sprintf("sheet %d element", n), ws.els, got[n].els)
				diffSorted(t, fmt.Sprintf("sheet %d line", n), ws.lines, got[n].lines)
			}
		})
	}
}
