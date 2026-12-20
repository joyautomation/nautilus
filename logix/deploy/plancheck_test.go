package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/logixd"
)

// planAgent is the part of the fake agent that stands for
// tools/logixd/PlanCheck.cs: it hashes what it writes and opens, and
// compares what a mode change and a download carry. Every test of a deploy
// runs against it, so a deploy that expects something that is not so fails.
type planAgent struct {
	// old makes it an agent older than the check: no hashes, no comparing.
	old bool
	// noHash makes it one that could not read back what it wrote.
	noHash bool
	// open is the open sessions, the last opened last. They all have one
	// id here, and a deploy closes the one it opened last first.
	open []openProject
	// is, when set, changes what it finds right before the named call
	// ("mode", "download"): the swap a test makes.
	is func(call string, now *found)
	// opening, when set, sees each project right before it is opened.
	opening func(project string)
	// seen is each call's expectation, by name; answer is the last check.
	seen   map[string]map[string]any
	answer *logixd.PlanChecked
}

// openProject is one session's file, changes and comm path.
type openProject struct {
	sha, commPath string
	changes       int
}

// found is what the agent finds when it looks.
type found struct {
	sha, commPath, product, controller, state string
	changes                                   int
	serial                                    uint32
	silent                                    bool // no identity, name or state
}

var controllerName = regexp.MustCompile(`<Controller [^>]*\bName="([^"]+)"`)

// hashed adds the sha256 a newer agent answers a write or an open with.
func (f *fakeAgent) hashed(r *http.Request, body map[string]any, data any) {
	m, is := data.(map[string]any)
	if !is || f.plan.old {
		return
	}
	switch {
	case f.plan.noHash && r.URL.Path != "/v1/sessions":
	case r.URL.Path == "/v1/convert":
		m["sha256"] = hashOf(f.files[body["output"].(string)])
	case strings.HasSuffix(r.URL.Path, "/save"):
		m["sha256"] = hashOf(f.files[f.project])
	case r.URL.Path == "/v1/sessions" && r.Method == http.MethodPost:
		m["sha256"] = f.plan.open[len(f.plan.open)-1].sha
	}
}

