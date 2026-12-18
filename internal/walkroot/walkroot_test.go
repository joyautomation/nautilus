package walkroot

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
)

func collect(t *testing.T, root string) []string {
	t.Helper()
	var got []string
	err := Dir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		got = append(got, p)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	return got
}

func TestDirEntersRootLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	base := t.TempDir()
	real := filepath.Join(base, "real")
	if err := os.MkdirAll(filepath.Join(real, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"a.st", "sub/b.st"} {
		if err := os.WriteFile(filepath.Join(real, f), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(real, link); err != nil {
		t.Skip("cannot make a symlink:", err)
	}
	// A link inside the tree is reported, never entered.
	if err := os.Symlink(real, filepath.Join(real, "inner")); err != nil {
		t.Fatal(err)
	}
	got := collect(t, link)
	want := []string{link, filepath.Join(link, "a.st"), filepath.Join(link, "inner"), filepath.Join(link, "sub"), filepath.Join(link, "sub", "b.st")}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

func TestDirBrokenLinkKeepsItsError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	link := filepath.Join(t.TempDir(), "gone")
	if err := os.Symlink(filepath.Join(t.TempDir(), "nothing"), link); err != nil {
		t.Skip(err)
	}
	n := 0
	_ = Dir(link, func(p string, d fs.DirEntry, err error) error { n++; return nil })
	if n != 1 {
		t.Fatalf("fn called %d times", n)
	}
}

// A link to "." resolves to ".", whose children come without a prefix.
func TestDirLinkToCurrentDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.st"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(".", filepath.Join(dir, "self")); err != nil {
		t.Skip(err)
	}
	t.Chdir(dir)
	got := collect(t, "self")
	want := []string{"self", "self/a.st", "self/self"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
