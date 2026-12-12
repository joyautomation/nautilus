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

const diffOtherLadder = `PROGRAM Other
LD
  RUNG go Start { Unused := 1 }
END_LD
END_PROGRAM
`

// twoTaskProject is a project of two tasks, each program file named for the
// routine of the upload it came from (<Program>_<Routine>), and the upload:
// one program, Main, with both routines.
func twoTaskProject(t *testing.T) (dir, upload string) {
	t.Helper()
	dir = t.TempDir()
	man := strings.Replace(fillManifest("http://127.0.0.1:1", ""), "tasks:\n  - program: Fill.ld\n    scan: 250ms\n",
		"tasks:\n  - program: Main_Fill.ld\n    scan: 250ms\n  - program: Main_Other.ld\n    scan: 250ms\n", 1)
	for name, body := range map[string]string{"nautilus.yaml": man, "Main_Fill.ld": fillLadder, "Main_Other.ld": diffOtherLadder} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	w := func(file, routine string) string {
		out := filepath.Join(t.TempDir(), routine+".L5X")
		if code := runLogixWrite([]string{filepath.Join(dir, file), "-o", out, "--program", "Main", "--routine", routine, "--controller", "Line"}); code != 0 {
			t.Fatalf("write %s: %d", file, code)
		}
		raw, _ := os.ReadFile(out)
		return string(raw)
	}
	fill, other := w("Main_Fill.ld", "Fill"), w("Main_Other.ld", "Other")
	// Splice Other's routine and the controller tag it uses into Fill's upload.
	i, j := strings.Index(other, "<Routine "), strings.Index(other, "</Routine>")
	if i < 0 || j < 0 {
		t.Fatal("no routine in the written file")
	}
	routine := other[i : j+len("</Routine>")]
	k := strings.Index(fill, "</Routines>")
	if k < 0 {
		t.Fatal("no </Routines> in the written file")
	}
	merged := fill[:k] + routine + fill[k:]
	ti := strings.Index(other, `<Tag Name="Unused"`)
	tj := strings.Index(other[ti:], "</Tag>")
	if ti < 0 || tj < 0 {
		t.Fatal("no Unused tag in the written file")
	}
	ci := strings.Index(merged, "<Tags>")
	merged = merged[:ci+len("<Tags>")] + other[ti:ti+tj+len("</Tag>")] + merged[ci+len("<Tags>"):]
	upload = filepath.Join(t.TempDir(), "up.L5X")
	os.WriteFile(upload, []byte(merged), 0o644)
	return dir, upload
}

