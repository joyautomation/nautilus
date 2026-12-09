package writer

import (
	"regexp"
	"strings"
	"testing"
)

// tagValue is the Decorated value the document gives tag name, or "".
func tagValue(doc []byte, name string) string {
	re := regexp.MustCompile(`(?s)<Tag Name="` + regexp.QuoteMeta(name) + `"[^>]*>.*?<DataValue [^>]*Value="([^"]*)"`)
	m := re.FindSubmatch(doc)
	if m == nil {
		return ""
	}
	return string(m[1])
}

// TestSTInitFolds (#1816): an ST declaration whose initial value is an
// expression starts the tag at the value nautilus folds it to, never at
// 0: arithmetic, a conversion, a negation, NOT, a named constant, a TIME
// sum (as DINT milliseconds). A literal stays as written.
func TestSTInitFolds(t *testing.T) {
	for _, c := range []struct{ decl, want string }{
		{"y : DINT := 2 + 3;", "5"},
		{"y : DINT := TIME_TO_DINT(T#5s);", "5000"},
		{"y : DINT := -(2 + 3);", "-5"},
		{"y : DINT := N * 2;", "8"},
		{"y : DINT := 7;", "7"},
		{"y : DINT := -7;", "-7"},
		{"y : BOOL := NOT TRUE;", "0"},
		{"y : BOOL := NOT FALSE;", "1"},
		{"y : REAL := 1.5 * 2;", "3.0"},
		{"y : TIME := T#1s + T#500ms;", "1500"},
	} {
		src := "PROGRAM P\nVAR CONSTANT N : DINT := 4; END_VAR\nVAR " + c.decl + " END_VAR\ny := y;\nEND_PROGRAM\n"
		doc, diags, err := WriteST(src, Options{Controller: "C"})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: %v %v", c.decl, err, diags)
			continue
		}
		if got := tagValue(doc, "y"); got != c.want {
			t.Errorf("%s: tag y starts at %q, want %q", c.decl, got, c.want)
		}
	}
}

// TestSTInitRefusedByLine (#1816): an initializer that folds to no value
// the tag can start at is refused at its line, never written as 0: one
// that reads a variable, one past its type, a negative TIME.
func TestSTInitRefusedByLine(t *testing.T) {
	for _, c := range []struct{ decl, want string }{
		{"y : DINT := x + 1;", "y: initial value must be a constant"},
		{"y : INT := 30000 + 30000;", "y: initial value: cannot assign 60000 to INT"},
		{"y : TIME := T#1s - T#5s;", "y: initial value folds to -4000 ms, a negative TIME"},
		{"y : TIME := TO_TIME(-5000);", "y: initial value folds to -5000 ms, a negative TIME"},
		{"y : TIME := T#20d + T#20d;", "y: initial value folds to 3456000000 ms, beyond the DINT"},
	} {
		src := "PROGRAM P\nVAR x : DINT; END_VAR\nVAR\n  " + c.decl + "\nEND_VAR\nx := x;\nEND_PROGRAM\n"
		doc, diags, err := WriteST(src, Options{Controller: "C"})
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written:\n%s", c.decl, doc)
		}
		wantDiag(t, c.decl, diags, 4, c.want)
	}
}

// TestBlockInitFolds (#1816): a FUNCTION_BLOCK's declarations fold the
// same way, with the block's own constants: a parameter's default is the
// folded value, and one that does not fold refuses the block by line.
func TestBlockInitFolds(t *testing.T) {
	lib := "FUNCTION_BLOCK Blk\nVAR CONSTANT K : DINT := 3; END_VAR\nVAR_INPUT p : DINT := K * 2; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nVAR x : DINT := K * 3; END_VAR\nQ := p > x;\nEND_FUNCTION_BLOCK\n"
	doc, diags, err := WriteST("PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !regexp.MustCompile(`(?s)<Parameter Name="p".*?DefaultData Format="Decorated">\s*<DataValue [^>]*Value="6"`).Match(doc) {
		t.Errorf("parameter p's default is not 6:\n%s", doc)
	}
	// What the controller starts at: the instance's member and the
	// block's local.
	if !regexp.MustCompile(`(?s)<Tag Name="b".*?<DataValueMember Name="p" [^>]*Value="6"`).Match(doc) {
		t.Errorf("instance b's p does not start at 6:\n%s", doc)
	}
	if !regexp.MustCompile(`(?s)<LocalTag Name="x".*?DefaultData Format="Decorated">\s*<DataValue [^>]*Value="9"`).Match(doc) {
		t.Errorf("local x does not start at 9:\n%s", doc)
	}

	bad := "FUNCTION_BLOCK Blk\nVAR_INPUT j : DINT; k : DINT := j + 1; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nQ := p > 5;\nEND_FUNCTION_BLOCK\n"
	doc, diags, err = WriteST("PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{bad}})
	if err != nil {
		t.Fatal(err)
	}
	if doc != nil {
		t.Errorf("written:\n%s", doc)
	}
	wantDiag(t, "block k := j + 1", diags, 2, "block Blk: k: initial value must be a constant")
}

// TestSTInitLibConstant (#1816): a constant a library (a GVL) declares
// folds in a program's initializer, as nautilus composes the sources; an
// enumeration's member stays the member.
func TestSTInitLibConstant(t *testing.T) {
	gvl := "TYPE Color : (Red, Green); END_TYPE\nVAR_GLOBAL CONSTANT G : DINT := 5; END_VAR\n"
	doc, diags, err := WriteST("PROGRAM Main\nVAR y : DINT := G * 2; c : Color := Green; END_VAR\ny := G;\nc := c;\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{gvl}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if got := tagValue(doc, "y"); got != "10" {
		t.Errorf("y starts at %q, want 10", got)
	}
	if got := tagValue(doc, "c"); got != "1" {
		t.Errorf("c starts at %q, want 1 (Green)", got)
	}
}

func wantDiag(t *testing.T, what string, diags []Diag, line int, want string) {
	t.Helper()
	for _, d := range diags {
		if d.Line == line && strings.Contains(d.Message, want) {
			return
		}
	}
	t.Errorf("%s: no diagnostic %q at line %d in %v", what, want, line, diags)
}
