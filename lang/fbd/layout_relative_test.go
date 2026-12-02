package fbd

import (
	"strings"
	"testing"
)

// A `(* @layout relative` block: the model says so, a drag keeps the
// mode, and an entry naming no node (a position a writer reads for an
// inline negation or a connector) survives every layout write.
func TestRelativeLayoutBlock(t *testing.T) {
	src := strings.Replace(editSrc, "END_FBD", "END_FBD\n  (* @layout relative\n    c:Run 320,64\n    b:w.NOT_7 40,12\n  *)", 1)
	m := mustGraph(t, src)
	if !m.LayoutRelative {
		t.Fatalf("the model does not say the layout is relative")
	}
	if run := m.node(t, "c:Run"); run.X == nil || *run.X != 320 || *run.Y != 64 {
		t.Errorf("c:Run position = %s", mustJSON(run))
	}
	x, y := 10, 20
	out := apply(t, src, mustOp(t, src, EditOp{Type: "setLayout", Node: "f:t1", X: &x, Y: &y}))
	if !strings.Contains(out, "(* @layout relative\n") {
		t.Errorf("a drag dropped the relative mode:\n%s", out)
	}
	for _, want := range []string{"f:t1 10,20", "c:Run 320,64", "b:w.NOT_7 40,12"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q after the drag:\n%s", want, out)
		}
	}
	if !mustGraph(t, out).LayoutRelative {
		t.Errorf("the rewritten block is not relative")
	}
	// Auto layout (clear everything) keeps the mode: the block stays,
	// empty, so the next drag is still stored per network.
	cleared := apply(t, out, mustOp(t, out, EditOp{Type: "clearLayout"}))
	if !strings.Contains(cleared, "(* @layout relative\n  *)") || strings.Contains(cleared, "c:Run 320") {
		t.Errorf("clearing all should leave an empty relative block:\n%s", cleared)
	}
	if !mustGraph(t, cleared).LayoutRelative {
		t.Errorf("the cleared block is not relative")
	}
	// A plain block stays plain.
	plain := apply(t, editSrc, mustOp(t, editSrc, EditOp{Type: "setLayout", Node: "f:t1", X: &x, Y: &y}))
	if strings.Contains(plain, "relative") || mustGraph(t, plain).LayoutRelative {
		t.Errorf("a plain layout became relative:\n%s", plain)
	}
	if _, err := Compile(out); err != nil {
		t.Errorf("the block broke compilation: %v", err)
	}
}
