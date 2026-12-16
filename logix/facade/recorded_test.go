package facade

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// The program plane of a recorded project (recorded.go): which routine a
// push is, and that only the plan a person saw is sent, once.

const (
	stFill  = "PROGRAM Line_Fill\nFill := 1;\nEND_PROGRAM\n"
	stDrain = "PROGRAM Line_Drain\nDrain := 1;\nEND_PROGRAM\n"
)

// recordedPlane is a project of two routines whose Plan answers plan-1,
// plan-2, …, and what was planned and sent of it.
type recordedPlane struct {
	mu       sync.Mutex
	files    []Routine
	planned  []string
	sent     []string
	planErr  error
	sendErr  error
	answer   func(*EditPlan)
	sendHook func(context.Context)
	askers   []string // who planned and who sent
}

func (r *recordedPlane) plane() *ProgramPlane {
	r.files = []Routine{
		{Name: "Line/Fill", POU: "Line_Fill", File: "Line_Fill.st", Language: "st", Source: stFill},
		{Name: "Line/Drain", POU: "Line_Drain", File: "Line_Drain.st", Language: "st", Source: stDrain},
	}
	return &ProgramPlane{Controller: "Plant", Recorded: &RecordedPlane{
		Routines: func() ([]Routine, error) { return append([]Routine{}, r.files...), nil },
		Plan: func(ctx context.Context, routine string, progress func(string)) (*EditPlan, error) {
			r.askers = append(r.askers, "plan "+RequesterOf(ctx).Caller)
			r.planned = append(r.planned, routine)
			if r.planErr != nil {
				return nil, r.planErr
			}
			progress("uploading")
			token := fmt.Sprintf("plan-%d", len(r.planned))
			ep := &EditPlan{Token: token, Lines: []string{"routines to replace:", "  " + routine}}
			ep.Send = func(ctx context.Context, progress func(string)) (*deploy.Report, error) {
				r.mu.Lock()
				r.sent = append(r.sent, token)
				r.askers = append(r.askers, "send "+RequesterOf(ctx).Caller)
				r.mu.Unlock()
				if r.sendHook != nil {
					r.sendHook(ctx)
				}
				if r.sendErr != nil {
					return &deploy.Report{ModeAfter: "Run"}, r.sendErr
				}
				return &deploy.Report{Applied: deploy.Online, Verified: true, ModeAfter: "Run", Warnings: []string{"a comment is lost"}}, nil
			}
			if r.answer != nil {
				r.answer(ep)
			}
			return ep, nil
		},
	}}
}

func lastOf(lines []map[string]any) map[string]any {
	if len(lines) == 0 {
		return nil
	}
	return lines[len(lines)-1]
}

// tokenOf plans src and returns the token.
func tokenOf(t *testing.T, url, src string) string {
	t.Helper()
	code, lines := postDeploy(t, url, map[string]any{"mode": "online-plan", "source": src})
	plan, _ := lastOf(lines)["plan"].(map[string]any)
	token, _ := plan["token"].(string)
	if code != 200 || token == "" {
		t.Fatalf("plan: %d %v", code, lines)
	}
	return token
}

// refusedPlan says a push was answered 409, asking for a new plan.
func refusedPlan(t *testing.T, what, url, src, token, says string) {
	t.Helper()
	code, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": src, "plan": token})
	m := lastOf(lines)
	if msg, _ := m["error"].(string); code != 409 || m["planAgain"] != true || !strings.Contains(msg, says) {
		t.Errorf("%s: %d %v, want a 409 saying %q", what, code, lines, says)
	}
}

