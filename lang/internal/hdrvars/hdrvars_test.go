package hdrvars

import (
	"strings"
	"testing"
)

func names(ds []Decl) string {
	var s []string
	for _, d := range ds {
		s = append(s, d.Section+":"+d.Name+":"+d.Type)
	}
	return strings.Join(s, ",")
}

func TestScanCompactForms(t *testing.T) {
	cases := []struct{ src, want string }{
		{"PROGRAM P\nVAR A : BOOL; B : BOOL; END_VAR\n", "VAR:A:BOOL,VAR:B:BOOL"},
		{"VAR\n  A : BOOL; B : INT := 3;\n  C : REAL;\nEND_VAR", "VAR:A:BOOL,VAR:B:INT,VAR:C:REAL"},
		{"VAR_EXTERNAL X : BOOL; END_VAR VAR Y : INT; END_VAR", "VAR_EXTERNAL:X:BOOL,VAR:Y:INT"},
		{"VAR_IN_OUT\nZ : INT;\nEND_VAR", "VAR_IN_OUT:Z:INT"},
		{"VAR RETAIN\n  Q : DINT;\nEND_VAR", "VAR:Q:DINT"},
		{"VAR\n  (* A : BOOL; *) B : BOOL; // C : BOOL;\nEND_VAR", "VAR:B:BOOL"},
		{"VAR\n  S : STRING := 'a;b'; T : BOOL;\nEND_VAR", "VAR:S:STRING,VAR:T:BOOL"},
		{"(* VAR X : BOOL; END_VAR *)\nVAR\nY : BOOL;\nEND_VAR", "VAR:Y:BOOL"},
		{"/* VAR X : BOOL; END_VAR */\nVAR\n  /* A : BOOL; */ Y : BOOL;\nEND_VAR", "VAR:Y:BOOL"},
		{"VAR\n  Arr : ARRAY[1..3] OF INT := [1,2,3];\nEND_VAR", "VAR:Arr:ARRAY[1..3] OF INT"},
		// One declaration naming several variables: one each, same type.
		{"VAR A, B : BOOL; C : INT; END_VAR", "VAR:A:BOOL,VAR:B:BOOL,VAR:C:INT"},
		{"VAR_INPUT\n  X ,Y,Z : ARRAY[0..1] OF INT := [1,2];\nEND_VAR", "VAR_INPUT:X:ARRAY[0..1] OF INT,VAR_INPUT:Y:ARRAY[0..1] OF INT,VAR_INPUT:Z:ARRAY[0..1] OF INT"},
		{"VAR A, 1B : BOOL; C : INT; END_VAR", "VAR:C:INT"},
		// ... or over several lines, with comments and blank lines between.
		{"VAR\n  A,\n  B,\n  C : DINT;\nEND_VAR", "VAR:A:DINT,VAR:B:DINT,VAR:C:DINT"},
		{"VAR\n  A, (* a *)\n  // b\n\n  B, C : DINT := 2; D : INT;\nEND_VAR", "VAR:A:DINT,VAR:B:DINT,VAR:C:DINT,VAR:D:INT"},
		{"VAR\n  A,\nEND_VAR\nVAR\n  B : INT;\nEND_VAR", "VAR:B:INT"},
		// ... or with the colon, the type or a comma on another line.
		{"VAR\n  A :\n  DINT;\nEND_VAR", "VAR:A:DINT"},
		{"VAR\n  A\n  : DINT;\nEND_VAR", "VAR:A:DINT"},
		{"VAR\n  A\n  , B : DINT;\nEND_VAR", "VAR:A:DINT,VAR:B:DINT"},
		{"VAR\n  A,\n  B\n  : ARRAY[0..1]\n    OF INT := [1,\n 2];\n  C : INT;\nEND_VAR", "VAR:A:ARRAY[0..1] OF INT,VAR:B:ARRAY[0..1] OF INT,VAR:C:INT"},
		{"VAR A :\n DINT; B : INT; END_VAR", "VAR:A:DINT,VAR:B:INT"},
		{"VAR\n  A : DINT\n", ""}, // no `;` and no END_VAR: no declaration
		// A section with no END_VAR (a header being typed) still gives what it has.
		{"VAR\n  A : INT;\n", "VAR:A:INT"},
		// A missing `;`, as lang/st reads it: the next declaration, or END_VAR, ends one.
		{"VAR\nA : INT\nB : INT;\nEND_VAR", "VAR:A:INT,VAR:B:INT"},
		{"VAR\nA : INT;\nB : INT\nEND_VAR", "VAR:A:INT,VAR:B:INT"},
		{"VAR\nA : INT := 1\nB, C : REAL\nD : ARRAY[0..1]\n OF INT\nEND_VAR", "VAR:A:INT,VAR:B:REAL,VAR:C:REAL,VAR:D:ARRAY[0..1] OF INT"},
		// END_VAR in a string is text.
		{"VAR\nA : STRING := 'x END_VAR';\nB : INT;\nEND_VAR", "VAR:A:STRING,VAR:B:INT"},
		{"VAR\nA : STRING := 'it$'s; END_VAR';\nB : INT;\nEND_VAR", "VAR:A:STRING,VAR:B:INT"},
	}
	for _, c := range cases {
		if got := names(Scan(c.src)); got != c.want {
			t.Errorf("Scan(%q) = %s, want %s", c.src, got, c.want)
		}
	}
	if l := Scan("VAR\n  P, Q : INT := 4;\nEND_VAR"); len(l) != 2 || l[0].Init != "4" || l[1].Init != "4" || l[1].Line != 2 {
		t.Errorf("P, Q = %+v", l)
	}
	if l := Scan("VAR\n  P,\n  Q,\n  R : INT;\nEND_VAR"); len(l) != 3 || l[0].Line != 2 || l[1].Line != 3 || l[2].Line != 4 {
		t.Errorf("P, Q, R = %+v", l)
	}
	// Line is the line of the name, however the declaration is cut.
	if l := Scan("VAR\n  A\n  , B :\n  DINT;\n  C\n  : INT;\nEND_VAR"); len(l) != 3 || l[0].Line != 2 || l[1].Line != 3 || l[2].Line != 5 {
		t.Errorf("lines of a cut declaration = %+v", l)
	}
	if l := Scan("VAR\n  A :\n  ARRAY[0..1]\n   OF INT := [1,\n 2];\nEND_VAR"); len(l) != 1 || l[0].Type != "ARRAY[0..1] OF INT" || l[0].Init != "[1, 2]" || l[0].Line != 2 {
		t.Errorf("a type over lines = %+v", l)
	}
	ds := Scan("PROGRAM P\nVAR A : BOOL; B : INT := 2; END_VAR\n")
	if ds[1].Line != 2 || ds[1].Init != "2" {
		t.Errorf("B = %+v", ds[1])
	}
}

