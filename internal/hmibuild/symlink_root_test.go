package hmibuild

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// A project directory reached through a link is walked like the real one, by
// every walk of a project root in this package. Each file name below is the
// one thing a walk looks for.
func TestWalksThroughLinkedProjectDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	dir := t.TempDir()
	for name, body := range map[string]string{
		"a/p.mimic.json":         "{}",
		"a/Valve.component.json": `{"x":1}`,
		"a/Valve.svelte":         "<p/>",
		"package.json":           "{}",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip(err)
	}
	t.Run("Mimics", func(t *testing.T) {
		if got := Mimics(link); len(got) != 1 || got[0] != "a/p.mimic.json" {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("sidecarFiles", func(t *testing.T) {
		if got, _ := sidecarFiles(link, everywhere); len(got) != 1 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("componentSources", func(t *testing.T) {
		if got := componentSources(link); len(got["Valve"]) != 1 {
			t.Fatalf("got %v", got)
		}
	})
	t.Run("shadowProject", func(t *testing.T) {
		sh, cleanup, err := shadowProject(link)
		if err != nil {
			t.Fatal(err)
		}
		defer cleanup()
		if _, err := os.Stat(filepath.Join(sh, "a", "p.mimic.json")); err != nil {
			t.Fatalf("the shadow of a linked project lacks its mimic: %v", err)
		}
	})
}
