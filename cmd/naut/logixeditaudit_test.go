package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// An online edit target.logix.writes allows leaves #1784's pair in the
// project's journal when the manifest sets audit.path: logix.edit,
// result unknown, on disk before the import, then logix.edit.resolved
// with how it ended. Each names the controller, its comm path and what
// the edit touches.

// importJournal makes f read the journal at dir/journal as the import
// arrives, into *at, then run then (nil: nothing) before it answers.
func importJournal(t *testing.T, f *fakeLogixd, dir string, at *[]audit.Entry, then func()) {
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/import-rungs") {
			*at = journalOf(t, filepath.Join(dir, "journal"))
			if then != nil {
				then()
			}
		}
	}
}

// cut is a then for importJournal: the connection drops before the
// agent answers.
func cut() { panic(http.ErrAbortHandler) }

// builtLine is the Line.L5X a build of the Fill project with Fill.ld
// src hands the agent: what the controller holds once an edit to src
// has taken.
func builtLine(t *testing.T, src string) string {
	t.Helper()
	f, url, stop := newFakeLogixd(t)
	defer stop()
	dir := writesFillProject(t, url, "allowed", noExtra)
	writeFiles2(t, dir, map[string]string{"Fill.ld": src})
	runsFill(t, f, url, dir)
	return f.controllerL5X
}

// imported reports whether f was sent an import.
func imported(f *fakeLogixd) bool {
	for _, seen := range f.seen {
		if strings.HasSuffix(seen, "/import-rungs") {
			return true
		}
	}
	return false
}

// unwritable makes the journal at dir/journal refuse a new entry, and
// puts it back when the test ends.
func unwritable(t *testing.T, dir string) {
	jdir := filepath.Join(dir, "journal")
	es, _ := os.ReadDir(jdir)
	for _, e := range es {
		_ = os.Chmod(filepath.Join(jdir, e.Name()), 0o400)
	}
	_ = os.Chmod(jdir, 0o500)
	t.Cleanup(func() {
		_ = os.Chmod(jdir, 0o755)
		for _, e := range es {
			_ = os.Chmod(filepath.Join(jdir, e.Name()), 0o644)
		}
	})
}

// servePlane is the program plane naut logix serve hands the editor
// for the project in dir, through the logixd at url.
func servePlane(t *testing.T, dir, url string) (*facade.ProgramPlane, func()) {
	t.Helper()
	p, err := loadLogixProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	return logixProgramPlane(dir, p, logixd.New(url, ""))
}

// sdkRefused is an import the SDK refused (operation_failed, settled).
var sdkRefused = map[string]any{"kind": "operation_failed", "fatal": false, "message": "rung 1 does not verify"}

// asked is the requester the editor tests send an online edit as.
var asked = facade.Requester{Caller: "token:ops", From: "192.0.2.9:5555"}

// runsFill makes the fake controller run the Fill project in dir as
// built (a build-only deploy hands it over), so an edited rung goes as an
// online edit.
func runsFill(t *testing.T, f *fakeLogixd, url, dir string) {
	t.Helper()
	f.controllerL5X, f.mode = emptyLine, "Run"
	captureStdout(t, func() int {
		_, code := captureStderr(t, func() int { return runLogixDeploy([]string{"--agent", url, dir}) })
		return code
	})
	for name, raw := range f.files {
		if strings.HasSuffix(name, "/Line.L5X") {
			f.controllerL5X = string(raw)
			return
		}
	}
	t.Fatal("the build handed the agent no Line.L5X")
}

// fillEdited is fillLadder with one rung changed.
var fillEdited = strings.Replace(fillLadder, "RUNG step Start", "RUNG step /Start", 1)

// editPair checks the journal holds the intent alone at the import (at)
// and, at the end, the intent and one resolution with result.
func editPair(t *testing.T, dir string, at []audit.Entry, result string) []audit.Entry {
	t.Helper()
	if len(at) != 1 || at[0].Action != actionLogixEdit || at[0].Result != audit.ResultUnknown || at[0].Detail["outcome"] != "sending" {
		t.Fatalf("the journal at the import: %+v, want the intent alone", at)
	}
	es := journalOf(t, filepath.Join(dir, "journal"))
	if len(es) != 2 || es[1].Action != actionLogixEditResolved || es[1].Detail["resolves"] != es[0].ID || es[1].Result != result {
		t.Fatalf("journal = %+v, want the intent and a %s resolution", es, result)
	}
	if es[0].Detail["commPath"] != flagPath || es[0].Target == "" {
		t.Errorf("the intent does not name the controller and its comm path: %+v", es[0])
	}
	return es
}

