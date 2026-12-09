package main

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// #1784: a download confirmed by flags to a target that allows it leaves
// an audit entry in the project's journal, written by the CLI with no
// runtime around: an intent, durable before anything changes the
// controller, then how it ended. A journal that cannot take it refuses
// the download, nothing sent.

const auditToken = "s3cret-logixd-token-1784"

// journalOf reads every entry in dir, in order.
func journalOf(t *testing.T, dir string) []audit.Entry {
	t.Helper()
	var out []audit.Entry
	if err := audit.Scan(dir, time.Time{}, func(e audit.Entry) bool { out = append(out, e); return true }); err != nil {
		t.Fatalf("reading the journal in %s: %v", dir, err)
	}
	return out
}

// journalBytes is every journal file in dir, concatenated.
func journalBytes(t *testing.T, dir string) []byte {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(dir, "audit-*.jsonl"))
	var b bytes.Buffer
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
	}
	return b.Bytes()
}

// verifies runs `naut audit verify` over dir and wants it clean.
func verifies(t *testing.T, dir string) {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := runAuditTo([]string{"verify", dir}, &out, &errOut, func(string) string { return "" }); code != 0 {
		t.Errorf("naut audit verify %s: exit %d\n%s%s", dir, code, out.String(), errOut.String())
	}
}

// runFlagDeploy runs `naut logix deploy args... dir` and returns its output.
func runFlagDeploy(t *testing.T, dir string, args ...string) (out, errOut string, code int) {
	t.Helper()
	out = captureStdout(t, func() int {
		errOut, code = captureStderr(t, func() int { return runLogixDeploy(append(args, dir)) })
		return code
	})
	return out, errOut, code
}

// takesTheDownload makes the fake controller hold what it is sent, so the
// verify after the download passes; before it does, see is called (the
// download is being sent).
func takesTheDownload(f *fakeLogixd, see func()) {
	f.hook = func(r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/download") {
			return
		}
		if see != nil {
			see()
		}
		for name, raw := range f.files {
			if strings.HasSuffix(name, "/Line.L5X") {
				f.controllerL5X = string(raw)
			}
		}
	}
}

// wantIntentAndOutcome checks a journal of exactly an intent and the
// entry resolving it, and returns the two.
func wantIntentAndOutcome(t *testing.T, es []audit.Entry, result, outcome string) (intent, resolved audit.Entry) {
	t.Helper()
	if len(es) != 2 {
		t.Fatalf("want an intent and its outcome, got %d entries: %+v", len(es), es)
	}
	intent, resolved = es[0], es[1]
	if intent.Action != actionLogixDownload || intent.Result != audit.ResultUnknown || intent.Detail["outcome"] != "sending" {
		t.Errorf("intent = %+v", intent)
	}
	if resolved.Action != actionLogixDownloadResolved || resolved.Result != result || resolved.Detail["outcome"] != outcome || resolved.Detail["resolves"] != intent.ID {
		t.Errorf("outcome = %+v, want result %s outcome %q resolving %s", resolved, result, outcome, intent.ID)
	}
	return intent, resolved
}

// wantWho checks the fields every entry carries: the principal is the OS
// user, marked self-asserted, through the CLI.
func wantWho(t *testing.T, e audit.Entry, command string) {
	t.Helper()
	if !strings.HasPrefix(e.User, "os:") || e.Source != audit.SourceCLI || e.Detail["identity"] != "self-asserted" || e.Detail["command"] != command {
		t.Errorf("who: user %q source %q detail %v", e.User, e.Source, e.Detail)
	}
}

