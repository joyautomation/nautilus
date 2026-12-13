package ld

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// An empty rung (a RUNG line, perhaps a comment, nothing else) is a
// comment rung: it compiles to nothing, the rungs around it run as before,
// and the graph keeps it in its place with no elements. A rung with
// elements but no output is still refused.
const emptyRungSrc = `PROGRAM p
VAR_EXTERNAL A : BOOL; B : BOOL; END_VAR
LD
  // a section heading
  RUNG head

  RUNG drive (* B follows A *)
    A ( B )

  RUNG spare
END_LD
END_PROGRAM`

func TestEmptyRungIsACommentRung(t *testing.T) {
	prog := compileST(t, toST(t, emptyRungSrc))
	frame := ir.NewFrame(prog)
	h := newHost()
	h.vals["A"] = ir.BoolVal(true)
	if err := ir.Run(prog, frame, h); err != nil {
		t.Fatal(err)
	}
	if !h.vals["B"].B {
		t.Errorf("the rung between two empty rungs did not run: B=%v", h.vals["B"].B)
	}
	m, err := Graph(emptyRungSrc)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, r := range m.Rungs {
		names = append(names, r.Name)
		if r.Name != "drive" && (len(r.Elements) != 0 || len(r.Coils) != 0) {
			t.Errorf("rung %s: elements %+v coils %+v, want none", r.Name, r.Elements, r.Coils)
		}
	}
	if got := strings.Join(names, " "); got != "head drive spare" {
		t.Errorf("graph rungs = %s, want head drive spare", got)
	}
}

func TestRungWithElementsButNoOutputStillRefused(t *testing.T) {
	src := strings.Replace(emptyRungSrc, "A ( B )", "A", 1)
	if _, err := Transpile(src); err == nil || !strings.Contains(err.Error(), "needs at least one coil") {
		t.Errorf("Transpile = %v, want the no-output refusal", err)
	}
}

// The editor keeps a comment rung: an edit anywhere else in the file leaves
// the empty rungs, their headers and their notes as they were, and the
// comment rung's own header can be edited or the rung deleted like any.
func TestEditorKeepsEmptyRungs(t *testing.T) {
	src := strings.Replace(emptyRungSrc, "VAR_EXTERNAL A : BOOL; B : BOOL; END_VAR", "VAR_EXTERNAL A : BOOL; B : BOOL; C : BOOL; END_VAR", 1)
	src = strings.Replace(src, "  RUNG spare\n", "  RUNG spare (* kept for later *)\n", 1)
	step := func(t *testing.T, s string, op EditOp) string {
		t.Helper()
		edits, err := ApplyEdit(s, op)
		if err != nil {
			t.Fatalf("%s: %v", op.Type, err)
		}
		return applyTextEdits(s, edits)
	}
	empties := func(t *testing.T, s string) map[string]string {
		t.Helper()
		m, err := Graph(s)
		if err != nil {
			t.Fatalf("graph after the edit: %v\n%s", err, s)
		}
		if _, err := Transpile(s); err != nil {
			t.Fatalf("transpile after the edit: %v\n%s", err, s)
		}
		out := map[string]string{}
		for _, r := range m.Rungs {
			if len(r.Elements) == 0 && len(r.Coils) == 0 {
				out[r.Name] = r.Comment
			}
		}
		return out
	}
	elsewhere := []struct {
		op   EditOp
		took string // what the edit wrote, so it is not a no-op
	}{
		{EditOp{Type: "insert", Rung: "drive", Kind: "contact", Ref: "C", Index: 0}, "C A ( B )"},
		{EditOp{Type: "addRung", Name: "more", After: "head"}, "RUNG more"},
		{EditOp{Type: "setRungComment", Rung: "drive", Text: "B follows A and C"}, "(* B follows A and C *)"},
		{EditOp{Type: "renameVar", Name: "A", NewName: "AA"}, "AA ( B )"},
	}
	for _, e := range elsewhere {
		op := e.op
		out := step(t, src, op)
		if !strings.Contains(out, e.took) {
			t.Errorf("%s did not take (no %q):\n%s", op.Type, e.took, out)
		}
		got := empties(t, out)
		if got["head"] != "" || got["spare"] != "kept for later" || len(got) < 2 {
			t.Errorf("%s: the comment rungs are %v, want head and spare (* kept for later *):\n%s", op.Type, got, out)
		}
		if !strings.Contains(out, "  // a section heading\n  RUNG head\n") {
			t.Errorf("%s: the note above the empty rung is gone:\n%s", op.Type, out)
		}
	}
	out := step(t, src, EditOp{Type: "setRungComment", Rung: "spare", Text: "spare, for the second pump"})
	if got := empties(t, out); got["spare"] != "spare, for the second pump" {
		t.Errorf("setRungComment on the comment rung: %v\n%s", got, out)
	}
	out = step(t, src, EditOp{Type: "deleteRung", Rung: "spare"})
	if got := empties(t, out); len(got) != 1 || strings.Contains(out, "spare") {
		t.Errorf("deleteRung on the comment rung: %v\n%s", got, out)
	}
}
