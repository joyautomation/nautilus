package main

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The pump on a drive is a kind of Pump: beside a direct-on-line one it checks
// clean and passes its test, and add says what it does not protect against.
// A restart does not start it.
func TestEquipmentAddVFDPump(t *testing.T) {
	const note = "Low-flow and high-pressure trips are off until MinFlow / MaxPressure are set, so this pump has no dry-run protection yet."
	dir := newMinimal(t)
	out, code := addPump(t, dir)
	if code != 0 || strings.Contains(out, note) {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	if out, code = addPump(t, dir, "--kind", "vfd"); code != 0 || !strings.Contains(out, note) {
		t.Fatalf("add: exit %d, want the note\n%s", code, out)
	}
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	for _, want := range []string{"P102 follows its speed, not below the minimum", "P102 trips on low flow while running, and only then", "P102 trips on high pressure"} {
		if tc != 0 || !strings.Contains(test, want) {
			t.Errorf("test (%s): exit %d\n%s", want, tc, test)
		}
	}
	// with a store, so a command that was retained would come back
	writeProjectFile(t, dir, "nautilus.yaml", readProjectFile(t, dir, "nautilus.yaml")+"retain: {}\n")
	file := filepath.Join(t.TempDir(), "retain.json")
	before := restartEquipment(t, dir, file, 5*time.Second, map[string]any{"P102.Auto": true, "P102.AutoRun": true})
	if global(t, before, "P102.RunCmd") != "true" {
		t.Fatal("not running before the restart")
	}
	after := restartEquipment(t, dir, file, time.Second, nil)
	if got := global(t, after, "P102.RunCmd"); got != "false" {
		t.Errorf("after the restart P102.RunCmd is %s", got)
	}
}