func TestDeleteSpan(t *testing.T) {
	cases := []struct {
		line, name, want string // want = line after removal ("" + whole)
		whole            bool
	}{
		{"  A : BOOL;", "A", "", true},
		{"  A : BOOL; B : INT;", "A", "  B : INT;", false},
		{"  A : BOOL; B : INT;", "b", "  A : BOOL;", false},
		{"VAR A : BOOL; B : BOOL; END_VAR", "A", "VAR B : BOOL; END_VAR", false},
		{"VAR A : BOOL; END_VAR", "A", "VAR END_VAR", false},
		{"  A : BOOL; (* note *)", "A", "", true},
	}
	for _, c := range cases {
		col, end, whole, ok := DeleteSpan(c.line, c.name)
		if !ok {
			t.Errorf("%q: %s not found", c.line, c.name)
			continue
		}
		if whole != c.whole {
			t.Errorf("%q: whole=%v", c.line, whole)
			continue
		}
		if whole {
			continue
		}
		if got := c.line[:col-1] + c.line[end-1:]; got != c.want {
			t.Errorf("%q delete %s = %q, want %q", c.line, c.name, got, c.want)
		}
	}
	if _, _, _, ok := DeleteSpan("  A : BOOL;", "Z"); ok {
		t.Error("found a missing name")
	}
}

