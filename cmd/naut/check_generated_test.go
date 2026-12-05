package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

// naut check builds a screen naut generates whole (the plant model's pages,
// no app, no mimic) but does not render it: nothing on it is the project's
// to lay out, and a render costs the agent loop ~40 s a check. A screen of
// the project's own (an app or a mimic) is still rendered.
func TestCheckDoesNotRenderAGeneratedScreen(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml":               "name: t\ntasks: [{ program: main.st, scan: 100ms }]\nplant: plant.yaml\ntags:\n  - { name: LT1, role: input, type: REAL, init: 0.0 }\n",
		"main.st":                     "PROGRAM Main\nVAR_EXTERNAL LT1 : REAL; END_VAR\nEND_PROGRAM\n",
		"plant.yaml":                  "areas: [{ id: A }]\nequipment:\n  - { id: T1, area: A, tag: LT1, type: Tank }\n",
		"asset-types/Tank.asset.yaml": "type: Tank\ncomponent: Tank\nreadings:\n  - { tag: \"{tag}\", label: Level }\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out, code := capture(t, func() int { return runCheck([]string{dir}) })
	if code != 0 || !strings.Contains(out, "the plant model's pages builds") || !strings.Contains(out, "hmi: not rendered: every page is generated") || strings.Contains(out, "hmi: rendered") {
		t.Errorf("naut check on a generated screen (exit %d): built, not rendered:\n%s", code, out)
	}
	for _, c := range []struct {
		name string
		p    project.Project
		want bool
	}{
		{"plant pages alone", project.Project{HMIPlant: true}, true},
		{"the project's mimics", project.Project{HMIScreens: true}, false},
		{"the project's app", project.Project{HMIApp: "hmi"}, false},
		{"no screen", project.Project{}, false},
	} {
		if got := generatedScreen(&c.p); got != c.want {
			t.Errorf("%s: generatedScreen = %v, want %v", c.name, got, c.want)
		}
	}
}
