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

// S:FS written by hand in Studio 5000, signed or parenthesised, comes back as
// it was; another spelling of it is text only.
func TestLogixSTFirstScanHandWritten(t *testing.T) {
	const src = "PROGRAM Main\nVAR warm : BOOL; n : DINT; END_VAR\nwarm := NOT FIRST_SCAN();\nIF FIRST_SCAN() THEN\n    n := 1;\nEND_IF;\nwarm := FIRST_SCAN() AND (n = 1);\nEND_PROGRAM\n"
	doc, diags, err := writer.WriteST(src, writer.Options{})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	for name, tc := range map[string]struct{ from, to, want string }{
		"not":           {"NOT S:FS;", "NOT S:FS;", " 0 EQUIVALENT-TEXT, 0 CHANGED"},
		"not in parens": {"NOT S:FS;", "NOT (S:FS);", " 0 EQUIVALENT-TEXT, 0 CHANGED"},
		"condition":     {"IF S:FS THEN", "IF (S:FS) THEN", " 0 EQUIVALENT-TEXT, 0 CHANGED"},
		"operand":       {"S:FS AND (n = 1);", "(S:FS) AND (n = 1);", " 0 EQUIVALENT-TEXT, 0 CHANGED"},
		"lower case":    {"IF S:FS THEN", "IF s:fs THEN", " 1 EQUIVALENT-TEXT, 0 CHANGED"},
		"spaced":        {"IF S:FS THEN", "IF S : FS THEN", " 1 EQUIVALENT-TEXT, 0 CHANGED"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(string(doc), tc.from) {
				t.Fatalf("no %q in:\n%s", tc.from, doc)
			}
			up := filepath.Join(t.TempDir(), "up.L5X")
			if err := os.WriteFile(up, []byte(strings.Replace(string(doc), tc.from, tc.to, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			proj := importOf(t, up)
			out, code := diffAll(t, proj, up)
			if code != 0 || !strings.Contains(out, tc.want+", 0 REFUSED, 0 NOT-CARRIED") {
				t.Errorf("diff exit %d:\n%s", code, out)
			}
		})
	}
}
