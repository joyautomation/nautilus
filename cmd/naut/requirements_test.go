package main

import (
	"archive/zip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/reqs"
)

// boosterDir is the booster-station eval task: its reference project and
// the hidden tests that cite the narrative's requirement IDs.
const boosterDir = "../../tools/agents-eval/tasks/booster-station"

// boosterWithRequirements builds the #1730 slice-1 fixture in a temp dir:
// the task's reference project, its hidden tests as the suite, and its
// narrative as requirements.yaml (testdata), named in the manifest. edit
// changes the files before the check; nil keeps them.
func boosterWithRequirements(t *testing.T, edit func(dir string)) string {
	t.Helper()
	dir := t.TempDir()
	if err := copyProject(filepath.Join(boosterDir, "reference"), dir); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ from, to string }{
		{filepath.Join(boosterDir, "hidden_test.yaml"), "booster_test.yaml"},
		{"testdata/requirements/booster.yaml", "requirements.yaml"},
	} {
		b, err := os.ReadFile(c.from)
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, dir, c.to, string(b))
	}
	appendFile(t, dir, "nautilus.yaml", "\nrequirements: requirements.yaml\n")
	if edit != nil {
		edit(dir)
	}
	return dir
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendFile(t *testing.T, dir, name, more string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, name, string(b)+more)
}

func replaceIn(t *testing.T, dir, name, old, new string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), old) {
		t.Fatalf("%s has no %q", name, old)
	}
	writeFile(t, dir, name, strings.Replace(string(b), old, new, 1))
}

// reqDiags runs naut check --json on dir and returns its REQ diagnostics,
// as "ID file:line message" lines (file relative to dir), sorted.
func reqDiags(t *testing.T, dir string) ([]string, checkReport) {
	t.Helper()
	var code int
	out := stdoutWhile(t, func() { code = runCheck([]string{"--json", "-render=false", dir}) })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("stdout is not one JSON object (exit %d): %v\n%s", code, err, out)
	}
	var got []string
	for _, d := range r.Diagnostics {
		if !strings.HasPrefix(d.ID, "REQ") {
			continue
		}
		rel := d.File
		if i := strings.LastIndex(rel, "/"); i >= 0 {
			rel = rel[i+1:]
		}
		got = append(got, d.ID+" "+rel+":"+strconv.Itoa(d.Line)+" "+d.Message)
	}
	sort.Strings(got)
	return got, r
}

func oneOf(t *testing.T, got []string, id, at, msg string) {
	t.Helper()
	for _, g := range got {
		if strings.HasPrefix(g, id+" "+at) && strings.Contains(g, msg) {
			return
		}
	}
	t.Errorf("want %s at %s containing %q, got:\n%s", id, at, msg, strings.Join(got, "\n"))
}

// The narrative's requirements against the task's 25 hidden tests: with
// the allow: on R1.3 (a pointer to R2 and R3), check says nothing about
// requirements; without it, exactly R1.3 is uncovered (REQ005).
func TestRequirementsBoosterTrace(t *testing.T) {
	got, r := reqDiags(t, boosterWithRequirements(t, nil))
	if len(got) > 0 {
		t.Fatalf("with the allow: on R1.3, want no REQ diagnostic, got:\n%s", strings.Join(got, "\n"))
	}
	if r.Errors > 0 {
		t.Fatalf("the reference project with its requirements has %d errors: %+v", r.Errors, r.Diagnostics)
	}

	dir := boosterWithRequirements(t, func(dir string) {
		replaceIn(t, dir, "requirements.yaml", `allow: { REQ005: "a pointer to R2 and R3, whose tests check it" },`, "")
	})
	got, r = reqDiags(t, dir)
	if len(got) != 1 {
		t.Fatalf("without the allow:, want exactly one REQ diagnostic, got:\n%s", strings.Join(got, "\n"))
	}
	oneOf(t, got, "REQ005", "requirements.yaml:13", "requirement R1.3 (Auto) is not covered")
	for _, d := range r.Diagnostics {
		if d.ID == "REQ005" && (d.Severity != "warning" || d.Fix == "") {
			t.Errorf("REQ005 is a warning with a fix hint, got %+v", d)
		}
	}
}

// A test that cites a dropped requirement, one that does not exist or a
// parent is REQ004 at its line; one that nearly cites is REQ007.
func TestRequirementsCitations(t *testing.T) {
	dir := boosterWithRequirements(t, func(dir string) {
		appendFile(t, dir, "requirements.yaml", "  - { id: R10, dropped: \"rev C: remote start removed\" }\n")
		appendFile(t, dir, "booster_test.yaml", `
  - name: R10 remote start
    advance: 1s
  - name: R11 a requirement nobody wrote
    advance: 1s
  - name: R4 a parent
    advance: 1s
  - name: "R4.1: a colon"
    advance: 1s
  - name: R4.1 R4.2, a comma
    advance: 1s
`)
	})
	got, _ := reqDiags(t, dir)
	b, _ := os.ReadFile(filepath.Join(dir, "booster_test.yaml"))
	line := func(name string) string {
		for i, l := range strings.Split(string(b), "\n") {
			if strings.Contains(l, name) {
				return "booster_test.yaml:" + strconv.Itoa(i+1)
			}
		}
		t.Fatalf("no test %q", name)
		return ""
	}
	oneOf(t, got, "REQ004", line("R10 remote start"), "cites R10, which was dropped (rev C: remote start removed)")
	oneOf(t, got, "REQ004", line("R11 a requirement"), "cites R11, which requirements.yaml does not have")
	oneOf(t, got, "REQ004", line("R4 a parent"), "cites R4, which has children: cite R4.1 or R4.2")
	oneOf(t, got, "REQ007", line("R4.1: a colon"), `"R4.1:" is not cited as a requirement: write it as R4.1`)
	oneOf(t, got, "REQ007", line("R4.1 R4.2, a comma"), `"R4.2," is not cited`)
}

