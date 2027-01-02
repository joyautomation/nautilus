package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// #1795: a mode change by `naut logix mode <project-dir>` leaves #1784's
// pair in the project's journal when the manifest sets audit.path: an
// intent before the controller is asked, then how it ended. No opt-in is
// needed, and without audit.path it records nothing and goes as before.

// modeProject is a Logix project at agent whose manifest has the given
// extra lines (an audit: section, or none).
func modeProject(t *testing.T, agent string, extra func(dir string) string) string {
	t.Helper()
	dir := t.TempDir()
	writeFiles2(t, dir, map[string]string{
		"nautilus.yaml": fillManifest(agent, "    comm-path: "+flagPath+"\n    writes: allowed\n"+extra(dir)),
		"Fill.ld":       fillLadder,
	})
	return dir
}

// runMode runs `naut logix mode args...` and returns stdout, stderr and
// the exit code.
func runMode(t *testing.T, args ...string) (out, errOut string, code int) {
	t.Helper()
	out = captureStdout(t, func() int {
		errOut, code = captureStderr(t, func() int { return runLogixMode(args) })
		return code
	})
	return out, errOut, code
}

// modeSet says whether the fake agent was asked to change the mode.
func modeSet(f *fakeLogixd) bool {
	for _, s := range f.seen {
		if strings.HasPrefix(s, "POST") && strings.HasSuffix(s, "/mode") {
			return true
		}
	}
	return false
}

func TestLogixModeChangeIsAudited(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.mode = "Run"
	dir := modeProject(t, agent, auditPathLine)
	journal := filepath.Join(dir, "journal")
	// The intent is on disk before the controller is asked.
	var atSet []audit.Entry
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mode") {
			atSet = journalOf(t, journal)
		}
	}
	out, errOut, code := runMode(t, "--agent", agent, "--token", auditToken, "--yes", "program", dir)
	if code != 0 || f.mode != "Program" {
		t.Fatalf("exit %d, mode %q\nstdout: %s\nstderr: %s", code, f.mode, out, errOut)
	}
	if len(atSet) != 1 || atSet[0].Action != actionLogixMode || atSet[0].Result != audit.ResultUnknown || atSet[0].Detail["outcome"] != "sending" {
		t.Fatalf("the journal as the mode was set: %+v, want the intent alone", atSet)
	}
	es := journalOf(t, journal)
	if len(es) != 2 {
		t.Fatalf("want an intent and its outcome, got %+v", es)
	}
	intent, resolved := es[0], es[1]
	if resolved.Action != actionLogixModeResolved || resolved.Result != audit.ResultOK || resolved.Detail["outcome"] != outcomeModeChanged ||
		resolved.Detail["resolves"] != intent.ID || resolved.Detail["modeAfter"] != "Program" {
		t.Errorf("outcome = %+v", resolved)
	}
	for _, e := range es {
		wantWho(t, e, "naut logix mode")
		if e.Target != "Line" || e.Detail["commPath"] != flagPath || e.Detail["modeWanted"] != "Program" ||
			e.Detail["modeBefore"] != "Run" || e.Detail["agent"] != agent {
			t.Errorf("controller fields: target %q detail %v", e.Target, e.Detail)
		}
	}
	abs, _ := filepath.Abs(journal)
	if want := "audit entry " + intent.ID + " -> " + abs; !strings.Contains(errOut, want) {
		t.Errorf("stderr lacks %q:\n%s", want, errOut)
	}
	if bytes.Contains(journalBytes(t, journal), []byte(auditToken)) {
		t.Error("the logixd token is in the journal")
	}
	verifies(t, journal)
}

