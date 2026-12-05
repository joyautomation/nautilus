package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// naut test's requirements block (docs/design/requirements.md §5).

const boosterAllowR13 = `allow: { REQ005: "a pointer to R2 and R3, whose tests check it" },`

// breakR42 makes one of R4.2's two tests fail.
func breakR42(t *testing.T, dir string) {
	replaceIn(t, dir, "booster_test.yaml",
		"      - given: { PT101: 50.0 }\n        advance: 40s\n        always:\n          - NOT P201_RunCmd AND NOT P202_RunCmd",
		"      - given: { PT101: 50.0 }\n        advance: 40s\n        always:\n          - P201_RunCmd")
}

func nautTest(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	return captureOutErr(t, func() int { return runTest(args) })
}

// The block the design shows: R1.3 not covered (no allow:), one of R4.2's
// two tests failing. A failed leaf and a not-covered one are listed;
// passed ones are counted.
func TestRequirementsTestBlock(t *testing.T) {
	dir := boosterWithRequirements(t, func(dir string) {
		replaceIn(t, dir, "requirements.yaml", boosterAllowR13, "")
		breakR42(t, dir)
	})
	out, _, code := nautTest(t, dir)
	if code != 1 {
		t.Errorf("a failing test exits 1, got %d", code)
	}
	for _, want := range []string{
		"25 tests, 24 passed, 1 failed\n\nrequirements: 26, 19 leaves: 17 passed, 1 failed, 1 not covered\n",
		"  FAIL   R4.2  Recovery after low suction (1 of 2 tests failed)\n",
		"  none   R1.3  Auto\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, reqTail(out))
		}
	}
	if strings.Contains(out, "  ok     R") {
		t.Errorf("a full run lists no passed leaf:\n%s", reqTail(out))
	}
}

// Coverage never changes the exit code; an allowed leaf is counted, not
// listed; a FAT leaf no test cites is FAT, never not covered.
func TestRequirementsTestBlockCounts(t *testing.T) {
	const fat = `  - { id: R20, title: Panel lamp test, text: "Every panel lamp lights on a lamp test.", verify: fat, how: "Press lamp test and watch every lamp light." }` + "\n"
	dir := boosterWithRequirements(t, func(dir string) { appendFile(t, dir, "requirements.yaml", fat) })
	out, _, code := nautTest(t, dir)
	if code != 0 {
		t.Errorf("every test passed: exit 0 whatever the coverage, got %d", code)
	}
	want := "requirements: 27, 20 leaves: 18 passed, 1 FAT, 1 allowed uncovered\n"
	if !strings.Contains(out, want) {
		t.Errorf("want %q in:\n%s", want, reqTail(out))
	}
	if strings.Contains(out, "none ") {
		t.Errorf("neither a FAT leaf nor an allowed one is listed as not covered:\n%s", reqTail(out))
	}

	// A skipped test covers nothing: R8's one test, skipped, leaves R8 not
	// covered.
	dir = boosterWithRequirements(t, func(dir string) {
		replaceIn(t, dir, "booster_test.yaml", "  - name: R8 the beacon shows a drive fault and a latched alarm\n",
			"  - name: R8 the beacon shows a drive fault and a latched alarm\n    skip: waiting for the beacon\n")
	})
	if out, _, _ = nautTest(t, dir); !strings.Contains(out, "  none   R8    Beacon (only skipped tests cite it)\n") {
		t.Errorf("a skipped test does not cover:\n%s", reqTail(out))
	}

	// -req of a leaf whose one test is skipped still shows it, not covered;
	// --no-skip runs that test, and it covers.
	if out, _, _ = nautTest(t, "-req", "R8", dir); !strings.Contains(out, "  none   R8    Beacon (only skipped tests cite it)\n") {
		t.Errorf("-req of a skipped-only leaf shows it:\n%s", reqTail(out))
	}
	if out, _, _ = nautTest(t, "-no-skip", dir); strings.Contains(out, "R8    Beacon") || !strings.Contains(out, "19 leaves: 18 passed, 1 allowed uncovered") {
		t.Errorf("-no-skip: the skipped test runs and covers R8:\n%s", reqTail(out))
	}

	// Without the allow:, an uncovered leaf still leaves the exit code alone.
	dir = boosterWithRequirements(t, func(dir string) { replaceIn(t, dir, "requirements.yaml", boosterAllowR13, "") })
	if out, _, code = nautTest(t, dir); code != 0 || !strings.Contains(out, "  none   R1.3  Auto\n") {
		t.Errorf("an uncovered leaf is listed and exits 0, got %d:\n%s", code, reqTail(out))
	}
}

// -req runs the tests that cite the IDs (a parent selects its leaves) and
// the block lists every leaf they cite with how many of its tests ran.
// -run narrows it further.
func TestRequirementsTestReq(t *testing.T) {
	dir := boosterWithRequirements(t, nil)
	out, _, code := nautTest(t, "-req", "R4", dir)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	for _, want := range []string{
		"4 tests, 4 passed, 0 failed\n\nrequirements cited by these tests: 3 leaves: 3 passed\n",
		"  ok     R4.1  Low suction trip (2 of 2 tests run)\n",
		"  ok     R9    Alarm reset (1 of 3 tests run)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if strings.Contains(out, "none ") {
		t.Errorf("a selection lists no not-covered line:\n%s", out)
	}

	out, _, _ = nautTest(t, "-req", "R4.1, R7.1", "-run", "suction", dir)
	if !strings.Contains(out, "2 tests, 2 passed") || !strings.Contains(out, "  ok     R4.1  Low suction trip (2 of 2 tests run)\n") {
		t.Errorf("-req and -run both apply:\n%s", out)
	}

	for _, c := range []struct{ arg, msg string }{
		{"R99", "requirements.yaml has no requirement R99"},
		{"R4,R99", "has no requirement R99"},
		{",", "give requirement IDs"},
	} {
		if _, errOut, code := nautTest(t, "-req", c.arg, dir); code != 2 || !strings.Contains(errOut, c.msg) {
			t.Errorf("-req %s: want exit 2 and %q, got %d %q", c.arg, c.msg, code, errOut)
		}
	}
}