// A verify: fat requirement no test cites is never REQ005; the same
// requirement to be verified by test is.
func TestRequirementsFAT(t *testing.T) {
	const fat = `  - { id: R20, title: Panel lamp test, text: "Every panel lamp lights on a lamp test.", verify: fat, how: "Press lamp test and watch every lamp light." }` + "\n"
	got, _ := reqDiags(t, boosterWithRequirements(t, func(dir string) { appendFile(t, dir, "requirements.yaml", fat) }))
	if len(got) > 0 {
		t.Fatalf("a FAT requirement no test cites is not REQ005, got:\n%s", strings.Join(got, "\n"))
	}
	asTest := strings.Replace(fat, `, verify: fat, how: "Press lamp test and watch every lamp light."`, "", 1)
	got, _ = reqDiags(t, boosterWithRequirements(t, func(dir string) { appendFile(t, dir, "requirements.yaml", asTest) }))
	if len(got) != 1 {
		t.Fatalf("want one REQ005 on R20, got:\n%s", strings.Join(got, "\n"))
	}
	oneOf(t, got, "REQ005", "requirements.yaml:", "requirement R20 (Panel lamp test) is not covered")
}

// A test file that does not load is REQ008, and holds REQ005 back: no
// flood of uncovered requirements with no cause.
func TestRequirementsBrokenSuiteHoldsBackREQ005(t *testing.T) {
	dir := boosterWithRequirements(t, func(dir string) {
		replaceIn(t, dir, "requirements.yaml", `allow: { REQ005: "a pointer to R2 and R3, whose tests check it" },`, "")
		writeFile(t, dir, "broken_test.yaml", "tests:\n  - name: R1.1 broken\n    advance: [not a duration\n")
	})
	got, _ := reqDiags(t, dir)
	oneOf(t, got, "REQ008", "broken_test.yaml:0", "does not load")
	for _, g := range got {
		if strings.HasPrefix(g, "REQ005") {
			t.Errorf("a suite that does not load holds REQ005 back, got %s", g)
		}
	}
}

// check.disable takes REQ006 and refuses REQ005, which is silenced only on
// its requirement.
func TestRequirementsCheckDisable(t *testing.T) {
	dir := boosterWithRequirements(t, func(dir string) {
		appendFile(t, dir, "nautilus.yaml", "check: { disable: [REQ005] }\n")
	})
	out, code, _ := runCheckCaptured(dir)
	if code == 0 || !strings.Contains(out, "REQ005 is silenced on its requirement, not project-wide") {
		t.Errorf("check.disable REQ005 is refused, got exit %d:\n%s", code, out)
	}
	dir = boosterWithRequirements(t, func(dir string) {
		replaceIn(t, dir, "requirements.yaml", "id: R9, title: Alarm reset,", "id: R9, title: Alarm reset, unverified: true,")
	})
	got, _ := reqDiags(t, dir)
	oneOf(t, got, "REQ006", "requirements.yaml:", "requirement R9 is marked unverified")
	appendFile(t, dir, "nautilus.yaml", "check: { disable: [REQ006] }\n")
	if got, _ := reqDiags(t, dir); len(got) > 0 {
		t.Errorf("check.disable REQ006 switches it off, got:\n%s", strings.Join(got, "\n"))
	}
}

// equipment: and area: name the plant (REQ002); tags: and alarms: name what
// the project declares (REQ003).
func TestRequirementsPlantAndReferences(t *testing.T) {
	dir := boosterWithRequirements(t, func(dir string) {
		writeFile(t, dir, "plant.yaml", "areas:\n  - { id: Station, label: Station }\n")
		appendFile(t, dir, "nautilus.yaml", "plant: plant.yaml\n")
		appendFile(t, dir, "requirements.yaml", `  - { id: R30, text: "x", area: Statoin, allow: { REQ005: "fixture" } }
  - { id: R31, text: "y", area: Station, equipment: P201, allow: { REQ005: "fixture" } }
  - { id: R32, text: "z", tags: [DischargeSp, PT1O2], alarms: [NoSuchAlarm], allow: { REQ005: "fixture" } }
`)
	})
	got, _ := reqDiags(t, dir)
	oneOf(t, got, "REQ002", "requirements.yaml:", "area Statoin is not a plant.yaml area id (did you mean Station?)")
	oneOf(t, got, "REQ002", "requirements.yaml:", "equipment P201 is not a plant.yaml equipment id")
	oneOf(t, got, "REQ003", "requirements.yaml:", "tag PT1O2 is not declared (did you mean PT102?)")
	oneOf(t, got, "REQ003", "requirements.yaml:", "alarm NoSuchAlarm is not an alarm the project defines")
	for _, g := range got {
		if strings.Contains(g, "DischargeSp") {
			t.Errorf("a tag compares case aside, as plant.yaml's tag: does: %s", g)
		}
	}
	if len(got) != 4 {
		t.Errorf("want exactly four, got:\n%s", strings.Join(got, "\n"))
	}
}

