package main

// #1507 at the command: -fail-on-skip, -no-skip, and the naut check warning
// for a skip whose day has passed.

import (
	"strings"
	"testing"
	"time"
)

func skipCmdProject(t *testing.T, suite string) string {
	return claimsProject(t, map[string]string{
		"nautilus.yaml": "tasks:\n  - program: main.st\ntags:\n  - { name: In, role: input, init: false }\n  - { name: Out, role: output, init: false }\n",
		"main.st":       claimsProgram,
		"a_test.yaml":   suite,
	})
}

const skipBroken = "    steps:\n      - given: { In: true }\n        scans: 1\n        expect: { Out: false }\n"

func TestNautTestSkipExitCodes(t *testing.T) {
	dir := skipCmdProject(t, "tests:\n  - name: parked\n    skip: waiting for the sensor\n"+skipBroken)
	for _, c := range []struct {
		args []string
		want int
	}{
		{[]string{dir}, 0},                  // a skip is not a failure
		{[]string{"-fail-on-skip", dir}, 1}, // unless CI asks
		{[]string{"-no-skip", dir}, 1},      // run it anyway: it fails
		{[]string{"-json", dir}, 0},
	} {
		if got := runTest(c.args); got != c.want {
			t.Errorf("naut test %v = %d, want %d", c.args, got, c.want)
		}
	}
}

func TestCheckWarnsOnAnExpiredSkip(t *testing.T) {
	dir := skipCmdProject(t, "tests:\n  - name: old\n    skip: waiting for the sensor\n    skip-until: 2026-01-31\n"+skipBroken+
		"  - name: fresh\n    skip: later\n    skip-until: 2099-01-01\n"+skipBroken)
	got := expiredSkipWarnings(dir, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	if len(got) != 1 || !strings.HasPrefix(got[0], "a_test.yaml:2: warning:") || !strings.Contains(got[0], `"old" expired on 2026-01-31`) {
		t.Fatalf("warnings = %q, want one for \"old\" at a_test.yaml:2", got)
	}
}
