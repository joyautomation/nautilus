package ld

import (
	"strings"
	"testing"
)

func listProg(decl string) string {
	return "PROGRAM p\n" + decl + "LD\n  RUNG one\n    A ( Out )\nEND_LD\nEND_PROGRAM"
}

func varNames(t *testing.T, src string) string {
	t.Helper()
	m, err := Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	var ns []string
	for _, v := range m.Vars {
		ns = append(ns, v.Name+":"+v.Type+":"+v.Init)
	}
	return strings.Join(ns, ",")
}

// A list of names is one declaration for every name: over one line or several,
// with comments between the lines.
func TestVariableListOverSeveralLines(t *testing.T) {
	for _, c := range []struct{ name, decl, want string }{
		{"one line", "VAR_EXTERNAL A, B, C : DINT := 3; END_VAR\n", "A:DINT:3,B:DINT:3,C:DINT:3"},
		{"several lines", "VAR_EXTERNAL\n  A,\n  B,\n  C : DINT;\nEND_VAR\n", "A:DINT:,B:DINT:,C:DINT:"},
		{"comments between", "VAR_EXTERNAL\n  A, (* first *)\n  // second\n  B,\n\n  C : DINT := 7; (* last *)\nEND_VAR\n", "A:DINT:7,B:DINT:7,C:DINT:7"},
		{"mixed", "VAR_EXTERNAL\n  X : BOOL; A,\n  B : DINT;\n  Y : BOOL;\nEND_VAR\n", "X:BOOL:,A:DINT:,B:DINT:,Y:BOOL:"},
		{"a list does not leak into the next section", "VAR_EXTERNAL\n  A,\nEND_VAR\nVAR_EXTERNAL\n  B : DINT;\nEND_VAR\n", "B:DINT:"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := varNames(t, listProg(c.decl)); got != c.want {
				t.Errorf("vars %s, want %s", got, c.want)
			}
		})
	}
}

func TestDeleteOneNameOfAList(t *testing.T) {
	for _, c := range []struct{ name, decl, del, want string }{
		{"first of one line", "VAR_EXTERNAL A, B, C : DINT := 3; (* note *) END_VAR\n", "A", "VAR_EXTERNAL B, C : DINT := 3; (* note *) END_VAR\n"},
		{"middle of one line", "VAR_EXTERNAL A, B, C : DINT := 3; END_VAR\n", "B", "VAR_EXTERNAL A, C : DINT := 3; END_VAR\n"},
		{"last of one line", "VAR_EXTERNAL A, B, C : DINT := 3; END_VAR\n", "C", "VAR_EXTERNAL A, B : DINT := 3; END_VAR\n"},
		{"of two", "VAR_EXTERNAL A, B : DINT; END_VAR\n", "B", "VAR_EXTERNAL A : DINT; END_VAR\n"},
		{"beside another declaration", "VAR_EXTERNAL X : BOOL; A, B : DINT; END_VAR\n", "A", "VAR_EXTERNAL X : BOOL; B : DINT; END_VAR\n"},
		{"first of several lines", "VAR_EXTERNAL\n  A,\n  B,\n  C : DINT;\nEND_VAR\n", "A", "VAR_EXTERNAL\n  B,\n  C : DINT;\nEND_VAR\n"},
		{"middle of several lines", "VAR_EXTERNAL\n  A,\n  B,\n  C : DINT;\nEND_VAR\n", "B", "VAR_EXTERNAL\n  A,\n  C : DINT;\nEND_VAR\n"},
		{"several names on a line of several", "VAR_EXTERNAL\n  A, B,\n  C, D : DINT;\nEND_VAR\n", "B", "VAR_EXTERNAL\n  A,\n  C, D : DINT;\nEND_VAR\n"},
		{"last of the second line", "VAR_EXTERNAL\n  A, B,\n  C, D : DINT;\nEND_VAR\n", "D", "VAR_EXTERNAL\n  A, B,\n  C : DINT;\nEND_VAR\n"},
		{"a single name is as it was", "VAR_EXTERNAL A : BOOL; B : DINT; END_VAR\n", "A", "VAR_EXTERNAL B : DINT; END_VAR\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := listProg(c.decl)
			got := applyStep(t, src, EditOp{Type: "deleteVar", Name: c.del})
			if want := listProg(c.want); got != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// The last name of a list that began on an earlier line cannot go without
// editing the line above it: it is refused by name, and nothing is touched.
func TestDeleteLastNameOfAListOverSeveralLinesIsRefused(t *testing.T) {
	src := listProg("VAR_EXTERNAL\n  A,\n  B,\n  C : DINT;\nEND_VAR\n")
	_, err := ApplyEdit(src, EditOp{Type: "deleteVar", Name: "C"})
	if err == nil || !strings.Contains(err.Error(), "list") {
		t.Fatalf("error %v", err)
	}
}

// Renaming a name in a list renames that name and no other.
func TestRenameOneNameOfAList(t *testing.T) {
	src := listProg("VAR_EXTERNAL A, B, Out : BOOL; END_VAR\n")
	got := applyStep(t, src, EditOp{Type: "renameVar", Name: "B", NewName: "Bb"})
	if want := listProg("VAR_EXTERNAL A, Bb, Out : BOOL; END_VAR\n"); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

// A declaration is read whole, up to its `;`: its colon, its type or a comma
// may stand on another line. A panel deletes it only where that cuts no
// sibling, else refuses with a reason; a rename always works.
func TestCutDeclarationIsReadAndNeverMisEdited(t *testing.T) {
	src := listProg("VAR_EXTERNAL\n  A :\n    DINT := 4;\n  B\n  , Out : BOOL;\nEND_VAR\n")
	if got, want := varNames(t, src), "A:DINT:4,B:BOOL:,Out:BOOL:"; got != want {
		t.Fatalf("vars %s, want %s", got, want)
	}
	for _, name := range []string{"A", "B", "Out"} {
		_, err := ApplyEdit(src, EditOp{Type: "deleteVar", Name: name})
		if err == nil || !strings.Contains(err.Error(), "more than one line") && !strings.Contains(err.Error(), "list") {
			t.Errorf("delete %s: error %v, want a reason", name, err)
		}
	}
	got := applyStep(t, src, EditOp{Type: "renameVar", Name: "A", NewName: "Z"})
	if want := strings.Replace(src, "  A :", "  Z :", 1); !strings.Contains(got, "Z :\n    DINT := 4;") || strings.Contains(got, "A :") {
		t.Errorf("rename: got\n%s\nwant %s", got, want)
	}
}