func TestLogixServeOnlineEditIsAudited(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	edited := builtLine(t, fillEdited)
	stopped := map[string]any{"kind": "sdk_service_stopped", "fatal": true, "message": "the SDK service is not running"}
	for _, c := range []struct {
		name    string
		fails   map[string]any
		then    func(f *fakeLogixd)
		result  string
		outcome string
	}{
		{"verified", nil, func(f *fakeLogixd) { f.controllerL5X = edited }, audit.ResultOK, outcomeVerified},
		{"in doubt", stopped, nil, audit.ResultUnknown, outcomeUnknown},
		// The SDK's own refusal after the intent: never "nothing sent".
		{"refused by the SDK", sdkRefused, nil, audit.ResultUnknown, outcomeUnknown},
		{"connection cut", nil, func(*fakeLogixd) { cut() }, audit.ResultUnknown, outcomeUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			dir := writesFillProject(t, url, "allowed", auditPathLine)
			runsFill(t, f, url, dir)
			f.importFails = c.fails
			var at []audit.Entry
			importJournal(t, f, dir, &at, func() {
				if c.then != nil {
					c.then(f)
				}
			})
			captureStderr(t, func() int {
				pl, release := servePlane(t, dir, url)
				defer release()
				_, _ = pl.Deploy(facade.WithRequester(context.Background(), asked), fillEdited, func(string) {})
				return 0
			})
			es := editPair(t, dir, at, c.result)
			if es[0].Source != audit.SourceIDE || es[0].Detail["routine"] == nil || es[0].Detail["rungs"] == nil {
				t.Errorf("the intent: %+v, want source ide and what the edit touches", es[0])
			}
			if es[0].Detail["caller"] != asked.Caller || es[0].Detail["from"] != asked.From {
				t.Errorf("the intent does not name who asked: %+v", es[0].Detail)
			}
			if es[1].Detail["outcome"] != c.outcome {
				t.Errorf("resolved %+v, want outcome %q", es[1], c.outcome)
			}
			if r, _ := es[1].Detail["reason"].(string); c.fails != nil && !strings.Contains(r, c.fails["message"].(string)) {
				t.Errorf("resolved %+v, want the edit's own error as its reason", es[1])
			}
			if c.outcome == outcomeVerified && (es[1].Detail["replaced"] == nil || es[1].Detail["modeAfter"] == nil) {
				t.Errorf("verified without replaced and modeAfter: %+v", es[1].Detail)
			}
		})
	}
	// A journal the manifest names that cannot be opened refuses the edit
	// before the agent is asked anything.
	t.Run("journal cannot be opened", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		dir := writesFillProject(t, url, "allowed", func(dir string) string {
			bad := filepath.Join(dir, "afile")
			writeFiles2(t, dir, map[string]string{"afile": "x"})
			return "audit:\n  path: " + filepath.ToSlash(bad) + "\n"
		})
		runsFill(t, f, url, dir)
		f.seen = nil
		var err error
		captureStderr(t, func() int {
			pl, release := servePlane(t, dir, url)
			defer release()
			_, err = pl.Deploy(context.Background(), fillEdited, func(string) {})
			return 0
		})
		if err == nil || imported(f) {
			t.Errorf("err = %v, imported %v: want refused, nothing sent", err, imported(f))
		}
	})
}

func TestLogixDeployOnlineIsAudited(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		name  string
		fails map[string]any
		step  bool // the step in doubt is named (an OutcomeUnknownError)
	}{
		{"in doubt", map[string]any{"kind": "sdk_service_stopped", "fatal": true, "message": "the SDK service is not running"}, true},
		// The SDK's own refusal after the intent: never "nothing sent".
		{"refused by the SDK", sdkRefused, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			dir := writesFillProject(t, url, "allowed", auditPathLine)
			runsFill(t, f, url, dir)
			f.importFails = c.fails
			writeFiles2(t, dir, map[string]string{"Fill.ld": fillEdited})
			var at []audit.Entry
			importJournal(t, f, dir, &at, nil)
			captureStdout(t, func() int {
				_, code := captureStderr(t, func() int { return runLogixDeploy([]string{"--agent", url, "--token", auditToken, "--online", dir}) })
				return code
			})
			es := editPair(t, dir, at, audit.ResultUnknown)
			// The edit's own outcome, not Close's fallback.
			if r, _ := es[1].Detail["reason"].(string); !strings.Contains(r, c.fails["message"].(string)) || (c.step && es[1].Detail["step"] == nil) {
				t.Errorf("the resolution is not the edit's own: %+v", es[1])
			}
			for _, e := range es {
				for _, v := range e.Detail {
					if s, ok := v.(string); ok && strings.Contains(s, auditToken) {
						t.Errorf("an entry carries the token: %+v", e)
					}
				}
			}
		})
	}
}

