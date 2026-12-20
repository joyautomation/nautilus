package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An ST call that passes an input the instance's own parameter keeps the
// stored value, as a ladder call does: the instance starts at 9, not at the
// parameter's default 4. (Before, the import dropped the value of a Required
// input, and the instance came back at its default.)
func TestStOwnParameterKeepsStoredValue(t *testing.T) {
	doc, diags, err := writer.WriteST(`PROGRAM Main
VAR
  a : Hold := (Count := 9, Level := 7.25);
  Go : BOOL;
  Y : BOOL;
END_VAR
a(Run := Go, Auto := TRUE, Count := a.Count, Level := a.Level);
Y := a.Q;
END_PROGRAM
`, writer.Options{Controller: "C", Libs: []string{heldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	p := mustImport(t, doc)
	src := string(p.Files["Main.st"])
	for _, want := range []string{"Count := 9", "Level := 7.25", "Count := a.Count"} {
		if !strings.Contains(src, want) {
			t.Errorf("the import lacks %q:\n%s", want, src)
		}
	}
}

// A left-out pin comes back as it was written: the export without a
// `.TimerEnable := 0` line, and the old one with it, import to ST that
// writes the same lines again. The same inside a block's ST body.
func TestStLeftOutPinRoundTrips(t *testing.T) {
	const lib = "FUNCTION_BLOCK Delay\nVAR_INPUT Go : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nVAR t : TON; END_VAR\nt.IN := Go;\nt(PT := T#1S);\nQ := t.Q;\nEND_FUNCTION_BLOCK\n"
	opts := writer.Options{Controller: "C", Libs: []string{lib}}
	src := "PROGRAM Main\nVAR\n  t : TON;\n  d : Delay;\n  X : BOOL;\n  Y : BOOL;\nEND_VAR\nt.IN := X;\nt(PT := T#1S);\nd(Go := X);\nY := t.Q AND d.Q;\nEND_PROGRAM\n"
	doc, diags, err := writer.WriteST(src, opts)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	if strings.Contains(string(doc), ".TimerEnable := 0;") {
		t.Fatalf("a left-out IN is written as 0")
	}
	for name, text := range map[string]string{"new": string(doc), "old": strings.Replace(string(doc), "TONR(t);", "t.TimerEnable := 0;\n    TONR(t);", -1)} {
		p := mustImport(t, []byte(text))
		for _, f := range p.Files {
			if strings.Contains(string(f), "t.TimerEnable := 0") && name == "new" {
				t.Errorf("%s: the import adds a 0 line", name)
			}
		}
		if got := string(p.Files["Main.st"]); !strings.Contains(got, "t.TimerEnable := X;") || strings.Contains(got, "TimerEnable := 0") != (name == "old") {
			t.Errorf("%s: the import lost the pin's statement:\n%s", name, p.Files["Main.st"])
		}
	}
}