// How a change the agent answered with an error ended: refused when the
// SDK said no, unknown when the call never settled (#1759).
func TestLogixModeChangeAuditOutcomes(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	refused := map[string]any{"kind": "operation_failed", "fatal": false, "message": "the keyswitch is in RUN"}
	for _, c := range []struct {
		name            string
		answer          map[string]any
		moves           bool // the controller changes mode before the agent answers the error
		result, outcome string
	}{
		{"refused", refused, false, audit.ResultRefused, outcomeRefused},
		{"unsettled", map[string]any{"kind": "sdk_service_stopped", "fatal": true, "message": "LdSdkService is not running"}, false, audit.ResultUnknown, outcomeUnknown},
		// logixd changes the mode, then reads it back: a read-back that
		// fails is a settled error after a change (Fable on #1795).
		{"changed, then an error", refused, true, audit.ResultUnknown, outcomeUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			f.mode, f.modeSetFails = "Run", c.answer
			if c.moves {
				f.hook = func(r *http.Request) {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mode") {
						f.mode = "Program"
					}
				}
			}
			dir := modeProject(t, agent, auditPathLine)
			out, errOut, code := runMode(t, "--agent", agent, "--yes", "program", dir)
			if code != 1 {
				t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
			}
			es := journalOf(t, filepath.Join(dir, "journal"))
			if len(es) != 2 || es[0].Action != actionLogixMode || es[1].Action != actionLogixModeResolved ||
				es[1].Result != c.result || es[1].Detail["outcome"] != c.outcome || es[1].Detail["resolves"] != es[0].ID {
				t.Fatalf("journal = %+v, want intent then %s/%s", es, c.result, c.outcome)
			}
		})
	}
}

// Without audit.path a change goes as before and nothing is written; a
// journal the manifest names that cannot take the entry refuses it,
// nothing sent; a read writes nothing.
func TestLogixModeAuditOptional(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Run("no audit.path", func(t *testing.T) {
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		dir := modeProject(t, agent, func(string) string { return "" })
		if out, errOut, code := runMode(t, "--agent", agent, "--yes", "program", dir); code != 0 || f.mode != "Program" {
			t.Fatalf("exit %d, mode %q\nstdout: %s\nstderr: %s", code, f.mode, out, errOut)
		}
	})
	t.Run("a file where the journal goes", func(t *testing.T) {
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		dir := modeProject(t, agent, func(dir string) string {
			return "audit:\n  path: " + filepath.ToSlash(filepath.Join(dir, "afile")) + "\n"
		})
		if err := os.WriteFile(filepath.Join(dir, "afile"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, errOut, code := runMode(t, "--agent", agent, "--yes", "program", dir)
		if code != 4 || modeSet(f) || !strings.Contains(errOut, "a mode change is not sent without its audit entry") {
			t.Fatalf("exit %d, mode set %v:\n%s", code, modeSet(f), errOut)
		}
	})
	t.Run("an intent the journal will not take", func(t *testing.T) {
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		dir := modeProject(t, agent, auditPathLine)
		downloadAuditOpened = func(a *downloadAudit) {
			a.record = func(audit.Entry) (audit.Entry, error) { return audit.Entry{}, errors.New("disk full") }
		}
		defer func() { downloadAuditOpened = nil }()
		_, errOut, code := runMode(t, "--agent", agent, "--yes", "program", dir)
		if code != 4 || modeSet(f) || !strings.Contains(errOut, "could not be written before it (disk full): nothing sent") {
			t.Fatalf("exit %d, mode set %v:\n%s", code, modeSet(f), errOut)
		}
	})
	t.Run("a read", func(t *testing.T) {
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		dir := modeProject(t, agent, auditPathLine)
		if _, errOut, code := runMode(t, "--agent", agent, dir); code != 0 {
			t.Fatalf("exit %d:\n%s", code, errOut)
		}
		if es, err := filepath.Glob(filepath.Join(dir, "journal", "audit-*.jsonl")); err != nil || len(es) != 0 {
			t.Errorf("a read wrote a journal: %v", es)
		}
	})
}

// #1795: a download from the editor (naut logix serve --project) leaves
// the same intent and outcome in the project's journal when the manifest
// sets audit.path, naming the request's caller and address; a journal it
// names that cannot be opened refuses the download, nothing sent.
func TestLogixServeDownloadIsAudited(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.mode = emptyLine, "Run"
	dir := modeProject(t, url, withDownloads(auditPathLine))
	journal := filepath.Join(dir, "journal")
	var atSend []audit.Entry
	takesTheDownload(f, func() { atSend = journalOf(t, journal) })
	p, err := loadLogixProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	captureStderr(t, func() int {
		plane, release := logixProgramPlane(dir, p, logixd.New(url, auditToken))
		defer release()
		rep, err := plane.Download(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true, Confirm: "Line",
			Requester: facade.Requester{Caller: "token:editor", From: "192.0.2.7:51234"}}, func(s string) { lines = append(lines, s) })
		if err != nil || rep.Applied != deploy.Download {
			t.Fatalf("download: %v %+v", err, rep)
		}
		return 0
	})
	if len(atSend) != 1 || atSend[0].Action != actionLogixDownload || atSend[0].Result != audit.ResultUnknown {
		t.Fatalf("the journal as the download was sent: %+v, want the intent alone", atSend)
	}
	intent, _ := wantIntentAndOutcome(t, journalOf(t, journal), audit.ResultOK, outcomeVerified)
	for _, e := range journalOf(t, journal) {
		if !strings.HasPrefix(e.User, "os:") || e.Source != audit.SourceIDE || e.Detail["command"] != "naut logix serve (editor download)" {
			t.Errorf("who: user %q source %q detail %v", e.User, e.Source, e.Detail)
		}
		if e.Target != "Line" || e.Detail["caller"] != "token:editor" || e.Detail["from"] != "192.0.2.7:51234" ||
			e.Detail["confirm"] != "Line" || e.Detail["agent"] != url || !strings.HasPrefix(e.Detail["confirmedIn"].(string), "editor") {
			t.Errorf("entry fields: target %q detail %v", e.Target, e.Detail)
		}
	}
	abs, _ := filepath.Abs(journal)
	if !hasLine(lines, "audit entry "+intent.ID+" -> "+abs) {
		t.Errorf("progress does not name the entry:\n%s", strings.Join(lines, "\n"))
	}
	if bytes.Contains(journalBytes(t, journal), []byte(auditToken)) {
		t.Error("the logixd token is in the journal")
	}
	verifies(t, journal)

	t.Run("a request's own words are capped", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.controllerL5X, f.mode = emptyLine, "Run"
		dir := modeProject(t, url, withDownloads(auditPathLine))
		p, err := loadLogixProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		long := strings.Repeat("x", 5000)
		captureStderr(t, func() int {
			plane, release := logixProgramPlane(dir, p, logixd.New(url, ""))
			defer release()
			_, _ = plane.Download(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true, Confirm: long, Plan: long}, func(string) {})
			return 0
		})
		es := journalOf(t, filepath.Join(dir, "journal"))
		if len(es) == 0 {
			t.Fatal("no entry for a refused download")
		}
		for _, e := range es {
			for _, k := range []string{"confirm", "plan"} {
				if v, _ := e.Detail[k].(string); len(v) > 210 {
					t.Errorf("%s is %d bytes in the journal", k, len(v))
				}
			}
		}
	})
	t.Run("a journal that cannot be opened", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.controllerL5X, f.mode = emptyLine, "Run"
		dir := modeProject(t, url, withDownloads(func(dir string) string {
			return "audit:\n  path: " + filepath.ToSlash(filepath.Join(dir, "afile")) + "\n"
		}))
		if err := os.WriteFile(filepath.Join(dir, "afile"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		p, err := loadLogixProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		captureStderr(t, func() int {
			plane, release := logixProgramPlane(dir, p, logixd.New(url, ""))
			defer release()
			_, err := plane.Download(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true, Confirm: "Line"}, func(string) {})
			if err == nil || !strings.Contains(err.Error(), "a download is not sent without its audit entry") {
				t.Errorf("err = %v", err)
			}
			return 0
		})
		if sent(f) {
			t.Errorf("the controller was asked to change: %v", f.seen)
		}
	})
}

