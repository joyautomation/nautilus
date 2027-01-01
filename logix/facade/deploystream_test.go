package facade

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/server"
)

// postDeploy sends POST /api/logix/deploy and returns the status and every
// NDJSON line of the answer (a plain JSON error is one line too).
func postDeploy(t *testing.T, url string, body map[string]any) (int, []map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	res, err := http.Post(url+"/api/logix/deploy", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var lines []map[string]any
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("not JSON: %q", sc.Text())
		}
		lines = append(lines, m)
	}
	return res.StatusCode, lines
}

func events(lines []map[string]any, kind string) []map[string]any {
	var out []map[string]any
	for _, l := range lines {
		if l["event"] == kind {
			out = append(out, l)
		}
	}
	return out
}

// The editor's Push Online Edit: progress lines as the deploy logs them,
// then the report; GET /api/program serves the new source and says it is a
// Logix target, so the extension knows which flow it is in.
func TestDeployStreamOnlineEdit(t *testing.T) {
	url := startPlaneWith(t, &ProgramPlane{
		Source: ladderA, Controller: "DemoLine", CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`,
		Deploy: func(_ context.Context, src string, progress func(string)) (*deploy.Report, error) {
			progress("session open and online")
			progress("online edit live and verified")
			return &deploy.Report{Applied: deploy.Online, Replaced: 2, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
		},
	})
	info := getProgram(t, url)
	if info["target"] != "logix" || info["controller"] != "DemoLine" || info["canDownload"] != false || !strings.Contains(info["commPath"].(string), "10.0.0.5") {
		t.Fatalf("info = %v", info)
	}
	code, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": ladderB, "baseHash": info["hash"]})
	if code != 200 {
		t.Fatalf("%d %v", code, lines)
	}
	prog := events(lines, "progress")
	if len(prog) != 3 || !strings.Contains(prog[0]["message"].(string), "online edit on AB_ETH-1") || prog[1]["message"] != "session open and online" {
		t.Errorf("progress = %v", prog)
	}
	done := events(lines, "done")
	if len(done) != 1 || done[0]["applied"] != "online edit" || done[0]["verified"] != true || done[0]["mode"] != "Run" {
		t.Fatalf("done = %v (all: %v)", done, lines)
	}
	if lines[len(lines)-1]["event"] != "done" {
		t.Error("the report is not the last line")
	}
	for _, k := range []string{"valuesKept", "valuesByName", "resets"} {
		if _, has := done[0][k]; has {
			t.Errorf("an online edit's done carries the download-only field %q: %v", k, done[0])
		}
	}
	if after := getProgram(t, url); after["source"] != ladderB || after["hash"] != done[0]["hash"] {
		t.Errorf("after = %v", after)
	}
}

// A download stops the controller: refused without the plan and the typed
// name (an older extension's "yes" included), refused where the server has
// no download, and otherwise run with the choices the editor sent.
func TestDeployStreamDownload(t *testing.T) {
	var calls int
	var gotMode, gotReset bool
	var gotConfirm, gotPlan, gotCaller, gotFrom string
	plane := &ProgramPlane{
		Source: ladderA, CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
			t.Error("a download ran the online-edit path")
			return &deploy.Report{}, nil
		},
		Plan: testPlan,
		Download: func(_ context.Context, src string, o DownloadOptions, progress func(string)) (*deploy.Report, error) {
			calls++
			gotMode, gotReset = o.ProgramMode, o.ResetValues
			gotConfirm, gotPlan = o.Confirm, o.Plan
			gotCaller, gotFrom = o.Caller, o.From
			progress("imported and built")
			rep := &deploy.Report{Applied: deploy.Download, Verified: true, ModeBefore: "Run", ModeAfter: "Program"}
			if !o.ResetValues {
				rep.Values = &deploy.ValuePlan{Kept: []string{"HiLevelSP", "SpareSP"}, ByName: []string{"1 kept by name: Panel is packed otherwise than on the controller (SpareSP)"}, Reset: []string{"Spare2: DINT → REAL"}, Fresh: []string{"dly: parameters kept, locals start at the new definition"}, Inputs: []string{"z.N: 0 → 4"}, InputsKept: []string{"z.T stays"}}
			}
			return rep, nil
		},
	}
	url := startPlaneWith(t, plane)
	if getProgram(t, url)["canDownload"] != true {
		t.Fatal("canDownload is false with a Download configured")
	}

	// An older extension's yes, and a body without the plan or the name:
	// refused before the stream, saying to update the extension.
	for _, body := range []map[string]any{
		{"mode": "download", "source": ladderB, "yes": true, "programMode": true},
		{"mode": "download", "source": ladderB, "confirm": "DemoLine"},
		{"mode": "download", "source": ladderB, "plan": "0123456789abcdef", "confirm": "  "},
	} {
		code, lines := postDeploy(t, url, body)
		if code != 400 || !strings.Contains(lines[0]["error"].(string), "Update the Nautilus extension: downloads now need a typed confirm") || calls != 0 {
			t.Fatalf("%v: %d %v (calls %d)", body, code, lines, calls)
		}
	}

	code, lines := postDeploy(t, url, map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef", "programMode": true})
	if code != 200 || calls != 1 || !gotMode || gotConfirm != "DemoLine" || gotPlan != "0123456789abcdef" {
		t.Fatalf("download: %d %v (calls %d, programMode %v)", code, lines, calls, gotMode)
	}
	// Who asked, for the download's audit entry (#1795): the server's
	// principal (no credential: anonymous) and the remote address.
	if gotCaller != "anonymous" || !strings.HasPrefix(gotFrom, "127.0.0.1:") {
		t.Errorf("caller %q from %q, want anonymous from 127.0.0.1", gotCaller, gotFrom)
	}
	if p := events(lines, "progress"); len(p) < 2 || !strings.Contains(p[0]["message"].(string), "download to AB_ETH-1\\10.0.0.5") {
		t.Errorf("progress = %v", p)
	}
	done := events(lines, "done")
	if len(done) != 1 || done[0]["applied"] != "download" || done[0]["mode"] != "Program" || done[0]["modeBefore"] != "Run" {
		t.Fatalf("done = %v", lines)
	}
	if done[0]["valuesKept"] != float64(2) || fmt.Sprint(done[0]["resets"]) != "[Spare2: DINT → REAL dly: parameters kept, locals start at the new definition z.N: 0 → 4]" || gotReset {
		t.Errorf("values: done = %v, resetValues %v", done[0], gotReset)
	}
	if b := reportBody(&deploy.Report{Applied: deploy.Download, Values: &deploy.ValuePlan{Kept: []string{"a"}}}, time.Now()); b["valuesKept"] != 1 || hasKey(b, "valuesByName") {
		t.Errorf("a download with none by name reports %v", b)
	}
	if got := fmt.Sprint(done[0]["valuesByName"]); got != "[1 kept by name: Panel is packed otherwise than on the controller (SpareSP)]" {
		t.Errorf("by name = %s", got)
	}
	if getProgram(t, url)["source"] != ladderB {
		t.Error("a download did not become the served source")
	}
	_, lines = postDeploy(t, url, map[string]any{"mode": "download", "source": ladderA, "confirm": "DemoLine", "plan": "0123456789abcdef", "resetValues": true})
	if done := events(lines, "done"); !gotReset || len(done) != 1 || done[0]["valuesKept"] != float64(-1) {
		t.Errorf("resetValues: %v (passed %v)", lines, gotReset)
	}

	noDL := startPlaneWith(t, &ProgramPlane{Source: ladderA, Deploy: plane.Deploy})
	if code, lines := postDeploy(t, noDL, map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef"}); code != 501 {
		t.Errorf("no Download configured: %d %v", code, lines)
	}
}

// A refusal from the controller side arrives as the stream's error event,
// with the status the PUT would have answered; nothing changes.
func TestDeployStreamRefusal(t *testing.T) {
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(_ context.Context, _ string, progress func(string)) (*deploy.Report, error) {
			progress("comparing with the controller")
			return &deploy.Report{}, &deploy.NeedsDownloadError{Diffs: []string{"tag X: only on the second side"}}
		}})
	code, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": ladderB})
	if code != 200 {
		t.Fatalf("%d %v", code, lines)
	}
	errs := events(lines, "error")
	if len(errs) != 1 || errs[0]["status"] != float64(422) || !strings.Contains(errs[0]["error"].(string), "Download Project to Logix Controller") {
		t.Fatalf("lines = %v", lines)
	}
	if getProgram(t, url)["source"] != ladderA {
		t.Error("a refused edit changed the served source")
	}
}

// What needs no controller is answered before the stream: a bad mode, a
// stale base, a second deploy while one runs, and a serve with no project.
func TestDeployStreamUpfrontRefusals(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
			started <- struct{}{}
			<-release
			return &deploy.Report{Applied: deploy.Online}, nil
		}})
	if code, _ := postDeploy(t, url, map[string]any{"mode": "build", "source": ladderB}); code != 400 {
		t.Errorf("bad mode: %d", code)
	}
	if code, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": ladderB, "baseHash": "deadbeef0000"}); code != 409 || !strings.Contains(lines[0]["error"].(string), "changed since your base") {
		t.Errorf("stale base: %d %v", code, lines)
	}
	first := make(chan int, 1)
	go func() {
		raw, _ := json.Marshal(map[string]any{"mode": "online", "source": ladderB})
		res, err := http.Post(url+"/api/logix/deploy", "application/json", bytes.NewReader(raw))
		if err != nil {
			first <- 0
			return
		}
		_, _ = bufio.NewReader(res.Body).ReadString(0)
		res.Body.Close()
		first <- res.StatusCode
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first deploy never started")
	}
	if code, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": ladderB}); code != 409 || !strings.Contains(lines[0]["error"].(string), "already in progress") {
		t.Errorf("second deploy: %d %v", code, lines)
	}
	close(release)
	if code := <-first; code != 200 {
		t.Errorf("the first deploy: %d", code)
	}

	bare := startPlaneWith(t, nil)
	if code, lines := postDeploy(t, bare, map[string]any{"mode": "online", "source": ladderB}); code != 404 || !strings.Contains(lines[0]["error"].(string), "--project") {
		t.Errorf("no project: %d %v", code, lines)
	}
}

// streamReader reads POST /api/logix/deploy's answer one line at a time,
// so a test can see what has arrived while the deploy is still running.
type streamReader struct {
	t   *testing.T
	res *http.Response
	sc  *bufio.Scanner
}

func openDeploy(t *testing.T, url string, body map[string]any) *streamReader {
	t.Helper()
	raw, _ := json.Marshal(body)
	res, err := http.Post(url+"/api/logix/deploy", "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	return &streamReader{t: t, res: res, sc: bufio.NewScanner(res.Body)}
}

// next is the next line, or nil at the end of the stream.
func (s *streamReader) next() map[string]any {
	s.t.Helper()
	got := make(chan map[string]any, 1)
	go func() {
		if !s.sc.Scan() {
			got <- nil
			return
		}
		var m map[string]any
		if err := json.Unmarshal(s.sc.Bytes(), &m); err != nil {
			m = map[string]any{"event": "not JSON", "raw": s.sc.Text()}
		}
		got <- m
	}()
	select {
	case m := <-got:
		return m
	case <-time.After(5 * time.Second):
		s.t.Fatal("no line within 5 s")
		return nil
	}
}

// A download's report goes out the moment it has verified; reopening the
// online session for the next edit follows on the same stream, and the
// plane takes the next deploy meanwhile (#379: the report arrived ~50 s
// late, after the session had reopened).
func TestDeployStreamReportsADownloadBeforeItsWarmUp(t *testing.T) {
	warmStarted, warmRelease := make(chan struct{}), make(chan struct{})
	url := startPlaneWith(t, &ProgramPlane{
		Source: ladderA, CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`,
		Deploy: func(_ context.Context, _ string, progress func(string)) (*deploy.Report, error) {
			progress("edit while the session warms")
			return &deploy.Report{Applied: deploy.Online, Verified: true}, nil
		},
		Plan: testPlan,
		Download: func(_ context.Context, _ string, _ DownloadOptions, progress func(string)) (*deploy.Report, error) {
			progress("verified")
			return &deploy.Report{Applied: deploy.Download, Verified: true, ModeAfter: "Program"}, nil
		},
		Warm: func(_ context.Context, progress func(string)) {
			close(warmStarted)
			<-warmRelease
			progress("session open and online")
		},
	})
	s := openDeploy(t, url, map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef", "programMode": true})
	var done map[string]any
	for done == nil {
		l := s.next()
		if l == nil {
			t.Fatal("the stream ended without a report")
		}
		if l["event"] == "done" {
			done = l
		}
	}
	// The report is here and the warm-up has not finished.
	select {
	case <-warmStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("the warm-up never started")
	}
	if done["applied"] != "download" || done["verified"] != true {
		t.Fatalf("done = %v", done)
	}
	if info := getProgram(t, url); info["error"] != nil || info["source"] != ladderB {
		t.Errorf("during the warm-up GET /api/program = %v", info)
	}
	if code, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": ladderA}); code != 200 || len(events(lines, "done")) != 1 {
		t.Errorf("an edit during the warm-up: %d %v", code, lines)
	}
	close(warmRelease)
	if l := s.next(); l == nil || l["event"] != "progress" || l["message"] != "session open and online" {
		t.Errorf("after the report: %v", l)
	}
	if l := s.next(); l != nil {
		t.Errorf("more after the warm-up: %v", l)
	}
}

