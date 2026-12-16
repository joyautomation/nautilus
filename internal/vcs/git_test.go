package vcs

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
)

// planted is a repository whose own configuration names a command, mark,
// that leaves a trace when anything runs it.
type planted struct {
	t          *testing.T
	proj, mark string
	trace      string
}

// plant makes a project with two commits in a repository at its root, and a
// global git configuration that is the test's own.
func plant(t *testing.T) *planted {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	box := t.TempDir()
	p := &planted{t: t, proj: filepath.Join(box, "proj"), mark: filepath.Join(box, "mark"), trace: filepath.Join(box, "trace")}
	script := "#!/bin/sh\necho \"$0 $*\" >> '" + p.trace + "'\nexit 0\n"
	if err := os.WriteFile(p.mark, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(box, "gitconfig"))
	write(t, box, "gitconfig", "[user]\n\tname = Global\n\temail = global@example.com\n")
	p.repo(p.proj, "nautilus.yaml", "name: line1\ntasks:\n  - program: program.st\n")
	write(t, p.proj, "program.st", "PROGRAM P\nEND_PROGRAM\n")
	p.git("add", ".")
	p.git("commit", "-q", "-m", "two")
	return p
}

func (p *planted) repo(dir, name, content string) {
	p.t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		p.t.Fatal(err)
	}
	write(p.t, dir, name, content)
	p.in(dir, "init", "-q", "-b", "main")
	p.in(dir, "add", ".")
	p.in(dir, "commit", "-q", "-m", "one")
}

func (p *planted) in(dir string, args ...string) string {
	p.t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		p.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (p *planted) git(args ...string) string { p.t.Helper(); return p.in(p.proj, args...) }

// hook installs the marker as a hook of the repository at dir.
func (p *planted) hook(dir, name string) {
	p.t.Helper()
	raw, err := os.ReadFile(p.mark)
	if err != nil {
		p.t.Fatal(err)
	}
	hooks := filepath.Join(dir, ".git", "hooks")
	if err := os.MkdirAll(hooks, 0o755); err != nil {
		p.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, name), raw, 0o755); err != nil {
		p.t.Fatal(err)
	}
}

// attributes applies to every file without being one of the project's.
func (p *planted) attributes(dir, line string) {
	p.t.Helper()
	info := filepath.Join(dir, ".git", "info")
	if err := os.MkdirAll(info, 0o755); err != nil {
		p.t.Fatal(err)
	}
	write(p.t, info, "attributes", line+"\n")
}

// stale makes git look at a file's content again: same text, another time.
func (p *planted) stale(file string) {
	p.t.Helper()
	old := mustStat(p.t, file).ModTime().Add(-3600e9)
	if err := os.Chtimes(file, old, old); err != nil {
		p.t.Fatal(err)
	}
}

func mustStat(t *testing.T, file string) fs.FileInfo {
	t.Helper()
	fi, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	return fi
}

// sign gives the newest commit a signature (of nothing).
func (p *planted) sign() {
	p.t.Helper()
	raw := p.git("cat-file", "commit", "HEAD")
	raw = strings.Replace(raw, "\n\n", "\ngpgsig -----BEGIN PGP SIGNATURE-----\n \n x\n -----END PGP SIGNATURE-----\n\n", 1)
	write(p.t, filepath.Dir(p.mark), "signed", raw+"\n")
	id := p.git("hash-object", "-t", "commit", "-w", filepath.Join(filepath.Dir(p.mark), "signed"))
	p.git("update-ref", "HEAD", id)
}

// ran returns what ran the marker since the last call.
func (p *planted) ran() string {
	raw, _ := os.ReadFile(p.trace)
	os.Remove(p.trace)
	return string(raw)
}

// partial makes the repository a partial clone of remote, with an old
// version of a file missing, so that reading the history has to fetch it.
func (p *planted) partial(remote string) {
	p.t.Helper()
	write(p.t, p.proj, "program.st", "PROGRAM P\nVAR x : INT; END_VAR\nEND_PROGRAM\n")
	p.git("commit", "-q", "-a", "-m", "three")
	id := p.git("rev-parse", "HEAD~1:program.st")
	if err := os.Remove(filepath.Join(p.proj, ".git", "objects", id[:2], id[2:])); err != nil {
		p.t.Fatal(err)
	}
	p.git("config", "core.repositoryformatversion", "1")
	p.git("config", "extensions.partialClone", "origin")
	p.git("config", "remote.origin.promisor", "true")
	p.git("config", "remote.origin.url", remote)
}

