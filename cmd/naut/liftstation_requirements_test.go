package main

import (
	"strings"
	"testing"
)

// The lift station is the dogfooded example of the requirements file
// (#1730 slice 3): every one of its 16 leaf requirements is cited by a
// passing test, it allows no REQ warning, and `naut check` stays silent.
func TestLiftStationRequirementsAllCovered(t *testing.T) {
	const dir = "../../examples/lift-station"
	out, stderr, code := nautTest(t, dir)
	if code != 0 {
		t.Fatalf("naut test exit %d\n%s%s", code, out, stderr)
	}
	if want := "requirements: 23, 16 leaves: 16 passed\n"; !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, reqTail(out))
	}
	cout, cerr, ccode := captureOutErr(t, func() int { return runCheck([]string{"-render=false", dir}) })
	if ccode != 0 {
		t.Fatalf("naut check exit %d\n%s%s", ccode, cout, cerr)
	}
	if strings.Contains(strings.ToLower(cout+cerr), "warning") || strings.Contains(cout+cerr, "REQ0") {
		t.Errorf("naut check should be silent on the lift station:\n%s%s", cout, cerr)
	}
}