// An online edit and a plain PUT have no warm-up; a download without Warm
// ends with its report.
func TestDeployStreamWarmsOnlyAfterADownload(t *testing.T) {
	warms := 0
	plane := &ProgramPlane{
		Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
			return &deploy.Report{Applied: deploy.Online, Verified: true}, nil
		},
		Plan: testPlan,
		Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
			return &deploy.Report{}, &deploy.VerifyError{Diffs: []string{"rung 0"}}
		},
		Warm: func(context.Context, func(string)) { warms++ },
	}
	url := startPlaneWith(t, plane)
	postDeploy(t, url, map[string]any{"mode": "online", "source": ladderB})
	postDeploy(t, url, map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef"}) // failed
	if warms != 0 {
		t.Errorf("warmed %d time(s) without a download that went through", warms)
	}
}

// The headers and a first line go out at once, before the deploy says
// anything: a warm edit's first word is otherwise its report (#379).
func TestDeployStreamFlushesAtOnce(t *testing.T) {
	release := make(chan struct{})
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA, Controller: "DemoLine",
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
			<-release
			return &deploy.Report{Applied: deploy.Online, Verified: true}, nil
		}})
	defer close(release)
	opened := make(chan *streamReader, 1)
	go func() { opened <- openDeploy(t, url, map[string]any{"mode": "online", "source": ladderB}) }()
	var s *streamReader
	select {
	case s = <-opened:
	case <-time.After(5 * time.Second):
		t.Fatal("no headers while the deploy runs")
	}
	if l := s.next(); l["event"] != "progress" || l["message"] != "starting an online edit on DemoLine" {
		t.Errorf("first line = %v", l)
	}
}

