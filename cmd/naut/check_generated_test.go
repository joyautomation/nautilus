package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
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

// naut check does not render a generated screen, so this does, once: the
// default shell with the plant model's pages, a tagged tank's and a
// signal-only well's, rendered in a real browser with no error. The asset
// and area pages are opened at their ids (check's render skips a route
// with a parameter), so the pages that carry the project's readings,
// units and ranges are looked at too. It runs in the rig job
// (naut-rig-tests.txt), not the main Go job, and skips without a browser.
func TestGeneratedScreenRendersWithoutErrors(t *testing.T) {
	if testing.Short() {
		t.Skip("renders the operator screen in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"nautilus.yaml": "name: t\ntasks: [{ program: main.st, scan: 100ms }]\nplant: plant.yaml\nio-list: { file: io.yaml, bind: false }\n" +
			"tags:\n  - { name: LT1, role: input, type: REAL, init: 0.0 }\n",
		"main.st":                     "PROGRAM Main\nVAR_EXTERNAL LT1 : REAL; END_VAR\nWell_Pump := Well_High;\nEND_PROGRAM\n",
		"plant.yaml":                  "areas: [{ id: A, label: \"Area A\" }]\nequipment:\n  - { id: T1, area: A, tag: LT1, type: Tank, label: \"Tank 1\" }\n  - { id: Well, area: A, label: \"Wet well\" }\n",
		"asset-types/Tank.asset.yaml": "type: Tank\ncomponent: Tank\nreadings:\n  - { tag: \"{tag}\", label: Level, unit: ft }\n",
		"io.yaml": "modules:\n  - id: RIO\n    driver: modbus\n    endpoint: \"192.0.2.1\"\n    groups:\n      DI: { channels: 4, table: discrete }\n      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }\n      DO: { channels: 2, table: coil }\n" +
			"signals:\n  - { signal: Well.High, at: RIO.DI0 }\n  - { signal: Well.Level, at: RIO.AI0, range: [0, 12], unit: ft, desc: \"Well level\", monitor: true }\n  - { signal: Well.Pump, at: RIO.DO0 }\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	proj, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	if !generatedScreen(proj) {
		t.Fatal("the fixture is not a generated screen")
	}
	res, err := buildHMI(proj, dir)
	if err != nil || res == nil {
		t.Fatalf("build: %v", err)
	}
	var pages []hmicheck.Page
	real := 0 // addresses of routes with a parameter
	for _, pg := range pagesOf(res) {
		at := map[string][]string{"/assets/[id]": {"/assets/T1", "/assets/Well"}, "/areas/[id]": {"/areas/A"}}[pg.ID]
		for _, a := range at {
			pages = append(pages, hmicheck.Page{ID: a, Path: a, Route: pg.ID, Built: true})
			real++
		}
		if at == nil {
			pages = append(pages, pg)
		}
	}
	if real != 3 {
		t.Fatalf("the generated screen has no asset or area page: %v", res.Pages)
	}
	var errs int
	out, _ := capture(t, func() int {
		prev := chk
		chk = &checkSink{out: os.Stdout} // what runCheck sets up
		defer func() { chk = prev }()
		errs, _ = renderHMI("nautilus.yaml", proj, res, pages, false)
		return 0
	})
	if errs != 0 || !strings.Contains(out, "hmi: rendered") {
		t.Errorf("the generated screen rendered with %d error(s):\n%s", errs, out)
	}
	t.Logf("%s", out)
}
