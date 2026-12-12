package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

func diffJSON(t *testing.T, dir, upload string) (diff.JSONReport, string, int) {
	t.Helper()
	var out string
	code := 0
	captureStderr(t, func() int {
		out = captureStdout(t, func() int {
			code = runLogixDiff([]string{"--project", dir, "--json", upload})
			return code
		})
		return code
	})
	var rep diff.JSONReport
	if err := json.Unmarshal([]byte(out), &rep); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, out)
	}
	return rep, out, code
}

// --json lists every item (SAME too, without -v), ok follows the exit code,
// and the cause of a refusal is in the object.
func TestLogixDiffJSON(t *testing.T) {
	dir := writeDiffProject(t, oneTask)
	up := filepath.Join(t.TempDir(), "up.L5X")
	if code := runLogixWrite([]string{filepath.Join(dir, "Fill.ld"), "-o", up}); code != 0 {
		t.Fatalf("write: %d", code)
	}
	rep, _, code := diffJSON(t, dir, up)
	if code != 0 || !rep.OK || !rep.Complete || rep.Schema != diff.JSONSchema {
		t.Fatalf("clean round trip: code=%d %+v", code, rep)
	}
	if rep.Summary.Same == 0 || len(rep.Items) != rep.Summary.Same+rep.Summary.EquivalentText {
		t.Errorf("every item must be listed, SAME included: %+v", rep.Summary)
	}

	raw, _ := os.ReadFile(up)
	bad := filepath.Join(t.TempDir(), "bad.L5X")
	os.WriteFile(bad, []byte(strings.Replace(string(raw), "Step", "Stop", 1)), 0o644)
	rep, _, code = diffJSON(t, dir, bad)
	if code != 1 || rep.OK || !rep.Complete || rep.Summary.Changed == 0 {
		t.Fatalf("changed: code=%d %+v", code, rep)
	}

	two := writeDiffProject(t, "tasks:\n  - program: Fill.ld\n    scan: 250ms\n  - program: Other.ld\n    scan: 500ms\n")
	rep, _, code = diffJSON(t, two, up)
	if code != 3 || rep.OK || rep.Complete || !strings.Contains(rep.Cause, "exactly one task") {
		t.Fatalf("refused: code=%d %+v", code, rep)
	}
}