// elapsedMs is the whole wait, from the request to the report — the
// session a first edit opens, the warm-up an edit waits behind — and
// deployMs the deploy's own part (#379: a 50 s first edit said 3.0 s).
func TestDeployStreamElapsedIsTheWholeWait(t *testing.T) {
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
			time.Sleep(150 * time.Millisecond) // the session opening
			return &deploy.Report{Applied: deploy.Online, Verified: true, Elapsed: 20 * time.Millisecond}, nil
		}})
	_, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": ladderB})
	done := events(lines, "done")
	if len(done) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	if ms := done[0]["elapsedMs"].(float64); ms < 150 {
		t.Errorf("elapsedMs = %v, want the whole 150+ ms", ms)
	}
	if done[0]["deployMs"] != float64(20) {
		t.Errorf("deployMs = %v", done[0]["deployMs"])
	}
}

// A plain download refused because the controller is in Run: a 409 with
// the way out, needsProgramMode for the editor's button, and the SDK's
// raw text as detail (#379).
func TestDeployStreamStartStateRefusal(t *testing.T) {
	raw := fmt.Errorf("download: %w\n  status [Download]: Preparing the download", fmt.Errorf("logixd: operation_failed (OperationFailedException): RxE_INVALID_START_STATE - Invalid start state.  Internal error."))
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) { return &deploy.Report{}, nil },
		Plan:   testPlan,
		Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
			return &deploy.Report{}, &deploy.StartStateError{Mode: "Run", Raw: raw}
		}})
	_, lines := postDeploy(t, url, map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef"})
	errs := events(lines, "error")
	if len(errs) != 1 {
		t.Fatalf("lines = %v", lines)
	}
	e := errs[0]
	if e["status"] != float64(409) || e["needsProgramMode"] != true {
		t.Errorf("error = %v", e)
	}
	if msg := e["error"].(string); !strings.Contains(msg, "in Run mode") || !strings.Contains(msg, "Show a New Plan…") || strings.Contains(msg, "RxE_") {
		t.Errorf("message = %q", msg)
	}
	if d, _ := e["detail"].(string); !strings.Contains(d, "RxE_INVALID_START_STATE") || !strings.Contains(d, "Preparing the download") {
		t.Errorf("detail = %q", d)
	}
	if code, msg := deployError(&deploy.NeedsDownloadError{}); code != 422 || strings.Contains(msg, "Program Mode") {
		t.Errorf("other refusals changed: %d %q", code, msg)
	}
}

