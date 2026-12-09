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
		{"y : TIME := T#5s - T#5s;", "0"},
		{"y : TIME := T#2147483647ms;", "2147483647"},
		{"y : REAL := 1.2345678 * 1.0;", "1.2345678"},
		{"y : LREAL := 0.1 * 3.0;", "0.30000000000000004"},
		{"y : INT := 16#7FFF;", "32767"},
		{"y : Mode := Run;", "1"},
		{"y : Mode := Mode#Run;", "1"},
	} {
		src := "TYPE Mode : (Idle, Run); END_TYPE\nPROGRAM P\nVAR CONSTANT N : DINT := 4; END_VAR\nVAR " + c.decl + " END_VAR\ny := y;\nEND_PROGRAM\n"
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
		{"y : TIME := T#2147483648ms;", "y: initial value folds to 2147483648 ms, beyond the DINT"},
		{"y : DINT := a[1];", "y: initial value must be a constant"},
		{"y : DINT := s.m;", "y: initial value must be a constant"},
		{"y : TIME := t.ET;", "y: initial value must be a constant"},
		// A literal nautilus refuses is refused, never written (N2).
		{"y : INT := 40000;", "y: initial value 40000 does not fit INT"},
		{"y : INT := 16#FFFF;", "y: initial value 65535 does not fit INT"},
		{"y : SINT := 200;", "y: initial value 200 does not fit SINT"},
		{"y : DINT := 3000000000;", "y: initial value 3000000000 does not fit DINT"},
		{"y : DINT := 16#FFFFFFFF;", "y: initial value 4294967295 does not fit DINT"},
		{"y : Mode := 1;", "y: initial value: cannot initialise a Mode with a INT"},
		// A name is a constant or nothing: a REAL variable named Inf is no
		// infinity (N1).
		{"y : REAL := Inf;", "y: initial value must be a constant"},
		// No value a Logix REAL or LREAL tag starts at (B1).
		{"y : REAL := SQRT(-1.0);", "y: initial value folds to NaN, which a Logix REAL tag does not start at"},
		{"y : REAL := LN(0.0);", "y: initial value folds to -Inf, which a Logix REAL tag does not start at"},
		{"y : LREAL := 1.0E308 * 10.0;", "y: initial value folds to +Inf, which a Logix LREAL tag does not start at"},
		{"y : REAL := 1.0E38 * 100.0;", "y: initial value folds to 1e+40, beyond a REAL"},
		{"y : REAL := REAL#Inf;", "y: initial value folds to +Inf"},
		{"y : REAL := REAL#NaN;", "y: initial value folds to NaN"},
	} {
		src := "TYPE Mode : (Idle, Run); S : STRUCT m : DINT; END_STRUCT; END_TYPE\nPROGRAM P\nVAR x : DINT; a : ARRAY [0..1] OF DINT; s : S; t : TON; Inf : REAL; END_VAR\nVAR\n  " + c.decl + "\nEND_VAR\nx := x;\nEND_PROGRAM\n"
		doc, diags, err := WriteST(src, Options{Controller: "C"})
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written:\n%s", c.decl, doc)
		}
		wantDiag(t, c.decl, diags, 5, c.want)
	}
}

