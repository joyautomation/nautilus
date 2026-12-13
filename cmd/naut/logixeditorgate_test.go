package main

// #1795: the editor's writes to the controller (naut logix serve
// --project) need target.logix.downloads: allowed, as a download
// confirmed by flags does: the editor's HTTP API can be scripted. Each
// entry point the editor writes through is refused without the setting,
// nothing sent and a refusal in the journal when audit.path is set, and
// goes with it. The plan, which sends nothing, answers either way and
// says ahead of time that the download would be refused.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/audit"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// withDownloads adds target.logix.downloads: allowed to a manifest's
// extra lines (it sits under target.logix, as comm-path does).
func withDownloads(extra func(dir string) string) func(dir string) string {
	return func(dir string) string { return "    downloads: allowed\n" + extra(dir) }
}

// manifestGate is what a test manifest says about the editor's writes.
type manifestGate int

const (
	gateRefused    manifestGate = iota // no target.logix.downloads
	gateAllowed                        // downloads: allowed, through its own logixd
	gateOtherAgent                     // downloads: allowed, but target.logix.agent is another logixd
)

// otherAgentURL is a logixd the editor's serve does not go through.
const otherAgentURL = "http://192.0.2.1:8188"

// agent is the manifest's target.logix.agent, for a serve that goes
// through the logixd at url.
func (g manifestGate) agent(url string) string {
	if g == gateOtherAgent {
		return otherAgentURL
	}
	return url
}

// extra is the manifest's extra lines: its journal, and the setting.
func (g manifestGate) extra() func(dir string) string {
	if g == gateRefused {
		return auditPathLine
	}
	return withDownloads(auditPathLine)
}