func TestLogixDeployFlagDownloadAuditVerified(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("GITHUB_REPOSITORY", "plant/line")
	t.Setenv("GITHUB_RUN_ID", "4242")
	t.Setenv("GITHUB_ACTOR", "deployer")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.mode = emptyLine, "Run"
	dir := flagProject(t, agent, "allowed")
	journal := filepath.Join(dir, "journal")
	// The intent is on disk before the controller is changed: a command
	// killed during the download leaves it, unresolved.
	var atSend []audit.Entry
	var modeBeforeIntent bool
	f.hook = func(r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/mode") && len(journalOf(t, journal)) == 0 {
			modeBeforeIntent = true
		}
	}
	inner := f.hook
	takesTheDownload(f, func() { atSend = journalOf(t, journal) })
	outer := f.hook
	f.hook = func(r *http.Request) { inner(r); outer(r) }

	out, errOut, code := runFlagDeploy(t, dir, "--download", "--yes", "--program-mode", "--run-after", "--confirm", "Line", "--token", auditToken)
	if code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if modeBeforeIntent {
		t.Error("the controller's mode was changed before the intent was journalled")
	}
	if len(atSend) != 1 || atSend[0].Action != actionLogixDownload || atSend[0].Result != audit.ResultUnknown {
		t.Fatalf("the journal as the download was sent: %+v, want the intent alone", atSend)
	}
	intent, resolved := wantIntentAndOutcome(t, journalOf(t, journal), audit.ResultOK, outcomeVerified)
	for _, e := range []audit.Entry{intent, resolved} {
		wantWho(t, e, "naut logix deploy --download")
		if e.Target != "Line" || e.Detail["commPath"] != flagPath || e.Detail["agent"] != agent || e.Detail["confirm"] != "Line" {
			t.Errorf("controller fields: target %q detail %v", e.Target, e.Detail)
		}
		if p, _ := e.Detail["pipeline"].(string); !strings.Contains(p, "github-actions") || !strings.Contains(p, "run=4242") || !strings.Contains(p, "actor=deployer") {
			t.Errorf("pipeline = %q", p)
		}
		opts, _ := e.Detail["options"].(map[string]any)
		if opts["programMode"] != true || opts["runAfter"] != true || opts["resetValues"] != false {
			t.Errorf("options = %v", e.Detail["options"])
		}
		if tok, _ := e.Detail["planNow"].(string); tok == "" {
			t.Errorf("no plan token: %v", e.Detail)
		}
	}
	// The loud line says where the entry went, absolute.
	abs, _ := filepath.Abs(journal)
	if want := deploy.LoudLine("Line", flagPath, agent) + "; audit entry " + intent.ID + " -> " + abs; !strings.Contains(out, want) {
		t.Errorf("stdout lacks %q:\n%s", want, out)
	}
	if bytes.Contains(journalBytes(t, journal), []byte(auditToken)) {
		t.Error("the logixd token is in the journal")
	}
	verifies(t, journal)
}

// The verify fails after the download (the fake controller never takes
// it): sent, and in doubt.
func TestLogixDeployFlagDownloadAuditOutcomeUnknown(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.mode = emptyLine, "Run"
	dir := flagProject(t, agent, "allowed")
	out, errOut, code := runFlagDeploy(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line")
	if code != 1 || !sent(f) {
		t.Fatalf("exit %d, sent %v\nstdout: %s\nstderr: %s", code, sent(f), out, errOut)
	}
	_, resolved := wantIntentAndOutcome(t, journalOf(t, filepath.Join(dir, "journal")), audit.ResultUnknown, outcomeUnknown)
	if resolved.Detail["step"] != "verify" {
		t.Errorf("step = %v", resolved.Detail["step"])
	}
	verifies(t, filepath.Join(dir, "journal"))
}

// A check refuses it: one refused entry, no intent, nothing sent.
func TestLogixDeployFlagDownloadAuditRefused(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		name, reason string
		args         []string
	}{
		{"the wrong name", `the confirmation "line" is not the controller's name "Line"`, []string{"--confirm", "line"}},
		{"another comm path", "refusing a download confirmed by flags at --comm-path", []string{"--confirm", "Line", "--comm-path", `AB_ETH-1\10.0.0.6\Backplane\0`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.mode = emptyLine, "Run"
			dir := flagProject(t, agent, "allowed")
			out, errOut, code := runFlagDeploy(t, dir, append([]string{"--download", "--yes", "--program-mode"}, c.args...)...)
			if code == 0 || sent(f) {
				t.Fatalf("exit %d, sent %v\nstdout: %s\nstderr: %s", code, sent(f), out, errOut)
			}
			es := journalOf(t, filepath.Join(dir, "journal"))
			if len(es) != 1 {
				t.Fatalf("want one refusal, got %+v", es)
			}
			e := es[0]
			wantWho(t, e, "naut logix deploy --download")
			if e.Action != actionLogixDownload || e.Result != audit.ResultRefused || e.Detail["outcome"] != outcomeRefused || e.Detail["resolves"] != nil {
				t.Errorf("refusal = %+v", e)
			}
			if r, _ := e.Detail["reason"].(string); !strings.Contains(r, c.reason) {
				t.Errorf("reason %q lacks %q", r, c.reason)
			}
			verifies(t, filepath.Join(dir, "journal"))
		})
	}
}

