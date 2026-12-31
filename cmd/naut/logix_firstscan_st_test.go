package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// FIRST_SCAN() is written as S:FS in an ST routine, a program's or an Add-On
// Instruction's; the import reads it back, so the project compiles and writes
// the controller's own text.
func TestLogixSTFirstScanRoundTrip(t *testing.T) {
	const lib = "FUNCTION_BLOCK Seed\nVAR_INPUT x : DINT; END_VAR\nVAR_OUTPUT y : DINT; started : BOOL; END_VAR\n" +
		"IF FIRST_SCAN() THEN\n    y := x;\nEND_IF;\nstarted := NOT FIRST_SCAN();\nEND_FUNCTION_BLOCK\n"
	const src = "PROGRAM Main\nVAR s : Seed; n : DINT; warm : BOOL; END_VAR\n" +
		"IF FIRST_SCAN() THEN\n    n := 5;\nEND_IF;\nwarm := NOT FIRST_SCAN();\ns(x := n);\nEND_PROGRAM\n"
	doc, diags, err := writer.WriteST(src, writer.Options{Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if n := strings.Count(string(doc), "S:FS"); n != 4 {
		t.Fatalf("S:FS %d times in:\n%s", n, doc)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, doc, 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	for _, f := range []string{"Main.st", "lib/Seed.st"} {
		if b := readText(t, filepath.Join(proj, f)); strings.Count(b, "FIRST_SCAN()") != 2 || strings.Contains(b, "THEN S:FS") || strings.Contains(b, "IF S:FS") || strings.Contains(b, "NOT S:FS") {
			t.Errorf("%s:\n%s", f, b)
		}
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{proj}); return code })
	if code != 0 {
		t.Errorf("check exit %d:\n%s", code, out)
	}
	out, code = diffAll(t, proj, up)
	if code != 0 || !strings.Contains(out, " 0 CHANGED, 0 REFUSED, 0 NOT-CARRIED") {
		t.Errorf("diff exit %d:\n%s", code, out)
	}
}
