package acceptance_test

// #1507: `skip: "<reason>"` switches a test off and the report says so. A
// skipped test is counted apart and never as passed; the reason is
// required; `skip-until:` ends the skip, after which the test runs again.

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/internal/project"
)

const skipProgram = `PROGRAM Main
VAR_EXTERNAL
    In  : BOOL;
    Out : BOOL;
END_VAR
Out := In;
END_PROGRAM`

func skipFS(suite string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml":  &fstest.MapFile{Data: []byte("tasks:\n  - program: main.st\ntags:\n  - { name: In, role: input, init: false }\n  - { name: Out, role: output, init: false }\n")},
		"main.st":        &fstest.MapFile{Data: []byte(skipProgram)},
		"skip_test.yaml": &fstest.MapFile{Data: []byte(suite)},
	}
}

func runSkip(t *testing.T, suite string, o ...acceptance.Option) ([]acceptance.Result, error) {
	t.Helper()
	fsys := skipFS(suite)
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	return acceptance.RunDir(fsys, proj.Runtime, o...)
}

var day = func(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d.Add(12 * time.Hour)
}

// a test that would FAIL, so a skip that ran it would show.
const brokenBody = "    steps:\n      - given: { In: true }\n        scans: 1\n        expect: { Out: false }\n"

func TestASkippedTestIsReportedSkippedNeverPassed(t *testing.T) {
	rs, err := runSkip(t, "tests:\n  - name: works\n    steps:\n      - given: { In: true }\n        scans: 1\n        expect: { Out: true }\n"+
		"  - name: off for now\n    skip: waiting for the new sensor\n"+brokenBody, acceptance.WithToday(day("2026-12-01")))
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 2 || !rs[0].Passed {
		t.Fatalf("results = %+v", rs)
	}
	s := rs[1]
	if !s.Skipped || s.Passed || s.Failure != nil || s.SkipReason != "waiting for the new sensor" {
		t.Fatalf("skipped result = %+v, want skipped, not passed, no failure, with its reason", s)
	}

	var text bytes.Buffer
	if failed := acceptance.Report(&text, rs, false); failed != 0 {
		t.Errorf("a skip counted as %d failure(s)", failed)
	}
	for _, want := range []string{
		"skip  off for now — waiting for the new sensor (skip_test.yaml:",
		"2 tests, 1 passed, 0 failed, 1 skipped",
	} {
		if !strings.Contains(text.String(), want) {
			t.Errorf("report missing %q:\n%s", want, text.String())
		}
	}

	var js bytes.Buffer
	if failed := acceptance.ReportJSON(&js, rs); failed != 0 {
		t.Errorf("JSON counted a skip as %d failure(s)", failed)
	}
	var ev []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(js.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		ev = append(ev, m)
	}
	if ev[0]["status"] != "passed" || ev[1]["status"] != "skipped" || ev[1]["passed"] != false || ev[1]["skipReason"] != "waiting for the new sensor" {
		t.Errorf("events = %v, want passed then skipped (passed:false, with the reason)", ev)
	}
}

func TestASkipOnTheFileSkipsEveryTestAndATestsOwnSkipWins(t *testing.T) {
	rs, err := runSkip(t, "skip: the rig is down\ntests:\n  - name: a\n"+brokenBody+"  - name: b\n"+brokenBody+"  - name: own\n    skip: its own reason\n"+brokenBody, acceptance.WithToday(day("2026-12-01")))
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 3 || !rs[0].Skipped || !rs[1].Skipped || rs[0].SkipReason != "the rig is down" || rs[2].SkipReason != "its own reason" {
		t.Fatalf("results = %+v", rs)
	}
}

func TestASkipRunsThroughItsLastDayThenTheTestRuns(t *testing.T) {
	suite := "tests:\n  - name: parked\n    skip: waiting for the sensor\n    skip-until: 2026-12-31\n" + brokenBody
	last, err := runSkip(t, suite, acceptance.WithToday(day("2026-12-31")))
	if err != nil {
		t.Fatal(err)
	}
	if !last[0].Skipped {
		t.Fatalf("on its last day the skip must still hold: %+v", last[0])
	}
	after, err := runSkip(t, suite, acceptance.WithToday(day("2027-01-01")))
	if err != nil {
		t.Fatal(err)
	}
	r := after[0]
	if r.Skipped || r.Passed || r.Failure == nil || r.SkipExpired != "2026-12-31" {
		t.Fatalf("after the day the test must run and fail, noting the expiry: %+v", r)
	}
	var text bytes.Buffer
	if failed := acceptance.Report(&text, after, false); failed != 1 {
		t.Errorf("failed = %d, want 1", failed)
	}
	if !strings.Contains(text.String(), "skip on \"parked\" expired on 2026-12-31") {
		t.Errorf("report does not say the skip expired:\n%s", text.String())
	}
}

func TestRunSkippedRunsTheSkippedTests(t *testing.T) {
	rs, err := runSkip(t, "tests:\n  - name: parked\n    skip: why\n"+brokenBody, acceptance.WithToday(day("2026-12-01")), acceptance.WithRunSkipped())
	if err != nil {
		t.Fatal(err)
	}
	if rs[0].Skipped || rs[0].Failure == nil {
		t.Fatalf("-no-skip must run it: %+v", rs[0])
	}
}

func TestASkipNeedsAReasonAndASkipUntilNeedsASkip(t *testing.T) {
	for _, c := range []struct{ name, suite, want string }{
		{"empty reason", "tests:\n  - name: x\n    skip: \"\"\n" + brokenBody, "skip: needs a reason"},
		{"blank reason", "tests:\n  - name: x\n    skip: \"  \"\n" + brokenBody, "skip: needs a reason"},
		{"file empty reason", "skip: \"\"\ntests:\n  - name: x\n" + brokenBody, "skip: needs a reason"},
		{"until alone", "tests:\n  - name: x\n    skip-until: 2026-12-31\n" + brokenBody, "skip-until: has nothing to expire"},
		{"bad date", "tests:\n  - name: x\n    skip: why\n    skip-until: soon\n" + brokenBody, "bad date"},
	} {
		_, err := runSkip(t, c.suite)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want one containing %q", c.name, err, c.want)
		}
	}
}

func TestExpiredSkipsListsOnlyTheRunOutOnes(t *testing.T) {
	fsys := skipFS("tests:\n  - name: old\n    skip: r1\n    skip-until: 2026-01-01\n" + brokenBody +
		"  - name: live\n    skip: r2\n    skip-until: 2099-01-01\n" + brokenBody + "  - name: forever\n    skip: r3\n" + brokenBody)
	s, err := acceptance.LoadSuite(fsys, "skip_test.yaml")
	if err != nil {
		t.Fatal(err)
	}
	got := acceptance.ExpiredSkips(s, day("2026-12-01"))
	if len(got) != 1 || got[0].Test != "old" || got[0].Until != "2026-01-01" || got[0].Reason != "r1" {
		t.Fatalf("expired = %+v, want only \"old\"", got)
	}
}
