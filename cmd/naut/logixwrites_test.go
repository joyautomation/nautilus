package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// writesProject is a project directory whose manifest names the
// controller Line at commPath and says target.logix.writes: writes ("" for
// none), with extra manifest lines under target.logix.
func writesProject(t *testing.T, commPath, writes, extra string) string {
	t.Helper()
	dir := t.TempDir()
	m := "name: line\ntarget:\n  logix:\n    controller: Line\n    comm-path: " + commPath + "\n"
	if writes != "" {
		m += "    writes: " + writes + "\n"
	}
	m += extra
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// writesFillProject is the Fill project at agent (fillManifest), at
// flagPath, saying target.logix.writes: writes ("" for none), with extra
// lines (an audit: section, an agent: line).
func writesFillProject(t *testing.T, agent, writes string, extra func(dir string) string) string {
	t.Helper()
	dir := t.TempDir()
	m := "    comm-path: " + flagPath + "\n"
	if writes != "" {
		m += "    writes: " + writes + "\n"
	}
	writeFiles2(t, dir, map[string]string{"nautilus.yaml": fillManifest(agent, m+extra(dir)), "Fill.ld": fillLadder})
	return dir
}

func noExtra(string) string { return "" }

// refusedIn says the journal at dir/journal holds one entry, the
// refusal of action, nothing else.
func refusedIn(t *testing.T, dir, action string) {
	t.Helper()
	es := journalOf(t, filepath.Join(dir, "journal"))
	if len(es) != 1 || es[0].Action != action || es[0].Result != audit.ResultRefused || !strings.Contains(es[0].Detail["reason"].(string), "target.logix.") {
		t.Errorf("journal = %+v, want one %s refusal", es, action)
	}
}

// noJournal says nothing was journalled at dir/journal.
func noJournal(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "journal")); err == nil {
		if es := journalOf(t, filepath.Join(dir, "journal")); len(es) != 0 {
			t.Errorf("journal = %+v, want nothing", es)
		}
	}
}

// `naut logix deploy --online` goes only where target.logix.writes
// allows it, at the manifest's comm path and through its logixd. A
// refusal asks nothing of the agent, exits 4 and is journalled.
func TestLogixDeployOnlineNeedsWritesAllowed(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		name, writes string
		args         func(url, other string) []string
		want         string // "" for allowed
	}{
		{"absent", "", func(url, _ string) []string { return []string{"--agent", url} },
			"refusing an online edit of Line at " + flagPath + ": target.logix.writes is not allowed (the default is refused); nothing sent. To let nautilus change the program this controller runs, set target.logix.writes: allowed"},
		{"refused", "refused", func(url, _ string) []string { return []string{"--agent", url} }, "target.logix.writes is not allowed"},
		{"another comm path", "allowed", func(url, _ string) []string {
			return []string{"--agent", url, "--comm-path", `AB_ETH-1\10.0.0.9\Backplane\0`}
		},
			`refusing an online edit at --comm-path AB_ETH-1\10.0.0.9\Backplane\0: target.logix.comm-path is`},
		{"another logixd", "allowed", func(_, other string) []string { return []string{"--agent", other} }, "target.logix.writes covers the controller behind that logixd only"},
		{"allowed", "allowed", func(url, _ string) []string { return []string{"--agent", url} }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			o, other, stopOther := newFakeLogixd(t)
			defer stopOther()
			dir := writesFillProject(t, url, c.writes, auditPathLine)
			var errOut string
			var code int
			captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int {
					return runLogixDeploy(append(append(c.args(url, other), "--online"), dir))
				})
				return code
			})
			if c.want == "" {
				if code == 4 || len(f.seen) == 0 || strings.Contains(errOut, "target.logix.writes") {
					t.Errorf("allowed: exit %d, agent asked %v:\n%s", code, f.seen, errOut)
				}
				// Allowed: whatever the edit's own outcome (journalled as an
				// edit), never a refusal by the setting.
				if _, err := os.Stat(filepath.Join(dir, "journal")); err == nil {
					for _, e := range journalOf(t, filepath.Join(dir, "journal")) {
						if r, _ := e.Detail["reason"].(string); strings.Contains(r, "target.logix.writes") {
							t.Errorf("allowed, yet journalled as refused by the setting: %+v", e)
						}
					}
				}
				return
			}
			if code != 4 || !strings.Contains(errOut, c.want) {
				t.Errorf("exit %d, want 4 and %q:\n%s", code, c.want, errOut)
			}
			if len(f.seen)+len(o.seen) != 0 {
				t.Errorf("the refused edit reached an agent: %v %v", f.seen, o.seen)
			}
			refusedIn(t, dir, actionLogixEdit)
		})
	}
}