// A project with no requirements: gets none of this: a test named like an
// ID means nothing there.
func TestRequirementsOffWithoutTheKey(t *testing.T) {
	dir := t.TempDir()
	if err := copyProject(filepath.Join(boosterDir, "reference"), dir); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "x_test.yaml", "tests:\n  - name: R99 nothing\n    advance: 1s\n  - name: \"R1: colon\"\n    advance: 1s\n")
	if got, _ := reqDiags(t, dir); len(got) > 0 {
		t.Errorf("without requirements:, want no REQ diagnostic, got:\n%s", strings.Join(got, "\n"))
	}
}

// naut build leaves the requirements file out, as it leaves the suites
// out, and the embedded project still loads: the manifest's requirements:
// names a file the controller never reads.
func TestBuildLeavesRequirementsOut(t *testing.T) {
	dir := boosterWithRequirements(t, nil)
	runner := filepath.Join(t.TempDir(), "runner")
	writeFile(t, filepath.Dir(runner), "runner", "FAKE-RUNNER")
	out := filepath.Join(t.TempDir(), "out")
	if _, err := emitBinary(runner, dir, out, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	off, ok := embeddedOffset(f, st.Size())
	if !ok {
		t.Fatal("no embedded project")
	}
	zr, err := zip.NewReader(io.NewSectionReader(f, off, st.Size()-16-off), st.Size()-16-off)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, zf := range zr.File {
		names[zf.Name] = true
	}
	if !names["nautilus.yaml"] || !names["duty.ld"] {
		t.Fatalf("the sources must still be embedded, got %v", names)
	}
	for _, n := range []string{"requirements.yaml", "booster_test.yaml"} {
		if names[n] {
			t.Errorf("the archive carries %s, which is dev-time", n)
		}
	}
	if _, err := project.Load(zr, ""); err != nil {
		t.Errorf("the embedded project must load without its requirements file: %v", err)
	}
}

// The example in AGENTS.md's requirements section is a file the checker
// takes, and its test names cite what they look like they cite.
func TestAgentsRequirementsExample(t *testing.T) {
	md := embeddedText("agents/requirements.md")
	blocks := strings.Split(md, "```yaml\n")
	if len(blocks) < 3 {
		t.Fatalf("want the file example and the test-name example, got %d blocks", len(blocks)-1)
	}
	file := blocks[1][:strings.Index(blocks[1], "```")]
	f, shape := reqs.Decode("requirements.yaml", []byte(file))
	if f == nil {
		t.Fatalf("the example does not decode: %v", shape)
	}
	tests := []reqs.TestRef{{File: "x_test.yaml", Line: 1, Name: "R4.1 low suction for 5 s stops the Auto pumps"}}
	if ps := reqs.Check(f, shape, reqs.Env{Tag: func(string) string { return "" }, Tests: tests}); len(ps) > 0 {
		t.Errorf("the example has problems: %v", ps)
	}
	names := blocks[2][:strings.Index(blocks[2], "```")]
	for _, want := range [][]string{{"R4.1"}, {"R4.2", "R9"}} {
		found := false
		for _, l := range strings.Split(names, "\n") {
			if i := strings.Index(l, "name: "); i >= 0 && reflect.DeepEqual(reqs.Cited(l[i+len("name: "):]), want) {
				found = true
			}
		}
		if !found {
			t.Errorf("no example test name cites %v:\n%s", want, names)
		}
	}
}

// Coverage uses today's skips: a requirement whose only test is skipped is
// uncovered, and once the skip's day has passed the test covers again.
func TestRequirementsSkipped(t *testing.T) {
	const r51 = "  - name: R5.1 high discharge pressure for 2 s stops Auto pumps and latches the alarm\n"
	skip := func(until string) func(dir string) {
		return func(dir string) {
			replaceIn(t, dir, "booster_test.yaml", r51, r51+"    skip: \"pressure sim under repair\"\n    skip-until: "+until+"\n")
		}
	}
	got, _ := reqDiags(t, boosterWithRequirements(t, skip("2999-12-31")))
	oneOf(t, got, "REQ005", "requirements.yaml:", "requirement R5.1 (High discharge trip) is not covered: only skipped tests cite it (booster_test.yaml:190)")
	got, _ = reqDiags(t, boosterWithRequirements(t, skip("2000-01-01")))
	for _, g := range got {
		if strings.HasPrefix(g, "REQ005") {
			t.Errorf("an expired skip runs again, so its test covers: %s", g)
		}
	}
}
