package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// naut hmi build says what naut check says about a screen: a binding to a
// tag the project does not declare is named, and counted (#1568: check
// named it, hmi build said "0 warnings").
func TestHMIBuildNamesWhatCheckFindsInAScreen(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles the operator screen")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml":   "name: p\ntasks:\n  - program: main.st\n    scan: 100ms\ntags:\n  - { name: MotorRunning, role: state, type: BOOL }\n",
		"main.st":         "PROGRAM main\nEND_PROGRAM\n",
		"skid.mimic.json": `{"canvas":{"width":800,"height":480},"equipment":[{"id":"V1","component":"Valve","x":0,"y":0,"bind":{"openPct":"MotorRunn"}}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	code := -1
	var out string
	stderr, _ := stderrOf(t, func() int {
		out = captureStdout(t, func() int { code = runHMI([]string{"build", dir}); return code })
		return code
	})
	if !strings.Contains(stderr, "binds MotorRunn") {
		t.Errorf("stderr does not name the undeclared binding:\n%s", stderr)
	}
	if strings.Contains(out, "0 errors, 0 warnings") || !strings.Contains(out, "1 error") {
		t.Errorf("summary does not count it: %q", out)
	}
	if code != 1 {
		t.Errorf("exit %d, want 1 (naut check refuses this screen too)", code)
	}
}
