package stproject

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestAnalysisOverlayThroughLinkedProjectDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	dir := t.TempDir()
	// A kept rung is the one thing the overlay rewrites.
	src := "PROGRAM A\nVAR_EXTERNAL\n    Done : BOOL;\nEND_VAR\nLD\n  RUNG keep (* @logix verbatim text: 'OTE(Done);', operands: 'Done', reason: 'kept' *)\nEND_LD\nEND_PROGRAM\n"
	if err := os.WriteFile(filepath.Join(dir, "A.ld"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	real, viaLink := AnalysisOverlay(dir, nil), AnalysisOverlay(link, nil)
	if len(real) != 1 || len(viaLink) != 1 {
		t.Fatalf("overlay holds %d files for the real path, %d through the link", len(real), len(viaLink))
	}
	if _, ok := viaLink[filepath.Join(link, "A.ld")]; !ok {
		t.Fatalf("overlay keys through the link: %v", viaLink)
	}
}
