package main

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

// linkTo makes a link to dir next to it, with the link's name.
func linkTo(t *testing.T, dir string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("a symlink needs privileges on Windows")
	}
	link := filepath.Join(t.TempDir(), "current")
	if err := os.Symlink(dir, link); err != nil {
		t.Skip("cannot make a symlink:", err)
	}
	return link
}

// `naut check` on a project directory reached through a link finds every
// file the real path finds. Before, it found none under the link and said ok.
func TestCheckThroughLinkedProjectDir(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"nautilus.yaml": "name: p\ntasks:\n  - program: a.st\n",
		"a.st":          "PROGRAM A\nEND_PROGRAM\n",
		"sub/b.st":      "PROGRAM B\nEND_PROGRAM\n",
	})
	link := linkTo(t, dir)
	outReal, codeReal := capture(t, func() int { return runCheck([]string{dir}) })
	outLink, codeLink := capture(t, func() int { return runCheck([]string{link}) })
	if codeReal != codeLink || !strings.Contains(outReal, "2 file(s)") {
		t.Fatalf("real: exit %d\n%s\nlink: exit %d\n%s", codeReal, outReal, codeLink, outLink)
	}
	if got, want := strings.ReplaceAll(outLink, link, dir), outReal; got != want {
		t.Fatalf("through the link:\n%s\nreal path:\n%s", outLink, outReal)
	}
}

func TestControllerScopedThroughLinkedProjectDir(t *testing.T) {
	ok := "    controller-scoped:\n      - { name: Step }\n"
	dir := writeFiles(t, map[string]string{"nautilus.yaml": fillManifest("http://127.0.0.1:1", ok), "Fill.ld": fillLadder})
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	link := linkTo(t, dir)
	if got := undeclaredControllerScoped(link, m); len(got) != len(undeclaredControllerScoped(dir, m)) {
		t.Fatalf("through the link: %v", got)
	}
	// Step is declared by Fill: with the walk reading nothing it would be refused.
	if got := undeclaredControllerScoped(link, m); len(got) != 0 {
		t.Fatalf("a declared entry refused through the link: %v", got)
	}
}

func TestMigratableThroughLinkedProjectDir(t *testing.T) {
	dir := writeFiles(t, map[string]string{"nautilus.yaml": "name: p\n", "a.st": "PROGRAM A\nEND_PROGRAM\n", "sub/b.st": "PROGRAM B\nEND_PROGRAM\n"})
	link := linkTo(t, dir)
	real, _, err := migratable(dir, nil, nil)
	if err != nil || len(real) < 3 {
		t.Fatalf("real path: %v %v", real, err)
	}
	got, _, err := migratable(link, nil, nil)
	if err != nil || len(got) != len(real) {
		t.Fatalf("through the link: %d files, real path %d (%v)", len(got), len(real), err)
	}
}

func TestBuildThroughLinkedProjectDir(t *testing.T) {
	dir := writeFiles(t, map[string]string{"nautilus.yaml": "name: p\ntasks:\n  - program: program.st\n", "program.st": "PROGRAM P\nEND_PROGRAM", "sub/b.st": "PROGRAM B\nEND_PROGRAM\n"})
	runner := filepath.Join(t.TempDir(), "runner")
	if err := os.WriteFile(runner, []byte("RUNNER"), 0o755); err != nil {
		t.Fatal(err)
	}
	build := func(proj string) []byte {
		out := filepath.Join(t.TempDir(), "out")
		if _, err := emitBinary(runner, proj, out, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	real, viaLink := build(dir), build(linkTo(t, dir))
	if !bytes.Equal(real, viaLink) {
		t.Fatalf("a binary built through the link is %d bytes, from the real path %d", len(viaLink), len(real))
	}
}

// A project directory called vendor or node_modules is the one the user
// named: it is checked and built, not skipped whole.
func TestRootNamedLikeASkippedDirIsNotSkipped(t *testing.T) {
	files := map[string]string{"nautilus.yaml": "name: p\ntasks:\n  - program: program.st\n", "program.st": "PROGRAM P\nEND_PROGRAM", "extra.st": "PROGRAM E\nEND_PROGRAM\n"}
	for _, name := range []string{"vendor", "node_modules"} {
		root := filepath.Join(writeFiles(t, nil), name)
		for f, body := range files {
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, f), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out, code := capture(t, func() int { return runCheck([]string{root}) })
		if code != 0 || !strings.Contains(out, "2 file(s)") {
			t.Fatalf("check of a directory called %s: exit %d\n%s", name, code, out)
		}
		runner := filepath.Join(t.TempDir(), "runner")
		os.WriteFile(runner, []byte("RUNNER"), 0o755)
		out1 := filepath.Join(t.TempDir(), "out")
		if _, err := emitBinary(runner, root, out1, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		plain := writeFiles(t, files)
		out2 := filepath.Join(t.TempDir(), "out")
		if _, err := emitBinary(runner, plain, out2, "", nil, nil); err != nil {
			t.Fatal(err)
		}
		a, _ := os.ReadFile(out1)
		b, _ := os.ReadFile(out2)
		if !bytes.Equal(a, b) {
			t.Fatalf("a build of a directory called %s holds different files than the same project elsewhere (%d vs %d bytes)", name, len(a), len(b))
		}
	}
}

// A project directory that is itself a key store (own/private in it) ships
// no key: not a PEM one, which pemPrivateKey would catch anywhere, and not a
// DER one, which only the store check keeps out.
func TestRootThatIsAKeyStoreShipsNoKey(t *testing.T) {
	root := writeFiles(t, map[string]string{
		"nautilus.yaml":       "name: p\ntasks:\n  - program: program.st\n",
		"program.st":          "PROGRAM P\nEND_PROGRAM",
		"own/private/key.der": "\x30\x82\x04\xa4DERKEYBYTES",
	})
	runner := filepath.Join(t.TempDir(), "runner")
	os.WriteFile(runner, []byte("RUNNER"), 0o755)
	out := filepath.Join(t.TempDir(), "out")
	if _, err := emitBinary(runner, root, out, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	st, _ := f.Stat()
	off, ok := embeddedOffset(f, st.Size())
	if !ok {
		t.Fatal("no embedded project")
	}
	zr, err := zip.NewReader(io.NewSectionReader(f, off, st.Size()-16-off), st.Size()-16-off)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range zr.File {
		if strings.Contains(e.Name, "private") || strings.HasSuffix(e.Name, ".der") {
			t.Fatalf("the binary carries %s", e.Name)
		}
	}
	if len(zr.File) == 0 {
		t.Fatal("nothing was built in")
	}
}
