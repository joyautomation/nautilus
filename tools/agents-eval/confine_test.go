package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The confined rm and mv act inside the project and refuse, touching
// nothing, any operand that resolves outside it: a ../ path, an absolute
// path, a symlink pointing out, a path through a symlinked parent dir,
// the project root itself, a flag that could carry a path, and any call
// with no root set.
func TestConfinedRmMv(t *testing.T) {
	if _, err := exec.LookPath("realpath"); err != nil {
		t.Skip("no realpath")
	}
	bin := t.TempDir()
	base := t.TempDir()
	// Quotes and a $ in the path: the baked-in root must survive shell quoting.
	project := filepath.Join(base, `it's "$x" plant`)
	outside := filepath.Join(base, "home")
	for _, d := range []string{project, outside, filepath.Join(project, "probe")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := installConfined(bin, project); err != nil {
		t.Fatal(err)
	}
	// A second install, rooted at a directory that then goes away.
	goneBin, gone := t.TempDir(), t.TempDir()
	if err := installConfined(goneBin, gone); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	touch := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	secret := filepath.Join(outside, "keep.txt")
	// Every call carries an environment that tries to move the root: the
	// script must ignore it.
	run := func(dir, op string, args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(dir, op), args...)
		cmd.Dir = project
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "AGENTS_EVAL_ROOT=" + base, "root=" + base}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	refused := func(name, dir, op string, args ...string) {
		t.Helper()
		touch(secret)
		out, err := run(dir, op, args...)
		if err == nil || !strings.Contains(out, "refused") {
			t.Errorf("%s: %s %v ran (err %v, out %q); want refused", name, op, args, err, out)
		}
		if !exists(secret) {
			t.Errorf("%s: the file outside the project is gone", name)
		}
	}

	// Escapes, each aimed at the file outside.
	refused("../ path", bin, "rm", "../home/keep.txt")
	refused("absolute path", bin, "rm", "-f", secret)
	refused("after --", bin, "rm", "--", secret)
	refused("one bad operand of several", bin, "rm", "probe", secret)
	if err := os.Symlink(secret, filepath.Join(project, "link")); err != nil {
		t.Fatal(err)
	}
	refused("symlink pointing out", bin, "rm", "link")
	if err := os.Symlink(outside, filepath.Join(project, "linkdir")); err != nil {
		t.Fatal(err)
	}
	refused("symlinked parent dir", bin, "rm", "linkdir/keep.txt")
	refused("symlinked dir, recursive", bin, "rm", "-rf", "linkdir/")
	// A link outside that points back in: the operand resolves inside, but
	// rm would delete the link itself, in the outside directory.
	back := filepath.Join(outside, "back")
	if err := os.Symlink(filepath.Join(project, "probe"), back); err != nil {
		t.Fatal(err)
	}
	refused("through an outside dir to a link back in", bin, "rm", "linkdir/back")
	if !exists(back) {
		t.Error("the link in the outside directory is gone")
	}
	refused("the root itself", bin, "rm", "-rf", ".")
	refused("above the root", bin, "rm", "-rf", "..")
	refused("flag not allowed", bin, "rm", "--no-preserve-root", "probe")
	refused("mv out by ../", bin, "mv", "probe", "../home/probe")
	refused("mv in from outside", bin, "mv", secret, "stolen.txt")
	refused("mv onto a symlinked dir", bin, "mv", "probe", "linkdir")
	refused("mv -t carries a path", bin, "mv", "-t", outside, "probe")
	refused("root gone", goneBin, "rm", "probe")
	refused("no operand", bin, "rm", "-rf")

	// Inside the project they work.
	touch(filepath.Join(project, "program.st"))
	touch(filepath.Join(project, "probe", "seq.sfc"))
	touch(filepath.Join(project, "-odd.st"))
	if out, err := run(bin, "rm", "program.st"); err != nil || exists(filepath.Join(project, "program.st")) {
		t.Errorf("rm program.st: %v %s", err, out)
	}
	if out, err := run(bin, "rm", "--", "-odd.st"); err != nil || exists(filepath.Join(project, "-odd.st")) {
		t.Errorf("rm -- -odd.st: %v %s", err, out)
	}
	if out, err := run(bin, "mv", "probe", "lib"); err != nil || !exists(filepath.Join(project, "lib", "seq.sfc")) {
		t.Errorf("mv probe lib: %v %s", err, out)
	}
	if out, err := run(bin, "rm", "-rf", filepath.Join(project, "lib")); err != nil || exists(filepath.Join(project, "lib")) {
		t.Errorf("rm -rf <abs path inside>: %v %s", err, out)
	}
	if !exists(secret) {
		t.Error("the file outside the project is gone")
	}
}

// The agent may call rm and mv by name, which reach the confined scripts.
func TestAgentGetsConfinedRmMv(t *testing.T) {
	allowed := claudeAllowed("/x")
	for _, want := range []string{"Bash(rm:*)", "Bash(mv:*)"} {
		if !slices.Contains(allowed, want) {
			t.Errorf("%s not allowed", want)
		}
	}
}

// The confined rm's directory may not be inside the project, where the
// agent could overwrite it, nor contain it; symlinks do not hide either.
func TestInstallConfinedRefusesOverlap(t *testing.T) {
	base := t.TempDir()
	project := filepath.Join(base, "plant")
	inside := filepath.Join(project, "bin")
	if err := os.MkdirAll(inside, 0o755); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(inside, alias); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string][2]string{
		"bin inside the project":        {inside, project},
		"bin is the project":            {project, project},
		"bin contains the project":      {base, project},
		"bin inside, through a symlink": {alias, project},
	} {
		if err := installConfined(c[0], c[1]); err == nil {
			t.Errorf("%s: installed", name)
		}
		if _, err := os.Stat(filepath.Join(c[0], "rm")); err == nil {
			t.Errorf("%s: an rm was written", name)
		}
	}
	if err := installConfined(t.TempDir(), project); err != nil {
		t.Errorf("a separate dir: %v", err)
	}
}