// No journal, no download: no audit.path, a path that cannot be a
// directory, a journal a running naut run holds, an intent the journal
// will not take. Each is refused before the controller is changed.
func TestLogixFlagDownloadRefusedWithoutItsJournal(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	type setup struct {
		manifest func(dir string) string // the audit: section
		before   func(t *testing.T, dir string) func()
		want     string
		code     int
		// asked: the agent may be asked things, never to change anything
		// (an intent that fails is found out only after the checks).
		asked bool
	}
	cases := map[string]setup{
		"no audit.path": {manifest: func(string) string { return "" }, want: "sets no audit.path", code: 4},
		"a file where the journal goes": {
			manifest: func(dir string) string {
				return "audit:\n  path: " + filepath.ToSlash(filepath.Join(dir, "afile")) + "\n"
			},
			before: func(t *testing.T, dir string) func() {
				if err := os.WriteFile(filepath.Join(dir, "afile"), []byte("x"), 0o644); err != nil {
					t.Fatal(err)
				}
				return func() {}
			},
			want: "cannot be opened", code: 4,
		},
		"an intent the journal will not take": {
			manifest: auditPathLine,
			before: func(t *testing.T, dir string) func() {
				downloadAuditOpened = func(a *downloadAudit) {
					a.record = func(audit.Entry) (audit.Entry, error) { return audit.Entry{}, errors.New("disk full") }
				}
				return func() { downloadAuditOpened = nil }
			},
			want: "audit entry could not be written before it (disk full): nothing sent", code: 1, asked: true,
		},
	}
	if runtime.GOOS == "linux" || runtime.GOOS == "darwin" {
		cases["a journal a running naut run holds"] = setup{
			manifest: auditPathLine,
			before: func(t *testing.T, dir string) func() {
				j, err := audit.OpenFile(filepath.Join(dir, "journal"), audit.FileOptions{})
				if err != nil {
					t.Fatal(err)
				}
				return func() { j.Close() }
			},
			want: "open in another process (another naut run", code: 4,
		}
	}
	for name, c := range cases {
		t.Run(name+"/deploy", func(t *testing.T) {
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.mode = emptyLine, "Run"
			dir := t.TempDir()
			if c.before != nil {
				defer c.before(t, dir)()
			}
			writeFiles2(t, dir, map[string]string{
				"nautilus.yaml": fillManifest(agent, "    comm-path: "+flagPath+"\n    downloads: allowed\n"+c.manifest(dir)),
				"Fill.ld":       fillLadder,
			})
			out, errOut, code := runFlagDeploy(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line")
			if code != c.code || !strings.Contains(errOut, c.want) || !strings.Contains(errOut, "nothing sent") {
				t.Fatalf("exit %d, want %d %q\nstdout: %s\nstderr: %s", code, c.code, c.want, out, errOut)
			}
			if sent(f) || (!c.asked && len(f.seen) > 0) {
				t.Errorf("the agent was asked: %v", f.seen)
			}
			if strings.Contains(out, "DOWNLOAD CONFIRMED BY FLAGS") {
				t.Errorf("the loud line went out:\n%s", out)
			}
		})
		t.Run(name+"/download", func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X = skid, skid
			dir := t.TempDir()
			if c.before != nil {
				defer c.before(t, dir)()
			}
			writeFiles2(t, dir, map[string]string{
				"nautilus.yaml": "name: skid\ntarget:\n  logix:\n    controller: Skid\n    comm-path: EmulateEthernet\\10.0.0.9\n    downloads: allowed\n" + c.manifest(dir),
			})
			var errOut string
			var code int
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int {
					return runLogixDownload([]string{"--agent", url, "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x")})
				})
				return code
			})
			if code != c.code || !strings.Contains(errOut, c.want) || !strings.Contains(errOut, "nothing sent") {
				t.Fatalf("exit %d, want %d %q\nstdout: %s\nstderr: %s", code, c.code, c.want, out, errOut)
			}
			if sent(f) || (!c.asked && len(f.seen) > 0) {
				t.Errorf("the agent was asked: %v", f.seen)
			}
		})
	}
}