// The build plan says whether --online would go.
func TestLogixDeployBuildSaysWhetherOnlineEditsGo(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for writes, want := range map[string]string{"": "online edits: refused (target.logix.writes)", "allowed": "online edits: allowed (target.logix.writes)"} {
		_, url, stop := newFakeLogixd(t)
		dir := t.TempDir()
		m := ""
		if writes != "" {
			m = "    writes: " + writes + "\n"
		}
		writeFiles2(t, dir, map[string]string{"nautilus.yaml": fillManifest(url, m), "Fill.ld": fillLadder}) // no comm path: built only
		var errOut string
		out := captureStdout(t, func() int {
			var code int
			errOut, code = captureStderr(t, func() int { return runLogixDeploy([]string{"--agent", url, dir}) })
			return code
		})
		stop()
		if !strings.Contains(out, want) {
			t.Errorf("writes %q: the build does not say %q:\n%s\n%s", writes, want, out, errOut)
		}
	}
}

// `naut logix push --comm-path` (an online push, finalized or not) needs
// --project, whose manifest allows writes, names that comm path and the
// logixd it goes through. Refused before the agent is asked anything.
func TestLogixPushOnlineNeedsWritesAllowed(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	rungs := writeTemp(t, "r.L5X", "<x/>")
	for _, c := range []struct {
		name, writes, extra string
		commPath, want      string
		project             bool
		code                int
	}{
		{"no project", "", "", flagPath, "an online push needs --project <dir>", false, 4},
		{"absent", "", "", flagPath, "refusing an online edit of Line at " + flagPath + ": target.logix.writes is not allowed", true, 4},
		{"another comm path", "allowed", "", `AB_ETH-1\10.0.0.9\Backplane\0`, "target.logix.writes covers that controller only", true, 4},
		{"another logixd", "allowed", "    agent: http://192.0.2.7:8188\n", flagPath, "target.logix.writes covers the controller behind that logixd only", true, 4},
		{"bad value", "maybe", "", flagPath, `target.logix.writes: "maybe" is neither allowed nor refused`, true, 2},
	} {
		for _, finalize := range []bool{true, false} {
			t.Run(c.name, func(t *testing.T) {
				f, url, stop := newFakeLogixd(t)
				defer stop()
				jdir := t.TempDir()
				args := []string{"--agent", url, "--program", "MainProgram", "--routine", "MainRoutine", "--comm-path", c.commPath}
				if finalize {
					args = append(args, "--finalize")
				}
				if c.project {
					args = append(args, "--project", writesProject(t, flagPath, c.writes, c.extra+auditPathLine(jdir)))
				}
				errOut, code := captureStderr(t, func() int { return runLogixPush(append(args, rungs)) })
				if code != c.code || !strings.Contains(errOut, c.want) {
					t.Errorf("finalize %v: exit %d, want %d and %q:\n%s", finalize, code, c.code, c.want, errOut)
				}
				if len(f.seen) != 0 {
					t.Errorf("finalize %v: the refused push reached the agent: %v", finalize, f.seen)
				}
				if c.code == 4 && c.project {
					refusedIn(t, jdir, actionLogixEdit)
				}
			})
		}
	}
	// --project is for an online push only.
	if _, code := captureStderr(t, func() int {
		return runLogixPush([]string{"--program", "P", "--routine", "R", "--project", t.TempDir(), writeTemp(t, "p.ACD", "x"), rungs})
	}); code != 2 {
		t.Errorf("offline push with --project: exit %d, want 2", code)
	}
}

