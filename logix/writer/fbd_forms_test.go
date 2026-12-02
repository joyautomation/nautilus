package writer_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
)

// applyEdits applies an edit op's text edits, bottom-up.
func applyEdits(t *testing.T, src string, edits []fbd.TextEdit) string {
	t.Helper()
	lines := strings.Split(src, "\n")
	sorted := append([]fbd.TextEdit(nil), edits...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Line != sorted[j].Line {
			return sorted[i].Line > sorted[j].Line
		}
		return sorted[i].Col > sorted[j].Col
	})
	for _, e := range sorted {
		endIdx := e.EndLine - 1
		tail := ""
		if endIdx < len(lines) {
			tail = lines[endIdx][e.EndCol-1:]
		}
		head := lines[e.Line-1][:e.Col-1]
		repl := strings.Split(head+e.NewText+tail, "\n")
		rest := []string{}
		if endIdx+1 < len(lines) {
			rest = append(rest, lines[endIdx+1:]...)
		}
		lines = append(append(lines[:e.Line-1:e.Line-1], repl...), rest...)
	}
	return strings.Join(lines, "\n")
}

func editFBD(t *testing.T, src string, op fbd.EditOp) string {
	t.Helper()
	edits, err := fbd.ApplyEdit(src, op)
	if err != nil {
		t.Fatalf("%+v: %v", op, err)
	}
	return applyEdits(t, src, edits)
}

// No drawing gesture changes what a routine does: dragging any element,
// one at a time or all at once, unpinning one, or auto layout of the whole
// diagram leaves every literal's form (IRef, or stored setting) as it was.
// The form is the (* @literal-refs *) list, not a position.
func TestFBDNoLayoutOpChangesALiteralsForm(t *testing.T) {
	src, opts := importedLineLogic(t)
	base, ok := writeLiteralForms(t, src, opts)
	if !ok {
		t.Fatal("the imported routine does not write")
	}
	if base["band_02.in1"] != "data 0" || base["eq_01.sourceb"] != "iref 3.0" {
		t.Fatalf("fixture changed: BAND_02.In1 %q, EQ_01.SourceB %q", base["band_02.in1"], base["eq_01.sourceb"])
	}
	m, err := fbd.Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	var all []fbd.LayoutOpEntry
	ops := []fbd.EditOp{{Type: "clearLayout"}}
	for _, n := range m.Nodes {
		if n.Kind == "comment" || n.Ghost {
			continue
		}
		x, y := 700, 900
		if n.X != nil {
			x, y = *n.X+7, *n.Y+7
		}
		xx, yy := x, y
		ops = append(ops, fbd.EditOp{Type: "setLayout", Node: n.ID, X: &xx, Y: &yy}, fbd.EditOp{Type: "clearLayout", Node: n.ID})
		all = append(all, fbd.LayoutOpEntry{Node: n.ID, X: x, Y: y})
	}
	ops = append(ops, fbd.EditOp{Type: "setLayout", Entries: all})
	for _, op := range ops {
		out := editFBD(t, src, op)
		got, ok := writeLiteralForms(t, out, opts)
		if !ok {
			t.Fatalf("%s %s: no longer writes", op.Type, op.Node)
		}
		for k, w := range base {
			if got[k] != w {
				t.Errorf("%s %s: %s was %q, now %q", op.Type, op.Node, k, w, got[k])
			}
		}
	}
	t.Logf("%d layout ops", len(ops))
}

// Changing a literal's form is its own edit: literalRef on/off.
func TestFBDLiteralRefOpChangesTheForm(t *testing.T) {
	src, opts := importedLineLogic(t)
	m, err := fbd.Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	var band string // the literal into BAND_02, a stored setting
	for _, e := range m.Edges {
		if e.To == "b:w.BAND_02" && strings.HasPrefix(e.From, "k:") {
			band = e.From
		}
	}
	if band == "" || m.LiteralRefs[band] {
		t.Fatalf("no stored literal into BAND_02 (%q)", band)
	}
	on := editFBD(t, src, fbd.EditOp{Type: "literalRef", Node: band, Value: "on"})
	if got, _ := writeLiteralForms(t, on, opts); got["band_02.in1"] != "iref 0" {
		t.Errorf("literalRef on: BAND_02.In1 %q, want the literal IRef", got["band_02.in1"])
	}
	off := editFBD(t, on, fbd.EditOp{Type: "literalRef", Node: band, Value: "off"})
	if got, _ := writeLiteralForms(t, off, opts); got["band_02.in1"] != "data 0" {
		t.Errorf("literalRef off: BAND_02.In1 %q, want the stored setting", got["band_02.in1"])
	}
}

