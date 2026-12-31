package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// A timer's TRUE or FALSE input is written 1 or 0; the import reads it back,
// in a call and in an assignment of its own.
func TestLogixSTTimerLiteralRoundTrip(t *testing.T) {
	const src = "PROGRAM Main\nVAR a : TON; b : TONR; c : TOF; d : TON; END_VAR\n" +
		"a(IN := TRUE, PT := T#2s);\n" +
		"a(IN := FALSE, PT := T#2s);\n" +
		"b(IN := TRUE, PT := T#2s, Reset := TRUE);\n" +
		"c(IN := FALSE, PT := T#2s);\n" +
		"d.IN := TRUE;\n" +
		"d(PT := T#2s);\n" +
		"END_PROGRAM\n"
	doc, diags, err := writer.WriteST(src, writer.Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, doc, 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	main := readText(t, filepath.Join(proj, "Main.st"))
	for _, want := range []string{"IN := TRUE", "IN := FALSE", "Reset := TRUE", "d.IN := TRUE;"} {
		if !strings.Contains(main, want) {
			t.Errorf("no %q in:\n%s", want, main)
		}
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{proj}); return code })
	if code != 0 {
		t.Errorf("check exit %d:\n%s\n%s", code, out, main)
	}
	out, code = diffAll(t, proj, up)
	if code != 0 || !strings.Contains(out, " 0 CHANGED, 0 REFUSED, 0 NOT-CARRIED") {
		t.Errorf("diff exit %d:\n%s\n%s", code, out, doc)
	}
}
