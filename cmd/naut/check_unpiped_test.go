package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #2192: naut check names a pump no pipe meets, and check: disable: stops it.
func TestCheckWarnsOfAPumpNoPipeMeets(t *testing.T) {
	check := func(disable string) string {
		dir := t.TempDir()
		for name, text := range map[string]string{
			"nautilus.yaml": "tasks:\n  - program: program.st\n" + disable,
			"program.st":    "PROGRAM Main\nEND_PROGRAM\n",
			"a.mimic.json": `{"canvas": {"width": 800, "height": 700}, "equipment": [{"id": "T", "component": "Tank", "x": 0, "y": 0},
				{"id": "P1", "component": "Pump", "x": 600, "y": 600}],
				"pipes": [{"id": "l", "points": [[300, 100]], "from": {"equip": "T", "port": "right"}}]}`,
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"-render=false", dir}); return code })
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		return out
	}
	if out := check(""); !strings.Contains(out, "P1 is a Pump at x ") || !strings.Contains(out, "1 warning(s)") {
		t.Errorf("not warned:\n%s", out)
	}
	if out := check("check:\n  disable: [mimics/unpiped]\n"); strings.Contains(out, "warning") {
		t.Errorf("disabled:\n%s", out)
	}
}