// Reading a project's history, which a controller does for anyone who may
// read its API, runs nothing the project's repository names. Each case first
// shows that plain git does run it, so a case cannot pass for being wrong.
func TestHistoryRunsNothingTheRepositoryNames(t *testing.T) {
	cases := map[string]struct {
		plant func(p *planted)
		plain []string // the git command that runs the marker
		fails bool     // the history cannot be read without it
		says  string   // what the error then names
		since [2]int   // the first git that runs it at all
	}{
		"file system monitor": {
			plant: func(p *planted) { p.git("config", "core.fsmonitor", p.mark) },
			plain: []string{"status", "--porcelain"},
		},
		"included file": {
			plant: func(p *planted) {
				write(p.t, filepath.Join(p.proj, ".git"), "more", "[core]\n\tfsmonitor = "+p.mark+"\n")
				p.git("config", "include.path", "more")
			},
			plain: []string{"status", "--porcelain"},
		},
		"worktree configuration": {
			plant: func(p *planted) {
				p.git("config", "extensions.worktreeConfig", "true")
				p.git("config", "--worktree", "filter.w.clean", p.mark)
				p.attributes(p.proj, "* filter=w")
				p.stale(filepath.Join(p.proj, "program.st"))
			},
			plain: []string{"status", "--porcelain"},
		},
		"hook": {
			plant: func(p *planted) {
				p.hook(p.proj, "post-index-change")
				p.stale(filepath.Join(p.proj, "program.st"))
			},
			plain: []string{"status", "--porcelain"},
		},
		"hooks directory": {
			plant: func(p *planted) {
				p.hook(p.proj, "post-index-change")
				p.git("config", "core.hooksPath", filepath.Join(p.proj, ".git", "hooks"))
				p.stale(filepath.Join(p.proj, "program.st"))
			},
			plain: []string{"status", "--porcelain"},
		},
		// The control has the hooks directory off: that does not stop these.
		"configured hook": {
			plant: func(p *planted) {
				p.git("config", "hook.My.Hook.command", p.mark)
				p.git("config", "hook.My.Hook.event", "post-index-change")
				p.stale(filepath.Join(p.proj, "program.st"))
			},
			plain: []string{"-c", "core.hooksPath=/dev/null", "status", "--porcelain"},
			since: configuredHooks,
		},
		"clean filter": {
			plant: func(p *planted) {
				p.git("config", "filter.a.b.clean", p.mark)
				p.git("config", "filter.a.b.required", "true")
				p.attributes(p.proj, "* filter=a.b")
				p.stale(filepath.Join(p.proj, "program.st"))
			},
			plain: []string{"status", "--porcelain"},
		},
		"filter with no name": {
			plant: func(p *planted) {
				p.git("config", "filter..clean", p.mark)
				p.attributes(p.proj, "* filter=")
				p.stale(filepath.Join(p.proj, "program.st"))
			},
			plain: []string{"status", "--porcelain"},
		},
		"filter process": {
			plant: func(p *planted) {
				p.git("config", "filter.x.process", p.mark)
				p.attributes(p.proj, "* filter=x")
				p.stale(filepath.Join(p.proj, "program.st"))
			},
			plain: []string{"status", "--porcelain"},
		},
		"text converter": {
			plant: func(p *planted) {
				p.git("config", "diff.x.textconv", p.mark)
				p.attributes(p.proj, "* diff=x")
			},
			plain: []string{"show", "HEAD"},
		},
		"signature check": {
			plant: func(p *planted) {
				p.git("config", "gpg.program", p.mark)
				p.git("config", "log.showSignature", "true")
				p.sign()
			},
			plain: []string{"log", "--format=%H"},
		},
		"submodule's monitor": {
			plant: func(p *planted) {
				sub := filepath.Join(p.proj, "sub")
				p.repo(sub, "lib.st", "x\n")
				p.git("add", "sub")
				p.git("commit", "-q", "-m", "sub")
				p.in(sub, "config", "filter.s.clean", p.mark)
				p.attributes(sub, "* filter=s")
				p.stale(filepath.Join(sub, "lib.st"))
			},
			plain: []string{"-c", "core.fsmonitor=false", "status", "--porcelain"},
		},
		"diff inside a submodule": {
			plant: func(p *planted) {
				sub := filepath.Join(p.proj, "sub")
				p.repo(sub, "lib.st", "x\n")
				p.git("add", "sub")
				p.git("commit", "-q", "-m", "sub")
				write(p.t, sub, "lib.st", "y\n")
				p.in(sub, "commit", "-q", "-a", "-m", "sub two")
				p.git("commit", "-q", "-a", "-m", "bump")
				p.in(sub, "config", "diff.external", p.mark)
				p.git("config", "diff.submodule", "diff")
			},
			plain: []string{"show", "HEAD"},
		},
		"upload command of a partial clone": {
			plant: func(p *planted) {
				p.partial(p.proj)
				p.git("config", "remote.origin.uploadpack", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
		},
		// The address names the host and uploadpack the command: the user's
		// own ssh would run it there.
		"upload command over ssh": {
			plant: func(p *planted) {
				p.partial("ssh://host.invalid/x")
				p.git("config", "remote.origin.uploadpack", "planted-command")
				p.t.Setenv("GIT_SSH", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
			says:  `"remote.origin.uploadpack"`,
		},
		"ssh command of a partial clone": {
			plant: func(p *planted) {
				p.partial("ssh://host.invalid/x")
				p.git("config", "core.sshCommand", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
			says:  `"core.sshcommand"`,
		},
		"credential helper": {
			plant: func(p *planted) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
					w.WriteHeader(http.StatusUnauthorized)
				}))
				p.t.Cleanup(srv.Close)
				p.partial(srv.URL)
				p.git("config", "credential.helper", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
		},
		"credential helper of one address": {
			plant: func(p *planted) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
					w.WriteHeader(http.StatusUnauthorized)
				}))
				p.t.Cleanup(srv.Close)
				p.partial(srv.URL)
				p.git("config", "credential."+srv.URL+".helper", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
			says:  `"credential.helper"`, // not the address: it can hold a password
		},
		"password command": {
			plant: func(p *planted) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("WWW-Authenticate", `Basic realm="x"`)
					w.WriteHeader(http.StatusUnauthorized)
				}))
				p.t.Cleanup(srv.Close)
				p.partial(srv.URL)
				p.git("config", "core.askPass", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
		},
		"proxy command": {
			plant: func(p *planted) {
				p.partial("git://host.invalid/x")
				p.git("config", "core.gitProxy", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
		},
		"remote helper in the project": {
			plant: func(p *planted) {
				p.partial("x")
				p.git("config", "remote.origin.vcs", "x/mark")
				raw, _ := os.ReadFile(p.mark)
				os.Mkdir(filepath.Join(p.proj, "git-remote-x"), 0o755)
				os.WriteFile(filepath.Join(p.proj, "git-remote-x", "mark"), raw, 0o755)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
		},
		"transport that is a command": {
			plant: func(p *planted) {
				p.partial("ext::" + p.mark)
				p.git("config", "protocol.ext.allow", "always")
			},
			plain: []string{"show", "HEAD"},
			fails: true,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := plant(t)
			if v := gitVersion(t); v[0] < c.since[0] || v[0] == c.since[0] && v[1] < c.since[1] {
				t.Skipf("git %v does not know this; it came with %v", v, c.since)
			}
			c.plant(p)
			p.ran()
			_ = exec.Command("git", append([]string{"-C", p.proj}, c.plain...)...).Run()
			if p.ran() == "" {
				t.Fatalf("plain git %v did not run the planted command: the case proves nothing", c.plain)
			}
			// What plain git refreshed is stale again.
			if strings.Contains(strings.Join(c.plain, " "), "status") {
				p.stale(filepath.Join(p.proj, "program.st"))
				if f := filepath.Join(p.proj, "sub", "lib.st"); fileExists(f) {
					p.stale(f)
				}
			}

			h, err := Capture(p.proj, 0)
			if got := p.ran(); got != "" {
				t.Errorf("reading the history ran the planted command:\n%s", got)
			}
			if c.fails {
				if err == nil {
					t.Error("a history with a missing object was captured whole")
				} else if !strings.Contains(err.Error(), c.says) {
					t.Errorf("error %q does not name %s", err, c.says)
				}
				return
			}
			if err != nil || h == nil || len(h.Commits) < 2 {
				t.Fatalf("history %+v, %v", h, err)
			}
			// What activating a commit loads.
			snap, ok := SnapshotFS(h, h.Commits[0].Sha)
			if !ok {
				t.Fatal("the newest commit has no snapshot")
			}
			if src, err := project.Sources(snap, ""); err != nil || len(src) == 0 {
				t.Fatalf("sources of the newest commit: %v, %v", src, err)
			}
		})
	}
}

// configuredHooks is the first git that takes hooks from its configuration.
var configuredHooks = [2]int{2, 54}

func gitVersion(t *testing.T) (v [2]int) {
	t.Helper()
	out, err := exec.Command("git", "version").Output()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Sscanf(string(out), "git version %d.%d", &v[0], &v[1]); err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	return v
}

func fileExists(f string) bool { _, err := os.Stat(f); return err == nil }

// A directory laid out as a repository itself, with no .git, is one to git.
func TestHistoryOfABareLayoutRunsNothing(t *testing.T) {
	p := plant(t)
	bare := filepath.Join(filepath.Dir(p.proj), "bare")
	p.git("clone", "-q", "--bare", p.proj, bare)
	p.in(bare, "config", "core.bare", "false")
	p.in(bare, "config", "core.worktree", p.proj)
	p.in(bare, "config", "core.fsmonitor", p.mark)
	_ = exec.Command("git", "-C", bare, "status", "--porcelain").Run()
	if p.ran() == "" {
		t.Fatal("plain git did not run the planted command: the test proves nothing")
	}
	if _, err := Capture(bare, 0); err != nil {
		t.Fatal(err)
	}
	if got := p.ran(); got != "" {
		t.Errorf("ran the planted command:\n%s", got)
	}
}

// A filter name that -c cannot spell cannot be switched off, so git does not
// run there at all, and the reason is said.
func TestOpenRefusesAFilterItCannotSwitchOff(t *testing.T) {
	p := plant(t)
	p.git("config", "filter.a=b.clean", p.mark)
	p.attributes(p.proj, "* filter=a=b")
	p.stale(filepath.Join(p.proj, "program.st"))
	if _, err := Capture(p.proj, 0); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `"a=b"`) {
		t.Errorf("error %v", err)
	}
	if got := p.ran(); got != "" {
		t.Errorf("ran the planted command:\n%s", got)
	}
}

func TestOpenRefusesAHookItCannotSwitchOff(t *testing.T) {
	p := plant(t)
	p.git("config", "hook.a=b.command", p.mark)
	if _, err := Open(p.proj, nil); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), `hook named "a=b"`) {
		t.Errorf("error %v", err)
	}
}

