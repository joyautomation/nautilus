package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A screen that binds or writes a tag, and an alarm that names it, use it:
// only the tag nothing names is called unbound (#2188).
func TestCheckCountsScreenAndAlarmUses(t *testing.T) {
	dir := t.TempDir()
	for name, text := range map[string]string{
		"nautilus.yaml": `tasks:
  - program: program.st
tags:
  - { name: Out, role: output, type: REAL }
  - { name: Shown, role: state, init: 0.0 }
  - { name: Ordered, role: setpoint, init: 0.0 }
  - { name: Tripped, role: state, init: false }
  - { name: Spare, role: state, init: 0.0 }
alarms:
  defs:
    - { id: trip, tag: Tripped, name: Trip, priority: high }
`,
		"program.st": "PROGRAM Main\nOut := 1.0;\nEND_PROGRAM\n",
		"a.mimic.json": `{"canvas":{"width":100,"height":100},"labels":[{"text":"A ","x":1,"y":1,"bind":"Shown"}],
"equipment":[{"id":"e","component":"CommandButton","x":1,"y":1,"props":{"tag":"Ordered"}}]}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"-render=false", dir}); return code })
	if code != 0 || strings.Count(out, "which no program binds") != 1 || !strings.Contains(out, `"Spare", which no program binds`) {
		t.Errorf("exit %d, only Spare is unused:\n%s", code, out)
	}
}
