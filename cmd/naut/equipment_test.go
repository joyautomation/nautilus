package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newMinimal is `naut new --template minimal` in a temporary directory.
func newMinimal(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	if code := quietly(func() int { return runNew([]string{"plant", "--template", "minimal"}) }); code != 0 {
		t.Fatalf("naut new: exit %d", code)
	}
	dir, err := filepath.Abs("plant")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func readProjectFile(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeProjectFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func addPump(t *testing.T, dir string, args ...string) (string, int) {
	t.Helper()
	return capture(t, func() int { return runEquipment(append([]string{"add", "Pump", dir}, args...)) })
}

func checkAndTest(t *testing.T, dir string) (check string, checkCode int, test string, testCode int) {
	t.Helper()
	check, checkCode = capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
	test, testCode = capture(t, func() int { return runTest([]string{dir}) })
	return
}

// A new project with a pump added passes check and its own test, which
// starts the pump, trips it and sees the alarm, with nothing edited by hand.
func TestEquipmentAddPump(t *testing.T) {
	dir := newMinimal(t)
	before := readProjectFile(t, dir, "nautilus.yaml")
	out, code := addPump(t, dir)
	if code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	after := readProjectFile(t, dir, "nautilus.yaml")
	// every line that was there still is, in order
	rest := after
	for _, line := range strings.Split(before, "\n") {
		i := strings.Index(rest, line+"\n")
		if line != "" && i < 0 {
			t.Fatalf("the manifest lost or moved %q\n%s", line, after)
		}
		if i >= 0 {
			rest = rest[i+len(line)+1:]
		}
	}
	for _, want := range []string{"nautilus.yaml: { name: P101, role: state, type: Pump }", "nautilus.yaml: alarms: {}", "added p101_test.yaml"} {
		if !strings.Contains(out, want) {
			t.Errorf("add did not say %q\n%s", want, out)
		}
	}
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	if tc != 0 || !strings.Contains(test, "P101 starts, trips and alarms") {
		t.Errorf("test: exit %d\n%s", tc, test)
	}

	// without the type's alarm the test has nothing to see
	asset := readProjectFile(t, dir, "asset-types/Pump.asset.yaml")
	head, _, ok := strings.Cut(asset, "alarms:\n")
	if !ok {
		t.Fatal("the asset type declares no alarms")
	}
	writeProjectFile(t, dir, "asset-types/Pump.asset.yaml", head)
	if _, _, test, tc := checkAndTest(t, dir); tc == 0 {
		t.Errorf("the test passes with no alarm rule\n%s", test)
	}
}

func TestEquipmentAddSecondAndRefusals(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: %d\n%s", code, out)
	}
	// the project's edit of a shared file stays
	lib := readProjectFile(t, dir, "lib/Pump.st") + "(* ours *)\n"
	writeProjectFile(t, dir, "lib/Pump.st", lib)
	out, code := addPump(t, dir)
	if code != 0 || !strings.Contains(out, "added p102.st") || !strings.Contains(out, "kept your lib/Pump.st") {
		t.Fatalf("second add: exit %d\n%s", code, out)
	}
	if readProjectFile(t, dir, "lib/Pump.st") != lib {
		t.Error("add replaced a file")
	}
	if check, cc, test, tc := checkAndTest(t, dir); cc != 0 || tc != 0 {
		t.Errorf("two pumps: check %d, test %d\n%s\n%s", cc, tc, check, test)
	}

	manifest := readProjectFile(t, dir, "nautilus.yaml")
	plantFile := readProjectFile(t, dir, "plant.yaml")
	for _, args := range [][]string{{"--id", "P101"}, {"--id", "p102"}, {"--id", "Setpoint"}, {"--id", "../x"}, {"--id", "1P"}} {
		if out, code := addPump(t, dir, args...); code == 0 {
			t.Errorf("%v was taken\n%s", args, out)
		}
	}
	if readProjectFile(t, dir, "nautilus.yaml") != manifest {
		t.Error("a refused add changed the manifest")
	}
	if readProjectFile(t, dir, "plant.yaml") != plantFile {
		t.Error("a refused add changed the plant file")
	}
	if _, err := os.Stat(filepath.Join(dir, "setpoint.st")); err == nil {
		t.Error("a refused add wrote files")
	}
}

// A manifest a command cannot add a line to is left alone and the rows are
// printed for the person to add.
func TestEquipmentAddFlowManifest(t *testing.T) {
	dir := newMinimal(t)
	m := strings.Replace(readProjectFile(t, dir, "nautilus.yaml"), "tasks:\n  - program: program.st\n    scan: 100ms\n", "tasks: [{ program: program.st, scan: 100ms }]\n", 1)
	writeProjectFile(t, dir, "nautilus.yaml", m)
	var out string
	stderr, code := captureStderr(t, func() int {
		var c int
		out, c = addPump(t, dir)
		return c
	})
	if code != 1 || readProjectFile(t, dir, "nautilus.yaml") != m {
		t.Fatalf("exit %d, and the manifest must be unchanged\n%s\n%s", code, out, stderr)
	}
	for _, want := range []string{"not a block list", "name: P101, role: state, type: Pump", "alarms: {}", "plant: plant.yaml"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("no %q in\n%s", want, stderr)
		}
	}
}

// Asset-type alarms with no alarms: section raise nothing, and check says so
// until the section is there or the file says why not.
func TestCheckPlantNoAlarmsSection(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: %d\n%s", code, out)
	}
	m := strings.Replace(readProjectFile(t, dir, "nautilus.yaml"), "alarms: {}\n", "", 1)
	writeProjectFile(t, dir, "nautilus.yaml", m)
	check := func() string {
		out, code := capture(t, func() int { return runCheck([]string{"-render=false", dir}) })
		if code != 0 {
			t.Fatalf("check: exit %d\n%s", code, out)
		}
		return out
	}
	if out := check(); !strings.Contains(out, "plant/no-alarms") || !strings.Contains(out, "Pump.asset.yaml") {
		t.Errorf("no warning\n%s", out)
	}
	writeProjectFile(t, dir, "nautilus.yaml", m+"check: { disable: [plant/no-alarms] }\n")
	if out := check(); strings.Contains(out, "raised") {
		t.Errorf("check.disable did not silence it\n%s", out)
	}
	writeProjectFile(t, dir, "nautilus.yaml", m)
	asset := readProjectFile(t, dir, "asset-types/Pump.asset.yaml")
	writeProjectFile(t, dir, "asset-types/Pump.asset.yaml", "# (* @allow plant/no-alarms: a bench, nobody to alarm *)\n"+asset)
	if out := check(); strings.Contains(out, "warning:") {
		t.Errorf("@allow did not silence it\n%s", out)
	}
}
