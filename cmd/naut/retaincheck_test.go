package main

import (
	"regexp"
	"strings"
	"testing"
)

// retain: true and VAR RETAIN keep nothing without a retain: section.
func TestCheckRetainWithNoStore(t *testing.T) {
	const global = "VAR_GLOBAL RETAIN\n  Hours : REAL;\nEND_VAR\n"
	project := func(manifest, tag, prog string, extra map[string]string) map[string]string {
		files := map[string]string{
			"nautilus.yaml": "name: r\n" + manifest + "tasks:\n  - program: main.st\n    scan: 100ms\ntags:\n  - { name: Mode, role: state, type: BOOL" + tag + " }\n",
			"main.st":       prog,
		}
		for k, v := range extra {
			files[k] = v
		}
		return files
	}
	const plain = "PROGRAM main\nVAR_EXTERNAL Mode : BOOL; END_VAR\nMode := Mode;\nEND_PROGRAM\n"
	const local = "PROGRAM main\nVAR_EXTERNAL Mode : BOOL; END_VAR\nVAR RETAIN\n  n : INT;\nEND_VAR\nn := n + 1;\nMode := Mode;\nEND_PROGRAM\n"
	const block = "FUNCTION_BLOCK B\nVAR RETAIN\n  n : INT;\nEND_VAR\nn := n + 1;\nEND_FUNCTION_BLOCK\n"
	const allowed = "(* @allow retain/unkept: a bench, nothing to keep *)\n" + local

	for name, c := range map[string]struct {
		files  map[string]string
		target string
		code   int
		want   []string
		not    []string
	}{
		"a tag":                 {files: project("", ", retain: true", plain, nil), code: 1, want: []string{"error:", "(Mode)", "add `retain: {}` to nautilus.yaml", "retain.json"}},
		"a tag, with a store":   {files: project("retain: {}\n", ", retain: true", plain, nil), not: []string{"retain: true", "kept by nothing"}},
		"a tag on logix":        {files: project("", ", retain: true", plain, nil), target: "logix", not: []string{"kept by nothing"}},
		"a tag on siemens":      {files: project("", ", retain: true", plain, nil), target: "siemens", code: 1, want: []string{"(Mode)"}},
		"VAR RETAIN":            {files: project("", "", local, nil), want: []string{"warning:", "main.st:3", "retain/unkept"}},
		"a block's VAR RETAIN":  {files: project("", "", plain, map[string]string{"lib/b.st": block}), want: []string{"b.st:2", "add `retain: {}` to nautilus.yaml", "a global instance also needs `retain: true` on its tag"}, not: []string{"keeps them in retain.json"}},
		"VAR RETAIN on logix":   {files: project("", "", local, nil), target: "logix", not: []string{"retain/unkept"}},
		"VAR RETAIN on siemens": {files: project("", "", local, nil), target: "siemens", not: []string{"retain/unkept"}},
		"allowed":               {files: project("", "", allowed, nil), not: []string{"retain/unkept"}},
		"disabled":              {files: project("check: { disable: [retain/unkept] }\n", "", local, nil), not: []string{"VAR RETAIN is kept"}},
		"a library's global":    {files: project("", "", plain, map[string]string{"gvl.st": global}), want: []string{"gvl.st:1", "retain/unkept"}},
		"a global, on siemens":  {files: project("", "", plain, map[string]string{"gvl.st": global}), target: "siemens", want: []string{"gvl.st:1"}},
		"RETAIN in a comment":   {files: project("", "", "(* VAR RETAIN *)\n"+plain, nil), not: []string{"retain/unkept"}},
	} {
		t.Run(name, func(t *testing.T) {
			var args []string
			if c.target != "" {
				args = []string{"--target", c.target}
			}
			out, code := checkRetainIn(t, c.files, args...)
			// a target's writer has rules of its own, so only naut's exit is pinned
			if c.target == "" && code != c.code {
				t.Errorf("exit %d, want %d\n%s", code, c.code, out)
			}
			// the warning names the file from where naut ran, not from the project
			if strings.Contains(out, "retain/unkept") && !regexp.MustCompile(`/(lib/)?[a-z]+\.st:\d+:\d+: warning: VAR RETAIN`).MatchString(out) {
				t.Errorf("no project directory on the file\n%s", out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("no %q\n%s", w, out)
				}
			}
			for _, w := range c.not {
				if strings.Contains(out, w) {
					t.Errorf("has %q\n%s", w, out)
				}
			}
		})
	}
}

// A mimic with no canvas draws a blank page, so check refuses it by name.
func TestCheckMimicWithoutCanvas(t *testing.T) {
	for _, canvas := range []string{``, `"canvas": {"width": 800}, `, `"canvas": {"width": 800, "height": 0}, `} {
		out, code := checkRetainIn(t, map[string]string{
			"nautilus.yaml": "name: m\ntasks:\n  - program: main.st\ntags:\n  - { name: P1, role: state, type: BOOL }\n",
			"main.st":       "PROGRAM main\nVAR_EXTERNAL P1 : BOOL; END_VAR\nP1 := P1;\nEND_PROGRAM\n",
			"a.mimic.json":  `{` + canvas + `"equipment": [], "pipes": []}`,
		})
		if code == 0 || !strings.Contains(out, "a.mimic.json: a mimic needs a top-level canvas") {
			t.Errorf("%q: exit %d\n%s", canvas, code, out)
		}
	}
}

// checkRetainIn is naut check, with no browser, over files.
func checkRetainIn(t *testing.T, files map[string]string, args ...string) (string, int) {
	t.Helper()
	dir := t.TempDir()
	simTree(t, dir, files)
	return capture(t, func() int { return runCheck(append(append([]string{"-render=false"}, args...), dir)) })
}
