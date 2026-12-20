package main

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// #1832: the CLI tells logixd which audit entry a controller write belongs
// to and who ran it, as request headers on the download and on the
// Program-mode change, so a write in the agent's log with no matching
// entry in the journal stands out. With no audit entry it sends nothing.

// stamp is the two headers of one request.
type stamp struct{ id, user string }

// stampOfEntry is what the headers say of a journal entry: its id, and its
// user with the pipeline identity (set under CI) after it.
func stampOfEntry(e audit.Entry) stamp {
	u := e.User
	if p, _ := e.Detail["pipeline"].(string); p != "" {
		u += " (" + p + ")"
	}
	return stamp{e.ID, u}
}

// stampsOf records, per "METHOD path-suffix", the audit headers of each
// controller-write request the fake agent sees.
func stampsOf(f *fakeLogixd, into map[string]stamp, inner func(*http.Request)) {
	f.hook = func(r *http.Request) {
		if inner != nil {
			inner(r)
		}
		for _, suffix := range []string{"/download", "/mode"} {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, suffix) {
				into[suffix] = stamp{r.Header.Get(logixd.HeaderAuditID), r.Header.Get(logixd.HeaderAuditUser)}
			}
		}
	}
}

func TestLogixDownloadSendsTheAuditEntryToLogixd(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.projectL5X = skid, skid
	dir := skidProject(t, "allowed")
	got := map[string]stamp{}
	args := withACDPlan(t, "--agent", url, "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x"))
	stampsOf(f, got, nil)
	if code := runLogixDownload(args); code != 0 {
		t.Fatalf("exit %d", code)
	}
	es := journalOf(t, filepath.Join(dir, "journal"))
	if len(es) == 0 {
		t.Fatal("no journal")
	}
	if want := (stampOfEntry(es[0])); got["/download"] != want || want.id == "" || !strings.HasPrefix(want.user, "os:") {
		t.Errorf("download headers %+v, want %+v (the intent's id and user)", got["/download"], want)
	}
}

// The deploy's Program-mode step and its download both carry the intent.
func TestLogixDeployDownloadSendsTheAuditEntryOnBothCalls(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.mode = emptyLine, "Run"
	dir := flagProject(t, agent, "allowed")
	journal := filepath.Join(dir, "journal")
	got := map[string]stamp{}
	args := withPlan(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line", "--token", auditToken)
	takesTheDownload(f, nil)
	stampsOf(f, got, f.hook)
	if out, errOut, code := runFlagDeploy(t, dir, args...); code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	intent, _ := wantIntentAndOutcome(t, journalOf(t, journal), "ok", outcomeVerified)
	want := stampOfEntry(intent)
	if got["/download"] != want || got["/mode"] != want {
		t.Errorf("headers: download %+v, mode %+v, want both %+v", got["/download"], got["/mode"], want)
	}
}

func TestLogixModeChangeSendsTheAuditEntryToLogixd(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.mode = "Run"
	dir := modeProject(t, agent, auditPathLine)
	got := map[string]stamp{}
	stampsOf(f, got, nil)
	if out, errOut, code := runMode(t, "--agent", agent, "--token", auditToken, "--yes", "program", dir); code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	es := journalOf(t, filepath.Join(dir, "journal"))
	if want := (stampOfEntry(es[0])); got["/mode"] != want || want.id == "" {
		t.Errorf("mode headers %+v, want %+v", got["/mode"], want)
	}
}

// No audit entry, no headers: nothing to cross-check.
func TestLogixWritesWithNoAuditEntrySendNoAuditHeaders(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.mode = "Run"
	dir := modeProject(t, agent, func(string) string { return "" }) // no audit.path
	seenAny := false
	f.hook = func(r *http.Request) {
		if len(r.Header.Values(logixd.HeaderAuditID)) > 0 || len(r.Header.Values(logixd.HeaderAuditUser)) > 0 {
			t.Errorf("%s %s carries audit headers: %v", r.Method, r.URL.Path, r.Header)
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mode") {
			seenAny = true
		}
	}
	if out, errOut, code := runMode(t, "--agent", agent, "--token", auditToken, "--yes", "program", dir); code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if !seenAny {
		t.Fatal("the mode change never reached the agent")
	}
}

// The user header names the same principal the journal entry does: the OS
// user and, in a pipeline, the pipeline's identity (#1832).
func TestLogixAuditHeaderNamesThePipelineToo(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_REPOSITORY", "plant/line")
	t.Setenv("GITHUB_RUN_ID", "4242")
	t.Setenv("GITHUB_ACTOR", "deployer")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.mode = "Run"
	dir := modeProject(t, agent, auditPathLine)
	got := map[string]stamp{}
	stampsOf(f, got, nil)
	if out, errOut, code := runMode(t, "--agent", agent, "--token", auditToken, "--yes", "program", dir); code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	e := journalOf(t, filepath.Join(dir, "journal"))[0]
	p, _ := e.Detail["pipeline"].(string)
	if p == "" || got["/mode"].user != e.User+" ("+p+")" {
		t.Errorf("user header %q, want %q + pipeline %q", got["/mode"].user, e.User, p)
	}
}
