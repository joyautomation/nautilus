package importer

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

const heldLib = `FUNCTION_BLOCK Hold
VAR_INPUT
  Run : BOOL;
  Auto : BOOL := TRUE;
  Count : DINT := 4;
  Level : REAL := 2.5;
END_VAR
VAR_OUTPUT
  Q : BOOL;
END_VAR
Q := Run AND Auto;
END_FUNCTION_BLOCK
`

func writeHeld(t *testing.T, src string, libs ...string) []byte {
	t.Helper()
	out, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs, ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	return out
}

// An input the source leaves out is written as the instance's own parameter
// (#1977). It comes back left out, with the value the instance starts at,
// and writes the same rungs again. (A BOOL stays bound to itself where no
// other BOOL takes the rung's power: left out, the power would land on it.)
func TestUnboundInputComesBackUnbound(t *testing.T) {
	doc := writeHeld(t, `PROGRAM Main
VAR
  a : Hold;
  b : Hold := (Auto := FALSE, Count := 9, Level := 0.0);
  c : Hold;
  d : Hold := (Auto := FALSE);
  Go : BOOL;
  Y : BOOL;
END_VAR
LD
  RUNG r_read (* reads an instance ahead of its call *)
    b.Q ( Y )
  RUNG r_all (* every input left out *)
    a:Hold() ( Y )
  RUNG r_cond (* under a condition, one input bound *)
    Go b:Hold(Auto := Go) ( Y )
  RUNG r_go (* under a condition, every input left out *)
    Go c:Hold() ( Y )
  RUNG r_off (* a BOOL that starts FALSE against its TRUE default *)
    d:Hold() ( Y )
END_LD
END_PROGRAM
`, heldLib)
	p := mustImport(t, doc)
	src := string(p.Files["Main.ld"])
	for _, want := range []string{"a:Hold(Run := TRUE, Auto := a.Auto)", "b:Hold(Auto := Go)", "Go c:Hold()", "d:Hold(Run := TRUE, Auto := d.Auto)", ": Hold := (Auto := FALSE);", "(Count := 9, Level := 0.0)"} {
		if !strings.Contains(src, want) {
			t.Errorf("the import lacks %q:\n%s", want, src)
		}
	}
	again := writeHeld(t, src, libsOf(p)...)
	f1, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := l5x.Parse(again)
	if err != nil {
		t.Fatal(err)
	}
	if r1, r2 := rungTexts(f1, "Main", "MainRoutine"), rungTexts(f2, "Main", "MainRoutine"); len(r1) == 0 || norm(strings.Join(r1, "\n")) != norm(strings.Join(r2, "\n")) {
		t.Errorf("the write-back's rungs differ:\n%s\n%s", strings.Join(r1, "\n"), strings.Join(r2, "\n"))
	}
	for _, v := range []string{`Name="Count" DataType="DINT" Radix="Decimal" Value="9"`, `Name="Level" DataType="REAL" Radix="Float" Value="0.0"`} {
		if !bytes.Contains(doc, []byte(v)) || !bytes.Contains(again, []byte(v)) {
			t.Errorf("the instance's value is not in both documents: %s", v)
		}
	}
}

// A source that binds the parameter to itself writes the same rung as one
// that leaves it out.
func TestOwnParameterBoundWritesTheSameRung(t *testing.T) {
	src := func(call string) string {
		return "PROGRAM Main\nVAR\n  a : Hold;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r (* calls it *)\n    " + call + " ( Y )\nEND_LD\nEND_PROGRAM\n"
	}
	out := writeHeld(t, src("a:Hold()"), heldLib)
	bound := writeHeld(t, src("a:Hold(Auto := a.Auto, Count := a.Count, Level := a.Level)"), heldLib)
	if !bytes.Equal(out, bound) {
		t.Error("a:Hold() and the call bound to its own parameters write different documents")
	}
}

// Logix text to nautilus and back: the rung and the stored values are the
// export's. A BOOL the rung's power would land on if it were left out stays
// bound, and another instance's parameter is a tag like any other.
func TestOwnParameterOperandRoundTrips(t *testing.T) {
	doc := writeHeld(t, `PROGRAM Main
VAR
  a : Hold := (Count := 9);
  b : Hold;
  Y : BOOL;
END_VAR
LD
  RUNG r_a (* calls it *)
    a:Hold() ( Y )
  RUNG r_b (* calls it *)
    b:Hold() ( Y )
END_LD
END_PROGRAM
`, heldLib)
	for _, tc := range []struct{ name, rung, call, init string }{
		{"lower case", "Hold(a,1,A.auto,a.count,a.Level)", "a:Hold(Run := TRUE, Auto := a.auto)", "a : Hold := (Count := 9);"},
		{"another instance's", "Hold(a,1,a.Auto,b.Count,a.Level)", "a:Hold(Run := TRUE, Auto := a.Auto, Count := b.Count)", "a : Hold;"},
		{"another parameter", "Hold(a,1,a.Run,a.Count,a.Level)", "a:Hold(Run := TRUE, Auto := a.Run)", "a : Hold := (Count := 9);"},
		{"power pin", "Hold(a,a.Run,a.Auto,a.Count,a.Level)", "a:Hold(Run := a.Run, Auto := a.Auto)", "a : Hold := (Count := 9);"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := bytes.Replace(doc, []byte("Hold(a,1,a.Auto,a.Count,a.Level)XIC(a.Q)"), []byte(tc.rung+"XIC(a.Q)"), 1)
			if tc.name != "lower case" && bytes.Equal(in, doc) {
				t.Fatal("the rung to replace is not in the document")
			}
			p := mustImport(t, in)
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, tc.call) || !strings.Contains(src, tc.init) {
				t.Errorf("want the call %s and %s:\n%s", tc.call, tc.init, src)
			}
			got := writeHeld(t, src, libsOf(p)...)
			if !strings.Contains(strings.ToLower(string(got)), strings.ToLower(tc.rung)) {
				t.Errorf("the write-back lacks %s", tc.rung)
			}
			if kept := bytes.Contains(got, []byte(`Name="Count" DataType="DINT" Radix="Decimal" Value="9"`)); kept != strings.Contains(tc.init, "9") {
				t.Errorf("the write-back holds the stored Count 9: %v", kept)
			}
		})
	}
}