func TestLogixServeEditorWritesNeedDownloadsAllowed(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	type result struct {
		err     error
		rep     *deploy.Report
		mode    string
		journal []audit.Entry
	}
	for _, c := range []struct {
		name   string
		mode   string // the controller's mode before
		call   func(plane *facade.ProgramPlane) (*deploy.Report, string, error)
		writes bool // the entry point writes to the controller
		// done says the allowed call did what it is for.
		done func(t *testing.T, f *fakeLogixd, r result)
	}{
		{"download", "Program", func(plane *facade.ProgramPlane) (*deploy.Report, string, error) {
			rep, err := plane.Download(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true, Confirm: "Line",
				Requester: facade.Requester{Caller: "token:editor", From: "192.0.2.7:51234"}}, func(string) {})
			return rep, "", err
		}, true, func(t *testing.T, f *fakeLogixd, r result) {
			if r.err != nil || r.rep == nil || r.rep.Applied != deploy.Download || !sent(f) {
				t.Errorf("download: %v %+v (sent %v)", r.err, r.rep, sent(f))
			}
		}},
		{"run button", "Program", func(plane *facade.ProgramPlane) (*deploy.Report, string, error) {
			plane.Warm = nil
			mode, err := plane.RunAfter(context.Background(), facade.Requester{Caller: "token:editor", From: "192.0.2.7:51234"})
			return nil, mode, err
		}, true, func(t *testing.T, f *fakeLogixd, r result) {
			if r.err != nil || f.mode != "Run" || !modeSet(f) {
				t.Errorf("run: %v, controller in %q", r.err, f.mode)
			}
		}},
		{"plan", "Program", func(plane *facade.ProgramPlane) (*deploy.Report, string, error) {
			rep, err := plane.Plan(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true}, func(string) {})
			return rep, "", err
		}, false, func(t *testing.T, f *fakeLogixd, r result) {
			if r.err != nil || r.rep == nil || r.rep.Plan == nil || strings.Contains(r.rep.Plan.Refused, "target.logix.downloads") {
				t.Errorf("plan: %v %+v", r.err, r.rep)
			}
		}},
	} {
		// run calls the entry point on a plane started with the manifest
		// at start, rewritten to the one at call before the call: serve
		// reads nautilus.yaml again for each request.
		run := func(t *testing.T, start, call manifestGate) (*fakeLogixd, result) {
			t.Helper()
			f, url, stop := newFakeLogixd(t)
			t.Cleanup(stop)
			f.controllerL5X, f.mode = emptyLine, c.mode
			takesTheDownload(f, nil)
			dir := modeProject(t, start.agent(url), start.extra())
			p, err := loadLogixProject(dir)
			if err != nil {
				t.Fatal(err)
			}
			again := modeProject(t, call.agent(url), call.extra())
			var r result
			captureStderr(t, func() int {
				plane, release := logixProgramPlane(dir, p, logixd.New(url, auditToken))
				defer release()
				// The manifest as it is at the call, in the project's dir
				// (its journal path names that dir).
				m, err := os.ReadFile(filepath.Join(again, "nautilus.yaml"))
				if err != nil {
					t.Fatal(err)
				}
				m = []byte(strings.ReplaceAll(string(m), filepath.ToSlash(again), filepath.ToSlash(dir)))
				if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), m, 0o644); err != nil {
					t.Fatal(err)
				}
				r.rep, r.mode, r.err = c.call(plane)
				return 0
			})
			if es, _ := filepath.Glob(filepath.Join(dir, "journal", "audit-*.jsonl")); len(es) > 0 {
				r.journal = journalOf(t, filepath.Join(dir, "journal"))
			}
			return f, r
		}
		for _, g := range []struct {
			name        string
			start, call manifestGate
			want        string // the refusal's words; "" goes
		}{
			{"refused without the setting", gateRefused, gateRefused, "target.logix.downloads is not allowed"},
			{"refused once the setting is taken out", gateAllowed, gateRefused, "target.logix.downloads is not allowed"},
			{"refused through another logixd than target.logix.agent", gateOtherAgent, gateOtherAgent, "target.logix.agent is " + otherAgentURL},
			{"allowed with it", gateAllowed, gateAllowed, ""},
			{"allowed once the setting is put in", gateRefused, gateAllowed, ""},
		} {
			t.Run(c.name+"/"+g.name, func(t *testing.T) {
				f, r := run(t, g.start, g.call)
				if g.want == "" {
					c.done(t, f, r)
					if c.writes && (len(r.journal) != 2 || r.journal[1].Result != audit.ResultOK) {
						t.Errorf("journal = %+v, want an intent and its outcome", r.journal)
					}
					return
				}
				if sent(f) {
					t.Errorf("the controller was asked to change: %v", f.seen)
				}
				if !c.writes {
					// The plan answers, and says the download would be refused.
					if r.err != nil || r.rep == nil || r.rep.Plan == nil ||
						!strings.HasPrefix(r.rep.Plan.Refused, "refusing a download from the editor ") || !strings.Contains(r.rep.Plan.Refused, g.want) {
						t.Fatalf("plan: %v %+v", r.err, r.rep)
					}
					if len(r.journal) != 0 {
						t.Errorf("a plan left journal entries: %+v", r.journal)
					}
					return
				}
				var fr *deploy.FlagDownloadsRefusedError
				if !errors.As(r.err, &fr) {
					t.Fatalf("err = %v (%T)", r.err, r.err)
				}
				msg := r.err.Error()
				for _, want := range []string{"from the editor", g.want, "nothing sent"} {
					if !strings.Contains(msg, want) {
						t.Errorf("the refusal lacks %q: %s", want, msg)
					}
				}
				if g.call == gateRefused && (fr.Controller != "Line" || fr.CommPath != flagPath ||
					!strings.Contains(msg, "set target.logix.downloads: allowed in the project's nautilus.yaml") && !strings.Contains(msg, "Set target.logix.downloads: allowed in the project's nautilus.yaml")) {
					t.Errorf("the refusal does not name the controller or the setting: %s", msg)
				}
				// Refused up front: the controller is not read for it.
				if indexOf(f.seen, "/upload-to-new") >= 0 {
					t.Errorf("work before the refusal: %v", f.seen)
				}
				if len(r.journal) != 1 || r.journal[0].Result != audit.ResultRefused || r.journal[0].Source != audit.SourceIDE ||
					!strings.Contains(r.journal[0].Detail["reason"].(string), g.want) {
					t.Errorf("journal = %+v, want one refusal naming the setting", r.journal)
				}
			})
		}
	}
}

// The backstop: a download from the editor to a target that does not
// allow it is refused by deploy.Run itself, with the editor's words,
// when serve's own check is not in the way (downloadOptions alone).
func TestServeDownloadOptionsCarryTheGate(t *testing.T) {
	for _, c := range []struct {
		allowed bool
		want    deploy.FlagDownloads
	}{{true, deploy.Typed}, {false, deploy.TypedRefused}} {
		o := downloadOptions(deploy.Options{}, &logixProject{downloads: c.allowed}, deploy.Download, facade.DownloadOptions{Confirm: "Line"})
		if o.ByFlags != c.want {
			t.Errorf("downloads allowed %v: ByFlags = %v, want %v", c.allowed, o.ByFlags, c.want)
		}
		// A plan is never confirmed: it sends nothing.
		if o := downloadOptions(deploy.Options{}, &logixProject{downloads: c.allowed}, deploy.BuildOnly, facade.DownloadOptions{}); o.ByFlags != deploy.Unconfirmed {
			t.Errorf("a plan's ByFlags = %v", o.ByFlags)
		}
	}
}

