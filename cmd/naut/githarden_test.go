package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/server"
)

// markedRepo is gitProject with a global git configuration of the test's own
// and mark, a command that leaves a trace when anything runs it; ran reports
// the trace and clears it.
func markedRepo(t *testing.T) (dir, mark string, ran func() string) {
	t.Helper()
	box := t.TempDir()
	mark, trace := filepath.Join(box, "mark"), filepath.Join(box, "trace")
	if err := os.WriteFile(mark, []byte("#!/bin/sh\necho \"$0 $*\" >> '"+trace+"'\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(box, "gitconfig"))
	dir = gitProject(t, "a: 1\n")
	return dir, mark, func() string {
		raw, _ := os.ReadFile(trace)
		os.Remove(trace)
		return string(raw)
	}
}

func putHook(t *testing.T, dir, name, body string) {
	t.Helper()
	hooks := filepath.Join(dir, ".git", "hooks")
	os.MkdirAll(hooks, 0o755)
	if err := os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func saveChange(t *testing.T, dir string) (server.IOCommitted, error) {
	t.Helper()
	return committer(t, dir).commit(ioState("a: 1\n", "a: 2\n"), server.IOCommit{By: "user:akhan", ID: "7"})
}

// Saving a change as a commit runs none of the commands the repository's
// configuration names. Plain git does run each: the control.
func TestConfigCommitRunsNothingTheConfigurationNames(t *testing.T) {
	// touch ages the files git would otherwise treat as just written: git
	// reads a file again only when its time is not older than the index's
	// (racy-git), so a file written in the same second as `git add` is
	// re-read either way, and one aged to the time the index already holds
	// is not read again at all. The first touch and the second therefore age
	// to different times (ago): the filtered file other.txt is then always
	// read again by the commit, whatever the clock did between the steps.
	touch := func(t *testing.T, dir string, ago time.Duration) {
		old := time.Now().Add(-ago)
		for _, f := range []string{"other.st", "other.txt"} {
			if err := os.Chtimes(filepath.Join(dir, f), old, old); err != nil && !(f == "other.txt" && os.IsNotExist(err)) {
				t.Fatal(err)
			}
		}
	}
	cases := map[string]struct {
		plant func(t *testing.T, dir, mark string)
		plain []string
	}{
		"file system monitor": {
			func(t *testing.T, dir, mark string) { gitIn(t, dir, "config", "core.fsmonitor", mark) },
			[]string{"status"},
		},
		// On another file: git reads the whole worktree for any commit.
		"clean filter": {
			func(t *testing.T, dir, mark string) {
				gitIn(t, dir, "config", "filter.x.clean", mark)
				os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("other.txt filter=x\n"), 0o644)
				os.WriteFile(filepath.Join(dir, "other.txt"), []byte("x\n"), 0o644)
			},
			[]string{"add", "other.txt"},
		},
		"signing program": {
			func(t *testing.T, dir, mark string) {
				gitIn(t, dir, "config", "gpg.program", mark)
				gitIn(t, dir, "config", "commit.gpgSign", "true")
			},
			[]string{"commit", "--allow-empty", "-m", "x"},
		},
		"signing program by its other name": {
			func(t *testing.T, dir, mark string) {
				gitIn(t, dir, "config", "gpg.openpgp.program", mark)
				gitIn(t, dir, "config", "commit.gpgSign", "true")
			},
			[]string{"commit", "--allow-empty", "-m", "x"},
		},
		"ssh signing program": {
			func(t *testing.T, dir, mark string) {
				gitIn(t, dir, "config", "gpg.format", "ssh")
				gitIn(t, dir, "config", "user.signingKey", "/nonexistent/key")
				gitIn(t, dir, "config", "gpg.ssh.program", mark)
				gitIn(t, dir, "config", "commit.gpgSign", "true")
			},
			[]string{"commit", "--allow-empty", "-m", "x"},
		},
		"ssh signing key command": {
			func(t *testing.T, dir, mark string) {
				gitIn(t, dir, "config", "gpg.format", "ssh")
				gitIn(t, dir, "config", "gpg.ssh.defaultKeyCommand", mark)
				gitIn(t, dir, "config", "commit.gpgSign", "true")
			},
			[]string{"commit", "--allow-empty", "-m", "x"},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir, mark, ran := markedRepo(t)
			gitIn(t, dir, "config", "user.name", "dev")
			gitIn(t, dir, "config", "user.email", "dev@x")
			c.plant(t, dir, mark)
			touch(t, dir, time.Hour)
			_ = exec.Command("git", append([]string{"-C", dir}, c.plain...)...).Run()
			if ran() == "" {
				t.Fatalf("plain git %v did not run the planted command: the case proves nothing", c.plain)
			}
			touch(t, dir, 2*time.Hour)
			// A signature asked for and impossible fails the commit, as ever.
			_, err := saveChange(t, dir)
			if got := ran(); got != "" {
				t.Errorf("saving a change ran the planted command:\n%s", got)
			}
			if name == "clean filter" {
				// git has to look at other.txt again, and cannot.
				if err == nil || !strings.Contains(err.Error(), "other.txt") || !strings.Contains(err.Error(), "global git configuration") {
					t.Errorf("error %v, want one that names the file and the way out", err)
				}
			} else if signing := strings.Contains(name, "signing"); !signing && err != nil {
				t.Error(err)
			} else if signing && err == nil && !strings.Contains(gitIn(t, dir, "cat-file", "commit", "HEAD"), "gpgsig") {
				t.Error("the repository asks for signed commits and this one is unsigned, without a word")
			}
		})
	}
}

// The user's own signing program signs, whatever the repository names.
func TestConfigCommitSignsWithTheUsersProgram(t *testing.T) {
	dir, mark, ran := markedRepo(t)
	box := filepath.Dir(mark)
	mine := filepath.Join(box, "mygpg")
	os.WriteFile(mine, []byte("#!/bin/sh\ncat >/dev/null\necho '[GNUPG:] SIG_CREATED x' >&2\necho '-----BEGIN PGP SIGNATURE-----'\necho mine\necho '-----END PGP SIGNATURE-----'\n"), 0o755)
	os.WriteFile(os.Getenv("GIT_CONFIG_GLOBAL"), []byte("[commit]\n\tgpgSign = true\n[gpg]\n\tprogram = "+mine+"\n"), 0o644)
	gitIn(t, dir, "config", "gpg.program", mark)
	if _, err := saveChange(t, dir); err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, dir, "cat-file", "commit", "HEAD"); !strings.Contains(got, "\n mine") {
		t.Errorf("not signed by the user's program:\n%s", got)
	}
	if got := ran(); got != "" {
		t.Errorf("ran the repository's program:\n%s", got)
	}
}

