package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// naut check gives the write's warning for a CompactLogix 5370 L1 whose
// target.logix.hardware lacks the embedded Discrete_IO module, and
// check.disable switches it off; with the module, no warning.
func TestCheckWarnsHardwareWithoutEmbeddedModule(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "logix", "writer", "testdata", "local", "1769-L16ER-BB1B.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	full := string(raw)
	i, j := strings.Index(full, `<Module Name="Discrete_IO"`), strings.Index(full, "</Modules>")
	const man = "tasks:\n  - program: probe.st\n    scan: 10ms\ntarget:\n  logix:\n    processor: 1769-L16ER-BB1B\n    revision: \"38.11\"\n    hardware: hw.L5X\n"
	const src = "PROGRAM Probe\nVAR\n  run : BOOL;\n  lamp : BOOL;\nEND_VAR\nlamp := run;\nEND_PROGRAM\n"
	for _, c := range []struct {
		name, hw, extra string
		warn            bool
	}{
		{"without", full[:i] + full[j:], "", true},
		{"disabled", full[:i] + full[j:], "check:\n  disable: [logix/local-module]\n", false},
		{"with", full, "", false},
	} {
		dir := t.TempDir()
		for name, body := range map[string]string{"nautilus.yaml": man + c.extra, "probe.st": src, "hw.L5X": c.hw} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out, code := capture(t, func() int { return runCheck([]string{dir}) })
		got := strings.Contains(out, "hw.L5X: the 1769-L16ER-BB1B's embedded Discrete_IO module is not in it") && strings.Contains(out, "[logix/local-module]")
		if code != 0 || got != c.warn {
			t.Errorf("%s: exit %d, warning %v, want %v:\n%s", c.name, code, got, c.warn, out)
		}
	}
}