// A mode change by `naut logix mode` needs the project form (or
// --project), whose manifest allows writes, names the comm path and the
// logixd. Reading the mode needs none of it.
func TestLogixModeChangeNeedsWritesAllowed(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		name, writes, extra string
		args                func(url, proj string) []string
		want                string
		code                int
	}{
		{"comm path only", "allowed", "", func(url, _ string) []string {
			return []string{"--agent", url, "--comm-path", flagPath, "--yes", "program"}
		},
			"a mode change needs --project <dir> (or the project directory), whose nautilus.yaml names this controller and says target.logix.writes: allowed; nothing sent", 4},
		{"absent", "", "", func(url, proj string) []string { return []string{"--agent", url, "--yes", "program", proj} },
			"refusing to put Line at " + flagPath + " in Program: target.logix.writes is not allowed (the default is refused); nothing sent. Set target.logix.writes: allowed in the project's nautilus.yaml", 4},
		{"another comm path", "allowed", "", func(url, proj string) []string {
			return []string{"--agent", url, "--comm-path", `AB_ETH-1\10.0.0.9\Backplane\0`, "--project", proj, "--yes", "run"}
		}, "target.logix.writes covers that controller only", 4},
		{"another logixd", "allowed", "    agent: http://192.0.2.7:8188\n", func(url, proj string) []string { return []string{"--agent", url, "--yes", "program", proj} },
			"target.logix.writes covers the controller behind that logixd only", 4},
		{"bad value", "maybe", "", func(url, proj string) []string { return []string{"--agent", url, "--yes", "program", proj} },
			`"maybe" is neither allowed nor refused`, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.mode = "Run"
			jdir := t.TempDir()
			proj := writesProject(t, flagPath, c.writes, c.extra+auditPathLine(jdir))
			_, errOut, code := runMode(t, c.args(url, proj)...)
			if code != c.code || !strings.Contains(errOut, c.want) {
				t.Errorf("exit %d, want %d and %q:\n%s", code, c.code, c.want, errOut)
			}
			if len(f.seen) != 0 {
				t.Errorf("the refused change reached the agent: %v", f.seen)
			}
			if c.code == 4 && c.name != "comm path only" {
				refusedIn(t, jdir, actionLogixMode)
			}
		})
	}
	// Reading the mode of a project that refuses writes still reads.
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.mode = "Run"
	out, errOut, code := runMode(t, "--agent", url, writesProject(t, flagPath, "", ""))
	if code != 0 || !strings.Contains(out, " is Run") || modeSet(f) {
		t.Errorf("read: exit %d\n%s\n%s", code, out, errOut)
	}
}

