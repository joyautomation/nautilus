package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// The writer drops DINT_TO_REAL where Logix converts by itself; the import
// puts it back there, so the project compiles and writes the controller's
// own text.
func TestLogixSTIntToRealRoundTrip(t *testing.T) {
	const lib = "FUNCTION_BLOCK Twice\nVAR_INPUT x : REAL; END_VAR\nVAR_OUTPUT y : REAL; END_VAR\ny := x * 2.0;\nEND_FUNCTION_BLOCK\n"
	const src = "PROGRAM Main\nVAR s : Twice; i : DINT; r : REAL; a : ARRAY[0..3] OF DINT; END_VAR\n" +
		"r := DINT_TO_REAL(i);\n" +
		"r := DINT_TO_REAL(i) / 1000.0;\n" +
		"r := r * DINT_TO_REAL(a[1]);\n" +
		"r := DINT_TO_REAL(i) - r;\n" +
		"r := r + DINT_TO_REAL(i) * 2.0;\n" +
		"r := r * r * DINT_TO_REAL(i);\n" +
		"s(x := DINT_TO_REAL(i));\n" +
		"END_PROGRAM\n"
	doc, diags, err := writer.WriteST(src, writer.Options{Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if strings.Contains(string(doc), "DINT_TO_REAL") {
		t.Fatalf("the writer kept a conversion:\n%s", doc)
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, doc, 0o644); err != nil {
		t.Fatal(err)
	}
	proj := importOf(t, up)
	main := readText(t, filepath.Join(proj, "Main.st"))
	if n := strings.Count(main, "DINT_TO_REAL("); n != 7 {
		t.Errorf("DINT_TO_REAL %d times in:\n%s", n, main)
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