func TestScanConstantSection(t *testing.T) {
	ds := Scan("PROGRAM P\nVAR CONSTANT\n  tMax : TIME := T#60S;\nEND_VAR\nVAR x : BOOL; END_VAR\nVAR_EXTERNAL CONSTANT k : INT; END_VAR\n")
	if len(ds) != 3 {
		t.Fatalf("Scan = %+v", ds)
	}
	if !ds[0].Constant || ds[0].Section != "VAR" || ds[0].Init != "T#60S" {
		t.Errorf("tMax = %+v", ds[0])
	}
	if ds[1].Constant {
		t.Errorf("x is not a constant: %+v", ds[1])
	}
	if !ds[2].Constant || ds[2].Section != "VAR_EXTERNAL" {
		t.Errorf("k = %+v", ds[2])
	}
}

// An IEC string escape, $', does not end the literal: the declaration
// after it is still read, and its initializer kept whole (#1842).
func TestScanStringEscape(t *testing.T) {
	got := Scan("VAR\n  a : STRING := 'it$'s; ok'; (* $' *)\n  b : INT;\nEND_VAR\n")
	if len(got) != 2 || got[0].Init != "'it$'s; ok'" || got[1].Name != "b" {
		t.Fatalf("Scan = %+v", got)
	}
}

// A panel deletes a declaration it can cut on its own line, or refuses with
// a reason; it never edits a sibling's text.
func TestDeleteSpanInRefusesACutDeclaration(t *testing.T) {
	cases := []struct {
		src, name string
		want      string // the text after the delete, "" when it refuses
	}{
		{"VAR\n  A,\n  B : DINT;\nEND_VAR", "A", "VAR\n  B : DINT;\nEND_VAR"},
		{"VAR\n  A :\n  DINT;\n  B : INT;\nEND_VAR", "A", ""},
		{"VAR\n  A :\n  DINT;\n  B : INT;\nEND_VAR", "B", "VAR\n  A :\n  DINT;\nEND_VAR"},
		{"VAR\n  A\n  : DINT;\nEND_VAR", "A", ""},
		{"VAR\n  A\n  , B : DINT;\nEND_VAR", "A", ""},
		{"VAR\n  A\n  , B : DINT;\nEND_VAR", "B", ""},
		{"VAR_EXTERNAL A, Out : BOOL; END_VAR", "A", "VAR_EXTERNAL Out : BOOL; END_VAR"},
		{"VAR_EXTERNAL A, Out : BOOL; END_VAR", "Out", "VAR_EXTERNAL A : BOOL; END_VAR"},
		{"VAR\n  A :\n  DINT; B : INT;\nEND_VAR", "B", "VAR\n  A :\n  DINT;\nEND_VAR"},
	}
	for _, c := range cases {
		lines := strings.Split(c.src, "\n")
		var line int
		for _, d := range Scan(c.src) {
			if d.Name == c.name {
				line = d.Line
			}
		}
		if line == 0 {
			t.Errorf("%q: %s not scanned", c.src, c.name)
			continue
		}
		col, end, whole, ok, why := DeleteSpanIn(lines, line, c.name)
		if !ok {
			if c.want != "" || why == "" {
				t.Errorf("%q delete %s: refused (%q), want %q", c.src, c.name, why, c.want)
			}
			continue
		}
		got := append([]string(nil), lines...)
		if whole {
			got = append(got[:line-1], got[line:]...)
		} else {
			got[line-1] = lines[line-1][:col-1] + lines[line-1][end-1:]
		}
		if g := strings.Join(got, "\n"); g != c.want {
			t.Errorf("%q delete %s = %q, want %q", c.src, c.name, g, c.want)
		}
	}
}