// What overrides makes of a configuration, whatever the git here knows.
func TestOverrides(t *testing.T) {
	// scope, key[, value]
	open := func(settings ...[]string) *Git {
		t.Helper()
		var list strings.Builder
		for _, s := range settings {
			list.WriteString(s[0] + "\x00" + strings.Join(s[1:], "\n") + "\x00")
		}
		g := &Git{dir: ".", off: map[string]bool{}}
		if err := g.overrides(list.String()); err != nil {
			t.Fatal(err)
		}
		return g
	}
	// has reports whether git gets -c option for the subcommand.
	has := func(g *Git, sub, option string) bool {
		a := g.Command(context.Background(), sub).Args
		for i := 1; i < len(a); i++ {
			if a[i-1] == "-c" && a[i] == option {
				return true
			}
		}
		return false
	}

	g := open(
		[]string{"local", "hook.Lint.command", "x"},
		[]string{"worktree", "hook.a.b.event", "pre-commit"},
		[]string{"local", "hook..enabled", "true"},
		[]string{"local", "hook.jobs", "2"},
		[]string{"global", "hook.mine.command", "x"},
	)
	for _, sub := range []string{"status", "log", "add", "reset"} {
		for _, o := range []string{"hook.Lint.enabled=false", "hook.a.b.enabled=false", "hook..enabled=false", "core.hooksPath=/dev/null"} {
			if !has(g, sub, o) {
				t.Errorf("git %s does not get %s", sub, o)
			}
		}
		if has(g, sub, "hook.mine.enabled=false") {
			t.Errorf("git %s switches the user's own hook off", sub)
		}
	}
	for _, a := range g.Command(context.Background(), "commit").Args {
		if strings.HasPrefix(a, "hook.") || strings.HasPrefix(a, "core.hooksPath") {
			t.Errorf("the commit gets %s: the repository's commit hooks run there", a)
		}
	}

	// Only the scopes known to be the user's are.
	for scope, mine := range map[string]bool{"system": true, "global": true, "command": true, "local": false, "worktree": false, "new": false} {
		g := open([]string{scope, "filter.x.clean", "x"})
		if g.off["x"] == mine {
			t.Errorf("a filter of scope %q: off is %v", scope, g.off["x"])
		}
	}

	g = open([]string{"global", "filter.u.clean", "x"}, []string{"local", "filter.u.required", "yes"})
	if !has(g, "status", "filter.u.required=false") {
		t.Error("a setting the user does not have is not back at git's default")
	}

	// The user's value comes back as it was; a key without one means true.
	for _, u := range []struct{ user, want []string }{
		{[]string{"global", "filter.u.required"}, []string{"filter.u.required"}},
		{[]string{"global", "filter.u.required", ""}, []string{"filter.u.required="}},
		{[]string{"global", "filter.u.required", "true"}, []string{"filter.u.required=true"}},
		{[]string{"global", "filter.u.required", "false"}, []string{"filter.u.required=false"}},
	} {
		// The system's word is overruled by the user's, where there is one.
		g := open([]string{"system", "filter.u.required"}, []string{"global", "filter.u.clean", "x"}, u.user, []string{"local", "filter.u.required", "no"})
		for _, sub := range []string{"status", "commit"} {
			if !has(g, sub, u.want[0]) {
				t.Errorf("git %s with the user's %q: no %q in %q", sub, u.user, u.want[0], g.Command(context.Background(), sub).Args)
			}
		}
	}
}

