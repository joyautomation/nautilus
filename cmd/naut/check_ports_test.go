package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func portsProject(t *testing.T, x, check string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml":       "tasks:\n  - program: program.st\n" + check,
		"program.st":          "PROGRAM Main\nEND_PROGRAM\n",
		"Cell.svelte":         `<script>let { width = 80, height = 48 } = $props();</script><svg {width} {height}><rect {width} {height} /></svg>` + "\n",
		"Cell.component.json": `{"examples": {"a": {}}, "ports": [{"name": "in", "x": 0, "y": 0.5}, {"name": "out", "x": ` + x + `}]}`,
		"a.mimic.json": `{"canvas": {"width": 800, "height": 480}, "equipment": [{"id": "F1", "component": "Cell", "x": 100, "y": 100, "width": 80, "height": 48}],
			"pipes": [{"id": "l", "points": [[400, 300]], "from": {"equip": "F1", "port": "out"}}]}`,
	} {
		if name == "Cell.component.json" {
			text = strings.Replace(text, `"x": `+x+`}`, `"x": `+x+`, "y": 0.5}`, 1)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// A port a little outside its box is a warning check: disable: takes; one
// in pixels fails the check.
func TestCheckPortsOutsideTheBox(t *testing.T) {
	check := func(x, disable string) (string, int) {
		dir := portsProject(t, x, disable)
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"-render=false", dir}); return code })
		return out, code
	}
	if out, code := check("1.2", ""); code != 0 || !strings.Contains(out, "mimics/port-outside") || !strings.Contains(out, "1 warning(s)") {
		t.Errorf("a little outside: exit %d:\n%s", code, out)
	}
	if out, code := check("1.2", "check:\n  disable: [mimics/port-outside]\n"); code != 0 || strings.Contains(out, "warning") {
		t.Errorf("disabled: exit %d:\n%s", code, out)
	}
	if out, code := check("80", ""); code == 0 || !strings.Contains(out, "If those are pixels: x 1") {
		t.Errorf("pixels: exit %d:\n%s", code, out)
	}
}

// The render names the port a pipe that goes far off was anchored at.
func TestCheckRenderNamesTheFarPipesPort(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	dir := portsProject(t, "80", "")
	out := captureStdout(t, func() int { return runCheck([]string{dir}) })
	if strings.Contains(out, "not rendered") {
		t.Skipf("no render here:\n%s", out)
	}
	for _, want := range []string{"draw far outside their drawing", "pipe l's end at Cell F1's port out", "fractions of the box, 0 to 1, not pixels"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "path.bore") || strings.Contains(out, "passed as text") {
		t.Errorf("the pipe is said by its layers, or with the other hint:\n%s", out)
	}
}

// The agents' guide says what a port and a canvas are written as.
func TestScreensGuideSaysPortsAreFractions(t *testing.T) {
	b, err := os.ReadFile("templates/agents/screens.md")
	if err != nil {
		t.Fatal(err)
	}
	guide := strings.Join(strings.Fields(string(b)), " ")
	for _, want := range []string{"x and y are fractions of the box, 0 to 1: the middle of the right edge is x 1, y 0.5", `"canvas": { "width": 1880, "height": 1000 }`} {
		if !strings.Contains(guide, want) {
			t.Errorf("screens.md does not say %q", want)
		}
	}
}
