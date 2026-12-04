package main

import (
	"os"
	"os/exec"
	"path/filepath"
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
	if err := installConfined(bin); err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	project := filepath.Join(base, "plant")
	outside := filepath.Join(base, "home")
	for _, d := range []string{project, outside, filepath.Join(project, "probe")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	touch := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(p string) bool { _, err := os.Lstat(p); return err == nil }
	secret := filepath.Join(outside, "keep.txt")
	run := func(root, op string, args ...string) (string, error) {
		cmd := exec.Command(filepath.Join(bin, op), args...)
		cmd.Dir = project
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		if root != "" {
			cmd.Env = append(cmd.Env, confinedRoot+"="+root)
		}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	refused := func(name, root, op string, args ...string) {
		t.Helper()
		touch(secret)
		out, err := run(root, op, args...)
		if err == nil || !strings.Contains(out, "refused") {
			t.Errorf("%s: %s %v ran (err %v, out %q); want refused", name, op, args, err, out)
		}
		if !exists(secret) {
			t.Errorf("%s: the file outside the project is gone", name)
		}
	}

	// Escapes, each aimed at the file outside.
	refused("../ path", project, "rm", "../home/keep.txt")
	refused("absolute path", project, "rm", "-f", secret)
	refused("after --", project, "rm", "--", secret)
	refused("one bad operand of several", project, "rm", "probe", secret)
	if err := os.Symlink(secret, filepath.Join(project, "link")); err != nil {
		t.Fatal(err)
	}
	refused("symlink pointing out", project, "rm", "link")
	if err := os.Symlink(outside, filepath.Join(project, "linkdir")); err != nil {
		t.Fatal(err)
	}
	refused("symlinked parent dir", project, "rm", "linkdir/keep.txt")
	refused("symlinked dir, recursive", project, "rm", "-rf", "linkdir/")
	// A link outside that points back in: the operand resolves inside, but
	// rm would delete the link itself, in the outside directory.
	back := filepath.Join(outside, "back")
	if err := os.Symlink(filepath.Join(project, "probe"), back); err != nil {
		t.Fatal(err)
	}
	refused("through an outside dir to a link back in", project, "rm", "linkdir/back")
	if !exists(back) {
		t.Error("the link in the outside directory is gone")
	}
	refused("the root itself", project, "rm", "-rf", ".")
	refused("above the root", project, "rm", "-rf", "..")
	refused("flag not allowed", project, "rm", "--no-preserve-root", "probe")
	refused("mv out by ../", project, "mv", "probe", "../home/probe")
	refused("mv in from outside", project, "mv", secret, "stolen.txt")
	refused("mv onto a symlinked dir", project, "mv", "probe", "linkdir")
	refused("mv -t carries a path", project, "mv", "-t", outside, "probe")
	refused("no root set", "", "rm", "probe")
	refused("no operand", project, "rm", "-rf")

	// Inside the project they work.
	touch(filepath.Join(project, "program.st"))
	touch(filepath.Join(project, "probe", "seq.sfc"))
	touch(filepath.Join(project, "-odd.st"))
	if out, err := run(project, "rm", "program.st"); err != nil || exists(filepath.Join(project, "program.st")) {
		t.Errorf("rm program.st: %v %s", err, out)
	}
	if out, err := run(project, "rm", "--", "-odd.st"); err != nil || exists(filepath.Join(project, "-odd.st")) {
		t.Errorf("rm -- -odd.st: %v %s", err, out)
	}
	if out, err := run(project, "mv", "probe", "lib"); err != nil || !exists(filepath.Join(project, "lib", "seq.sfc")) {
		t.Errorf("mv probe lib: %v %s", err, out)
	}
	if out, err := run(project, "rm", "-rf", filepath.Join(project, "lib")); err != nil || exists(filepath.Join(project, "lib")) {
		t.Errorf("rm -rf <abs path inside>: %v %s", err, out)
	}
	if !exists(secret) {
		t.Error("the file outside the project is gone")
	}
}

// The agent reaches the confined rm and mv: they are allowed by name and
// the root is in its environment.
func TestAgentGetsConfinedRmMv(t *testing.T) {
	allowed := claudeAllowed("/x")
	for _, want := range []string{"Bash(rm:*)", "Bash(mv:*)"} {
		found := false
		for _, a := range allowed {
			found = found || a == want
		}
		if !found {
			t.Errorf("%s not allowed", want)
		}
	}
	env := agentEnv("/bin-dir", "/tmp/plant")
	found := false
	for _, kv := range env {
		found = found || kv == confinedRoot+"=/tmp/plant"
	}
	if !found {
		t.Errorf("%s not in the agent's environment", confinedRoot)
	}
}