// legacy is an imported routine as the import wrote it before the
// literal-refs list existed: the same file without the list.
func legacy(t *testing.T, src string) string {
	t.Helper()
	i := strings.Index(src, "  (* @literal-refs")
	if i < 0 {
		t.Fatal("the import wrote no literal-refs list")
	}
	j := strings.Index(src[i:], "*)\n")
	return src[:i] + src[i+j+3:]
}

// A routine imported before the list reads its placed literals as its
// IRefs (they were), and its first edit, whatever it is, writes the list
// from them: after that a drag or an auto layout changes nothing. Once:
// the next edit finds the list and leaves it.
func TestFBDLegacyImportGetsItsListOnTheFirstEdit(t *testing.T) {
	src, opts := importedLineLogic(t)
	base, _ := writeLiteralForms(t, src, opts)
	old := legacy(t, src)
	if got, ok := writeLiteralForms(t, old, opts); !ok || got["eq_01.sourceb"] != base["eq_01.sourceb"] || got["band_02.in1"] != base["band_02.in1"] {
		t.Fatalf("legacy read: EQ_01.SourceB %q BAND_02.In1 %q, want %q %q", got["eq_01.sourceb"], got["band_02.in1"], base["eq_01.sourceb"], base["band_02.in1"])
	}
	m, err := fbd.Graph(old)
	if err != nil {
		t.Fatal(err)
	}
	var stored string // BAND_02's stored literal, unplaced
	for _, e := range m.Edges {
		if e.To == "b:w.BAND_02" && strings.HasPrefix(e.From, "k:") {
			stored = e.From
		}
	}
	x, y := 400, 400
	dragged := editFBD(t, old, fbd.EditOp{Type: "setLayout", Node: stored, X: &x, Y: &y})
	if !strings.Contains(dragged, "@literal-refs") {
		t.Fatalf("the first edit wrote no list:\n%s", dragged)
	}
	for _, step := range []struct {
		name string
		src  string
	}{
		{"after the migrating drag", dragged},
		{"then auto layout", editFBD(t, dragged, fbd.EditOp{Type: "clearLayout"})},
	} {
		got, ok := writeLiteralForms(t, step.src, opts)
		if !ok {
			t.Fatalf("%s: no longer writes", step.name)
		}
		for k, w := range base {
			if got[k] != w {
				t.Errorf("%s: %s was %q, now %q", step.name, k, w, got[k])
			}
		}
	}
	again := editFBD(t, dragged, fbd.EditOp{Type: "setLayout", Node: stored, X: &y, Y: &x})
	if strings.Count(again, "@literal-refs") != 1 {
		t.Errorf("the migration ran again:\n%s", again)
	}
}

// A rename in the migrating edit carries the inferred list along.
func TestFBDLegacyImportRenameKeepsItsIRefs(t *testing.T) {
	src, opts := importedLineLogic(t)
	base, _ := writeLiteralForms(t, src, opts)
	out := editFBD(t, legacy(t, src), fbd.EditOp{Type: "rename", Node: "b:w.EQ_01", NewName: "EQ_09"})
	got, ok := writeLiteralForms(t, out, opts)
	if !ok || got["eq_09.sourceb"] != base["eq_01.sourceb"] {
		t.Errorf("renamed EQ_09.SourceB %q, want %q (the IRef it was)\n%s", got["eq_09.sourceb"], base["eq_01.sourceb"], out)
	}
}

// A diagram drawn in nautilus (a layout that is not relative) has no
// legacy: a placed literal is a stored setting like any other.
func TestFBDNativeDiagramPlacedLiteralIsStored(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL L : REAL; Q : BOOL; END_VAR\nFBD\n  Q := GT(L, 80.0)\nEND_FBD\n  (* @layout\n    k:c.Q.1 10,10\n  *)\nEND_PROGRAM"
	f, diags := writeFBD(t, src)
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	if tg := progTag(f, "GT_01"); tg == nil || member(tg, "SourceB") != "80" {
		t.Errorf("GT_01: %+v, want SourceB 80 stored", tg)
	}
}
