package main

import (
	"strings"
	"testing"
)

// A bad @logix pragma is an error on a plain `naut check` (no --target), with
// its line; a good one, and the importer's older @logix markers, are not.
func TestCheckReportsABadLogixPragma(t *testing.T) {
	prog := func(body string) map[string]string {
		return map[string]string{
			"nautilus.yaml": "name: p\ntasks:\n  - program: main.st\n    scan: 100ms\n",
			"main.st":       "PROGRAM Main\nVAR\n" + body + "END_VAR\nEND_PROGRAM\n",
		}
	}
	out, code := checkIn(t, prog("  a : DINT; (* @logix radix: Nope *)\n"))
	if code != 1 || !strings.Contains(out, "main.st:3") || !strings.Contains(out, `radix "Nope"`) {
		t.Errorf("bad radix: exit %d\n%s", code, out)
	}
	out, code = checkIn(t, prog("  a : DINT;\n\n  (* @logix radix: Hex *)\n\n  b : DINT;\n"))
	if code != 1 || !strings.Contains(out, "binds to nothing") {
		t.Errorf("a gap: exit %d\n%s", code, out)
	}
	// A program's own VARs are not read yet: a pragma there is an error
	// (a gap of ours, until the Logix writer carries it), not silence.
	out, code = checkIn(t, prog("  a : DINT; (* @logix radix: Hex *)\n"))
	if code != 1 || !strings.Contains(out, "does not carry @logix") {
		t.Errorf("a pragma nothing reads: exit %d\n%s", code, out)
	}
	out, code = checkIn(t, prog("  s : STRING; (* @logix STRING 20 *)\n"))
	if strings.Contains(out, "@logix:") || strings.Contains(out, "binds to nothing") || strings.Contains(out, "does not carry") {
		t.Errorf("an older marker was reported (exit %d):\n%s", code, out)
	}
	files := prog("  a : DINT;\n")
	files["main.st"] = "TYPE T : STRUCT\n  (* @logix radix: Hex *)\n  M : DINT;\nEND_STRUCT\nEND_TYPE\n" + files["main.st"]
	out, code = checkIn(t, files)
	if strings.Contains(out, "does not carry") || strings.Contains(out, "binds to nothing") {
		t.Errorf("a pragma on a UDT member was reported (exit %d):\n%s", code, out)
	}
}