// A configuration that cannot be read is not "no repository": the error says
// what failed, and one that never ends is given up on.
func TestUnreadableConfigurationIsAnError(t *testing.T) {
	p := plant(t)
	config := filepath.Join(p.proj, ".git", "config")
	was, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	write(t, p.proj, ".git/config", string(was)+"[broken\n")
	if h, err := Capture(p.proj, 0); err == nil || !strings.Contains(err.Error(), "bad config line") {
		t.Errorf("a broken configuration: %+v, %v", h, err)
	}

	write(t, p.proj, ".git/config", string(was)+"[include]\n\tpath = endless\n")
	if out, err := exec.Command("mkfifo", filepath.Join(p.proj, ".git", "endless")).CombinedOutput(); err != nil {
		t.Skipf("mkfifo: %v %s", err, out)
	}
	defer func(d time.Duration) { configTimeout = d }(configTimeout)
	configTimeout = 200 * time.Millisecond
	if h, err := Capture(p.proj, 0); err == nil || !strings.Contains(err.Error(), "took more than 200ms") {
		t.Errorf("a configuration that never ends: %+v, %v", h, err)
	}

	if h, err := Capture(filepath.Join(p.proj, "nowhere"), 0); h != nil || err != nil {
		t.Errorf("a directory that is not there: %+v, %v", h, err)
	}
	t.Setenv("PATH", t.TempDir())
	if h, err := Capture(p.proj, 0); h != nil || err != nil {
		t.Errorf("without git: %+v, %v", h, err)
	}
}