// The repository's hooks are its users' checks on a commit: they run, once,
// for the commit. The git commands around it run none.
func TestConfigCommitRunsTheCommitHooks(t *testing.T) {
	dir, mark, ran := markedRepo(t)
	for _, h := range []string{"pre-commit", "commit-msg", "post-commit"} {
		putHook(t, dir, h, mark+" "+h)
	}
	if _, err := saveChange(t, dir); err != nil {
		t.Fatal(err)
	}
	got := ran()
	for _, h := range []string{"pre-commit", "commit-msg", "post-commit"} {
		if strings.Count(got, " "+h+"\n") != 1 {
			t.Errorf("%s ran %d times, want once:\n%s", h, strings.Count(got, " "+h+"\n"), got)
		}
	}

	// The checks before it: a refused commit has run no hook.
	putHook(t, dir, "post-index-change", mark+" post-index-change")
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(dir, "other.st"), old, old)
	os.WriteFile(filepath.Join(dir, "modbus.yaml"), []byte("a: 1\n"), 0o644) // uncommitted
	if _, err := saveChange(t, dir); !errors.Is(err, server.ErrIOCommitRefused) {
		t.Fatalf("error %v, want a refusal", err)
	}
	if got := ran(); got != "" {
		t.Errorf("a refused commit ran a hook:\n%s", got)
	}
}

