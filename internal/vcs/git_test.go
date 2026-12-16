package vcs

import (
	"context"
	"errors"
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
	"testing"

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
		"ssh command of a partial clone": {
			plant: func(p *planted) {
				p.partial("ssh://host.invalid/x")
				p.git("config", "core.sshCommand", p.mark)
			},
			plain: []string{"show", "HEAD"},
			fails: true,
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

// Nothing that ships starts git anywhere but in this package. tools/ is the
// maintainers' own and runs on this repository.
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
