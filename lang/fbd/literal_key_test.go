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

const litOpsSrc = `PROGRAM Main
VAR_EXTERNAL TempC : REAL; A : BOOL; Q : BOOL; Hot : BOOL; R : BOOL; END_VAR
FBD
  X = OR(A, FALSE, TRUE)
  Q := X
  Y = GT(TempC, 80.0)
  R := Y
  Hot := GT(TempC, 90.0)
  t1 : TON(IN := A, PT := T#5S)
END_FBD
%LAYOUT%END_PROGRAM`

// Every op that removes or replaces an argument carries its literals'
// entries: a removed argument's go, a later one's move down with it, and
// none is left for a literal put there later to inherit (a placed literal
// is a Logix IRef, an unplaced one a stored setting).
func TestLiteralKeysFollowArgumentOps(t *testing.T) {
	src := withLayout(litOpsSrc, "    k:w.X.1 10,10\n    k:w.Y.1 20,20\n    k:c.Hot.1 30,30\n    k:f.t1.PT 40,40\n")
	for _, c := range []struct {
		name     string
		op       EditOp
		want     []string // entries the edit leaves
		gone     []string // ids it must drop
		pinnedAt map[string][2]int
	}{
		{"n-ary argument removed: the later ones move down", EditOp{Type: "disconnect", To: "b:w.X", ToPin: "IN1"},
			[]string{"k:w.X.0 10,10"}, []string{"k:w.X.1"}, map[string][2]int{"k:w.X.0": {10, 10}}},
		{"fixed-arity argument replaced by _", EditOp{Type: "disconnect", To: "b:w.Y", ToPin: "IN2"},
			nil, []string{"k:w.Y.1"}, nil},
		{"instance pin disconnected", EditOp{Type: "disconnect", To: "f:t1", ToPin: "PT"},
			nil, []string{"k:f.t1.PT"}, nil},
		{"coil disconnected", EditOp{Type: "disconnect", To: "c:Hot"},
			nil, []string{"k:c.Hot.1"}, nil},
		{"literal rewired to a variable", EditOp{Type: "rewire", To: "b:w.Y", ToPin: "IN2", Source: "v:TempC"},
			nil, []string{"k:w.Y.1"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := apply(t, src, mustOp(t, src, c.op))
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("no entry %q:\n%s", w, out)
				}
			}
			for _, g := range c.gone {
				if strings.Contains(out, g+" ") {
					t.Errorf("entry %q left behind:\n%s", g, out)
				}
			}
			m := mustGraph(t, out)
			for id, at := range c.pinnedAt {
				if got := pinnedAt(t, m, id); got != at {
					t.Errorf("%s at %v, want %v", id, got, at)
				}
			}
		})
	}
}

// A layout with an ordinal key and the new key for the same literal: the
// new key wins (the ordinal is older). An op that writes the layout block
// itself (a delete) stores only new keys.
func TestOrdinalLiteralKeysMigrateThroughLayoutOps(t *testing.T) {
	src := withLayout(literalKeySrc, "    k:0 10,10\n    k:w.hot.1 50,50\n    k:1 20,20\n")
	if got := pinnedAt(t, mustGraph(t, src), "k:w.hot.1"); got != [2]int{50, 50} {
		t.Errorf("k:w.hot.1 at %v, want its own 50,50 over the ordinal's", got)
	}
	out := apply(t, src, mustOp(t, src, EditOp{Type: "deleteNode", Node: "b:w.hot"}))
	if strings.Contains(out, "k:0 ") || strings.Contains(out, "k:1 ") || strings.Contains(out, "k:w.hot.") {
		t.Errorf("the delete left ordinal or deleted keys:\n%s", out)
	}
	if !strings.Contains(out, "k:w.warm.1 20,20") {
		t.Errorf("the delete did not store the surviving literal by consumer:\n%s", out)
	}
}