// planned compares a mode change's or a download's expectation and answers
// a difference: true when it did.
func (f *fakeAgent) planned(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
	call := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	var at openProject
	if n := len(f.plan.open); n > 0 {
		at = f.plan.open[n-1]
	}
	switch {
	case r.URL.Path == "/v1/sessions" && r.Method == http.MethodPost:
		project, _ := body["project"].(string)
		if f.plan.opening != nil {
			f.mu.Unlock()
			f.plan.opening(project)
			f.mu.Lock()
		}
		f.plan.open = append(f.plan.open, openProject{sha: hashOf(f.files[project])})
	case !strings.HasPrefix(r.URL.Path, "/v1/sessions/") || len(f.plan.open) == 0:
	case r.Method == http.MethodDelete:
		f.plan.open = f.plan.open[:len(f.plan.open)-1]
	case call == "save" && string(f.files[f.project]) != "UPLOADED":
		// The file is another one after it, as the SDK's is after a build.
		f.files[f.project] = append(slices.Clone(f.files[f.project]), '\n')
	case call == "comm-path":
		f.plan.open[len(f.plan.open)-1].commPath, _ = body["path"].(string)
	case strings.Contains(call, "import"):
		f.plan.open[len(f.plan.open)-1].changes++
	}
	if r.Method != http.MethodPost || call != "mode" && call != "download" {
		return false
	}
	if f.plan.seen == nil {
		f.plan.seen = map[string]map[string]any{}
	}
	f.plan.seen[call], f.plan.answer = nil, nil
	raw, sent := body["expect"]
	if !sent {
		return false
	}
	e := raw.(map[string]any)
	f.plan.seen[call] = e
	if f.plan.old {
		return false
	}
	now := found{sha: at.sha, commPath: at.commPath, changes: at.changes, state: "stopped"}
	if inRun(f.mode) {
		now.state = "run"
	}
	if m := controllerName.FindSubmatch(f.running); m != nil {
		now.controller = string(m[1])
	}
	id := f.identity
	if strings.Count(at.commPath, `\`) > 1 {
		id = f.route.id // the controller at the end, not its bridge
	}
	if id != nil {
		now.serial, now.product = id.Serial, id.ProductName
	}
	if f.plan.is != nil {
		f.mu.Unlock()
		f.plan.is(call, &now)
		f.mu.Lock()
	}
	got := &logixd.PlanChecked{}
	var differs []string
	compare := func(what, key string, is any, answers bool) {
		was, planned := e[key]
		switch {
		case !planned:
			got.NotChecked = append(got.NotChecked, logixd.NotChecked{What: what, Why: "the plan does not have it"})
		case !answers:
			got.NotChecked = append(got.NotChecked, logixd.NotChecked{What: what, Why: "no answer"})
		case was != is:
			differs = append(differs, what)
		default:
			got.Checked = append(got.Checked, what)
		}
	}
	compare("file", "sha256", now.sha, true)
	compare(logixd.FactChanges, "changes", float64(now.changes), true)
	compare("comm path", "commPath", now.commPath, true)
	compare("serial", "serial", float64(now.serial), !now.silent)
	compare("product", "product", now.product, !now.silent)
	compare("project name", "controller", now.controller, !now.silent)
	compare("run state", "state", now.state, !now.silent)
	if len(differs) > 0 {
		w.WriteHeader(http.StatusConflict)
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": map[string]any{
			"kind": "plan_mismatch", "message": "differs: " + strings.Join(differs, ", "), "fatal": false, "differs": differs}})
		return true
	}
	f.plan.answer = got
	return false
}

// downloads are every way naut downloads a project, each planned and
// confirmed, the controller in Run.
var downloads = []struct {
	name string
	run  func(*testing.T) (*fakeAgent, Options, func(Options) (*Report, error))
}{
	{"a ladder program", func(t *testing.T) (*fakeAgent, Options, func(Options) (*Report, error)) {
		f, c := newFakeAgent(t, running(t))
		return f, f.checked(Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"}),
			func(o Options) (*Report, error) { return Run(context.Background(), keepSource(t), o) }
	}},
	{"with the built file kept", func(t *testing.T) (*fakeAgent, Options, func(Options) (*Report, error)) {
		f, c := newFakeAgent(t, running(t))
		return f, f.checked(Options{Client: c, Target: keepTarget(t), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine", Keep: func(string, []byte) {}}),
			func(o Options) (*Report, error) { return Run(context.Background(), keepSource(t), o) }
	}},
	{"built in two steps", func(t *testing.T) (*fakeAgent, Options, func(Options) (*Report, error)) {
		dir := filepath.Join("..", "writer", "testdata", "conformance", "aoi")
		motor, _ := os.ReadFile(filepath.Join(dir, "lib", "motor.ld"))
		src, _ := os.ReadFile(filepath.Join(dir, "Main.ld"))
		tgt := target()
		tgt.Libs = []string{string(motor)}
		f, c := newFakeAgent(t, controllerOf(t, demoSource(t)))
		return f, f.checked(Options{Client: c, Target: tgt, Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "DemoLine"}),
			func(o Options) (*Report, error) { return Run(context.Background(), string(src), o) }
	}},
	{"an FBD program", func(t *testing.T) (*fakeAgent, Options, func(Options) (*Report, error)) {
		f, c := newFakeAgent(t, fbdLive(t, fbdSrc))
		f.fbdOverwrite = true
		return f, f.checked(Options{Client: c, Target: fbdTarget(), Mode: Download, ByFlags: Typed, ProgramMode: true, Confirm: "Plant"}),
			func(o Options) (*Report, error) { return Run(context.Background(), fbdPT2to5, o) }
	}},
	{"a recorded project", func(t *testing.T) (*fakeAgent, Options, func(Options) (*Report, error)) {
		f, o, e := projectDownloadOf(t)
		return f, o, func(o Options) (*Report, error) { return RunProjectDownload(context.Background(), o, e) }
	}},
}

const runIt = "naut logix mode --yes run ./skid"

// Every download says what it was planned on, twice: at the switch to
// Program mode, with the controller in Run, and at the download, with the
// controller as naut left it. All of it agrees, and the log says so.
func TestDownloadSendsWhatItWasPlannedOn(t *testing.T) {
	for _, tc := range downloads {
		t.Run(tc.name, func(t *testing.T) {
			f, o, run := tc.run(t)
			var lines []string
			o.Log = func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
			rep, err := run(o)
			if err != nil || rep.Applied != Download {
				t.Fatalf("%v\n%s", err, strings.Join(lines, "\n"))
			}
			if e := f.plan.seen["mode"]; e == nil || e["state"] != "run" || e["serial"] != float64(0xC0FFEE) || e["commPath"] != o.Target.CommPath {
				t.Errorf("the switch to Program mode expected %v", e)
			}
			e := f.plan.seen["download"]
			if e["state"] != "stopped" || e["changes"] != float64(0) || e["vendor"] != float64(1) || e["sha256"] == "" {
				t.Errorf("the download expected %v", e)
			}
			if a := f.plan.answer; a == nil || len(a.Checked) != 7 || len(a.NotChecked) != 0 {
				t.Errorf("compared %+v", a)
			}
			if all := strings.Join(lines, "\n"); !strings.Contains(all, "logixd checked right before the download: file, changes to the open project, comm path, serial, product, project name, run state") {
				t.Errorf("the log does not say what was compared:\n%s", all)
			}
			if rep.Plan.NotRechecked != "" {
				t.Errorf("the plan: not checked, %s", rep.Plan.NotRechecked)
			}
		})
	}
}

// A controller swapped between the plan and the switch to Program mode is
// refused there: it still runs.
func TestDownloadRefusedBeforeTheStop(t *testing.T) {
	for _, tc := range downloads {
		t.Run(tc.name, func(t *testing.T) {
			f, o, run := tc.run(t)
			o.RunCommand = runIt
			f.plan.is = func(call string, now *found) { now.serial++ }
			_, err := run(o)
			var pm *PlanMismatchError
			if !errors.As(err, &pm) || pm.Stopped || pm.Why != "differs: serial" || !strings.Contains(err.Error(), "the controller not changed") || strings.Contains(err.Error(), runIt) {
				t.Fatalf("err = %v", err)
			}
			if len(f.modeSets) != 0 || called(f, "/download") != 0 || f.mode != "Run" {
				t.Errorf("modes set %v, %d download(s), mode %s", f.modeSets, called(f, "/download"), f.mode)
			}
		})
	}
}

// One swapped, started or changed between naut's stop and the download is
// refused there, and the refusal says what is known: that the controller is
// stopped, with the command that puts it back in Run, only where it is still
// the plan's and nothing says it runs. naut does not start it.
func TestDownloadRefusedAfterTheStop(t *testing.T) {
	const modeIt = "naut logix mode ./skid"
	stopped := []string{"(serial 16#00C0_FFEE) IS STOPPED, with its old program", "does not start it again by itself", "\n  " + runIt + "\n", "target.logix.writes: allowed"}
	runs := []string{"it read back Program", "(serial 16#00C0_FFEE) answered that it runs", "Read its mode before anything else:\n  " + modeIt}
	another := []string{"what answers there now may be another one than the plan's", "(serial 16#00C0_FFEE)", "Look at both before you run anything"}
	swaps := []struct {
		what string
		is   func(*found)
		says []string
	}{
		{"file", func(n *found) { n.sha = hashOf([]byte("another")) }, stopped},
		{"changes to the open project", func(n *found) { n.changes++ }, stopped},
		{"comm path", func(n *found) { n.commPath += `\Backplane\1` }, another},
		{"serial", func(n *found) { n.serial++ }, another},
		{"product", func(n *found) { n.product = "1756-L81E" }, another},
		{"project name", func(n *found) { n.controller = "Other" }, another},
		{"run state", func(n *found) { n.state = "run" }, runs},
		{"file, run state", func(n *found) { n.sha, n.state = "x", "run" }, runs},
		{"serial, run state", func(n *found) { n.serial++; n.state = "run" }, another},
	}
	for _, tc := range downloads {
		for _, sw := range swaps {
			t.Run(tc.name+", "+sw.what, func(t *testing.T) {
				f, o, run := tc.run(t)
				o.RunCommand, o.ModeCommand, o.RunAfter = runIt, modeIt, true
				if tc.name == "a recorded project" {
					o.RunAfter = false // not in the plan it confirms
				}
				f.plan.is = func(call string, now *found) {
					if call == "download" {
						sw.is(now)
					}
				}
				before := string(f.running)
				rep, err := run(o)
				var pm *PlanMismatchError
				if !errors.As(err, &pm) || !pm.Stopped || errors.As(err, new(*OutcomeUnknownError)) {
					t.Fatalf("err = %v", err)
				}
				for _, want := range append([]string{"differs: " + sw.what + ".", "Nothing was downloaded"}, sw.says...) {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal does not say %q:\n%v", want, err)
					}
				}
				left := "Program"
				if &sw.says[0] != &stopped[0] {
					left = ""
					if strings.Contains(err.Error(), "IS STOPPED") || strings.Contains(err.Error(), runIt) || strings.Contains(err.Error(), "--yes") {
						t.Errorf("says it is stopped, or how to start it:\n%v", err)
					}
				}
				if pm.StillStopped() != (left != "") || rep.ModeBefore != "Run" || rep.ModeAfter != left {
					t.Errorf("still stopped %v, reported %s then %q, want %q", pm.StillStopped(), rep.ModeBefore, rep.ModeAfter, left)
				}
				if fmt.Sprint(f.modeSets) != "[Program]" || f.mode != "Program" || string(f.running) != before || rep.Applied == Download {
					t.Errorf("modes set %v, mode %s, applied %v", f.modeSets, f.mode, rep.Applied)
				}
			})
		}
	}
}

// An agent that does not name what differs, or names something this naut does
// not know: nothing is said of the controller but its path.
func TestRefusalAfterTheStopWithoutNames(t *testing.T) {
	for _, differs := range [][]string{nil, {"firmware"}, {logixd.FactFile, "firmware"}} {
		e := &PlanMismatchError{Why: "the reason in words", Stopped: true, Differs: differs, Controller: "Line", CommPath: `AB_ETH-1\192.0.2.1`, Mode: "Program", RunCommand: runIt}
		for _, want := range []string{"the reason in words. Nothing was downloaded", `answered at AB_ETH-1\192.0.2.1 then`, "Look at both"} {
			if !strings.Contains(e.Error(), want) {
				t.Errorf("%v: does not say %q:\n%v", differs, want, e)
			}
		}
		if e.StillStopped() || strings.Contains(e.Error(), "IS STOPPED") || strings.Contains(e.Error(), runIt) {
			t.Errorf("%v: says too much:\n%v", differs, e)
		}
	}
	// In any order, a controller that says it runs is not told as stopped.
	if e := (&PlanMismatchError{Stopped: true, Differs: []string{logixd.FactRunState, logixd.FactFile}}); e.StillStopped() {
		t.Errorf("told as stopped: %v", e)
	}
}

// What was not compared at the stop is said there, before the stop's own
// line, and on the result: the download's check says nothing of it.
func TestWhatWasNotCheckedAtTheStopIsSaid(t *testing.T) {
	f, o, run := downloads[0].run(t)
	f.plan.is = func(call string, now *found) { now.silent = call == "mode" }
	var lines []string
	o.Log = func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
	if _, err := run(o); err != nil {
		t.Fatal(err)
	}
	const not = "serial (no answer), product (no answer), project name (no answer), run state (no answer)"
	at := slices.Index(lines, "NOT CHECKED by logixd before the controller was stopped: "+not)
	stop := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(l, "is in Program mode for the download") })
	if at < 0 || stop != at+1 {
		t.Errorf("line %d, the stop's is %d:\n%s", at, stop, strings.Join(lines, "\n"))
	}
	if !slices.Contains(lines, "logixd checked right before the download: file, changes to the open project, comm path, serial, product, project name, run state. NOT CHECKED before the controller was stopped: "+not) {
		t.Errorf("the result does not say it:\n%s", strings.Join(lines, "\n"))
	}
}

// A controller that is stopped already is no difference, and there is no
// stop to make or to speak of.
func TestDownloadToAStoppedController(t *testing.T) {
	for _, mode := range []string{"Program", "Test"} {
		f, o, run := downloads[0].run(t)
		f.mode, o.RunCommand = mode, runIt
		if _, err := run(o); err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if e := f.plan.seen["download"]; e["state"] != "stopped" || len(f.modeSets) != 0 {
			t.Errorf("%s: expected %v, modes set %v", mode, e, f.modeSets)
		}
		f, o, run = downloads[0].run(t)
		f.mode, o.RunCommand = mode, runIt
		f.plan.is = func(call string, now *found) { now.serial++ }
		_, err := run(o)
		if pm := new(*PlanMismatchError); !errors.As(err, pm) || (*pm).Stopped || strings.Contains(err.Error(), "STOPPED") {
			t.Errorf("%s: err = %v", mode, err)
		}
	}
}

// The file naut last wrote is the one it opens for the download: one swapped
// in the work directory meanwhile is refused before the controller stops.
func TestDownloadRefusesAFileSwappedBeforeItIsOpened(t *testing.T) {
	for _, tc := range downloads {
		t.Run(tc.name, func(t *testing.T) {
			f, o, run := tc.run(t)
			opened := map[string]int{}
			f.plan.opening = func(project string) {
				// Built in one session, downloaded in the next.
				if opened[project]++; opened[project] == 2 && !strings.HasSuffix(project, "before.ACD") {
					f.files[project] = []byte("SWAPPED")
				}
			}
			_, err := run(o)
			pm := new(*PlanMismatchError)
			if !errors.As(err, pm) || (*pm).Stopped || !strings.Contains(err.Error(), "is not the one written there for this download") {
				t.Fatalf("err = %v", err)
			}
			if len(writes(f)) != 0 {
				t.Errorf("changed the controller: %v", writes(f))
			}
		})
	}
}

// An agent older than the check takes the download as before. The plan says
// it is not checked, and so does the log: never "checked".
func TestDownloadThroughAnOlderAgent(t *testing.T) {
	for _, tc := range downloads {
		t.Run(tc.name, func(t *testing.T) {
			f, o, run := tc.run(t)
			f.plan.old = true
			var lines []string
			o.Log = func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
			rep, err := run(o)
			if err != nil || rep.Applied != Download {
				t.Fatal(err)
			}
			if plan := strings.Join(rep.Plan.Lines(), "\n"); strings.Count(plan, "NOT CHECKED by this logixd right before the download") != 1 || !strings.Contains(plan, "older than this check; update it") {
				t.Errorf("the plan:\n%s", plan)
			}
			if all := strings.Join(lines, "\n"); !strings.Contains(all, "\nNOT CHECKED by this logixd right before the download") || strings.Contains(all, "logixd checked") {
				t.Errorf("the log:\n%s", all)
			}
			for _, w := range rep.Warnings {
				if strings.Contains(w, "CHECKED") {
					t.Errorf("a warning nobody can silence: %s", w)
				}
			}
		})
	}
}

// What the controller does not answer is named, and refuses nothing.
func TestDownloadToAControllerThatDoesNotAnswer(t *testing.T) {
	f, o, run := downloads[0].run(t)
	f.plan.is = func(call string, now *found) { now.silent = true }
	var lines []string
	o.Log = func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
	if _, err := run(o); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(lines, "\n"); !strings.Contains(all, "file, changes to the open project, comm path. NOT CHECKED: serial (no answer), product (no answer), project name (no answer), run state (no answer)") {
		t.Errorf("the log:\n%s", all)
	}
}

// A file whose hash the agent could not give is not checked: what it opened
// is never taken for what was written.
func TestDownloadOfAFileWithoutAHash(t *testing.T) {
	f, o, run := downloads[0].run(t)
	f.plan.noHash = true
	if _, err := run(o); err != nil {
		t.Fatal(err)
	}
	if a := f.plan.answer; a == nil || len(a.NotChecked) != 1 || a.NotChecked[0].What != "file" {
		t.Errorf("compared %+v", a)
	}
}

// What the plan could not read is not sent, so nothing false is compared.
func TestExpectLeavesOutWhatThePlanDoesNotHave(t *testing.T) {
	p := &DownloadPlan{CommPath: "x", Controller: "C", Empty: true}
	if e := p.expect("Run"); e.Controller != "" || e.State != "" || e.Serial != nil || e.Vendor != nil || e.CommPath != "x" {
		t.Errorf("an empty controller: %+v", e)
	}
	p.who = &logixd.Identity{Serial: 7, Vendor: 1, ProductName: "PLC \xe9"}
	if e := p.expect("Run"); e.Product != "" || *e.Serial != 7 {
		t.Errorf("a product name JSON does not carry as it is: %+v", e)
	}
	p.who, p.Empty = nil, false
	if e := p.expect(""); e.State != "" || e.Controller != "C" {
		t.Errorf("an unread mode: %+v", e)
	}
	for mode, want := range map[string]string{"Run": "run", "Remote Run": "run", "Remote Program": "stopped", "Program": "stopped", "Test": "stopped"} {
		if e := p.expect(mode); e.State != want {
			t.Errorf("%s: state %q, want %q", mode, e.State, want)
		}
	}
}

// naut logix download: the file's own hash, and one call that stops and
// downloads, so a refusal leaves the controller as it was.
func TestACDPlanSendsWhatItWasMadeOn(t *testing.T) {
	file := acdFile(t)
	for _, tc := range []struct {
		name string
		is   func(*found)
		why  string
	}{
		{"as planned", nil, ""},
		{"another controller", func(n *found) { n.serial++ }, "differs: serial"},
		{"stopped meanwhile", func(n *found) { n.state = "stopped" }, "differs: run state"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, o := acdAgent(t, acdUp)
			p, err := PlanACD(context.Background(), o, ACDDownload{File: "backup.ACD", Raw: []byte(file), DiscardEdits: true})
			if err != nil {
				t.Fatal(err)
			}
			s, err := p.Open(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.SetCommPath(context.Background(), o.Target.CommPath); err != nil {
				t.Fatal(err)
			}
			if tc.is != nil {
				f.plan.is = func(_ string, now *found) { tc.is(now) }
			}
			checked, _, err := p.Send(context.Background(), s, "Run")
			if e := f.plan.seen["download"]; e["sha256"] != hashOf([]byte(file)) || e["state"] != "run" || e["controller"] != "C" {
				t.Errorf("expected %v", e)
			}
			if tc.why == "" {
				if err != nil || !strings.HasPrefix(checked, "logixd checked right before the download: file, ") {
					t.Errorf("%q, %v", checked, err)
				}
				return
			}
			pm := new(*PlanMismatchError)
			if !errors.As(err, pm) || (*pm).Stopped || (*pm).Why != tc.why || !strings.Contains(err.Error(), "the controller not changed") {
				t.Errorf("err = %v", err)
			}
		})
	}
	f, o := acdAgent(t, acdUp)
	p, err := PlanACD(context.Background(), o, ACDDownload{File: "backup.ACD", Raw: []byte(file), DiscardEdits: true})
	if err != nil {
		t.Fatal(err)
	}
	f.files[p.Staged] = []byte("another project")
	if _, err := p.Open(context.Background()); !errors.As(err, new(*PlanMismatchError)) {
		t.Errorf("a staged file swapped: %v", err)
	}
	f.plan.old = true
	if p, err = PlanACD(context.Background(), o, ACDDownload{File: "backup.ACD", Raw: []byte(file), DiscardEdits: true}); err != nil || !strings.Contains(strings.Join(p.Lines(), "\n"), "NOT CHECKED by this logixd right before the download") {
		t.Errorf("an older agent's plan does not say so: %v", err)
	}
}