// The gate's refusals as Fable checked them (#1889): no credentials
// from a logixd URL; Run only to the controller of the download it
// follows; a refused download leaves the held online session alone; a
// plan already refused for another reason still says the gate's.
func TestLogixServeEditorGateEdges(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	t.Run("no credentials in the other-logixd refusal", func(t *testing.T) {
		fresh := &logixProject{downloads: true, agent: "http://ops:manifestpw@192.0.2.1:8188/?token=q1"}
		err := editorGate(fresh, logixd.New("http://me:servepw@127.0.0.1:1/?token=q2", ""), deploy.Target{Controller: "Line", CommPath: flagPath}, false)
		if err == nil {
			t.Fatal("another logixd was let through")
		}
		for _, secret := range []string{"manifestpw", "servepw", "ops", "q1", "q2"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("the refusal carries %q: %s", secret, err)
			}
		}
		if !strings.Contains(err.Error(), "http://192.0.2.1:8188/") || !strings.Contains(err.Error(), "http://127.0.0.1:1/") {
			t.Errorf("the refusal does not name both logixds: %s", err)
		}
	})
	t.Run("Run refused once the manifest names another controller", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.mode = "Program"
		dir := modeProject(t, url, withDownloads(auditPathLine))
		p, err := loadLogixProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		other := `AB_ETH-1\10.0.0.6\Backplane\0`
		captureStderr(t, func() int {
			plane, release := logixProgramPlane(dir, p, logixd.New(url, ""))
			defer release()
			plane.Warm = nil
			m, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
			if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(strings.Replace(string(m), flagPath, other, 1)), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err = plane.RunAfter(context.Background(), facade.Requester{})
			return 0
		})
		var fr *deploy.FlagDownloadsRefusedError
		if !errors.As(err, &fr) || fr.CommPath != flagPath || fr.NowCommPath != other || !strings.Contains(err.Error(), "target.logix.comm-path is "+other+" now") {
			t.Fatalf("err = %v", err)
		}
		if modeSet(f) || sent(f) {
			t.Errorf("the controller was asked to change: %v", f.seen)
		}
		es := journalOf(t, filepath.Join(dir, "journal"))
		if len(es) != 1 || es[0].Result != audit.ResultRefused {
			t.Errorf("journal = %+v, want one refusal", es)
		}
	})
	t.Run("a refused download leaves the online session alone", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.controllerL5X, f.mode = emptyLine, "Program"
		dir := modeProject(t, url, withDownloads(auditPathLine))
		p, err := loadLogixProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		captureStderr(t, func() int {
			plane, release := logixProgramPlane(dir, p, logixd.New(url, ""))
			defer release()
			_, _ = plane.Deploy(context.Background(), fillLadder, func(string) {}) // opens a session
			if indexOf(f.seen, "/online") < 0 {
				t.Fatalf("no session opened: %v", f.seen)
			}
			if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(fillManifest(url, "    comm-path: "+flagPath+"\n"+auditPathLine(dir))), 0o644); err != nil {
				t.Fatal(err)
			}
			f.seen = nil
			_, err := plane.Download(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true, Confirm: "Line"}, func(string) {})
			if !errors.As(err, new(*deploy.FlagDownloadsRefusedError)) {
				t.Fatalf("err = %v", err)
			}
			if len(f.seen) != 0 {
				t.Errorf("the refused download reached the agent (the held session closed?): %v", f.seen)
			}
			return 0
		})
	})
	t.Run("a plan refused for another reason says the gate's too", func(t *testing.T) {
		f, url, stop := newFakeLogixd(t)
		defer stop()
		f.controllerL5X, f.mode = emptyLine, "Program"
		// A serial pinned behind a bridge cannot be read: refused anyway.
		dir := modeProject(t, url, func(dir string) string { return "    serial: \"16#0000_0001\"\n" + auditPathLine(dir) })
		p, err := loadLogixProject(dir)
		if err != nil {
			t.Fatal(err)
		}
		var rep *deploy.Report
		captureStderr(t, func() int {
			plane, release := logixProgramPlane(dir, p, logixd.New(url, ""))
			defer release()
			rep, err = plane.Plan(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true}, func(string) {})
			return 0
		})
		if err != nil || rep == nil || rep.Plan == nil {
			t.Fatalf("plan: %v %+v", err, rep)
		}
		if !strings.HasPrefix(rep.Plan.Refused, "refusing a download from the editor of Line") || !strings.Contains(rep.Plan.Refused, "; also: ") ||
			!strings.Contains(rep.Plan.Refused, "serial could not be read") {
			t.Errorf("plan.refused = %q", rep.Plan.Refused)
		}
	})
}
