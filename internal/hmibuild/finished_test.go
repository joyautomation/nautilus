package hmibuild

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFinishedServesTheProjectsFiles(t *testing.T) {
	t.Parallel()
	box := ownTree(t, map[string]string{
		"out/x.txt": "out", "out/deep/x.txt": "out", "shared/x.txt": "shared", "shared/.git/config": "git", "link": "-> proj",
		"proj/static/x.txt": "in", "proj/.git/config": "git", "proj/away": "-> ../out", "proj/gitdir": "-> .git", "proj/also": "-> build",
		"proj/build/index.html": "in", "proj/build/a/b.js": "in", "proj/build/.GIT/config": "git",
		"proj/build/in.txt": "-> a/b.js", "proj/build/indir": "-> a", "proj/build/out.txt": "-> ../../out/x.txt",
		"proj/build/outdir": "-> ../../out", "proj/build/gone": "-> ../../nothing", "proj/build/static.txt": "-> ../static/x.txt", "proj/build/static": "-> ../static",
		"proj/build/git": "-> ../.git/config", "proj/build/shared.txt": "-> ../../shared/x.txt", "proj/build/loop": "-> loop", "proj/keys/own.key": "key", "proj/build/own": "-> ../keys/own.key", "proj/build/sharedgit": "-> ../../shared/.git/config",
	})
	if err := os.Symlink(filepath.Join(box, "proj/build/index.html"), filepath.Join(box, "proj/build/abs.txt")); err != nil {
		t.Fatal(err)
	}
	const refused, none = "refused", "none"
	for _, c := range []struct{ dir, name, want string }{
		{"proj/build", "index.html", "in"}, {"proj/build", "a/b.js", "in"},
		{"proj/build", "in.txt", "in"}, {"proj/build", "indir/b.js", "in"}, {"proj/build", "abs.txt", "in"},
		{"proj/build", "static.txt", "in"}, {"proj/build", "static/x.txt", "in"}, {"link/build", "static.txt", "in"}, {"proj/build", "static/missing", none},
		{"link/build", "index.html", "in"}, {"link/build", "in.txt", "in"}, {"proj/also", "index.html", "in"},
		{"proj/build", "missing", none}, {"proj/build", "index.html/x", none}, {"proj/none", "x", none},
		{"proj/build", "out.txt", refused}, {"link/build", "out.txt", refused},
		{"proj/build", "outdir/x.txt", refused}, {"proj/build", "outdir/deep/x.txt", refused}, {"proj/build", "outdir/missing", refused},
		{"proj/build", "gone", refused}, {"proj/build", "loop", refused},
		{"proj/build", "git", refused}, {"proj/build", ".GIT/config", refused}, {"proj/build", "shared.txt", refused},
		{"proj/away", ".", refused}, {"proj/away", "x.txt", refused}, {"proj/gitdir", "config", refused}, {"proj/.git", "config", refused}, {"proj", ".git/config", refused},
	} {
		raw, err := fs.ReadFile(Finished(filepath.Join(box, filepath.Dir(c.dir)), filepath.Join(box, c.dir), nil, nil, nil), c.name)
		got := string(raw)
		switch {
		case errors.Is(err, fs.ErrPermission):
			got = refused
		case errors.Is(err, fs.ErrNotExist):
			got = none
		case err != nil:
			got = err.Error()
		}
		if c.dir == "proj" { // the project itself is the directory
			if _, err := fs.ReadFile(Finished(filepath.Join(box, "proj"), filepath.Join(box, "proj"), nil, nil, nil), c.name); errors.Is(err, fs.ErrPermission) {
				got = refused
			}
		}
		if got != c.want {
			t.Errorf("%s of %s: %q, want %q", c.name, c.dir, got, c.want)
		}
	}

	// A shared directory is served too, but not the project's .git by way of it.
	var told []string
	f := Finished(filepath.Join(box, "proj"), filepath.Join(box, "proj/build"), []string{filepath.Join(box, "shared"), filepath.Join(box, "proj/.git")},
		func(real string) bool { return filepath.Base(real) == "own.key" }, func(n string, why Refusal) { told = append(told, n+": "+string(why)) })
	if raw, err := fs.ReadFile(f, "shared.txt"); string(raw) != "shared" {
		t.Errorf("shared.txt: %q, %v", raw, err)
	}
	for _, n := range []string{"git", "outdir/x.txt", "outdir/missing", "git", "out.txt", "sharedgit", "gone", "loop", "own"} {
		if _, err := f.Open(n); !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s: %v", n, err)
		}
	}
	// each link once, whatever is asked for behind it
	if want := []string{"git: " + string(LeadsOut), "outdir: " + string(LeadsOut), "out.txt: " + string(LeadsOut), "sharedgit: " + string(LeadsOut),
		"gone: " + string(ToNothing), "loop: " + string(LeadsOut), "own: " + string(Private)}; !slices.Equal(told, want) {
		t.Errorf("told %q, want %q", told, want)
	}
}