// A project of two tasks is not refused wholesale: each routine is rendered
// and compared, the tasks and the program's scheduling say why they are not
// (guard 2), and a tag only the second task uses is not one-sided (guard 1).
func TestLogixDiffTwoTasksComparesEachRoutine(t *testing.T) {
	dir, up := twoTaskProject(t)
	stdout, stderr, code := diffRun(t, dir, up)
	if code != 3 {
		t.Fatalf("exit %d, want 3:\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "exactly one task") {
		t.Fatalf("the project-wide cause must be named:\n%s", stderr)
	}
	for _, w := range []string{"REFUSED         task MainTask", "REFUSED         program Main"} {
		if !strings.Contains(stdout, w) {
			t.Fatalf("lacks %q:\n%s", w, stdout)
		}
	}
	all, _, _ := func() (string, string, int) {
		var out string
		errOut, c := captureStderr(t, func() int {
			out = captureStdout(t, func() int { return runLogixDiff([]string{"--project", dir, "-v", up}) })
			return 0
		})
		return out, errOut, c
	}()
	for _, w := range []string{"SAME            routine Main/Fill", "SAME            routine Main/Other", "SAME            tag Unused"} {
		if !strings.Contains(all, w) {
			t.Fatalf("lacks %q:\n%s", w, all)
		}
	}
	if strings.Contains("\n"+stdout, "\nCHANGED ") {
		t.Fatalf("nothing changed:\n%s", stdout)
	}

	// One rung of the second routine edited in the upload: that routine is
	// CHANGED, the first stays SAME, and the refusals stay.
	raw, _ := os.ReadFile(up)
	at := strings.LastIndex(string(raw), "XIC(Start)") // the second routine's
	if at < 0 {
		t.Fatal("fixture has no XIC(Start)")
	}
	edited := string(raw)[:at] + "XIO(Start)" + string(raw)[at+len("XIC(Start)"):]
	os.WriteFile(up, []byte(edited), 0o644)
	stdout, _, code = diffRun(t, dir, up)
	if code != 3 || !strings.Contains(stdout, "CHANGED         routine Main/Other") || strings.Contains(stdout, "CHANGED         routine Main/Fill") {
		t.Fatalf("exit %d:\n%s", code, stdout)
	}

	// A controller tag no task uses: REFUSED with the cause, not CHANGED.
	os.WriteFile(up, raw, 0o644)
	ghost := strings.Replace(string(raw), "<Tags>", `<Tags><Tag Name="Ghost" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"><Data Format="L5K"><![CDATA[0]]></Data></Tag>`, 1)
	if ghost == string(raw) {
		t.Fatal("no <Tags> to put the ghost in")
	}
	os.WriteFile(up, []byte(ghost), 0o644)
	stdout, _, _ = diffRun(t, dir, up)
	if !strings.Contains(stdout, "REFUSED         tag Ghost") || strings.Contains(stdout, "CHANGED         tag Ghost") {
		t.Fatalf("an item no render carries must be REFUSED:\n%s", stdout)
	}
}

const pumpLib = `FUNCTION_BLOCK Pump
VAR_INPUT Run : BOOL; END_VAR
VAR_OUTPUT Out : BOOL; END_VAR
Out := Run;
END_FUNCTION_BLOCK
`

// An Add-On Instruction the project uses is written, so its logic is
// compared: the same logic is SAME, an edited line is CHANGED, and it is
// not NOT-CARRIED.
func TestLogixDiffAOILogicIsCompared(t *testing.T) {
	dir := t.TempDir()
	man := "name: line\ntasks:\n  - program: Main.st\n    scan: 250ms\ntags:\n  - { name: Go, role: input, init: false }\n  - { name: Lamp, role: state, type: BOOL }\ntarget:\n  logix:\n    controller: Line\n    agent: http://127.0.0.1:1\n"
	prog := "PROGRAM Main\nVAR p : Pump; END_VAR\np(Run := Go);\nLamp := p.Out;\nEND_PROGRAM\n"
	os.MkdirAll(filepath.Join(dir, "lib"), 0o755)
	for name, body := range map[string]string{"nautilus.yaml": man, "Main.st": prog, "lib/Pump.st": pumpLib} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	if code := runLogixWrite([]string{filepath.Join(dir, "Main.st"), "-o", up, "--controller", "Line"}); code != 0 {
		t.Fatalf("write: %d", code)
	}
	var stdout string
	var code int
	captureStderr(t, func() int {
		stdout = captureStdout(t, func() int { code = runLogixDiff([]string{"--project", dir, "-v", up}); return code })
		return code
	})
	if code != 0 || !strings.Contains(stdout, "aoi Pump") || !strings.Contains(stdout, "SAME            routine AOI:Pump/") || strings.Contains("\n"+stdout, "\nNOT-CARRIED ") {
		t.Fatalf("exit %d:\n%s", code, stdout)
	}
	if !strings.Contains(stdout, "routine AOI:Pump/") {
		t.Fatalf("the AOI's logic is not among the items:\n%s", stdout)
	}
	raw, _ := os.ReadFile(up)
	edited := strings.Replace(string(raw), "Out := Run;", "Out := NOT Run;", 1)
	if edited == string(raw) {
		t.Fatal("fixture has no AOI logic line to edit")
	}
	os.WriteFile(up, []byte(edited), 0o644)
	stdout, _, code = diffRun(t, dir, up)
	if code != 1 || !strings.Contains(stdout, "CHANGED         routine AOI:Pump/") {
		t.Fatalf("exit %d, want 1 with the AOI logic CHANGED:\n%s", code, stdout)
	}
}
