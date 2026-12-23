//go:build unix

package hmibuild

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
)

// A named pipe is not served: opening one that nobody writes to does not return.
func TestFinishedOpensNoPipe(t *testing.T) {
	t.Parallel()
	box := ownTree(t, map[string]string{"proj/build/index.html": "in", "proj/build/link": "-> pipe"})
	if err := syscall.Mkfifo(filepath.Join(box, "proj/build/pipe"), 0o644); err != nil {
		t.Skip("no named pipes here:", err)
	}
	var told []string
	f := Finished(filepath.Join(box, "proj"), filepath.Join(box, "proj/build"), nil, nil, func(n string, why Refusal) { told = append(told, n+": "+string(why)) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, n := range []string{"pipe", "link", "pipe"} {
			if _, err := f.Open(n); !errors.Is(err, fs.ErrPermission) {
				t.Errorf("%s: %v", n, err)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("opening a pipe does not return")
	}
	if want := []string{"pipe: " + string(NotAFile), "link: " + string(NotAFile)}; !slices.Equal(told, want) {
		t.Errorf("told %q, want %q", told, want)
	}
}