// The same for an instance in a block's ladder body, read ahead of its call.
// Its block declares EN, so the rung's power lands there and no BOOL has to
// stay bound.
func TestUnboundInputInABlockBodyComesBackUnbound(t *testing.T) {
	gate := `FUNCTION_BLOCK Gate
VAR_INPUT
  Arm : BOOL := TRUE;
  EN : BOOL;
  Count : DINT := 4;
END_VAR
VAR_OUTPUT
  Q : BOOL;
END_VAR
Q := EN AND Arm AND Count > 3;
END_FUNCTION_BLOCK
`
	outer := `FUNCTION_BLOCK Outer
VAR_INPUT
  In : BOOL;
END_VAR
VAR_OUTPUT
  Out : BOOL;
  Was : BOOL;
END_VAR
VAR
  g : Gate := (Arm := FALSE, Count := 9);
END_VAR
LD
  RUNG r_was (* last scan's *)
    g.Q ( Was )
  RUNG r (* leaves Arm and Count out *)
    In g:Gate() ( Out )
END_LD
END_FUNCTION_BLOCK
`
	doc := writeHeld(t, "PROGRAM Main\nVAR\n  o : Outer;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r (* runs it *)\n    o:Outer() ( Y )\nEND_LD\nEND_PROGRAM\n", gate, outer)
	p := mustImport(t, doc)
	libs := strings.Join(libsOf(p), "\n")
	for _, want := range []string{"In g:Gate()", "g : Gate := (Arm := FALSE, Count := 9);"} {
		if !strings.Contains(libs, want) {
			t.Errorf("the import lacks %q:\n%s", want, libs)
		}
	}
	again := writeHeld(t, string(p.Files["Main.ld"]), libsOf(p)...)
	for _, d := range [][]byte{doc, again} {
		if !strings.Contains(norm(string(d)), "Gate(g,g.Arm,<gen>,g.Count)") {
			t.Error("a document lacks the call on g's own Arm and Count")
		}
	}
}

// What an instance stored does not hang on whether its call holds an input:
// one read ahead of a call that binds them all still starts at the export's
// values, its outputs included.
func TestAnInstanceReadAheadKeepsItsValuesWithEveryInputBound(t *testing.T) {
	gate := `FUNCTION_BLOCK Gate
VAR_INPUT
  Arm : BOOL := TRUE;
  EN : BOOL;
  Count : DINT := 4;
END_VAR
VAR_OUTPUT
  Q : BOOL;
  N : DINT := 2;
END_VAR
Q := EN AND Arm AND Count > 3;
END_FUNCTION_BLOCK
`
	for _, tc := range []struct{ call, init string }{
		{"g:Gate()", "g : Gate := (Arm := FALSE, Count := 9, N := 7);"},
		{"g:Gate(Arm := In, Count := 5)", "g : Gate := (N := 7);"},
	} {
		outer := "FUNCTION_BLOCK Outer\nVAR_INPUT\n  In : BOOL;\nEND_VAR\nVAR_OUTPUT\n  Out : BOOL;\n  Was : BOOL;\nEND_VAR\nVAR\n  g : Gate := (Arm := FALSE, Count := 9, N := 7);\nEND_VAR\nLD\n  RUNG r_was (* last scan's *)\n    g.Q ( Was )\n  RUNG r (* calls it *)\n    In " + tc.call + " ( Out )\nEND_LD\nEND_FUNCTION_BLOCK\n"
		doc := writeHeld(t, "PROGRAM Main\nVAR\n  o : Outer;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r (* runs it *)\n    o:Outer() ( Y )\nEND_LD\nEND_PROGRAM\n", gate, outer)
		if libs := strings.Join(libsOf(mustImport(t, doc)), "\n"); !strings.Contains(libs, tc.init) {
			t.Errorf("%s: the import lacks %q:\n%s", tc.call, tc.init, libs)
		}
	}
}

// A block that declares EN takes the rung's power there. EN passed its own
// parameter is an operand like any other, not an input the call leaves out:
// left out, the rung would drive it.
func TestENsOwnOperandIsNotLeftOut(t *testing.T) {
	gate := `FUNCTION_BLOCK Gate
VAR_INPUT
  Arm : BOOL := TRUE;
  EN : BOOL;
  Count : DINT := 4;
END_VAR
VAR_OUTPUT
  Q : BOOL;
END_VAR
Q := EN AND Arm AND Count > 3;
END_FUNCTION_BLOCK
`
	doc := writeHeld(t, "PROGRAM Main\nVAR\n  g : Gate;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r (* calls it *)\n    g:Gate() ( Y )\nEND_LD\nEND_PROGRAM\n", gate)
	const rail, own = "Gate(g,g.Arm,1,g.Count)", "Gate(g,g.Arm,g.EN,g.Count)"
	if !bytes.Contains(doc, []byte(rail)) {
		t.Fatalf("the document lacks %s", rail)
	}
	src := string(mustImport(t, bytes.Replace(doc, []byte(rail), []byte(own), 1)).Files["Main.ld"])
	if strings.Contains(src, "g:Gate()") {
		t.Errorf("EN's own operand was dropped:\n%s", src)
	}
}
