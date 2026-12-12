package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An FBD project's own program tags are rendered and compared, not only its
// routine: an upload
// whose program tag differs from what the writer sends is CHANGED on that
// tag, and the report no longer says the declarations are not rendered.
func TestLogixDiffFBDComparesDeclarations(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	up := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(oneTaskFBD), 0o644); err != nil {
		t.Fatal(err)
	}
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
	out, errOut, _ := diffRun(t, dir, up)
	if strings.Contains(out, "REFUSED         tag Line.") || strings.Contains(errOut, "program tags are not rendered") {
		t.Fatalf("the program's own tags are not rendered:\n%s", out)
	}
	// The same upload with the program tag's access changed: CHANGED, on the tag.
	bad := strings.Replace(oneTaskFBD, `ExternalAccess="Read Only"`, `ExternalAccess="None"`, 1)
	if bad == oneTaskFBD {
		t.Fatal("fixture has no Read Only tag to change")
	}
	upBad := filepath.Join(t.TempDir(), "bad.L5X")
	os.WriteFile(upBad, []byte(bad), 0o644)
	out, _, code := diffRun(t, dir, upBad)
	_ = code
	if !strings.Contains(out, "CHANGED         tag Line.Level") {
		t.Fatalf("no CHANGED on tag Line.Level:\n%s", out)
	}
}
