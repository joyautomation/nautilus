package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeDiffProject is a one-task Logix project (the fill program of
// logixproject_test.go); the L5X the writer sends for it is the baseline
// an upload is compared with.
func writeDiffProject(t *testing.T, tasks string) string {
	t.Helper()
	dir := t.TempDir()
	man := strings.Replace(fillManifest("http://127.0.0.1:1", ""), "tasks:\n  - program: Fill.ld\n    scan: 250ms\n", tasks, 1)
	for name, body := range map[string]string{"nautilus.yaml": man, "Fill.ld": fillLadder, "Other.ld": fillLadder} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

const oneTask = "tasks:\n  - program: Fill.ld\n    scan: 250ms\n"

func diffRun(t *testing.T, dir, upload string) (string, string, int) {
	t.Helper()
	var out string
	code := 0
	errOut, _ := captureStderr(t, func() int {
		out = captureStdout(t, func() int {
			code = runLogixDiff([]string{"--project", dir, upload})
			return code
		})
		return code
	})
	return out, errOut, code
}

func TestLogixDiffAgainstItsOwnOutput(t *testing.T) {
	dir := writeDiffProject(t, oneTask)
	// The upload is the project's own L5X: nothing changed.
	out := filepath.Join(t.TempDir(), "up.L5X")
	if code := runLogixWrite([]string{filepath.Join(dir, "Fill.ld"), "-o", out}); code != 0 {
		t.Fatalf("write: %d", code)
	}
	stdout, _, code := diffRun(t, dir, out)
	if code != 0 {
		t.Fatalf("exit %d, want 0:\n%s", code, stdout)
	}
	if strings.Contains(stdout, "CHANGED ") || strings.Contains(stdout, "REFUSED ") {
		t.Fatalf("unexpected verdicts:\n%s", stdout)
	}
	// One rung edited in the upload: CHANGED, exit 1, the rung named.
	raw, _ := os.ReadFile(out)
	edited := strings.Replace(string(raw), "Step", "Stop", 1)
	if edited == string(raw) {
		t.Skip("fixture has no Step to edit")
	}
	bad := filepath.Join(t.TempDir(), "bad.L5X")
	os.WriteFile(bad, []byte(edited), 0o644)
	stdout, _, code = diffRun(t, dir, bad)
	if code != 1 || !strings.Contains(stdout, "CHANGED") {
		t.Fatalf("exit %d, want 1 with a CHANGED item:\n%s", code, stdout)
	}
}

func TestLogixDiffRefusedWhenTheWriterRefusesTheProject(t *testing.T) {
	two := "tasks:\n  - program: Fill.ld\n    scan: 250ms\n  - program: Other.ld\n    scan: 500ms\n"
	dir := writeDiffProject(t, two)
	up := filepath.Join(t.TempDir(), "up.L5X")
	one := writeDiffProject(t, oneTask)
	runLogixWrite([]string{filepath.Join(one, "Fill.ld"), "-o", up})
	stdout, stderr, code := diffRun(t, dir, up)
	if code != 3 {
		t.Fatalf("exit %d, want 3:\n%s", code, stdout)
	}
	if !strings.Contains(stdout, "REFUSED") || !strings.Contains(stderr, "exactly one task") {
		t.Fatalf("the refusal and its reason must show:\nstdout:\n%s\nstderr:\n%s", stdout, stderr)
	}
}

func TestLogixDiffUsageAndParseErrorsExit2(t *testing.T) {
	dir := writeDiffProject(t, oneTask)
	if _, _, code := diffRun(t, dir, filepath.Join(dir, "missing.L5X")); code != 2 {
		t.Fatalf("missing upload: exit %d, want 2", code)
	}
	junk := filepath.Join(t.TempDir(), "junk.L5X")
	os.WriteFile(junk, []byte("not xml"), 0o644)
	if _, _, code := diffRun(t, dir, junk); code != 2 {
		t.Fatalf("unparseable upload: exit %d, want 2", code)
	}
	if code := runLogixDiff(nil); code != 2 {
		t.Fatalf("no args: exit %d, want 2", code)
	}
}

// An Add-On Instruction in the upload is one the offline writer cannot send:
// NOT-CARRIED, exit 3 (not CHANGED).
func TestLogixDiffAOIIsNotCarried(t *testing.T) {
	dir := writeDiffProject(t, oneTask)
	out := filepath.Join(t.TempDir(), "up.L5X")
	if code := runLogixWrite([]string{filepath.Join(dir, "Fill.ld"), "-o", out}); code != 0 {
		t.Fatalf("write: %d", code)
	}
	raw, _ := os.ReadFile(out)
	aoi := `<AddOnInstructionDefinitions><AddOnInstructionDefinition Name="Pump" Revision="1.0"><Parameters/></AddOnInstructionDefinition></AddOnInstructionDefinitions><Tags`
	with := strings.Replace(string(raw), "<Tags", aoi, 1)
	if with == string(raw) {
		t.Fatal("fixture has no <Tags to put the AOI before")
	}
	up := filepath.Join(t.TempDir(), "aoi.L5X")
	os.WriteFile(up, []byte(with), 0o644)
	stdout, _, code := diffRun(t, dir, up)
	if code != 3 || !strings.Contains(stdout, "NOT-CARRIED") || !strings.Contains(stdout, "aoi Pump") {
		t.Fatalf("exit %d, want 3 with NOT-CARRIED aoi Pump:\n%s", code, stdout)
	}
}