// A hook may still push with the repository's own transport, as it could.
func TestConfigCommitHookKeepsItsTransport(t *testing.T) {
	dir, _, _ := markedRepo(t)
	backup := filepath.Join(t.TempDir(), "backup.git")
	gitIn(t, dir, "init", "-q", "--bare", backup)
	gitIn(t, dir, "config", "core.sshCommand", "ssh -i key")
	putHook(t, dir, "post-commit", "git push -q '"+backup+"' main")
	res, err := saveChange(t, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := gitIn(t, backup, "rev-parse", "main"); got != res.Commit {
		t.Errorf("the hook's push left %s, want %s", got, res.Commit)
	}
}

// A file that goes through a filter only the repository defines is not
// committed: stored unfiltered, an encrypted file would be in the history in
// the clear. The same goes for what a hook adds.
func TestConfigCommitNeverStoresAFilteredFileRaw(t *testing.T) {
	dir, mark, ran := markedRepo(t)
	gitIn(t, dir, "config", "filter.crypt.clean", mark)
	os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("modbus.yaml filter=crypt\n"), 0o644)
	head := gitIn(t, dir, "rev-parse", "HEAD")
	_, err := saveChange(t, dir)
	if !errors.Is(err, server.ErrIOCommitRefused) || !strings.Contains(err.Error(), `"crypt"`) {
		t.Errorf("error %v, want a refusal naming the filter", err)
	}
	if got := readFile(t, dir, "modbus.yaml"); got != "a: 1\n" || gitIn(t, dir, "rev-parse", "HEAD") != head {
		t.Errorf("the refused commit left modbus.yaml = %q", got)
	}

	os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("secret.txt filter=crypt\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("plain text\n"), 0o644)
	putHook(t, dir, "pre-commit", "git add secret.txt")
	if _, err := saveChange(t, dir); err == nil {
		t.Error("the hook's unfiltered add went through")
	}
	if files := gitIn(t, dir, "ls-files"); strings.Contains(files, "secret.txt") {
		t.Errorf("secret.txt is in the index, unfiltered:\n%s", files)
	}
	if got := readFile(t, dir, "modbus.yaml"); got != "a: 1\n" {
		t.Errorf("the failed commit left modbus.yaml = %q", got)
	}
	if got := ran(); got != "" {
		t.Errorf("ran the repository's filter:\n%s", got)
	}
}

// A filtered file nobody touched is in no commit's way.
func TestConfigCommitBesideAFilteredFile(t *testing.T) {
	dir, mark, _ := markedRepo(t)
	gitIn(t, dir, "config", "filter.crypt.clean", "cat; "+mark)
	os.WriteFile(filepath.Join(dir, ".git", "info", "attributes"), []byte("other.st filter=crypt\n"), 0o644)
	old := time.Now().Add(-time.Hour)
	os.Chtimes(filepath.Join(dir, "other.st"), old, old)
	gitIn(t, dir, "status")
	if _, err := saveChange(t, dir); err != nil {
		t.Error(err)
	}
}

// Looking for a worktree, and everything else naut asks of git, runs nothing
// either.
func TestOtherGitCallsRunNothingTheRepositoryNames(t *testing.T) {
	dir, mark, ran := markedRepo(t)
	gitIn(t, dir, "config", "core.fsmonitor", mark)
	calls := map[string]func(){
		"worktree check":   func() { inGitWorktree(dir) },
		"committer":        func() { committerFor(dir) },
		"siemens record":   func() { gitHead(dir) },
		"deploy id":        func() { gitDescribe(dir) },
		"migrate, clean":   func() { _ = gitClean(dir) },
		"migrate, tracked": func() { gitTracked(dir) },
		"build history":    func() { captureHistory(dir) },
		"live history":     func() { loadHistory(os.DirFS(dir), dir)() },
		"boot tree":        func() { checkoutBootTree(os.DirFS(dir), dir, "") },
		"history re-read":  func() { p := newProgHistory(os.DirFS(dir), dir, ""); p.head = "moved"; p.loaded = true; p.refresh() },
	}
	_ = exec.Command("git", "-C", dir, "ls-files").Run()
	if ran() == "" {
		t.Fatal("plain git did not run the planted command: the test proves nothing")
	}
	for name, call := range calls {
		call()
		if got := ran(); got != "" {
			t.Errorf("%s ran the planted command:\n%s", name, got)
		}
	}
	boot, _, booted := checkoutBootTree(os.DirFS(dir), dir, "")
	if !inGitWorktree(dir) || gitHead(dir) == "" || gitDescribe(dir) == "" || gitClean(dir) != nil || !gitTracked(dir)["modbus.yaml"] ||
		!booted || boot.files["modbus.yaml"] == "" {
		t.Error("a call no longer answers")
	}
}

// A repository whose git configuration cannot be read is not taken for a
// directory without one: each place that goes on without git says why.
func TestUnreadableGitConfigurationIsSaid(t *testing.T) {
	dir, _, _ := markedRepo(t)
	config := filepath.Join(dir, ".git", "config")
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(config, append(raw, "[broken\n"...), 0o644)
	for name, call := range map[string]func(){
		"worktree check": func() { inGitWorktree(dir) },
		"build history":  func() { captureHistory(dir) },
		"live history":   func() { loadHistory(os.DirFS(dir), dir)() },
	} {
		said, _ := captureStderr(t, func() int { call(); return 0 })
		if !strings.Contains(said, "bad config line") {
			t.Errorf("%s said %q", name, said)
		}
	}
	os.WriteFile(config, raw, 0o644)
	c := committer(t, dir)
	os.WriteFile(config, append(raw, "[broken\n"...), 0o644)
	if _, err := c.commit(ioState("a: 1\n", "a: 2\n"), server.IOCommit{By: "user:akhan", ID: "7"}); err == nil || !strings.Contains(err.Error(), "bad config line") {
		t.Errorf("saving a change: %v", err)
	}
	// Where there is nothing to read there is nothing to say.
	if said, _ := captureStderr(t, func() int { inGitWorktree(filepath.Join(dir, "nowhere")); return 0 }); said != "" {
		t.Errorf("no such directory: said %q", said)
	}
}

// Saving needs an object that a partial clone lacks, and the repository's own
// transport is off: git only says the transport is not allowed.
func TestConfigCommitSaysWhyNothingWasFetched(t *testing.T) {
	for _, when := range []string{"comparing with the boot commit", "looking for uncommitted work"} {
		t.Run(when, func(t *testing.T) {
			dir, mark, ran := markedRepo(t)
			c := committer(t, dir)
			if when == "looking for uncommitted work" { // the boot commit is whole, a newer one is not
				os.WriteFile(filepath.Join(dir, "other.st"), []byte("y\n"), 0o644)
				gitIn(t, dir, "commit", "-q", "-a", "-m", "two")
			}
			tree := gitIn(t, dir, "rev-parse", "HEAD^{tree}")
			for _, kv := range [][2]string{
				{"core.repositoryformatversion", "1"}, {"extensions.partialClone", "origin"},
				{"remote.origin.promisor", "true"}, {"remote.origin.url", "ssh://host.invalid/x"},
				{"core.sshCommand", mark},
			} {
				gitIn(t, dir, "config", kv[0], kv[1])
			}
			if err := os.Remove(filepath.Join(dir, ".git", "objects", tree[:2], tree[2:])); err != nil {
				t.Fatal(err)
			}
			_, err := c.commit(ioState("a: 1\n", "a: 2\n"), server.IOCommit{By: "user:akhan", ID: "7"})
			if err == nil || !strings.Contains(err.Error(), `"core.sshcommand"`) {
				t.Errorf("error %v does not name the setting", err)
			}
			if got := ran(); got != "" {
				t.Errorf("ran the repository's transport:\n%s", got)
			}
		})
	}
}