// What the user configured for themselves still works: identity, trusted
// directories, and a filter of their own, also where the repository sets the
// same one.
func TestUsersOwnConfigurationStays(t *testing.T) {
	p := plant(t)
	global := os.Getenv("GIT_CONFIG_GLOBAL")
	p.in(p.proj, "config", "--file", global, "filter.mine.clean", "tr a-z A-Z")
	p.in(p.proj, "config", "--file", global, "safe.directory", p.proj)
	p.attributes(p.proj, "*.txt filter=mine")
	write(t, p.proj, "a.txt", "SHOUT\n")
	p.git("add", "a.txt")
	p.git("commit", "-q", "-m", "filtered")
	write(t, p.proj, "a.txt", "shout\n") // the same, filtered

	for _, local := range []string{"", p.mark} {
		if local != "" {
			p.git("config", "filter.mine.clean", local)
		}
		g, err := Open(p.proj, nil)
		if err != nil {
			t.Fatal(err)
		}
		if out, err := g.Status(true, ""); err != nil || out != "" {
			t.Errorf("with the repository's filter %q: status %q, %v; the user's own filter did not run", local, out, err)
		}
		if path, f, err := g.FilterOff("a.txt"); path != "" || err != nil {
			t.Errorf("the user's own filter counts as off: %q %q %v", path, f, err)
		}
		if got := p.ran(); got != "" {
			t.Errorf("ran the repository's filter:\n%s", got)
		}
	}
	// safe.directory: git trusts a repository somebody else owns only with it.
	t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
	if h, err := Capture(p.proj, 0); err != nil || h == nil || h.Commits[0].Author != "Global" {
		t.Errorf("history of a directory the user marked safe: %+v, %v", h, err)
	}
	p.in(filepath.Dir(p.proj), "config", "--file", global, "--unset", "safe.directory")
	if h, _ := Capture(p.proj, 0); h != nil {
		t.Error("the control is wrong: the history was read without safe.directory")
	}
}

