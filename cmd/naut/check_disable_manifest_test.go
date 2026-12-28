package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

// check: disable: silences a warning about the project, out of the count
// too, and leaves the others.
func TestCheckDisableSilencesAManifestWarning(t *testing.T) {
	check := func(disable string) string {
		dir := t.TempDir()
		for name, text := range map[string]string{
			"nautilus.yaml": "tasks:\n  - program: program.st\n" + disable + "tags:\n  - { name: Out, role: output, type: REAL }\n  - { name: Spare, role: state, init: 0.0 }\ntag-meta:\n  Ghost: { desc: nobody }\n",
			"program.st":    "PROGRAM Main\nOut := 1.0;\nEND_PROGRAM\n",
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
	if out := check(""); !strings.Contains(out, "which no program binds") || !strings.Contains(out, "2 warning(s)") {
		t.Fatalf("with nothing disabled:\n%s", out)
	}
	out := check("check:\n  disable: [tags/declared-unbound]\n")
	if strings.Contains(out, "which no program binds") || !strings.Contains(out, "Ghost") || !strings.Contains(out, "1 warning(s)") {
		t.Errorf("disabled:\n%s", out)
	}
}

// Every ID check.disable takes for a project warning is one naut check has,
// and check.disable still refuses one it does not.
func TestManifestWarningsAreCheckIDs(t *testing.T) {
	for id := range project.ManifestWarnings {
		if !slices.ContainsFunc(checkIDs, func(c struct{ ID, Fix string }) bool { return c.ID == id }) {
			t.Errorf("%s is not a check ID", id)
		}
	}
	bad := project.CheckConfig{Disable: []string{"tags/no-such-rule"}}
	if _, err := bad.Structure(); err == nil {
		t.Error("check.disable took an ID that is no rule")
	}
}
