//go:build unix

package project

import (
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A pipe made after the walk: opening one that nobody writes to does not
// return, and naut run would hang on it.
func TestSimDirFSOpensNoPipe(t *testing.T) {
	proj := t.TempDir()
	enterForTest(t, proj)
	if err := syscall.Mkfifo(filepath.Join(proj, "p.st"), 0o600); err != nil {
		t.Skip("no pipes here:", err)
	}
	writeTree(t, proj, map[string]string{"link.st": "-> p.st"})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, name := range []string{"p.st", "link.st"} {
			if b, err := fs.ReadFile(DirFS(proj), name); err == nil {
				t.Errorf("%s was read: %q", name, b)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the read of a pipe does not return")
	}
}