// Git LFS runs the repository's extensions from the user's own filter.
func TestLFSExtensionsTurnTheFilterOff(t *testing.T) {
	p := plant(t)
	p.in(p.proj, "config", "--file", os.Getenv("GIT_CONFIG_GLOBAL"), "filter.lfs.clean", p.mark)
	p.attributes(p.proj, "* filter=lfs")
	p.git("config", "lfs.extension.x.clean", "anything")
	p.stale(filepath.Join(p.proj, "program.st"))
	if _, err := Capture(p.proj, 0); err != nil {
		t.Fatal(err)
	}
	if got := p.ran(); got != "" {
		t.Errorf("ran the LFS filter:\n%s", got)
	}
}

func TestStatusAndDescribeSeeSubmodules(t *testing.T) {
	p := plant(t)
	sub := filepath.Join(p.proj, "lib", "sub")
	p.repo(sub, "lib.st", "x\n")
	p.git("add", "lib")
	p.git("commit", "-q", "-m", "sub")
	p.git("tag", "v1")
	g, err := Open(filepath.Join(p.proj, "lib"), nil) // whole repository from below its root
	if err != nil {
		t.Fatal(err)
	}
	check := func(when, describe string, dirty bool) {
		t.Helper()
		if d, err := g.Describe(); err != nil || d != describe {
			t.Errorf("%s: described %q, %v; want %q", when, d, err, describe)
		}
		if s, err := g.Status(true, ""); err != nil || (s != "") != dirty {
			t.Errorf("%s: status %q, %v; want dirty %v", when, s, err, dirty)
		}
	}
	check("clean", "v1", false)
	write(t, sub, "new.st", "n\n")
	check("untracked file in the submodule", "v1", true)
	write(t, sub, "lib.st", "y\n")
	check("change in the submodule", "v1-dirty", true)
	if want := p.git("describe", "--tags", "--always", "--dirty"); want != "v1-dirty" {
		t.Errorf("git itself says %q", want)
	}
}

