package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Blocks with EN and another BOOL, in each order.
const (
	enAfterLib  = "FUNCTION_BLOCK Latch\nVAR_INPUT Auto : BOOL; EN : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nQ := Auto AND EN;\nEND_FUNCTION_BLOCK\n"
	enBeforeLib = "FUNCTION_BLOCK Latch2\nVAR_INPUT EN : BOOL; Auto : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nQ := Auto AND EN;\nEND_FUNCTION_BLOCK\n"
)

// A block that declares EN takes the rung's power on EN. Another BOOL
// passed 1 is that input bound to TRUE, whichever comes first: it came in as
// the power pin with `EN := TRUE`, which nautilus refuses, so the rung was
// kept as Logix text (not ladder).
func TestEnBlockOtherBoolPassedOne(t *testing.T) {
	for _, tc := range []struct{ typ, lib string }{{"Latch", enAfterLib}, {"Latch2", enBeforeLib}} {
		doc := writeHeld(t, "PROGRAM Main\nVAR\n  a : "+tc.typ+";\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r (* x *)\n    a:"+tc.typ+"(Auto := TRUE) ( Y )\nEND_LD\nEND_PROGRAM\n", tc.lib)
		p := mustImport(t, doc)
		src := string(p.Files["Main.ld"])
		if !strings.Contains(src, "a:"+tc.typ+"(Auto := TRUE)") || strings.Contains(src, "@logix verbatim") {
			t.Errorf("%s: the rung is not ladder with Auto bound:\n%s", tc.typ, src)
		}
		again := writeHeld(t, src, libsOf(p)...)
		f1, _ := l5x.Parse(doc)
		f2, _ := l5x.Parse(again)
		if r1, r2 := rungTexts(f1, "Main", "MainRoutine"), rungTexts(f2, "Main", "MainRoutine"); len(r1) == 0 || norm(strings.Join(r1, "\n")) != norm(strings.Join(r2, "\n")) {
			t.Errorf("%s: the write-back's rungs differ:\n%v\n%v", tc.typ, r1, r2)
		}
	}
}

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