// TestBlockInitFolds (#1816): a FUNCTION_BLOCK's declarations fold the
// way nautilus lowers the block: the controller's instance member and the
// block's local start at the folded value, a library constant included.
// One nautilus refuses refuses the block by line: a non-constant default,
// a VAR_INPUT naming a VAR CONSTANT declared after it (#1820), a REAL no Logix tag holds.
func TestBlockInitFolds(t *testing.T) {
	gvl := "VAR_GLOBAL CONSTANT LC : DINT := 3; END_VAR\n"
	lib := "FUNCTION_BLOCK Blk\nVAR CONSTANT K : DINT := 3; END_VAR\nVAR_INPUT p : DINT := LC * 2; pk : DINT := K * 2; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nVAR x : DINT := K * 3; END_VAR\nQ := p > x;\nEND_FUNCTION_BLOCK\n"
	doc, diags, err := WriteST("PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{gvl, lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	// The emitted parameter order is the slot order (inputs, outputs, then
	// locals), not source order: K's block-constant position moved nothing.
	if !regexp.MustCompile(`(?s)Name="p".*Name="pk".*Name="Q".*Name="K".*Name="x"`).Match(doc) {
		t.Errorf("parameter/local order changed:\n%s", doc)
	}
	for what, re := range map[string]string{
		"parameter p's default":                   `(?s)<Parameter Name="p".*?DefaultData Format="Decorated">\s*<DataValue [^>]*Value="6"`,
		"instance b's p":                          `(?s)<Tag Name="b".*?<DataValueMember Name="p" [^>]*Value="6"`,
		"parameter pk's default (block constant)": `(?s)<Parameter Name="pk".*?DefaultData Format="Decorated">\s*<DataValue [^>]*Value="6"`,
		"local x": `(?s)<LocalTag Name="x".*?DefaultData Format="Decorated">\s*<DataValue [^>]*Value="9"`,
	} {
		if !regexp.MustCompile(re).Match(doc) {
			t.Errorf("%s is not the folded value:\n%s", what, doc)
		}
	}

	for _, c := range []struct{ decls, want string }{
		{"VAR_INPUT j : DINT; k : DINT := j + 1; END_VAR", "block Blk: k: initial value must be a constant"},
		{"VAR_INPUT p2 : DINT := K * 2; END_VAR VAR CONSTANT K : DINT := 3; END_VAR", `block Blk: p2: initial value: undeclared identifier "K"`},
		{"VAR lr : REAL := LN(0.0); END_VAR", "block Blk: lr: initial value folds to -Inf"},
	} {
		bad := "FUNCTION_BLOCK Blk\n" + c.decls + "\nVAR_OUTPUT Q : BOOL; END_VAR\nQ := TRUE;\nEND_FUNCTION_BLOCK\n"
		doc, diags, err := WriteST("PROGRAM Main\nVAR b : Blk; END_VAR\nb();\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{bad}})
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written:\n%s", c.decls, doc)
		}
		wantDiag(t, c.decls, diags, 2, c.want)
	}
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

// TestSTInitNautilusRefuses (#1816): an initializer nautilus refuses
// for where it is declared or what it names is refused the same way: a
// tag's VAR_EXTERNAL initial value; a library constant the program
// declares again (lowered together, the name is declared twice).
func TestSTInitNautilusRefuses(t *testing.T) {
	_, diags, _ := WriteST("PROGRAM P\nVAR_EXTERNAL y : DINT := 2 + 3; END_VAR\ny := y;\nEND_PROGRAM\n", Options{Controller: "C"})
	wantDiag(t, "VAR_EXTERNAL", diags, 2, "y: initial value: VAR_EXTERNAL y: an initial value is not applied to a tag")
	gvl := "VAR_GLOBAL CONSTANT G : DINT := 42; END_VAR\n"
	_, diags, _ = WriteST("VAR_GLOBAL CONSTANT G : DINT := 1; END_VAR\nPROGRAM P\nVAR y : DINT := G; END_VAR\ny := y;\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{gvl}})
	wantDiag(t, "G twice", diags, 3, `y: initial value: duplicate constant "G"`)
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

// TestLiteralRange (#1816 B1): a literal the writer reads as text (an FBD
// declaration) is refused when no Logix tag of its type holds it: an
// integer past SINT/INT/DINT, a REAL past float32, never written.
func TestLiteralRange(t *testing.T) {
	opts := Options{Controller: "C", Program: "P", Routine: "Main"}
	for _, decl := range []string{"y : INT := 40000;", "y : SINT := -129;", "y : DINT := 3000000000;", "y : REAL := 1.0E40;"} {
		doc, diags, err := WriteRoutine("P.fbd", "PROGRAM P\nVAR_EXTERNAL Go : BOOL; END_VAR\nVAR "+decl+" z : REAL; END_VAR\nFBD\n  z := y\nEND_FBD\nEND_PROGRAM\n", opts)
		if err != nil {
			t.Fatal(err)
		}
		if doc != nil {
			t.Errorf("%s: written", decl)
		}
		wantDiag(t, decl, diags, 3, "y: initial value")
	}
	for typ, want := range map[string]bool{"SINT 127": true, "SINT 128": false, "INT -32768": true, "DINT 2147483647": true, "REAL 3.4e38": true, "LREAL 1e300": true, "REAL NaN": false, "LREAL Inf": false} {
		f := strings.Fields(typ)
		if _, ok := literal(f[0], f[1]); ok != want {
			t.Errorf("literal(%s) ok = %v, want %v", typ, ok, want)
		}
	}
}