func TestUnknownSubcommandIsRefused(t *testing.T) {
	p := plant(t)
	g, err := Open(p.proj, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Command(context.Background(), "diff", "HEAD").Run(); err == nil || !strings.Contains(err.Error(), "git diff") {
		t.Errorf("git diff: %v", err)
	}
}

// No Go file outside tools/ names git as the program to start, but for this
// package's. It sees a literal "git" only; cmd/naut's check-reach.txt lists
// every file that starts any process. The VS Code extension (tools/vscode-iec)
// is not Go and is not covered here.
func TestGitRunsOnlyHere(t *testing.T) {
	root := filepath.Join("..", "..")
	found := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || rel != "." && strings.HasPrefix(n, ".") && n != ".." || rel == "tools" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return nil // a template
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Command" && sel.Sel.Name != "CommandContext" && sel.Sel.Name != "StartProcess" {
				return true
			}
			for _, a := range call.Args {
				if lit, ok := a.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					if s, _ := strconv.Unquote(lit.Value); s == "git" || strings.HasSuffix(s, "/git") {
						if filepath.ToSlash(rel) == "internal/vcs/git.go" {
							found++
						} else {
							t.Errorf("%s starts git itself: use vcs.Open, which keeps a repository's own commands from running", rel)
						}
					}
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == 0 {
		t.Error("found no git call in internal/vcs/git.go: the scan is broken")
	}
}

// A process the repository adds to the user's own filter cannot be undone,
// so that filter is off, and said to be.
func TestRepositoryProcessOverUsersFilterIsOff(t *testing.T) {
	p := plant(t)
	p.in(p.proj, "config", "--file", os.Getenv("GIT_CONFIG_GLOBAL"), "filter.mine.clean", "cat")
	p.git("config", "filter.mine.process", p.mark)
	p.attributes(p.proj, "* filter=mine")
	p.stale(filepath.Join(p.proj, "program.st"))
	g, err := Open(p.proj, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Status(true, ""); err != nil {
		t.Fatal(err)
	}
	if got := p.ran(); got != "" {
		t.Errorf("ran the repository's process:\n%s", got)
	}
	if path, f, err := g.FilterOff("program.st"); path != "program.st" || f != "mine" || err != nil {
		t.Errorf("FilterOff = %q %q %v", path, f, err)
	}
}

// A partial clone's missing object comes over the user's transports, and not
// from a local path, where git would run in the other repository.
func TestPartialCloneFetches(t *testing.T) {
	p := plant(t)
	full := filepath.Join(filepath.Dir(p.proj), "full")
	p.partial(full)
	// Whole: the object removed from proj is in this one.
	p.repo(full, "nautilus.yaml", "name: line1\ntasks:\n  - program: program.st\n")
	write(t, full, "program.st", "PROGRAM P\nEND_PROGRAM\n")
	p.in(full, "add", ".")
	p.in(full, "commit", "-q", "-m", "two")
	p.in(full, "config", "uploadpack.allowAnySHA1InWant", "true")
	if h, err := Capture(p.proj, 0); err == nil {
		t.Errorf("fetched from a local path: %d commits", len(h.Commits))
	} else if !strings.Contains(err.Error(), "from a local path") {
		t.Errorf("error %q does not say why", err)
	}

	p.in(p.proj, "config", "--file", os.Getenv("GIT_CONFIG_GLOBAL"), "protocol.ext.allow", "always")
	p.git("config", "remote.origin.url", "ext::"+p.mark)
	_, _ = Capture(p.proj, 0)
	if p.ran() == "" {
		t.Error("a transport the user allowed was not used")
	}

	p.git("config", "remote.origin.url", full)
	p.git("cat-file", "-p", "HEAD~1:program.st") // plain git does fetch it
	if h, err := Capture(p.proj, 0); err != nil || len(h.Commits) != 3 {
		t.Errorf("with the object there: %+v, %v", h, err)
	}
}

// No hook runs for the git commands around a commit, only for the commit.
func TestOnlyACommitRunsHooks(t *testing.T) {
	p := plant(t)
	p.hook(p.proj, "post-index-change")
	g, err := Open(p.proj, nil)
	if err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) string {
		t.Helper()
		if _, err := g.Output(args...); err != nil {
			t.Fatal(err)
		}
		return p.ran()
	}
	write(t, p.proj, "new.st", "n\n")
	if got := run("add", "--", "new.st"); got != "" {
		t.Errorf("git add ran a hook:\n%s", got)
	}
	if got := run("reset", "-q", "--", "new.st"); got != "" {
		t.Errorf("git reset ran a hook:\n%s", got)
	}
	write(t, p.proj, "program.st", "PROGRAM P\nVAR y : INT; END_VAR\nEND_PROGRAM\n")
	if got := run("commit", "-q", "-m", "three", "--only", "--", "program.st"); got == "" {
		t.Error("the commit ran no hook")
	}
}

// The same for hooks the configuration defines, which the hooks directory
// being off does not stop.
func TestOnlyACommitRunsConfiguredHooks(t *testing.T) {
	p := plant(t)
	if v := gitVersion(t); v[0] < configuredHooks[0] || v[0] == configuredHooks[0] && v[1] < configuredHooks[1] {
		t.Skipf("git %v has no hooks in its configuration", v)
	}
	p.git("config", "hook.x.command", p.mark)
	p.git("config", "hook.x.event", "post-index-change")
	p.git("config", "--add", "hook.x.event", "pre-commit")
	write(t, p.proj, "new.st", "n\n")
	p.ran()
	p.git("-c", "core.hooksPath=/dev/null", "add", "--", "new.st")
	if p.ran() == "" {
		t.Fatal("plain git add did not run the hook: the test proves nothing")
	}
	p.git("reset", "-q", "--", "new.st")
	p.ran()
	g, err := Open(p.proj, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "--", "new.st"}, {"reset", "-q", "--", "new.st"}} {
		if _, err := g.Output(args...); err != nil {
			t.Fatal(err)
		}
		if got := p.ran(); got != "" {
			t.Errorf("git %v ran a hook:\n%s", args, got)
		}
	}
	write(t, p.proj, "program.st", "PROGRAM P\nVAR y : INT; END_VAR\nEND_PROGRAM\n")
	if _, err := g.Output("commit", "-q", "-m", "three", "--only", "--", "program.st"); err != nil {
		t.Fatal(err)
	}
	if p.ran() == "" {
		t.Error("the commit ran none of the configured hooks")
	}
}