func TestRecordedRoutineOfAPush(t *testing.T) {
	r := &recordedPlane{}
	url := startPlaneWith(t, r.plane())
	fill2 := strings.Replace(stFill, "1", "2", 1)
	for _, c := range []struct {
		name    string
		body    map[string]any
		files   func()
		code    int
		routine string // planned, "" for none
		says    string
	}{
		{name: "by its PROGRAM name", body: map[string]any{"source": stDrain}, code: 200, routine: "Line/Drain"},
		{name: "in any case", body: map[string]any{"source": strings.Replace(stDrain, "Line_Drain", "LINE_DRAIN", 1)}, files: func() { r.files[1].Source = strings.Replace(stDrain, "Line_Drain", "LINE_DRAIN", 1) }, code: 200, routine: "Line/Drain"},
		{name: "no such PROGRAM", body: map[string]any{"source": "PROGRAM Other\nEND_PROGRAM\n"}, code: 409, says: "records no routine whose file says PROGRAM Other"},
		{name: "named outright", body: map[string]any{"source": stDrain, "routine": "line/drain"}, code: 200, routine: "Line/Drain"},
		{name: "another named than its text is", body: map[string]any{"source": stDrain, "routine": "Line/Fill"}, code: 409, says: "save it first"},
		{name: "no such routine", body: map[string]any{"source": stDrain, "routine": "Line/Nope"}, code: 409, says: "no routine Line/Nope"},
		{name: "one PROGRAM name in two files", body: map[string]any{"source": stFill}, files: func() { r.files[1].POU = "line_fill" }, code: 409, says: "in the files of 2 routines (Line/Fill, Line/Drain)"},
		{name: "not saved", body: map[string]any{"source": fill2}, code: 409, says: "Line_Fill.st on disk is not the text you push"},
		{name: "saved with a mark and other line ends", body: map[string]any{"source": stFill}, files: func() { r.files[0].Source = "\ufeff" + strings.ReplaceAll(stFill, "\n", "\r\n") }, code: 200, routine: "Line/Fill"},
		{name: "pushed with other line ends", body: map[string]any{"source": strings.ReplaceAll(stFill, "\n", "\r\n")}, code: 200, routine: "Line/Fill"},
	} {
		r.plane() // the files as they were
		if c.files != nil {
			c.files()
		}
		r.planned = nil
		c.body["mode"] = "online-plan"
		code, lines := postDeploy(t, url, c.body)
		msg, _ := lastOf(lines)["error"].(string)
		if code != c.code || strings.Join(r.planned, " ") != c.routine || !strings.Contains(msg, c.says) {
			t.Errorf("%s: %d %v, planned %v", c.name, code, lines, r.planned)
		}
		if (lastOf(lines)["saveFirst"] == true) != strings.Contains(msg, "save it first") {
			t.Errorf("%s: saveFirst in %v", c.name, lastOf(lines))
		}
	}
}

func TestRecordedSendsOnlyTheHeldPlan(t *testing.T) {
	r := &recordedPlane{}
	url := startPlaneWith(t, r.plane())
	refusedPlan(t, "a plan nobody made", url, stFill, "plan-9", "not the one the server holds")

	a := tokenOf(t, url, stFill)
	b := tokenOf(t, url, stDrain)
	refusedPlan(t, "a plan another took the place of", url, stFill, a, "another plan was made since")
	refusedPlan(t, "the text of another routine", url, stFill, b, "not the one the plan was made for")
	refusedPlan(t, "a plan once refused", url, stDrain, b, "sent already")

	// A plan that ends in an error, or has nothing to send, replaces it too.
	for name, set := range map[string]func(){
		"a failed plan":   func() { r.planErr = errors.New("no route") },
		"a refused plan":  func() { r.answer = func(e *EditPlan) { e.Refused = "it needs a download" } },
		"nothing to send": func() { r.answer = func(e *EditPlan) { e.Same = true } },
	} {
		token := tokenOf(t, url, stFill)
		set()
		_, lines := postDeploy(t, url, map[string]any{"mode": "online-plan", "source": stFill})
		if plan, _ := lastOf(lines)["plan"].(map[string]any); plan["token"] != nil {
			t.Errorf("%s has a token: %v", name, lines)
		}
		r.planErr, r.answer = nil, nil
		refusedPlan(t, name, url, stFill, token, "not the one the server holds")
		refusedPlan(t, name+", its own token", url, stFill, fmt.Sprintf("plan-%d", len(r.planned)-1), "not the one the server holds")
	}
	if len(r.sent) != 0 {
		t.Fatalf("sent: %v", r.sent)
	}

	old := editPlanFor
	defer func() { editPlanFor = old }()
	token := tokenOf(t, url, stFill)
	editPlanFor = 0
	refusedPlan(t, "an old plan", url, stFill, token, "minutes old")
	editPlanFor = old

	token = tokenOf(t, url, stFill)
	code, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": stFill, "plan": token})
	m := lastOf(lines)
	if code != 200 || m["event"] != "done" || m["verified"] != true || m["routine"] != "Line/Fill" || fmt.Sprint(m["warnings"]) != "[a comment is lost]" {
		t.Fatalf("the held plan: %d %v", code, lines)
	}
	refusedPlan(t, "a plan sent before", url, stFill, token, "sent already")
	if n := len(r.askers); strings.Join(r.askers[n-2:], ", ") != "plan anonymous, send anonymous" {
		t.Errorf("asked by: %v", r.askers)
	}
	if len(r.sent) != 1 || !strings.HasPrefix(token, r.sent[0]+"-") {
		t.Errorf("sent %v, want %s once", r.sent, token)
	}
}

