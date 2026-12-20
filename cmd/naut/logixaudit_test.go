package main

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/internal/project"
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

// withPlan is args, a download confirmed by flags, with the token of the
// plan the same command prints without --yes.
func withPlan(t *testing.T, dir string, args ...string) []string {
	t.Helper()
	var ask []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--yes":
		case "--confirm":
			i++
		default:
			ask = append(ask, args[i])
		}
	}
	out, errOut, code := runFlagDeploy(t, dir, ask...)
	m := planTokenRe.FindStringSubmatch(errOut)
	if code != 2 || m == nil {
		t.Fatalf("the plan: exit %d, no confirming command:\n%s%s", code, out, errOut)
	}
	return append(slices.Clone(args), "--plan", m[2])
}

// withACDPlan is withPlan for naut logix download: args, its file included,
// with the token of the plan they print without --yes first.
func withACDPlan(t *testing.T, args ...string) []string {
	t.Helper()
	var ask []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--yes":
		case "--confirm":
			i++
		default:
			ask = append(ask, args[i])
		}
	}
	var errOut string
	var code int
	out := captureStdout(t, func() int {
		errOut, code = captureStderr(t, func() int { return runLogixDownload(ask) })
		return code
	})
	m := regexp.MustCompile(`--plan (\S+)`).FindStringSubmatch(errOut)
	if code != 2 || m == nil {
		t.Fatalf("the plan: exit %d, no confirming command:\n%s%s", code, out, errOut)
	}
	return append([]string{"--plan", m[1]}, args...)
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
	args := withPlan(t, dir, "--download", "--yes", "--program-mode", "--run-after", "--confirm", "Line", "--token", auditToken)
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

	out, errOut, code := runFlagDeploy(t, dir, args...)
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
		if tok, _ := e.Detail["planNow"].(string); tok == "" || e.Detail["plan"] != tok {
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
	out, errOut, code := runFlagDeploy(t, dir, withPlan(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line")...)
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
	const wrongName = `the confirmation "line" is not the controller's name "Line"`
	for _, c := range []struct {
		name, reason string
		args         []string
		plan         bool // with the token of the plan printed first
		stale        bool // and the controller edited since
		code         int  // 1 when 0
	}{
		{name: "the wrong name", reason: wrongName, args: []string{"--confirm", "line"}},
		{name: "no plan token", reason: "download refused, nothing sent: plan first", args: []string{"--confirm", "Line"}},
		{name: "no plan token, and the plan is refused", reason: "another project", args: []string{"--confirm", "Boiler"}},
		{name: "no plan token, and no plan: no logixd answers", reason: "unreachable", args: []string{"--confirm", "Line"}},
		{name: "another comm path", reason: "refusing a download confirmed by flags at --comm-path", args: []string{"--confirm", "Line", "--comm-path", `AB_ETH-1\10.0.0.6\Backplane\0`}, code: 4},
		// Refused by the download itself, its plan's token given.
		{name: "a good token, the wrong name", reason: wrongName, args: []string{"--confirm", "line"}, plan: true},
		{name: "a stale token", reason: "the controller changed since the plan you confirmed", args: []string{"--confirm", "Line"}, plan: true, stale: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.mode = emptyLine, "Run"
			if slices.Contains(c.args, "Boiler") {
				f.controllerL5X = strings.Replace(emptyLine, `Name="Line"`, `Name="Boiler"`, 1)
			}
			if c.reason == "unreachable" {
				agent = "http://127.0.0.1:1"
			}
			dir := flagProject(t, agent, "allowed")
			args := append([]string{"--download", "--yes", "--program-mode"}, c.args...)
			if c.plan {
				args = withPlan(t, dir, args...)
			}
			if c.stale {
				f.controllerL5X = strings.Replace(emptyLine, "<Programs/>", `<Tags><Tag Name="Added" TagType="Base" DataType="DINT"/></Tags><Programs/>`, 1)
			}
			out, errOut, code := runFlagDeploy(t, dir, args...)
			if code != max(c.code, 1) || sent(f) {
				t.Fatalf("exit %d, sent %v\nstdout: %s\nstderr: %s", code, sent(f), out, errOut)
			}
			if c.reason == "unreachable" && (!strings.Contains(errOut, "could not work out the download's plan") || !strings.Contains(errOut, "Is logixd running?")) {
				t.Errorf("stderr does not say why there is no plan:\n%s", errOut)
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
			args := []string{"--download", "--yes", "--program-mode", "--confirm", "Line"}
			if c.asked {
				args = withPlan(t, dir, args...)
			}
			out, errOut, code := runFlagDeploy(t, dir, args...)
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
			args := []string{"--agent", url, "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x")}
			if c.asked {
				args = withACDPlan(t, args...)
			}
			var errOut string
			var code int
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int {
					return runLogixDownload(args)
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
			args := withACDPlan(t, "--agent", url, "--token", auditToken, "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x"))
			var errOut string
			var code int
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int {
					return runLogixDownload(args)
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
				if e.Target != "Skid" || e.Detail["file"] != "Skid.ACD" || e.Detail["plan"] != args[1] || e.Detail["planNow"] != args[1] || e.Detail["before"] == nil {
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
	out, errOut, code := runFlagDeploy(t, proj, withPlan(t, proj, "--download", "--yes", "--program-mode", "--confirm", "Line")...)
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
	a := &downloadAudit{}
	a.keepSecret("1") // too short to be a secret: left alone
	a.keepSecret(auditToken)
	for in, want := range map[string]string{
		"logixd: unreachable: http://u:p@ss@10.0.0.2:8080: refused": "logixd: unreachable: http://10.0.0.2:8080: refused",
		"token " + auditToken + " at step 1":                        "token [redacted] at step 1",
	} {
		if got := a.scrub(in); got != want {
			t.Errorf("scrub(%q) = %q, want %q", in, got, want)
		}
	}
	if got := agentURL("http://user:" + auditToken + "@10.0.0.2:8080/x?token=" + auditToken); strings.Contains(got, auditToken) || got != "http://10.0.0.2:8080/x" {
		t.Errorf("agentURL = %q", got)
	}
	// No scheme: url.Parse reads "user" as the scheme and keeps the rest.
	if got := agentURL("user:" + auditToken + "@10.0.0.2:8080/?token=" + auditToken); got != "10.0.0.2:8080/" {
		t.Errorf("agentURL, no scheme = %q", got)
	}
	// The refusals of a logixd other than the manifest's print both URLs
	// bare: otherAgent's goes to the journal too.
	for _, msg := range []string{
		otherAgent("user:"+auditToken+"@10.0.0.3:8080", "http://me:"+auditToken+"@10.0.0.2:8080/?token="+auditToken),
		otherModeAgent("user:"+auditToken+"@10.0.0.3:8080", "http://me:"+auditToken+"@10.0.0.2:8080/?token="+auditToken),
	} {
		if msg == "" || strings.Contains(msg, auditToken) {
			t.Errorf("other-agent refusal = %q: want one, with no credential", msg)
		}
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

// A logixd URL with credentials in it (user:password@) never reaches the
// journal, whether the refusal names the URL (another logixd) or a
// transport error does (an agent that does not answer).
func TestLogixFlagDownloadAuditKeepsURLCredentialsOut(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	const secret = "pw-in-url-1784"
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	withCreds := func(u string) string { return strings.Replace(u, "://", "://ci:"+secret+"@", 1) }
	for _, c := range []struct {
		name string
		// agent is --agent from the fake's URL, manifest the manifest's.
		agent, manifest func(fake string) string
	}{
		{"another logixd", withCreds, func(u string) string { return u }},
		{"a logixd that does not answer", func(string) string { return withCreds("http://127.0.0.1:1") }, func(string) string { return withCreds("http://127.0.0.1:1") }},
	} {
		t.Run(c.name+"/deploy", func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.mode = emptyLine, "Run"
			dir := flagProject(t, c.manifest(url), "allowed")
			out, errOut, code := runFlagDeploy(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line", "--agent", c.agent(url))
			if code == 0 || sent(f) {
				t.Fatalf("exit %d sent %v\n%s%s", code, sent(f), out, errOut)
			}
			raw := journalBytes(t, filepath.Join(dir, "journal"))
			if len(raw) == 0 || bytes.Contains(raw, []byte(secret)) {
				t.Errorf("the journal holds the URL's password (or nothing):\n%s", raw)
			}
		})
		t.Run(c.name+"/download", func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X = skid, skid
			dir := t.TempDir()
			writeFiles2(t, dir, map[string]string{"nautilus.yaml": "name: skid\ntarget:\n  logix:\n    controller: Skid\n    comm-path: EmulateEthernet\\10.0.0.9\n    downloads: allowed\n    agent: " + c.manifest(url) + "\n" + auditPathLine(dir)})
			var errOut string
			var code int
			captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int {
					return runLogixDownload([]string{"--agent", c.agent(url), "--project", dir, "--yes", "--confirm", "Skid", writeTemp(t, "Skid.ACD", "x")})
				})
				return code
			})
			if code == 0 {
				t.Fatalf("exit 0\n%s", errOut)
			}
			raw := journalBytes(t, filepath.Join(dir, "journal"))
			if len(raw) == 0 || bytes.Contains(raw, []byte(secret)) {
				t.Errorf("the journal holds the URL's password (or nothing):\n%s", raw)
			}
		})
	}
}

// Every refusal of naut logix download on a target that allows it is
// one refused entry with its reason, nothing sent.
func TestLogixDownloadAuditRefusals(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	for _, c := range []struct {
		name, reason string
		args         []string // past --project --yes
		agentLine    bool     // the manifest names the fake as its logixd
	}{
		{"no --confirm", "no --confirm", nil, false},
		{"another comm path", "is not", []string{"--confirm", "Skid", "--comm-path", `EmulateEthernet\10.0.0.8`}, false},
		{"another logixd", "target.logix.agent is", []string{"--confirm", "Skid", "--agent", "http://127.0.0.1:1"}, true},
		{"the wrong name", "Skid", []string{"--confirm", "Boiler"}, false},
		{"no --plan", "plan first", []string{"--confirm", "Skid"}, false},
		{"another plan", "is not this one", []string{"--confirm", "Skid", "--plan", "0123456789abcdef-t7k2ab"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X = skid, skid
			dir := t.TempDir()
			m := "name: skid\ntarget:\n  logix:\n    controller: Skid\n    comm-path: EmulateEthernet\\10.0.0.9\n    downloads: allowed\n"
			if c.agentLine {
				m += "    agent: " + url + "\n"
			}
			writeFiles2(t, dir, map[string]string{"nautilus.yaml": m + auditPathLine(dir)})
			args := []string{"--project", dir, "--yes"}
			if !c.agentLine {
				args = append(args, "--agent", url)
			}
			var errOut string
			var code int
			captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int {
					return runLogixDownload(append(append(args, c.args...), writeTemp(t, "Skid.ACD", "x")))
				})
				return code
			})
			if code == 0 || sent(f) {
				t.Fatalf("exit %d, sent %v\n%s", code, sent(f), errOut)
			}
			es := journalOf(t, filepath.Join(dir, "journal"))
			if len(es) != 1 || es[0].Result != audit.ResultRefused || es[0].Detail["resolves"] != nil {
				t.Fatalf("want one refusal, got %+v", es)
			}
			if r, _ := es[0].Detail["reason"].(string); !strings.Contains(r, c.reason) || strings.Contains(r, "the command ended") {
				t.Errorf("reason %q, want it to say %q", r, c.reason)
			}
		})
	}
}

// Asked for Program mode, the controller stays in Run (its keyswitch):
// refused after the intent, nothing downloaded, and the intent resolved
// as refused.
func TestLogixDeployFlagDownloadAuditKeyswitchRefusal(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X, f.mode = emptyLine, "Run"
	f.modeSetFails = map[string]any{"kind": "operation_failed", "message": "the keyswitch is in RUN", "fatal": false}
	dir := flagProject(t, agent, "allowed")
	out, errOut, code := runFlagDeploy(t, dir, withPlan(t, dir, "--download", "--yes", "--program-mode", "--confirm", "Line")...)
	if code == 0 {
		t.Fatalf("exit 0\n%s%s", out, errOut)
	}
	_, resolved := wantIntentAndOutcome(t, journalOf(t, filepath.Join(dir, "journal")), audit.ResultRefused, outcomeRefused)
	if r, _ := resolved.Detail["reason"].(string); !strings.Contains(r, "keyswitch") {
		t.Errorf("reason = %q", r)
	}
}

// The outcomes no path says: after an intent, unknown; before one, a
// refusal. And an answer after the intent that is not a known refusal is
// never recorded as nothing sent.
func TestDownloadAuditOutcomeNoPathSays(t *testing.T) {
	open := func(t *testing.T) (*downloadAudit, string) {
		dir := filepath.Join(t.TempDir(), "j")
		a, err := openDownloadAudit(&project.AuditConfig{Path: dir}, "nautilus.yaml", "naut logix deploy --download", func(string) string { return "" }, os.Stderr)
		if err != nil {
			t.Fatal(err)
		}
		return a, dir
	}
	t.Run("killed after the intent", func(t *testing.T) {
		a, dir := open(t)
		if _, err := a.Intent(); err != nil {
			t.Fatal(err)
		}
		a.Close(1)
		_, r := wantIntentAndOutcome(t, journalOf(t, dir), audit.ResultUnknown, outcomeUnknown)
		if s, _ := r.Detail["reason"].(string); !strings.Contains(s, "exit 1") {
			t.Errorf("reason = %q", s)
		}
	})
	t.Run("ended before it", func(t *testing.T) {
		a, dir := open(t)
		a.Close(2)
		es := journalOf(t, dir)
		if len(es) != 1 || es[0].Result != audit.ResultRefused {
			t.Errorf("got %+v", es)
		}
	})
	t.Run("an unknown answer after the intent", func(t *testing.T) {
		a, dir := open(t)
		if _, err := a.Intent(); err != nil {
			t.Fatal(err)
		}
		a.deployOutcome(&deploy.Report{}, errors.New("logixd: connection reset"))
		wantIntentAndOutcome(t, journalOf(t, dir), audit.ResultUnknown, outcomeUnknown)
	})
}

// The command does not hold the journal between its entries: a naut run
// that starts on the same audit.path meanwhile opens it.
func TestDownloadAuditDoesNotHoldTheJournal(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the journal is locked on flock platforms only (#1831)")
	}
	dir := filepath.Join(t.TempDir(), "j")
	a, err := openDownloadAudit(&project.AuditConfig{Path: dir}, "nautilus.yaml", "naut logix download", func(string) string { return "" }, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"opened", "intent"} {
		if step == "intent" {
			if _, err := a.Intent(); err != nil {
				t.Fatal(err)
			}
		}
		j, err := audit.OpenFile(dir, audit.FileOptions{})
		if err != nil {
			t.Fatalf("%s: a naut run could not open the journal: %v", step, err)
		}
		j.Close()
	}
	a.Close(0)
}
