package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// TND imports as the language's ( RETURN ) coil and writes back as TND, so a
// rung that ends the scan survives the round trip (#1844).
func TestTNDImportsAsReturnAndWritesBack(t *testing.T) {
	tags := []string{"go:BOOL", "a:BOOL", "b:BOOL"}
	rungs := []string{
		"XIC(go)TND();",
		"XIC(go)OTE(a)TND();",
		"XIC(a)[OTE(b),TND()];",
	}
	p := mustImport(t, miniL5X(tags, rungs...))
	src := string(p.Files["Main.ld"])
	if strings.Contains(src, "not imported") || strings.Contains(src, "NOT deployable") {
		t.Fatalf("TND was refused:\n%s", src)
	}
	for _, want := range []string{"go ( RETURN )", "go ( a ) ( RETURN )"} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	out, diags, err := writer.Write(src, writer.Options{Controller: "Mini"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v\n%s", err, diags, src)
	}
	back, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	got := rungTexts(back, "Main", "MainRoutine")
	if strings.Join(got, "|") != "XIC(go)TND();|XIC(go)[OTE(a) ,TND() ];|XIC(a)[OTE(b) ,TND() ];" {
		t.Errorf("written back: %q", got)
	}
}

// Logic after a TND in one rung has no reading, and a TND in an Add-On
// Instruction would end only the instruction: both stay refused.
func TestTNDRefusedWhereItMeansSomethingElse(t *testing.T) {
	tags := []string{"go:BOOL", "a:BOOL", "b:BOOL"}
	p := mustImport(t, miniL5X(tags, "XIC(go)TND()OTE(a);"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "not imported (TND") {
		t.Errorf("want TND followed by logic refused:\n%s", src)
	}
}