// #1837: the editor's Run button (POST /api/logix/run, RunAfter) leaves
// the same logix.mode pair as naut logix mode when the manifest sets
// audit.path, with the same rules: refused only when the controller is
// still in its mode before, otherwise unknown.
func TestLogixServeRunAfterIsAudited(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	who := facade.Requester{Caller: "token:editor", From: "192.0.2.7:51234"}
	refused := map[string]any{"kind": "operation_failed", "fatal": false, "message": "the keyswitch is in PROG"}
	run := func(t *testing.T, extra func(string) string, setup func(f *fakeLogixd, dir string)) (f *fakeLogixd, dir string, lines []string, err error) {
		t.Helper()
		f, url, stop := newFakeLogixd(t)
		t.Cleanup(stop)
		f.mode = "Program"
		dir = modeProject(t, url, withDownloads(extra))
		if setup != nil {
			setup(f, dir)
		}
		p, perr := loadLogixProject(dir)
		if perr != nil {
			t.Fatal(perr)
		}
		captureStderr(t, func() int {
			plane, release := logixProgramPlane(dir, p, logixd.New(url, auditToken))
			defer release()
			plane.Warm = nil
			_, err = plane.RunAfter(context.Background(), who)
			return 0
		})
		return f, dir, lines, err
	}
	for _, c := range []struct {
		name            string
		setup           func(f *fakeLogixd)
		result, outcome string
	}{
		{"changed", nil, audit.ResultOK, outcomeModeChanged},
		{"refused", func(f *fakeLogixd) { f.modeSetFails = refused }, audit.ResultRefused, outcomeRefused},
		{"changed, then an error", func(f *fakeLogixd) {
			f.modeSetFails = refused
			f.hook = func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mode") {
					f.mode = "Run"
				}
			}
		}, audit.ResultUnknown, outcomeUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The intent is on disk when the controller is asked.
			var atSet []audit.Entry
			_, dir, _, err := run(t, auditPathLine, func(f *fakeLogixd, dir string) {
				if c.setup != nil {
					c.setup(f)
				}
				inner := f.hook
				f.hook = func(r *http.Request) {
					if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mode") {
						atSet = journalOf(t, filepath.Join(dir, "journal"))
					}
					if inner != nil {
						inner(r)
					}
				}
			})
			journal := filepath.Join(dir, "journal")
			if (err == nil) != (c.result == audit.ResultOK) {
				t.Fatalf("RunAfter err = %v, want result %s", err, c.result)
			}
			es := journalOf(t, journal)
			if len(es) != 2 || es[0].Action != actionLogixMode || es[1].Action != actionLogixModeResolved ||
				es[1].Result != c.result || es[1].Detail["outcome"] != c.outcome || es[1].Detail["resolves"] != es[0].ID {
				t.Fatalf("journal = %+v, want intent then %s/%s", es, c.result, c.outcome)
			}
			if len(atSet) != 1 || atSet[0].Action != actionLogixMode || atSet[0].Result != audit.ResultUnknown {
				t.Errorf("the journal as the mode was set: %+v, want the intent alone", atSet)
			}
			for _, e := range es {
				if e.Source != audit.SourceIDE || e.Target != "Line" || e.Detail["caller"] != "token:editor" || e.Detail["from"] != "192.0.2.7:51234" ||
					e.Detail["modeBefore"] != "Program" || e.Detail["modeWanted"] != "Run" || e.Detail["command"] != "naut logix serve (editor run)" {
					t.Errorf("entry: source %q target %q detail %v", e.Source, e.Target, e.Detail)
				}
			}
			if bytes.Contains(journalBytes(t, journal), []byte(auditToken)) {
				t.Error("the logixd token is in the journal")
			}
			verifies(t, journal)
		})
	}
	t.Run("no audit.path", func(t *testing.T) {
		f, dir, _, err := run(t, func(string) string { return "" }, nil)
		if err != nil || f.mode != "Run" {
			t.Fatalf("err %v, mode %q", err, f.mode)
		}
		if es, _ := filepath.Glob(filepath.Join(dir, "journal", "audit-*.jsonl")); len(es) != 0 {
			t.Errorf("a journal was written: %v", es)
		}
	})
	t.Run("a journal that cannot be opened", func(t *testing.T) {
		f, _, _, err := run(t, func(dir string) string {
			if err := os.WriteFile(filepath.Join(dir, "afile"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
			return "audit:\n  path: " + filepath.ToSlash(filepath.Join(dir, "afile")) + "\n"
		}, nil)
		if err == nil || !strings.Contains(err.Error(), "a mode change is not sent without its audit entry") || modeSet(f) {
			t.Fatalf("err %v, mode set %v", err, modeSet(f))
		}
	})
}

// #1835: naut logix mode <project-dir> goes through the logixd the
// manifest names (target.logix.agent), as deploy and download do.
func TestLogixModeBindsTheManifestAgent(t *testing.T) {
	none := func(string) string { return "" }
	t.Run("manifest agent used", func(t *testing.T) {
		t.Setenv("NAUTILUS_LOGIXD_URL", "")
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		dir := modeProject(t, agent, none)
		out, errOut, code := runMode(t, "--yes", "program", dir)
		if code != 0 || f.mode != "Program" {
			t.Fatalf("exit %d, mode %q\n%s\n%s", code, f.mode, out, errOut)
		}
	})
	t.Run("same agent repeated is fine", func(t *testing.T) {
		t.Setenv("NAUTILUS_LOGIXD_URL", "")
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		dir := modeProject(t, agent, none)
		if _, errOut, code := runMode(t, "--agent", agent+"/", "--yes", "program", dir); code != 0 {
			t.Fatalf("exit %d\n%s", code, errOut)
		}
	})
	for _, how := range []string{"flag", "env"} {
		t.Run("conflicting "+how+" refused, nothing sent", func(t *testing.T) {
			t.Setenv("NAUTILUS_LOGIXD_URL", "")
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			other, otherURL, stopOther := newFakeLogixd(t)
			defer stopOther()
			f.mode, other.mode = "Run", "Run"
			dir := modeProject(t, agent, none)
			args := []string{"--yes", "program", dir}
			if how == "flag" {
				args = append([]string{"--agent", otherURL}, args...)
			} else {
				t.Setenv("NAUTILUS_LOGIXD_URL", otherURL)
			}
			_, errOut, code := runMode(t, args...)
			if code != 4 || !strings.Contains(errOut, otherURL) || !strings.Contains(errOut, agent) || !strings.Contains(errOut, "nothing sent") {
				t.Errorf("exit %d, want 4 naming both agents:\n%s", code, errOut)
			}
			if len(f.seen)+len(other.seen) != 0 {
				t.Errorf("requests reached an agent: %v %v", f.seen, other.seen)
			}
		})
	}
	t.Run("a read is refused too", func(t *testing.T) {
		t.Setenv("NAUTILUS_LOGIXD_URL", "")
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		_, otherURL, stopOther := newFakeLogixd(t)
		defer stopOther()
		dir := modeProject(t, agent, none)
		if _, _, code := runMode(t, "--agent", otherURL, dir); code != 4 || len(f.seen) != 0 {
			t.Errorf("exit %d, seen %v", code, f.seen)
		}
	})
	t.Run("no manifest agent: unchanged", func(t *testing.T) {
		t.Setenv("NAUTILUS_LOGIXD_URL", "")
		f, agent, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Run"
		dir := modeProject(t, "", none)
		if out, errOut, code := runMode(t, "--agent", agent, "--yes", "program", dir); code != 0 || f.mode != "Program" {
			t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
		}
	})
}

// A client that closes the Run request after the mode was asked for:
// logixd goes on and finishes, so the journal records the mode read
// back, not a failure with the mode unknown.
func TestLogixServeRunAfterCancelledRecordsTheRealOutcome(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		name, final, result, outcome string
	}{
		{"finished in Run", "Run", audit.ResultOK, outcomeModeChanged},
		{"still in Program", "Program", audit.ResultUnknown, outcomeUnknown},
		// A mode that merely contains "run" is not Run.
		{"a mode that contains run", "Prerun Fault", audit.ResultUnknown, outcomeUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := deploy.CancelReadBack
			deploy.CancelReadBack = 600 * time.Millisecond
			t.Cleanup(func() { deploy.CancelReadBack = old })
			f, url, stop := newFakeLogixd(t)
			t.Cleanup(stop)
			f.mode = "Program"
			if c.final != "Run" {
				// logixd finishes, and the controller refuses the change.
				f.modeSetFails = map[string]any{"kind": "operation_failed", "fatal": false, "message": "the keyswitch is in PROG"}
			}
			dir := modeProject(t, url, withDownloads(auditPathLine))
			ctx, cancel := context.WithCancel(context.Background())
			f.hook = func(r *http.Request) {
				if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mode") {
					cancel() // the client goes away as the change starts
					time.Sleep(100 * time.Millisecond)
					if c.final != "Run" {
						f.mode = c.final
					}
				}
			}
			p, err := loadLogixProject(dir)
			if err != nil {
				t.Fatal(err)
			}
			captureStderr(t, func() int {
				plane, release := logixProgramPlane(dir, p, logixd.New(url, auditToken))
				defer release()
				plane.Warm = nil
				_, err = plane.RunAfter(ctx, facade.Requester{Caller: "token:editor", From: "192.0.2.7:51234"})
				return 0
			})
			if err == nil {
				t.Fatal("RunAfter answered without an error after the cancel")
			}
			es := journalOf(t, filepath.Join(dir, "journal"))
			if len(es) != 2 || es[1].Result != c.result || es[1].Detail["outcome"] != c.outcome || es[1].Detail["cancelledByClient"] != true {
				t.Fatalf("journal = %+v, want %s/%s noting the cancel", es, c.result, c.outcome)
			}
			if c.result == audit.ResultUnknown && !strings.Contains(fmt.Sprint(es[1].Detail["reason"]), "cancelled by the client, mode read back as "+c.final) {
				t.Errorf("reason = %v", es[1].Detail["reason"])
			}
		})
	}
}