// An online push, with --finalize or without: the import (its accept
// and assemble in the same SDK call) is in the pair. It took: "imported,
// not verified" (push reads nothing back). Any failure after the intent,
// the SDK's own refusal too: unknown, since one call that fails part way
// may have left rungs on the controller.
func TestLogixPushOnlineIsAudited(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	stopped := map[string]any{"kind": "sdk_service_stopped", "fatal": true, "message": "the SDK service is not running"}
	refused := map[string]any{"kind": "operation_failed", "fatal": false, "message": "rung 1 does not verify"}
	rungs := writeTemp(t, "r.L5X", "<x/>")
	for _, c := range []struct {
		name     string
		fails    map[string]any
		then     func()
		finalize bool
		result   string
		outcome  string
	}{
		{"finalized", nil, nil, true, audit.ResultOK, outcomeImported},
		{"left pending", nil, nil, false, audit.ResultOK, outcomeImported},
		{"finalize in doubt", stopped, nil, true, audit.ResultUnknown, outcomeUnknown},
		{"finalize refused by the SDK", refused, nil, true, audit.ResultUnknown, outcomeUnknown},
		{"connection cut", nil, cut, true, audit.ResultUnknown, outcomeUnknown},
		// It took, but its own log says a tag's data was dropped: in
		// doubt, as a deploy's import is.
		{"import log drops data", nil, nil, true, audit.ResultUnknown, outcomeUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.importFails = c.fails
			if c.name == "import log drops data" {
				f.importEvents = []map[string]any{{"kind": "status", "message": "ImportLog <![CDATA[The data for 'Recipe' will not be imported (Data doesn't match the name of the member).]]>"}}
			}
			jdir := t.TempDir()
			proj := writesProject(t, flagPath, "allowed", auditPathLine(jdir))
			var at []audit.Entry
			importJournal(t, f, jdir, &at, c.then)
			args := []string{"--agent", url, "--program", "MainProgram", "--routine", "MainRoutine", "--comm-path", flagPath, "--project", proj}
			if c.finalize {
				args = append(args, "--finalize")
			}
			captureStdout(t, func() int {
				_, code := captureStderr(t, func() int { return runLogixPush(append(args, rungs)) })
				return code
			})
			es := editPair(t, jdir, at, c.result)
			if es[1].Detail["outcome"] != c.outcome || es[0].Detail["routine"] != "MainRoutine" || es[0].Detail["rungsFile"] != "r.L5X" {
				t.Errorf("entries: %+v", es)
			}
		})
	}
	// The intent cannot be written (the journal turned read-only once the
	// push opened it): refused, the import never sent.
	t.Run("intent cannot be written", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes a read-only journal")
		}
		f, url, stop := newFakeLogixd(t)
		defer stop()
		jdir := t.TempDir()
		proj := writesProject(t, flagPath, "allowed", auditPathLine(jdir))
		once := false
		f.hook = func(r *http.Request) {
			if !once {
				once = true
				unwritable(t, jdir)
			}
		}
		var code int
		captureStdout(t, func() int {
			_, code = captureStderr(t, func() int {
				return runLogixPush([]string{"--agent", url, "--program", "MainProgram", "--routine", "MainRoutine", "--comm-path", flagPath, "--project", proj, "--finalize", rungs})
			})
			return code
		})
		if code != 4 || imported(f) {
			t.Errorf("exit %d, imported %v: want 4, nothing sent", code, imported(f))
		}
	})
}

// The hook keeps its intent when the same edit runs it again (a session
// the agent dropped, retried with nothing imported); an edit that
// changed nothing leaves no entry, not even at Close; an error before
// the intent is one refusal.
func TestEditAuditIntentAndNoOp(t *testing.T) {
	var written []audit.Entry
	rec := func() *downloadAudit {
		written = nil
		return &downloadAudit{action: actionLogixEdit, fields: map[string]any{}, record: func(e audit.Entry) (audit.Entry, error) {
			e.ID = "e" + string(rune('1'+len(written)))
			written = append(written, e)
			return e, nil
		}}
	}
	a := rec()
	hook := editHook(a)
	rep := &deploy.Report{Controller: "Line", Program: "P", Routine: "R", Rungs: 3, Diffs: []string{"d"}}
	_, _ = hook(rep)
	_, _ = hook(rep)
	if len(written) != 1 {
		t.Fatalf("two runs of the hook wrote %d intent(s), want 1", len(written))
	}
	a.editOutcome(&deploy.Report{Applied: deploy.Online, Verified: true}, nil)
	if len(written) != 2 || written[1].Action != actionLogixEditResolved || written[1].Result != audit.ResultOK {
		t.Errorf("verified: %+v", written)
	}
	// An intent, then no error and no verified edit (a session reopened
	// after the import that found the controller already the same):
	// unknown, never verified.
	a = rec()
	_, _ = editHook(a)(rep)
	a.editOutcome(&deploy.Report{Same: true}, nil)
	if len(written) != 2 || written[1].Result != audit.ResultUnknown {
		t.Errorf("an intent, then neither error nor verified: %+v", written)
	}
	a = rec()
	a.editOutcome(&deploy.Report{Same: true}, nil)
	a.Close(0)
	if len(written) != 0 {
		t.Errorf("an edit that changed nothing wrote %+v", written)
	}
	a = rec()
	a.editOutcome(&deploy.Report{}, errors.New("needs a download"))
	a.Close(1)
	if len(written) != 1 || written[0].Action != actionLogixEdit || written[0].Result != audit.ResultRefused {
		t.Errorf("refused before the intent: %+v", written)
	}
	if editHook(nil) != nil {
		t.Error("no journal, yet a hook")
	}
}
