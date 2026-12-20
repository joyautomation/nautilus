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