// -list -req lists the selection and runs nothing; no match is exit 1
// with a message that names what was asked.
func TestRequirementsTestReqListAndNoMatch(t *testing.T) {
	dir := boosterWithRequirements(t, nil)
	out, _, code := nautTest(t, "-list", "-req", "R4.1", dir)
	if code != 0 || strings.Count(out, "\n") != 2 || !strings.Contains(out, `"name":"R4.1 the suction switch trips at once"`) || strings.Contains(out, "requirements") {
		t.Errorf("-list -req lists R4.1's two tests and no block, got %d:\n%s", code, out)
	}
	if _, errOut, code := nautTest(t, "-list", "-req", "R99", dir); code != 2 || !strings.Contains(errOut, "no requirement R99") {
		t.Errorf("-list -req of an unknown ID: want exit 2, got %d %q", code, errOut)
	}
	if _, errOut, code := nautTest(t, "-req", "R4.1", "-run", "nothing-matches", dir); code != 1 || !strings.Contains(errOut, `no test that cites R4.1 matched "nothing-matches"`) {
		t.Errorf("-req and -run matching nothing: got %d %q", code, errOut)
	}
}

func TestRequirementsTestReqUsage(t *testing.T) {
	plain := boosterWithRequirements(t, func(dir string) {
		replaceIn(t, dir, "nautilus.yaml", "\nrequirements: requirements.yaml\n", "\n")
	})
	if _, errOut, code := nautTest(t, "-req", "R4", plain); code != 2 || !strings.Contains(errOut, "names no requirements file") {
		t.Errorf("-req with no requirements: want exit 2, got %d %q", code, errOut)
	}
	if out, _, _ := nautTest(t, "-run", "R4.1", plain); strings.Contains(out, "requirements") {
		t.Errorf("no requirements: no block:\n%s", out)
	}
	dropped := boosterWithRequirements(t, func(dir string) {
		appendFile(t, dir, "requirements.yaml", "  - { id: R30, dropped: \"Rev D: gone\" }\n")
	})
	if _, errOut, code := nautTest(t, "-req", "R30", dropped); code != 2 || !strings.Contains(errOut, "R30 was dropped") {
		t.Errorf("-req of a dropped ID: want exit 2, got %d %q", code, errOut)
	}
}

// A file that does not load shows no block, one line instead, and leaves
// the exit code alone; -req cannot select from it.
func TestRequirementsTestBrokenFile(t *testing.T) {
	dir := boosterWithRequirements(t, func(dir string) {
		appendFile(t, dir, "requirements.yaml", "  - { id: R30, text: x, txet: y }\n")
	})
	out, _, code := nautTest(t, dir)
	if code != 0 {
		t.Errorf("exit %d", code)
	}
	if !strings.Contains(out, "\nrequirements: not shown, naut check reports REQ001 in requirements.yaml\n") || strings.Contains(out, "leaves") {
		t.Errorf("want the not-shown line and no block:\n%s", reqTail(out))
	}
	if _, errOut, code := nautTest(t, "-req", "R4", dir); code != 2 || !strings.Contains(errOut, "not shown, naut check reports REQ001") {
		t.Errorf("-req on a file that does not load: want exit 2, got %d %q", code, errOut)
	}
}

// --json: one event per leaf after the test events, with a type key and no
// name key, so both NDJSON readers (the eval's ParseTestJSON, pinned in its
// own test, and the extension's lookup by name) count only the tests.
func TestRequirementsTestJSON(t *testing.T) {
	dir := boosterWithRequirements(t, func(dir string) { breakR42(t, dir) })
	out, _, _ := nautTest(t, "-json", dir)
	var tests, reqEvents int
	var r42 map[string]any
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("not NDJSON: %q", line)
		}
		if ev["type"] == "requirement" {
			reqEvents++
			if _, named := ev["name"]; named {
				t.Errorf("a requirement event has no name key: %s", line)
			}
			if ev["requirement"] == "R4.2" {
				r42 = ev
			}
			continue
		}
		if reqEvents > 0 {
			t.Errorf("requirement events come after every test event: %s", line)
		}
		tests++
	}
	if tests != 25 || reqEvents != 19 {
		t.Errorf("want 25 test events and 19 requirement events, got %d and %d", tests, reqEvents)
	}
	if r42["status"] != "failed" || r42["tests"] != 2.0 || r42["ran"] != 2.0 || r42["failed"] != 1.0 {
		t.Errorf("R4.2's event: %v", r42)
	}
}

func reqTail(s string) string {
	if i := strings.Index(s, "\n25 tests"); i >= 0 {
		return s[i:]
	}
	return s
}