// A user who has git log check signatures gets a history all the same: the
// check's output is not part of it, and no check runs.
func TestHistoryChecksNoSignatures(t *testing.T) {
	p := plant(t)
	global := os.Getenv("GIT_CONFIG_GLOBAL")
	p.in(p.proj, "config", "--file", global, "log.showSignature", "true")
	p.in(p.proj, "config", "--file", global, "gpg.program", p.mark)
	p.sign()
	if h, err := Capture(p.proj, 0); err != nil || len(h.Commits) != 2 {
		t.Errorf("history %+v, %v", h, err)
	}
	if got := p.ran(); got != "" {
		t.Errorf("checked a signature:\n%s", got)
	}
}

// Which repository the environment names is the outer one's business: a
// submodule is looked at as itself.
func TestStatusOfASubmoduleIgnoresGitDir(t *testing.T) {
	p := plant(t)
	sub := filepath.Join(p.proj, "sub")
	p.repo(sub, "lib.st", "x\n")
	p.git("add", "sub")
	p.git("commit", "-q", "-m", "sub")
	write(t, sub, "lib.st", "y\n")
	g, err := Open(p.proj, append(os.Environ(), "GIT_DIR="+filepath.Join(p.proj, ".git"), "GIT_WORK_TREE="+p.proj))
	if err != nil {
		t.Fatal(err)
	}
	if s, err := g.Status(true, ""); err != nil || s != " M sub\n" {
		t.Errorf("status %q, %v", s, err)
	}
}

// Repositories that name each other as submodules do not keep naut busy.
func TestStatusEndsWhereSubmodulesLoop(t *testing.T) {
	p := plant(t)
	sub := filepath.Join(p.proj, "sub")
	p.repo(sub, "lib.st", "x\n")
	p.git("add", "sub")
	p.git("commit", "-q", "-m", "sub")
	head := p.in(sub, "rev-parse", "HEAD")
	p.in(sub, "config", "core.worktree", p.proj)
	p.in(sub, "update-index", "--add", "--cacheinfo", "160000,"+head+",sub")
	g, err := Open(p.proj, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Status(true, ""); err != nil {
		t.Error(err)
	}
}

// After NeverFetch no git reaches the address a partial clone names, though
// nothing in the repository's configuration is a command. The switch cannot
// be turned back, so it is thrown in a process of its own.
func TestNeverFetch(t *testing.T) {
	if dir := os.Getenv("NAUT_TEST_NEVER_FETCH"); dir != "" {
		g, err := Open(dir, nil) // before: an open one is held to it too
		if err != nil {
			t.Fatal(err)
		}
		NeverFetch()
		if _, err := g.Output("show", "HEAD"); err == nil || !strings.Contains(err.Error(), "sim-only") {
			t.Errorf("show: error %v does not say why nothing was fetched", err)
		}
		if _, err := Capture(dir, 0); err == nil || !strings.Contains(err.Error(), "sim-only") {
			t.Errorf("history: error %v does not say why nothing was fetched", err)
		}
		for _, args := range [][]string{{"commit", "--allow-empty", "-m", "x"}, {"add", "."}, {"reset", "-q"}} {
			if _, err := g.Output(args...); !errors.Is(err, ErrRefused) {
				t.Errorf("%s: %v, want it refused", args[0], err)
			}
		}
		return
	}
	p := plant(t)
	var asked atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		asked.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()
	p.partial(srv.URL)
	p.hook(p.proj, "pre-commit")
	_, _ = Capture(p.proj, 0)
	if asked.Swap(0) == 0 {
		t.Fatal("without the switch nothing was fetched: the test shows nothing")
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestNeverFetch$", "-test.v")
	cmd.Env = append(os.Environ(), "NAUT_TEST_NEVER_FETCH="+p.proj)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: TestNeverFetch") {
		t.Errorf("%v\n%s", err, out)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("git asked the address the repository names %d times", n)
	}
	if got := p.ran(); got != "" {
		t.Errorf("ran a hook:\n%s", got)
	}
}