// writeFiles2 writes files into dir.
func writeFiles2(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// naut logix download never reads the controller back: what it records
// is that the download was taken, not that it was verified.
func TestLogixDownloadAuditOutcomes(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	for _, c := range []struct {
		name            string
		fails           string // the download's failure, "" for none
		code            int
		result, outcome string
	}{
		{"taken", "", 0, audit.ResultOK, outcomeNotVerified},
		{"in doubt", "the SDK service stopped answering", 1, audit.ResultUnknown, outcomeUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X, f.downloadFails = skid, skid, c.fails
			dir := skidProject(t, "allowed")
			journal := filepath.Join(dir, "journal")
			var atSend []audit.Entry
			f.hook = func(r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/download") {
					atSend = journalOf(t, journal)
				}
			}
			var errOut string
			var code int
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int {
					return runLogixDownload([]string{"--agent", url, "--token", auditToken, "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x")})
				})
				return code
			})
			if code != c.code {
				t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", code, c.code, out, errOut)
			}
			if len(atSend) != 1 || atSend[0].Result != audit.ResultUnknown {
				t.Fatalf("the journal as the download was sent: %+v, want the intent alone", atSend)
			}
			intent, resolved := wantIntentAndOutcome(t, journalOf(t, journal), c.result, c.outcome)
			if c.fails != "" && resolved.Detail["step"] != "download" {
				t.Errorf("step = %v, want download", resolved.Detail["step"])
			}
			for _, e := range []audit.Entry{intent, resolved} {
				wantWho(t, e, "naut logix download")
				if e.Target != "Skid" || e.Detail["file"] != "Skid.ACD" || e.Detail["plan"] != nil {
					t.Errorf("fields: target %q detail %v", e.Target, e.Detail)
				}
			}
			abs, _ := filepath.Abs(journal)
			if !strings.Contains(out, deploy.LoudLine("Skid", `EmulateEthernet\10.0.0.9`, url)+"; audit entry "+intent.ID+" -> "+abs) {
				t.Errorf("the loud line does not name the entry:\n%s", out)
			}
			if bytes.Contains(journalBytes(t, journal), []byte(auditToken)) {
				t.Error("the logixd token is in the journal")
			}
			verifies(t, journal)
		})
	}
}

// A relative audit.path is the working directory's, as naut run's and
// naut audit verify's are: the same manifest, run from the same place,
// writes one journal.
func TestLogixFlagDownloadAuditPathIsTheWorkingDirectorys(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.mode = emptyLine, "Run"
	takesTheDownload(f, nil)
	proj := t.TempDir()
	writeFiles2(t, proj, map[string]string{
		"nautilus.yaml": fillManifest(agent, "    comm-path: "+flagPath+"\n    downloads: allowed\naudit:\n  path: rel-journal\n"),
		"Fill.ld":       fillLadder,
	})
	cwd := t.TempDir()
	t.Chdir(cwd)
	out, errOut, code := runFlagDeploy(t, proj, "--download", "--yes", "--program-mode", "--confirm", "Line")
	if code != 0 {
		t.Fatalf("exit %d\nstdout: %s\nstderr: %s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(proj, "rel-journal")); err == nil {
		t.Error("the journal went to the project's directory")
	}
	wantIntentAndOutcome(t, journalOf(t, filepath.Join(cwd, "rel-journal")), audit.ResultOK, outcomeVerified)
	// naut audit verify, from the same place, with the same relative path.
	verifies(t, "rel-journal")
	abs, _ := filepath.Abs("rel-journal")
	if !strings.Contains(out, " -> "+abs) {
		t.Errorf("the loud line does not name %s:\n%s", abs, out)
	}
}

func TestLogixDownloadAuditFields(t *testing.T) {
	if got := agentURL("http://user:" + auditToken + "@10.0.0.2:8080/x?token=" + auditToken); strings.Contains(got, auditToken) || got != "http://10.0.0.2:8080/x" {
		t.Errorf("agentURL = %q", got)
	}
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, c := range []struct {
		env  map[string]string
		want string
	}{
		{nil, ""},
		{map[string]string{"CI": "true"}, "ci"},
		{map[string]string{"GITLAB_CI": "true", "CI_PROJECT_PATH": "g/p", "CI_JOB_ID": "9", "GITLAB_USER_LOGIN": "u"}, "gitlab-ci project=g/p job=9 user=u"},
		{map[string]string{"JENKINS_URL": "http://j", "JOB_NAME": "line", "BUILD_NUMBER": "3"}, "jenkins job=line build=3"},
	} {
		if got := pipelineIdentity(env(c.env)); got != c.want {
			t.Errorf("pipelineIdentity(%v) = %q, want %q", c.env, got, c.want)
		}
	}
}