// An FBD program's online edit that needs a download sends the user to
// one, as a ladder program's does: FBD has a download (fbddownload.go).
// An FBD refusal a download would not clear does not.
func TestDeployErrorFBDNeedsDownloadOffersADownload(t *testing.T) {
	code, msg := deployError(&deploy.NeedsDownloadError{FBD: true, RoutineMissing: true})
	if code != 422 || !strings.Contains(msg, "Download Project to Logix Controller") || strings.Contains(msg, "not in the Logix subset") {
		t.Errorf("FBD: %d %q", code, msg)
	}
	if code, msg := deployError(&deploy.FBDRefusedError{Reasons: []string{"x"}}); code != 422 || strings.Contains(msg, "download") {
		t.Errorf("FBD refusal: %d %q", code, msg)
	}
}

// testPlan is a build's plan for a test plane.
func testPlan(_ context.Context, _ string, o DownloadOptions, progress func(string)) (*deploy.Report, error) {
	progress("imported and built")
	return &deploy.Report{Applied: deploy.BuildOnly, Plan: &deploy.DownloadPlan{
		CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`, Controller: "DemoLine", ProjectController: "DemoLine", Mode: "Run",
		Processor: "1756-L85E", ProjectProcessor: "1756-L85E", ResetValues: o.ResetValues,
		Modules: []string{"Out1 (1756-OB16E, slot 1)"}, Token: "0123456789abcdef",
	}}, nil
}

// The plan step: the build's plan in words, its token and what to type;
// nothing is downloaded and the served source does not change.
func TestDeployStreamPlan(t *testing.T) {
	downloads := 0
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA, Controller: "DemoLine",
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
			t.Error("a plan ran the online edit")
			return &deploy.Report{}, nil
		},
		Plan: testPlan,
		Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
			downloads++
			return &deploy.Report{}, nil
		},
	})
	info := getProgram(t, url)
	if info["canPlan"] != true || info["canDownload"] != true {
		t.Fatalf("info = %v", info)
	}
	code, lines := postDeploy(t, url, map[string]any{"mode": "plan", "source": ladderB, "programMode": true})
	done := events(lines, "done")
	if code != 200 || len(done) != 1 || done[0]["applied"] != "plan" || done[0]["confirm"] != "DemoLine" || downloads != 0 {
		t.Fatalf("%d %v (downloads %d)", code, lines, downloads)
	}
	plan, _ := done[0]["plan"].(map[string]any)
	if plan["token"] != "0123456789abcdef" || plan["mode"] != "Run" {
		t.Errorf("plan = %v", plan)
	}
	text := fmt.Sprint(done[0]["lines"])
	for _, want := range []string{"THE CONTROLLER STOPS", "Out1 (1756-OB16E, slot 1)", "plan 0123456789abcdef"} {
		if !strings.Contains(text, want) {
			t.Errorf("lines lack %q: %s", want, text)
		}
	}
	if getProgram(t, url)["source"] != ladderA {
		t.Error("a plan changed the served source")
	}
	// No Plan configured: no download either (a download needs its plan).
	noPlan := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
			return &deploy.Report{}, nil
		}})
	if info := getProgram(t, noPlan); info["canDownload"] != false {
		t.Errorf("canDownload without a Plan: %v", info)
	}
	if code, _ := postDeploy(t, noPlan, map[string]any{"mode": "plan", "source": ladderB}); code != 501 {
		t.Errorf("plan with no Plan: %d", code)
	}
}

// Back to Run: only right after a verified download that found the
// controller running, once; never after an online edit, a download from
// Program mode, or a failed one.
func TestRunAfterAVerifiedDownload(t *testing.T) {
	runs := 0
	var gotWho Requester
	modeBefore, verified := "Run", true
	var inDoubt bool
	plane := &ProgramPlane{Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
			return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
		},
		Plan: testPlan,
		Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
			rep := &deploy.Report{Applied: deploy.Download, Verified: verified, ModeBefore: modeBefore, ModeAfter: "Program"}
			if inDoubt {
				// What deploy.Run gives back when the verify after the
				// download cannot settle it: the report and an in-doubt error.
				return rep, &deploy.OutcomeUnknownError{Step: "verify", Err: errors.New("upload timed out")}
			}
			return rep, nil
		},
		RunAfter: func(_ context.Context, who Requester) (string, error) {
			runs++
			gotWho = who
			return "Run", nil
		},
	}
	url := startPlaneWith(t, plane)
	run := func() (int, map[string]any) {
		res, err := http.Post(url+"/api/logix/run", "application/json", strings.NewReader("{}"))
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var body map[string]any
		_ = json.NewDecoder(res.Body).Decode(&body)
		return res.StatusCode, body
	}
	dl := map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef", "programMode": true}
	if code, _ := run(); code != 409 || runs != 0 {
		t.Errorf("before any download: %d (runs %d)", code, runs)
	}
	postDeploy(t, url, dl)
	if code, body := run(); code != 200 || body["mode"] != "Run" || runs != 1 {
		t.Errorf("after a verified download from Run: %d %v", code, body)
	}
	// Who asked, for its audit entry (#1837).
	if gotWho.Caller != "anonymous" || !strings.HasPrefix(gotWho.From, "127.0.0.1:") {
		t.Errorf("run-after requester = %+v, want anonymous from 127.0.0.1", gotWho)
	}
	if code, _ := run(); code != 409 || runs != 1 {
		t.Errorf("a second time: %d (runs %d)", code, runs)
	}
	modeBefore = "Program"
	postDeploy(t, url, dl)
	if code, _ := run(); code != 409 || runs != 1 {
		t.Errorf("after a download from Program: %d", code)
	}
	modeBefore, verified = "Run", false
	postDeploy(t, url, dl)
	if code, _ := run(); code != 409 || runs != 1 {
		t.Errorf("after an unverified download: %d", code)
	}
	verified = true
	postDeploy(t, url, dl)
	postDeploy(t, url, map[string]any{"mode": "online", "source": ladderA})
	if code, _ := run(); code != 409 || runs != 1 {
		t.Errorf("after an online edit that followed the download: %d", code)
	}
	// A verified download whose offer was declined, then a download that
	// ends in doubt: the first one's offer is gone.
	postDeploy(t, url, dl)
	inDoubt = true
	postDeploy(t, url, dl)
	if code, _ := run(); code != 409 || runs != 1 {
		t.Errorf("after a download in doubt that followed a verified one: %d", code)
	}
	// The offer lasts runAfterWindow.
	inDoubt = false
	defer func(w time.Duration) { runAfterWindow = w }(runAfterWindow)
	runAfterWindow = -time.Second
	postDeploy(t, url, dl)
	if code, _ := run(); code != 409 || runs != 1 {
		t.Errorf("after the window: %d", code)
	}
}

// #1755: GET /api/program answers the program's own language, so the
// editor opens an ST or FBD program as one; ladder when none is set. A
// download is offered for each, FBD included.
func TestProgramInfoLanguage(t *testing.T) {
	for _, c := range []struct{ lang, want string }{{"", "ld"}, {"st", "st"}, {"FBD", "fbd"}} {
		p := &programPlane{cfg: ProgramPlane{Source: "PROGRAM P\nEND_PROGRAM\n", Language: c.lang, Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) { return nil, nil }, Plan: testPlan}}
		w := httptest.NewRecorder()
		p.get(w, httptest.NewRequest("GET", "/api/program", nil))
		var info programInfo
		if err := json.NewDecoder(w.Body).Decode(&info); err != nil {
			t.Fatal(err)
		}
		if info.Language != c.want || !info.CanDownload {
			t.Errorf("language %q: answered %q, canDownload %v; want %q and true", c.lang, info.Language, info.CanDownload, c.want)
		}
	}
}

// A download refused before anything was sent, for a controller changed
// since its upload or a built copy that is not the plan, is a conflict;
// an FBD download refused by name is not the person's to retry.
func TestDeployErrorFBDDownloadRefusals(t *testing.T) {
	for _, c := range []struct {
		err  error
		code int
	}{
		{&deploy.ControllerChangedError{Before: deploy.Signal{Counters: "a"}, Now: deploy.Signal{Counters: "b"}}, 409},
		{&deploy.ControllerChangedError{Unchecked: "the change counters could not be read (timeout)"}, 409},
		{&deploy.ReadBackError{Diffs: []string{"tag X: gone"}}, 409},
		{&deploy.PlanMismatchError{Why: "another controller", Stopped: true}, 409},
		// A project without the controller's embedded Discrete_IO: refused
		// before anything was sent, like a module removed.
		{&deploy.EmbeddedModuleResetError{Modules: []string{"Discrete_IO (Embedded, slot 1)"}}, 409},
		{&deploy.FBDDownloadRefusedError{Reasons: []string{"x"}}, 422},
		// An online edit refused unsent because the controller changed
		// since the session read it (#1757): a conflict, and one whose new
		// plan needs a download says so with the download's hint.
		{&deploy.SessionChangedError{Again: true}, 409},
		{&deploy.SessionChangedError{Read: errors.New("timeout")}, 409},
		{&deploy.SessionChangedError{Err: &deploy.NeedsDownloadError{Diffs: []string{"tag X (BOOL): only on the second side"}}}, 422},
	} {
		if code, msg := deployError(c.err); code != c.code || msg == "" {
			t.Errorf("%T: %d %q, want %d", c.err, code, msg, c.code)
		}
	}
}

// The caller a download names for its audit entry is the server's
// principal for the credential presented, not a fixed word (#1795).
func TestDeployStreamDownloadNamesTheCaller(t *testing.T) {
	var gotCaller string
	plane := &ProgramPlane{
		Source: ladderA, CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`, Plan: testPlan,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) { return &deploy.Report{}, nil },
		Download: func(_ context.Context, _ string, o DownloadOptions, _ func(string)) (*deploy.Report, error) {
			gotCaller = o.Caller
			return &deploy.Report{Applied: deploy.Download, Verified: true}, nil
		},
	}
	port, _ := startController(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, TagWrites: allowWrites, Poll: 30 * time.Millisecond, Program: plane, Server: server.Options{AuthToken: "s3cret-1795-token"}})
	if err != nil {
		t.Fatal(err)
	}
	go f.Run(ctx)
	api := httptest.NewServer(f.Handler())
	t.Cleanup(api.Close)
	raw, _ := json.Marshal(map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef"})
	req, _ := http.NewRequest(http.MethodPost, api.URL+"/api/logix/deploy", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer s3cret-1795-token")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	_, _ = body.ReadFrom(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || gotCaller != "token" {
		t.Fatalf("status %d, caller %q, want token:\n%s", res.StatusCode, gotCaller, body)
	}
	// The same server, a request with a token it does not know: named
	// anonymous (and refused), never the word a valid one got.
	gotCaller = ""
	req, _ = http.NewRequest(http.MethodPost, api.URL+"/api/logix/deploy", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer not-the-token")
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if gotCaller == "token" {
		t.Errorf("a request with an unknown token was named %q", gotCaller)
	}
	if f.prog.requester(req).Caller != "anonymous" {
		t.Errorf("an unknown token is named %q, want anonymous", f.prog.requester(req).Caller)
	}
}

// #1795: a download or a Run from the editor that target.logix.downloads
// does not allow is a refusal before anything was sent, a conflict, its
// words (naming the setting) the editor's message; never a 502 that reads
// as the controller failing.
func TestEditorDownloadsRefusalIsAConflict(t *testing.T) {
	refused := &deploy.FlagDownloadsRefusedError{Controller: "DemoLine", CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`, Editor: true}
	if code, msg := deployError(refused); code != 409 || msg != refused.Error() || !strings.Contains(msg, "target.logix.downloads: allowed") {
		t.Errorf("download: %d %q", code, msg)
	}
	runRefused := &deploy.FlagDownloadsRefusedError{Controller: "DemoLine", CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`, Run: true}
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) { return &deploy.Report{}, nil },
		Plan:   testPlan,
		Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
			return &deploy.Report{Applied: deploy.Download, Verified: true, ModeBefore: "Run", ModeAfter: "Program"}, nil
		},
		RunAfter: func(context.Context, Requester) (string, error) { return "Program", runRefused },
	})
	postDeploy(t, url, map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef", "programMode": true})
	res, err := http.Post(url+"/api/logix/run", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var body map[string]any
	_ = json.NewDecoder(res.Body).Decode(&body)
	if res.StatusCode != 409 || body["error"] != runRefused.Error() || body["mode"] != "Program" {
		t.Errorf("run: %d %v", res.StatusCode, body)
	}
}

// A Run the setting refuses sent nothing (#1795): the offer stands, so
// once the manifest allows it the same button goes, and the refusal is
// not a deploy that may have changed the controller.
func TestRunRefusedBySettingKeepsTheOffer(t *testing.T) {
	refuse, runs, deployed := true, 0, 0
	p := &programPlane{
		cfg: ProgramPlane{RunAfter: func(context.Context, Requester) (string, error) {
			if refuse {
				return "", &deploy.FlagDownloadsRefusedError{Controller: "DemoLine", CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`, Run: true}
			}
			runs++
			return "Run", nil
		}},
		auth:          func(*http.Request, string) (int, string) { return 0, "" },
		deployed:      func() { deployed++ },
		runnable:      true,
		runnableUntil: time.Now().Add(time.Minute),
	}
	post := func() int {
		w := httptest.NewRecorder()
		p.runAfter(w, httptest.NewRequest("POST", "/api/logix/run", strings.NewReader("{}")))
		return w.Code
	}
	if code := post(); code != 409 || deployed != 0 {
		t.Fatalf("refused run: %d (deployed told %d times)", code, deployed)
	}
	refuse = false
	if code := post(); code != 200 || runs != 1 || deployed != 1 {
		t.Errorf("the run once allowed: %d (runs %d, deployed %d)", code, runs, deployed)
	}
	if code := post(); code != 409 || runs != 1 {
		t.Errorf("a second run after it went: %d", code)
	}
}

// An online edit target.logix.writes does not allow, by PUT /api/program
// or the deploy stream's online mode, is a refusal before anything was
// sent: a conflict, its words (naming the setting) the editor's message,
// and never a deploy that may have changed the controller. A caller
// that forgot to say is the server's bug, a 500.
func TestEditorOnlineEditWritesRefusalIsAConflict(t *testing.T) {
	refused := &deploy.WritesRefusedError{Controller: "DemoLine", CommPath: `AB_ETH-1\10.0.0.5\Backplane\0`, Editor: true}
	if code, msg := deployError(refused); code != 409 || msg != refused.Error() || !strings.Contains(msg, "target.logix.writes: allowed") {
		t.Errorf("deployError: %d %q", code, msg)
	}
	if code, _ := deployError(&deploy.WritesUnsetError{}); code != 500 {
		t.Errorf("unset: %d, want 500", code)
	}
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) { return &deploy.Report{}, refused },
		Plan:   testPlan,
	})
	base := getProgram(t, url)["hash"].(string)
	if code, m := putProgram(t, url, ladderB, base); code != 409 || m["error"] != refused.Error() {
		t.Errorf("PUT: %d %v", code, m)
	}
	_, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": ladderB, "baseHash": base})
	errs := events(lines, "error")
	if len(errs) != 1 || errs[0]["status"] != float64(409) || errs[0]["error"] != refused.Error() {
		t.Errorf("stream: %v", lines)
	}
	// Nothing was sent: the program the editor reads is still the one it had.
	if got := getProgram(t, url)["source"]; got != ladderA {
		t.Errorf("after a refused edit the plane's source is %q", got)
	}
}

// An online edit's Deploy is told who asked (RequesterOf), by PUT
// /api/program and by the deploy stream, for its audit entry.
func TestOnlineEditDeployKnowsItsRequester(t *testing.T) {
	var got []Requester
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(ctx context.Context, _ string, _ func(string)) (*deploy.Report, error) {
			got = append(got, RequesterOf(ctx))
			return &deploy.Report{Applied: deploy.Online, Verified: true}, nil
		},
		Plan: testPlan,
	})
	base := getProgram(t, url)["hash"].(string)
	putProgram(t, url, ladderB, base)
	base = getProgram(t, url)["hash"].(string)
	postDeploy(t, url, map[string]any{"mode": "online", "source": ladderA, "baseHash": base})
	if len(got) != 2 {
		t.Fatalf("Deploy ran %d time(s), want 2", len(got))
	}
	for i, who := range got {
		if !strings.HasPrefix(who.From, "127.0.0.1:") {
			t.Errorf("edit %d: requester %+v, want the request's address", i, who)
		}
	}
	if (RequesterOf(context.Background()) != Requester{}) {
		t.Error("a context with no requester names one")
	}
}

func hasKey(m map[string]any, k string) bool { _, has := m[k]; return has }

// While Run is under way GET /api/program says so, in the words the VS Code
// extension reads when it has lost the answer to POST /api/logix/run.
func TestProgramSaysBusyWhileRunIsUnderWay(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	url := startPlaneWith(t, &ProgramPlane{Source: ladderA,
		Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) { return nil, nil },
		Plan:   testPlan,
		Download: func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
			return &deploy.Report{Applied: deploy.Download, Verified: true, ModeBefore: "Run", ModeAfter: "Program"}, nil
		},
		RunAfter: func(context.Context, Requester) (string, error) {
			close(entered)
			<-release
			return "Run", nil
		},
	})
	postDeploy(t, url, map[string]any{"mode": "download", "source": ladderB, "confirm": "DemoLine", "plan": "0123456789abcdef", "programMode": true})
	done := make(chan struct{})
	go func() {
		defer close(done)
		res, err := http.Post(url+"/api/logix/run", "application/json", strings.NewReader("{}"))
		if err == nil {
			res.Body.Close()
		}
	}()
	select {
	case <-entered:
	case <-done:
		t.Fatal("POST /api/logix/run did not reach RunAfter")
	}
	defer func() { close(release); <-done }()
	if info := getProgram(t, url); info["error"] != "a deploy is in progress" {
		t.Errorf("error = %v", info["error"])
	}
}