// The editor's online edit (naut logix serve) goes only where
// target.logix.writes, read again at each edit, allows it. Refused, it
// asks nothing of the agent and is journalled; a session held from
// before the setting changed is closed, which goes offline and releases
// the project and sends no edit. Warm, which nobody asked for, opens no
// session where writes are not allowed, and says nothing.
func TestLogixServeOnlineEditNeedsWritesAllowed(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	plane := func(t *testing.T, dir, url string) (*facade.ProgramPlane, func()) {
		t.Helper()
		p, err := loadLogixProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		return logixProgramPlane(dir, p, logixd.New(url, ""))
	}
	// Read again at each edit: serve started where writes were allowed,
	// and the manifest now refuses them. The refusal is serve's own (the
	// editor's words, the journal entry), not deploy's backstop.
	t.Run("refused", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		dir := writesFillProject(t, url, "allowed", noExtra)
		captureStderr(t, func() int {
			pl, release := plane(t, dir, url)
			defer release()
			writeFiles2(t, dir, map[string]string{"nautilus.yaml": fillManifest(url, "    comm-path: "+flagPath+"\n"+auditPathLine(dir))})
			_, err := pl.Deploy(facade.WithRequester(context.Background(), asked), fillLadder, func(string) {})
			want := "refusing an online edit from the editor of Line at " + flagPath + ": target.logix.writes is not allowed (the default is refused); nothing sent."
			if !errors.As(err, new(*deploy.WritesRefusedError)) || !strings.HasPrefix(fmt.Sprint(err), want) {
				t.Errorf("err = %v, want %q", err, want)
			}
			return 0
		})
		if len(f.seen) != 0 {
			t.Errorf("the refused edit reached the agent: %v", f.seen)
		}
		refusedIn(t, dir, actionLogixEdit)
		if es := journalOf(t, filepath.Join(dir, "journal")); len(es) == 1 && (es[0].Source != audit.SourceIDE || es[0].Detail["caller"] != asked.Caller || es[0].Detail["from"] != asked.From) {
			t.Errorf("the refusal %+v, want source %q and who asked", es[0], audit.SourceIDE)
		}
	})
	// And the other way: serve started where writes were refused, the
	// manifest now allows them, and the next edit goes.
	t.Run("refused, then allowed", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.controllerL5X, f.mode = emptyLine, "Program"
		dir := writesFillProject(t, url, "", noExtra)
		captureStderr(t, func() int {
			pl, release := plane(t, dir, url)
			defer release()
			if _, err := pl.Deploy(context.Background(), fillLadder, func(string) {}); !errors.As(err, new(*deploy.WritesRefusedError)) {
				t.Errorf("refused: err = %v", err)
			}
			writeFiles2(t, dir, map[string]string{"nautilus.yaml": fillManifest(url, "    comm-path: "+flagPath+"\n    writes: allowed\n")})
			if _, err := pl.Deploy(context.Background(), fillLadder, func(string) {}); errors.As(err, new(*deploy.WritesRefusedError)) || errors.As(err, new(*deploy.WritesUnsetError)) {
				t.Errorf("allowed now: err = %v", err)
			}
			return 0
		})
		if indexOf(f.seen, "/online") < 0 {
			t.Errorf("the edit once allowed opened no session: %v", f.seen)
		}
	})
	t.Run("another logixd", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		dir := writesFillProject(t, "http://192.0.2.7:8188", "allowed", noExtra)
		captureStderr(t, func() int {
			pl, release := plane(t, dir, url)
			defer release()
			if _, err := pl.Deploy(context.Background(), fillLadder, func(string) {}); err == nil || !strings.Contains(err.Error(), "target.logix.writes covers the controller behind that logixd only") {
				t.Errorf("err = %v", err)
			}
			return 0
		})
		if len(f.seen) != 0 {
			t.Errorf("the refused edit reached the agent: %v", f.seen)
		}
	})
	t.Run("a held session is closed, nothing finalized", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.controllerL5X, f.mode = emptyLine, "Program"
		dir := writesFillProject(t, url, "allowed", noExtra)
		var seen []string
		captureStderr(t, func() int {
			pl, release := plane(t, dir, url)
			defer release()
			_, _ = pl.Deploy(context.Background(), fillLadder, func(string) {}) // opens a session
			if indexOf(f.seen, "/online") < 0 {
				t.Fatalf("no session opened: %v", f.seen)
			}
			writeFiles2(t, dir, map[string]string{"nautilus.yaml": fillManifest(url, "    comm-path: "+flagPath+"\n")})
			f.seen = nil
			if _, err := pl.Deploy(context.Background(), fillLadder, func(string) {}); !errors.As(err, new(*deploy.WritesRefusedError)) {
				t.Errorf("err = %v", err)
			}
			seen = append(seen, f.seen...) // before release closes anything
			return 0
		})
		offline, closed := false, false
		for _, s := range seen {
			switch {
			case strings.HasPrefix(s, "POST") && strings.HasSuffix(s, "/offline"):
				offline = true
			case strings.HasPrefix(s, "DELETE /v1/sessions/"):
				closed = true
			default:
				t.Errorf("the refusal sent %q: only going offline and releasing the session may go", s)
			}
		}
		if !offline || !closed {
			t.Errorf("the held session was not let go: %v", seen)
		}
	})
	t.Run("warm", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		dir := writesFillProject(t, url, "", auditPathLine)
		var lines []string
		errOut, _ := captureStderr(t, func() int {
			pl, release := plane(t, dir, url)
			defer release()
			pl.Warm(context.Background(), func(s string) { lines = append(lines, s) })
			return 0
		})
		if len(f.seen) != 0 || len(lines) != 0 || strings.Contains(errOut, "online session") {
			t.Errorf("warm with writes refused: agent %v, progress %v, log:\n%s", f.seen, lines, errOut)
		}
		noJournal(t, dir)
	})
}

// naut check reads target.logix.writes: allowed, refused or absent; any
// other value is an error, never allowed.
func TestCheckLogixWritesValue(t *testing.T) {
	const head = "name: d\ntasks:\n  - program: main.st\n    scan: 100ms\ntarget:\n  logix:\n    controller: C\n"
	const prog = "PROGRAM main\nVAR x : BOOL; END_VAR\nx := TRUE;\nEND_PROGRAM\n"
	for _, w := range []string{"", "    writes: allowed\n", "    writes: refused\n"} {
		if out, code := checkIn(t, map[string]string{"nautilus.yaml": head + w, "main.st": prog}); code != 0 || strings.Contains(out, "logix/writes") {
			t.Errorf("%q: exit %d:\n%s", w, code, out)
		}
	}
	if _, code := checkIn(t, map[string]string{"nautilus.yaml": head + "    writes: yes\n", "main.st": prog}); code == 0 {
		t.Errorf("writes: yes passes naut check")
	}
}
