package main

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

// naut build packs a file linked in from outside the project, and says so,
// once per link; a link that stays inside the project says nothing.
func TestBuildNamesPackedLinksOutOfProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	base, err := filepath.EvalSymlinks(writeFiles(t, map[string]string{
		"p/nautilus.yaml": "name: p\ntasks:\n  - program: program.st\n",
		"p/program.st":    "PROGRAM P\nEND_PROGRAM",
		"shared/b.st":     "PROGRAM B\nEND_PROGRAM\n",
		"p-other/c.st":    "PROGRAM C\nEND_PROGRAM\n",
		"runner":          "RUNNER",
		"shared/key.pem":  "-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n",
	}))
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(base, "p")
	for name, to := range map[string]string{
		"out.st":     "../shared/b.st",
		"sibling.st": "../p-other/c.st", // shares the project's name as a prefix
		"in.st":      "program.st",
		"key.pem":    "../shared/key.pem", // never packed, so never named
		"hop.st":     "out.st",            // leads out by way of another link
	} {
		if err := os.Symlink(to, filepath.Join(proj, name)); err != nil {
			t.Skip("cannot make a symlink:", err)
		}
	}
	var packed []string // the archive's entries, from the last build
	warnings := func(dir string) string {
		bin := filepath.Join(t.TempDir(), "out")
		out, code := captureStderr(t, func() int {
			if _, err := emitBinary(filepath.Join(base, "runner"), dir, bin, "", nil, nil); err != nil {
				t.Error(err)
				return 1
			}
			return 0
		})
		if code != 0 {
			t.Fatal(out)
		}
		packed = entries(t, bin)
		return out
	}
	line := func(link, to string) string {
		return `naut build: packing "` + link + `", a link to "` + filepath.Join(base, to) + `" outside the project` + "\n"
	}
	want := line("hop.st", "shared/b.st") + line("out.st", "shared/b.st") + line("sibling.st", "p-other/c.st")
	if got := warnings(proj); got != want {
		t.Errorf("warnings:\n%s\nwant:\n%s", got, want)
	}
	// Named, not refused: what is linked in still ships.
	wantPacked := []string{"hop.st", "in.st", "nautilus.yaml", "out.st", "program.st", "sibling.st"}
	if !slices.Equal(packed, wantPacked) {
		t.Errorf("packed %v, want %v", packed, wantPacked)
	}
	// The project directory reached through a link, or named relatively, is
	// the same project: its own files are not outside it.
	if got := warnings(linkTo(t, proj)); got != want {
		t.Errorf("through a linked project dir:\n%s\nwant:\n%s", got, want)
	}
	t.Chdir(proj)
	if got := warnings("."); got != want {
		t.Errorf("from inside the project:\n%s\nwant:\n%s", got, want)
	}
	t.Chdir(linkTo(t, proj))
	if got := warnings("."); got != want {
		t.Errorf("from inside a linked project dir:\n%s\nwant:\n%s", got, want)
	}
}

// A link to a directory is not followed into the archive: the build fails on it.
func TestBuildStillFailsOnADirLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	base := writeFiles(t, map[string]string{
		"p/nautilus.yaml": "name: p\ntasks:\n  - program: program.st\n",
		"p/program.st":    "PROGRAM P\nEND_PROGRAM",
		"shared/b.st":     "PROGRAM B\nEND_PROGRAM\n",
		"runner":          "RUNNER",
	})
	if err := os.Symlink("../shared", filepath.Join(base, "p", "lib")); err != nil {
		t.Skip("cannot make a symlink:", err)
	}
	_, err := emitBinary(filepath.Join(base, "runner"), filepath.Join(base, "p"), filepath.Join(t.TempDir(), "out"), "", nil, nil)
	if err == nil {
		t.Fatal("built with a link to a directory in the project")
	}
}

// entries lists the files of a built binary's archive, sorted.
func entries(t *testing.T, bin string) []string {
	t.Helper()
	f, err := os.Open(bin)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	off, ok := embeddedOffset(f, st.Size())
	if !ok {
		t.Fatal("no embedded project")
	}
	zr, err := zip.NewReader(io.NewSectionReader(f, off, st.Size()-16-off), st.Size()-16-off)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range zr.File {
		names = append(names, e.Name)
	}
	slices.Sort(names)
	return names
}