// What GET says of the routines: what runs now as far as the plane sent it,
// and how each one's last edit ended.
func TestRecordedProgramInfo(t *testing.T) {
	r := &recordedPlane{}
	url := startPlaneWith(t, r.plane())
	get := func(pou string) map[string]any {
		t.Helper()
		return getProgram(t, url+"/api/program?pou="+pou+"&x=") // the path it adds is x's
	}
	info := getProgram(t, url)
	if info["routine"] != "Line/Fill" || info["planEdits"] != true || info["canDownload"] != false || info["canPlan"] != false || info["target"] != "logix" || len(info["programs"].([]any)) != 2 {
		t.Errorf("info = %v", info)
	}
	if d := get("line_drain"); d["routine"] != "Line/Drain" || d["source"] != stDrain || d["file"] != "Line_Drain.st" || d["lastEdit"] != nil {
		t.Errorf("?pou=line_drain: %v", d)
	}
	drain2 := strings.Replace(stDrain, "1", "2", 1)
	push := func() (string, map[string]any) {
		t.Helper()
		token := tokenOf(t, url, drain2)
		_, lines := postDeploy(t, url, map[string]any{"mode": "online", "source": drain2, "plan": token})
		return token, lastOf(lines)
	}
	r.files[1].Source = drain2
	for _, c := range []struct {
		err          error
		result, text string
		status       any
		source       string
		again        any
	}{
		{errors.New("no route"), "failed", "no route", float64(502), stDrain, nil},
		{&deploy.ControllerChangedError{Online: true}, "failed", "change counters moved", float64(409), stDrain, true},
		{&deploy.PlanAgainError{Why: "the file changed", Err: &deploy.NeedsDownloadError{Diffs: []string{"tag X"}}}, "failed", "Plan the edit again", float64(409), stDrain, true},
		{&deploy.OutcomeUnknownError{Step: "verify", Err: errors.New("no answer")}, "unknown", "OUTCOME UNKNOWN", float64(502), stDrain, nil},
		{nil, "ok", "", nil, drain2, nil},
	} {
		r.sendErr = c.err
		token, end := push()
		if end["planAgain"] != c.again {
			t.Errorf("%v: answered %v", c.err, end)
		}
		d := get("Line_Drain")
		le, _ := d["lastEdit"].(map[string]any)
		msg, _ := le["error"].(string)
		if le["result"] != c.result || le["plan"] != token || le["routine"] != "Line/Drain" || le["status"] != c.status || !strings.Contains(msg, c.text) || strings.Contains(msg, "Download Project") || d["source"] != c.source {
			t.Errorf("%v: %v", c.err, d)
		}
	}
	if f := getProgram(t, url); f["lastEdit"] != nil || f["source"] != stFill {
		t.Errorf("the other routine: %v", f)
	}
}

// One at a time, and the other ways in are shut.
func TestRecordedOneAtATime(t *testing.T) {
	r := &recordedPlane{}
	in, out := make(chan struct{}), make(chan struct{})
	r.sendHook = func(context.Context) { close(in); <-out }
	url := startPlaneWith(t, r.plane())
	token := tokenOf(t, url, stFill)
	done := make(chan struct{})
	go func() {
		defer close(done)
		postDeploy(t, url, map[string]any{"mode": "online", "source": stFill, "plan": token})
	}()
	<-in
	for _, body := range []map[string]any{{"mode": "online-plan", "source": stDrain}, {"mode": "online", "source": stFill, "plan": token}} {
		if code, lines := postDeploy(t, url, body); code != 409 || !strings.Contains(fmt.Sprint(lines), "already in progress") {
			t.Errorf("%v while one runs: %d %v", body, code, lines)
		}
	}
	if info := getProgram(t, url); info["error"] != "a deploy is in progress" {
		t.Errorf("info = %v", info)
	}
	close(out)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the push never ended")
	}
	if len(r.planned) != 1 || len(r.sent) != 1 {
		t.Errorf("planned %v, sent %v", r.planned, r.sent)
	}

	for _, body := range []map[string]any{
		{"mode": "plan", "source": stFill}, {"mode": "download", "source": stFill, "confirm": "Plant", "plan": "x"},
	} {
		if code, lines := postDeploy(t, url, body); code != 501 {
			t.Errorf("%v: %d %v", body, code, lines)
		}
	}
	if code, lines := postDeploy(t, url, map[string]any{"mode": "go", "source": stFill}); code != 400 {
		t.Errorf("another mode: %d %v", code, lines)
	}
	req, _ := http.NewRequest(http.MethodPut, url+"/api/program", strings.NewReader(`{"source":"PROGRAM Line_Fill END_PROGRAM"}`))
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 409 {
		t.Errorf("PUT: %v %v", res, err)
	}
	if res, err := http.Post(url+"/api/logix/run", "application/json", strings.NewReader("{}")); err != nil || res.StatusCode != 501 {
		t.Errorf("run: %v %v", res, err)
	}
}

// One plan made again has the same token of its own and is another push:
// how the first ended never answers for the second.
func TestRecordedPushesOfOnePlanAreTwo(t *testing.T) {
	r := &recordedPlane{answer: func(ep *EditPlan) { ep.Token = "same" }, sendErr: errors.New("line 3 does not verify")}
	url := startPlaneWith(t, r.plane())
	first := tokenOf(t, url, stFill)
	postDeploy(t, url, map[string]any{"mode": "online", "source": stFill, "plan": first})
	second := tokenOf(t, url, stFill)
	le, _ := getProgram(t, url)["lastEdit"].(map[string]any)
	if first == second || le["plan"] != first || le["result"] != "failed" {
		t.Errorf("pushes %s and %s, last edit %v", first, second, le)
	}
}
