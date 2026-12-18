package deploy

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestProjectHasSTThroughLinkedProjectDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "a.st"), []byte("PROGRAM A\nEND_PROGRAM\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	if !projectHasST(dir) || !projectHasST(link) {
		t.Fatalf("a project with an .st file: real %v, through a link %v", projectHasST(dir), projectHasST(link))
	}
}
