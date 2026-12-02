package fbd

import (
	"strings"
	"testing"
)

const literalKeySrc = `PROGRAM Main
VAR_EXTERNAL TempC : REAL; Hot : BOOL; Warm : BOOL; END_VAR
FBD
  hot = GT(TempC, 80.0)
  Hot := hot
  warm = GT(TempC, 40.0)
  Warm := warm
END_FBD
%LAYOUT%END_PROGRAM`

func withLayout(src, entries string) string {
	return strings.Replace(src, "%LAYOUT%", "  (* @layout\n"+entries+"  *)\n", 1)
}

func pinnedAt(t *testing.T, m *Model, id string) [2]int {
	t.Helper()
	n := m.node(t, id)
	if n.X == nil || n.Y == nil {
		return [2]int{-1, -1}
	}
	return [2]int{*n.X, *n.Y}
}

// A literal chip's id is its consumer and pin, so a literal added before it
// leaves its @layout entry on it.
func TestLiteralKeyIsItsConsumer(t *testing.T) {
	src := withLayout(literalKeySrc, "    k:w.warm.1 20,20\n")
	m := mustGraph(t, src)
	if got := pinnedAt(t, m, "k:w.warm.1"); got != [2]int{20, 20} {
		t.Fatalf("k:w.warm.1 at %v, want 20,20", got)
	}
	edited := strings.Replace(src, "  hot = GT(", "  cold = LT(TempC, 5.0)\n  hot = GT(", 1)
	m = mustGraph(t, edited)
	if got := pinnedAt(t, m, "k:w.warm.1"); got != [2]int{20, 20} {
		t.Errorf("after a literal added above it, k:w.warm.1 at %v, want 20,20", got)
	}
	if got := pinnedAt(t, m, "k:w.cold.1"); got != [2]int{-1, -1} {
		t.Errorf("the new literal took a position %v; it has none", got)
	}
}

// A @layout written with the old ordinal keys (k:0, k:1 in source order)
// reads onto the literals they named, and the next edit stores them by
// consumer, so a later insert no longer shifts them.
func TestOrdinalLiteralKeysMigrate(t *testing.T) {
	src := withLayout(literalKeySrc, "    k:0 10,10\n    k:1 20,20\n")
	m := mustGraph(t, src)
	if got := pinnedAt(t, m, "k:w.hot.1"); got != [2]int{10, 10} {
		t.Errorf("k:0 read onto k:w.hot.1 at %v, want 10,10", got)
	}
	if got := pinnedAt(t, m, "k:w.warm.1"); got != [2]int{20, 20} {
		t.Errorf("k:1 read onto k:w.warm.1 at %v, want 20,20", got)
	}
	out := apply(t, src, mustOp(t, src, EditOp{Type: "setLiteral", Node: "k:w.warm.1", Value: "45.0"}))
	if strings.Contains(out, "k:0 ") || strings.Contains(out, "k:1 ") {
		t.Errorf("an edit left the ordinal keys:\n%s", out)
	}
	for _, want := range []string{"k:w.hot.1 10,10", "k:w.warm.1 20,20"} {
		if !strings.Contains(out, want) {
			t.Errorf("an edit did not store %q:\n%s", want, out)
		}
	}
	edited := strings.Replace(out, "  hot = GT(", "  cold = LT(TempC, 5.0)\n  hot = GT(", 1)
	m = mustGraph(t, edited)
	if got := pinnedAt(t, m, "k:w.hot.1"); got != [2]int{10, 10} {
		t.Errorf("after the migrating edit and an insert, k:w.hot.1 at %v, want 10,10", got)
	}
}

// Two literals at one place (two calls of one instance setting one pin)
// keep distinct ids.
func TestLiteralKeySecondAtOnePlace(t *testing.T) {
	m := mustGraph(t, `PROGRAM Main
VAR t : TON; A : BOOL; END_VAR
FBD
  t(IN := A, PT := T#1S)
  t(IN := A, PT := T#2S)
END_FBD
END_PROGRAM`)
	a, b := m.node(t, "k:f.t.PT"), m.node(t, "k:f.t.PT~2")
	if a.Label != "T#1S" || b.Label != "T#2S" {
		t.Errorf("literal ids: %q=%s, %q=%s", a.ID, a.Label, b.ID, b.Label)
	}
}

// The editor's ops carry a literal's entry with its consumer: a renamed
// wire or instance keeps its literals' positions, a deleted statement's
// go with it (a later statement of the same name must not inherit them).
func TestLiteralKeysFollowEditorOps(t *testing.T) {
	src := withLayout(literalKeySrc, "    k:w.hot.1 10,10\n    k:w.warm.1 20,20\n")
	out := apply(t, src, mustOp(t, src, EditOp{Type: "rename", Node: "b:w.hot", NewName: "heat"}))
	if !strings.Contains(out, "k:w.heat.1 10,10") || strings.Contains(out, "k:w.hot.1") {
		t.Errorf("renaming the wire left its literal's entry behind:\n%s", out)
	}
	if got := pinnedAt(t, mustGraph(t, out), "k:w.heat.1"); got != [2]int{10, 10} {
		t.Errorf("after the rename the literal is at %v, want 10,10", got)
	}

	out = apply(t, src, mustOp(t, src, EditOp{Type: "deleteNode", Node: "b:w.hot"}))
	if strings.Contains(out, "k:w.hot.") {
		t.Errorf("deleting the wire kept its literal's entry:\n%s", out)
	}
	if !strings.Contains(out, "k:w.warm.1 20,20") {
		t.Errorf("deleting one wire dropped another's literal:\n%s", out)
	}

	inst := `PROGRAM Main
VAR A : BOOL; Q : BOOL; END_VAR
FBD
  t1 : TON(IN := A, PT := T#5S)
  Q := t1.Q
END_FBD
  (* @layout
    k:f.t1.PT 30,30
  *)
END_PROGRAM`
	out = apply(t, inst, mustOp(t, inst, EditOp{Type: "rename", Node: "f:t1", NewName: "t2"}))
	if !strings.Contains(out, "k:f.t2.PT 30,30") {
		t.Errorf("renaming the instance left its literal's entry behind:\n%s", out)
	}
}
