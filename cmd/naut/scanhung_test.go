package main

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	goruntime "runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

// The alarm comes at a third of WatchdogSec, at most 10 s in, and so
// before the earliest moment systemd can kill the controller: half of
// WatchdogSec after a hang that takes a second to be seen.
func TestScanHungAfter(t *testing.T) {
	for w, want := range map[time.Duration]time.Duration{
		0: 10 * time.Second, 9 * time.Second: 3 * time.Second, 30 * time.Second: 10 * time.Second, time.Hour: 10 * time.Second,
	} {
		if got := scanHungAfter(w); got != want {
			t.Errorf("WatchdogSec %v: after %v, want %v", w, got, want)
		}
	}
	for w := minWatchdog; w <= time.Minute; w += time.Second {
		if after, kill := scanHungAfter(w), time.Second+w/2; kill-after < 2*time.Second {
			t.Errorf("WatchdogSec %v: raised %v into the hang, killed from %v: under 2 s for the page", w, after, kill)
		}
	}
}

func TestScanHungText(t *testing.T) {
	main, side := runtime.StuckScan{Task: "main"}, runtime.StuckScan{Task: "side", Late: true}
	for _, c := range []struct {
		stuck []runtime.StuckScan
		want  string
		main  bool
	}{
		{nil, "", false},
		{[]runtime.StuckScan{{Task: "main", First: "side"}}, "Controller hung: the first scan of task side does not end, and the start waits for it. Inputs are not read, outputs are not written, and the project's alarms are not evaluated until it does. Restart the controller", true},
		{[]runtime.StuckScan{side}, "Controller hung: task side does not start its scans. Its logic is not running, and what it writes keeps its last values. Restart the controller", false},
		{[]runtime.StuckScan{main, side}, "Controller hung: a scan of task main does not end, task side does not start its scans. Inputs are not read, outputs are not written, and the project's alarms are not evaluated until it does. Restart the controller", true},
	} {
		if got, m := scanHungText(c.stuck); got != c.want || m != c.main {
			t.Errorf("got  %q, %v\nwant %q, %v", got, m, c.want, c.main)
		}
	}
	redundant := &project.Project{Runtime: runtime.Options{Coordinator: leader.NewLocal("p", time.Second)}}
	if s := newScanHung(redundant, nil, time.Second); s != nil || s.alarms() != nil {
		t.Error("a redundant controller has the alarm: its hung leader hands over instead")
	}
}

// scanHang hangs a scan in one place, once armed, until released: in the
// driver's read or write, or in the logic of the program that has a TON
// (through the clock the TON reads), which holds that program's lock.
type scanHang struct {
	at    string // "read", "write" or "logic"
	armed atomic.Bool
	hung  chan struct{}
	gate  chan struct{}
}

func (h *scanHang) stop(at string) {
	if at == h.at && h.armed.CompareAndSwap(true, false) {
		close(h.hung)
		<-h.gate
	}
}

func (h *scanHang) ReadInputs() (nio.Values, error) { h.stop("read"); return nio.Values{}, nil }
func (h *scanHang) WriteOutputs(nio.Values) error   { h.stop("write"); return nil }

func (h *scanHang) Now() time.Time {
	if h.at == "logic" && h.armed.Load() {
		pcs := make([]uintptr, 64)
		frames := goruntime.CallersFrames(pcs[:goruntime.Callers(1, pcs)])
		for more := true; more; {
			var f goruntime.Frame
			if f, more = frames.Next(); strings.HasSuffix(f.Function, "lang/ir.Run") {
				h.stop("logic")
				break
			}
		}
	}
	return time.Now()
}

func hungProject(timerIn string) fstest.MapFS {
	prog := func(name, tag string) *fstest.MapFile {
		ton, use := "", ""
		if name == timerIn {
			ton, use = " t : TON;", "t(IN := TRUE, PT := T#1H);\n"
		}
		return &fstest.MapFile{Data: []byte("PROGRAM " + name + "\nVAR_EXTERNAL " + tag + " : DINT; END_VAR\nVAR n : DINT;" + ton + " END_VAR\nn := n + 1;\n" + tag + " := n;\n" + use + "END_PROGRAM\n")}
	}
	return fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: hung
tasks:
  - { program: main.st, scan: 10ms }
  - { program: side.st, scan: 10ms, name: side }
tags:
  - { name: Out, role: output, init: 0 }
  - { name: Beat, role: state, init: 0 }
  - { name: Hot, role: state, init: false }
alarms:
  defs:
    - { id: Hot, tag: Hot, priority: high, class: system }
  oncall:
    rosters:
      - { id: ops, members: [alice] }
  escalation:
    - id: system
      match: { class: system }
      levels:
        - { after: 0s, notify: [roster:ops], via: [log] }
`)},
		"main.st": prog("Main", "Out"),
		"side.st": prog("Side", "Beat"),
	}
}

// A scan that never returns, hung in turn while it holds each lock a scan
// holds as it runs a program or a driver (the main scan's own, that and
// the main program's, a second task's program's): the alarm comes up in
// the engine the API serves, is paged, and names the task; the API answers
// with the task on its stuck list; and a stream opened before the hang goes
// on and carries both (#2098).
//
// The mutants scan_hung_none and locals_wait_for_the_scan turn it red.
func TestScanHungIsAlarmedPagedAndShown(t *testing.T) {
	for _, c := range []struct{ name, at, timer, task string }{
		{"driver read", "read", "", "main"},
		{"driver write", "write", "", "main"},
		{"main logic", "logic", "Main", "main"},
		{"side logic", "logic", "Side", "side"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			proj, err := project.Load(hungProject(c.timer), "")
			if err != nil {
				t.Fatal(err)
			}
			h := &scanHang{at: c.at, hung: make(chan struct{}), gate: make(chan struct{})}
			release := sync.OnceFunc(func() { close(h.gate) })
			proj.Runtime.Driver, proj.Runtime.Clock = h, h
			rt, err := runtime.New(proj.Runtime)
			if err != nil {
				t.Fatal(err)
			}
			hung := newScanHung(proj, rt, 1200*time.Millisecond)
			alarms, err := startAlarms(proj, rt, hung.alarms()...)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			var wg sync.WaitGroup
			wg.Go(func() { rt.Run(ctx) })
			wg.Go(func() { hung.run(ctx, alarms) })
			srv := server.New(rt, server.Options{Alarms: alarms.Engine, Interval: 50 * time.Millisecond})
			wg.Go(func() { srv.Run(ctx) })
			web := httptest.NewServer(srv.Handler())
			defer func() { release(); cancel(); wg.Wait(); alarms.Close() }()
			defer web.Close()
			defer web.CloseClientConnections()

			frames := make(chan server.Frame, 1000)
			res, err := http.Get(web.URL + "/api/stream")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			go func() {
				sc := bufio.NewScanner(res.Body)
				sc.Buffer(nil, 1<<20)
				for sc.Scan() {
					var f server.Frame
					if d, ok := strings.CutPrefix(sc.Text(), "data: "); ok && json.Unmarshal([]byte(d), &f) == nil {
						frames <- f
					}
				}
			}()
			pairWait(t, "a frame while the scans run", 10*time.Second, func() bool {
				select {
				case f := <-frames:
					return f.Scans > 5
				default:
					return false
				}
			})
			if len(rt.StuckScans(0)) > 0 {
				t.Fatal("a task reads as stuck while it scans")
			}

			h.armed.Store(true)
			<-h.hung
			// The API, in every place that reads the runtime.
			cl := &http.Client{Timeout: time.Second}
			get := func(path string, into any) {
				t.Helper()
				res, err := cl.Get(web.URL + path)
				if err != nil {
					t.Fatalf("%s while the scan hangs: %v", path, err)
				}
				defer res.Body.Close()
				if err := json.NewDecoder(res.Body).Decode(into); err != nil || res.StatusCode != http.StatusOK {
					t.Fatalf("%s while the scan hangs: %s, %v", path, res.Status, err)
				}
			}
			for _, p := range []string{"/api/state", "/api/meta", "/api/program", "/api/alarms", "/api/drivers"} {
				var v any
				get(p, &v)
			}
			// And every other read the server has, whatever it answers.
			for _, p := range getRoutes(t) {
				res, err := cl.Get(web.URL + p)
				if err != nil {
					t.Errorf("GET %s while the scan hangs: %v", p, err)
					continue
				}
				res.Body.Close()
			}
			lookup := func() alarm.Record { r, _ := alarms.Engine.Lookup(ScanHungAlarmID); return r }
			pairWait(t, "the alarm", 10*time.Second, func() bool { return lookup().Cond })
			if r := lookup(); !strings.Contains(r.Name, "a scan of task "+c.task+" does not end") || r.Priority != alarm.Critical ||
				strings.Contains(r.Name, "alarms are not evaluated") != (c.task == "main") {
				t.Errorf("the alarm: %v, %q", r.Priority, r.Name)
			}
			pages := func() (n int) {
				evs, err := alarms.Engine.Journal(time.Time{}, time.Time{}, alarm.Filter{Kinds: []string{alarm.KindNotify}})
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range evs {
					if e.ID == ScanHungAlarmID {
						n++
					}
				}
				return n
			}
			pairWait(t, "its page", 5*time.Second, func() bool { return pages() == 1 })

			var list struct {
				Alarms []struct {
					ID string `json:"id"`
				} `json:"alarms"`
			}
			get("/api/alarms", &list)
			if len(list.Alarms) != 1 || list.Alarms[0].ID != ScanHungAlarmID {
				t.Errorf("/api/alarms lists %+v, want the hung scan", list.Alarms)
			}
			var st server.Frame
			get("/api/state", &st)
			shown := func(f server.Frame) bool {
				return len(f.Stuck) == 1 && f.Stuck[0].Task == c.task && f.Stuck[0].SinceMs > 0 && f.Stuck[0].LocalsMs > 0 && f.Alarms != nil && f.Alarms.Active == 1
			}
			if !shown(st) {
				t.Errorf("/api/state: stuck %+v, alarms %+v", st.Stuck, st.Alarms)
			}
			for len(frames) > 0 {
				<-frames
			}
			select {
			case f := <-frames:
				if !shown(f) {
					t.Errorf("the open stream: stuck %+v, alarms %+v", f.Stuck, f.Alarms)
				}
			case <-time.After(2 * time.Second):
				t.Error("the open stream stopped with the scan")
			}

			// It ends with the hang, paged once.
			release()
			pairWait(t, "the alarm to end", 10*time.Second, func() bool { return !lookup().Cond && len(rt.StuckScans(0)) == 0 })
			if n := pages(); n != 1 {
				t.Errorf("%d pages for one hang, want 1", n)
			}
		})
	}
}

// getRoutes is every GET route the server package registers, a path
// parameter filled in, but for the streams, which do not end.
func getRoutes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../server/*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`HandleFunc\("GET ([^"]+)"`).FindAllStringSubmatch(string(b), -1) {
			if p := regexp.MustCompile(`\{[^}]*\}`).ReplaceAllString(m[1], "x"); !strings.Contains(p, "stream") {
				out = append(out, p)
			}
		}
	}
	if len(out) < 20 {
		t.Fatalf("only %d GET routes found: %v", len(out), out)
	}
	return out
}

// hungRig runs a hungProject with its alarms and the hung-scan alarm.
func hungRig(t *testing.T, files fstest.MapFS, h *scanHang) (*runtime.Runtime, *project.Alarms) {
	t.Helper()
	proj, err := project.Load(files, "")
	if err != nil {
		t.Fatal(err)
	}
	proj.Runtime.Driver, proj.Runtime.Clock = h, h
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	hung := newScanHung(proj, rt, 1200*time.Millisecond)
	alarms, err := startAlarms(proj, rt, hung.alarms()...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { rt.Run(ctx) })
	wg.Go(func() { hung.run(ctx, alarms) })
	t.Cleanup(func() {
		select {
		case <-h.gate:
		default:
			close(h.gate)
		}
		cancel()
		wg.Wait()
		alarms.Close()
	})
	return rt, alarms
}

// A controller that was frozen and resumed (SIGSTOP, a paused VM) sees its
// loops overdue for one look, before they have run again. That is no hang
// and pages nobody; the same seen twice is one. The mutant
// scan_hung_one_look turns it red.
func TestAFrozenControllerIsNotHung(t *testing.T) {
	t.Parallel()
	proj, err := project.Load(hungProject(""), "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	var looks atomic.Int64
	var hangs atomic.Bool
	hung := newScanHung(proj, rt, time.Second)
	hung.stuck = func(time.Duration) []runtime.StuckScan {
		if n := looks.Add(1); hangs.Load() || n%3 == 0 { // a freeze every third look
			return []runtime.StuckScan{{Task: "main", Late: true}}
		}
		return nil
	}
	alarms, err := startAlarms(proj, rt, hung.alarms()...)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Go(func() { hung.run(ctx, alarms) })
	defer func() { cancel(); wg.Wait(); alarms.Close() }()
	pairWait(t, "ten looks", 10*time.Second, func() bool { return looks.Load() > 10 })
	if n := len(levels(t, alarms, ScanHungAlarmID)); n != 0 {
		t.Fatalf("%d pages for freezes", n)
	}
	if r, _ := alarms.Engine.Lookup(ScanHungAlarmID); r.Occurrence != "" || r.Cond {
		t.Fatalf("raised by a freeze: %+v", r)
	}
	hangs.Store(true)
	pairWait(t, "a hang's page", 10*time.Second, func() bool { return len(levels(t, alarms, ScanHungAlarmID)) == 1 })
}

// levels is the levels alarm id was paged at, oldest first.
func levels(t *testing.T, a *project.Alarms, id string) (out []int) {
	t.Helper()
	evs, err := a.Engine.Journal(time.Time{}, time.Time{}, alarm.Filter{Kinds: []string{alarm.KindNotify}})
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range slices.Backward(evs) {
		if e.ID == id {
			out = append(out, e.Level)
		}
	}
	return out
}

// An alarm that was up before the hang goes on to its next level during
// it: the scan's own looks have stopped, the hung-scan alarm's go on.
func TestAlarmsEscalateWhileAScanHangs(t *testing.T) {
	t.Parallel()
	files := hungProject("")
	y := string(files["nautilus.yaml"].Data)
	files["nautilus.yaml"].Data = []byte(y + "        - { after: 4s, notify: [roster:ops], via: [log] }\n")
	h := &scanHang{at: "read", hung: make(chan struct{}), gate: make(chan struct{})}
	rt, alarms := hungRig(t, files, h)
	if err := rt.Tags().WriteGlobal("Hot", ir.BoolVal(true)); err != nil {
		t.Fatal(err)
	}
	pairWait(t, "Hot's first page", 10*time.Second, func() bool { return len(levels(t, alarms, "Hot")) == 1 })
	h.armed.Store(true)
	<-h.hung
	pairWait(t, "Hot's second level during the hang", 10*time.Second, func() bool { return slices.Equal(levels(t, alarms, "Hot"), []int{1, 2}) })
}

// A task that hangs in its first scan, inside the start pass, holds up the
// whole start: the page names that task and says what has stopped.
func TestAHungFirstScanIsPagedByItsOwnName(t *testing.T) {
	t.Parallel()
	h := &scanHang{at: "logic", hung: make(chan struct{}), gate: make(chan struct{})}
	h.armed.Store(true) // before the start
	rt, alarms := hungRig(t, hungProject("Side"), h)
	<-h.hung
	pairWait(t, "the page", 10*time.Second, func() bool { return len(levels(t, alarms, ScanHungAlarmID)) == 1 })
	r, _ := alarms.Engine.Lookup(ScanHungAlarmID)
	if !strings.Contains(r.Name, "the first scan of task side does not end") || !strings.Contains(r.Name, "outputs are not written") {
		t.Errorf("paged %q", r.Name)
	}
	if n := rt.Stats().Count; n != 0 {
		t.Errorf("main counts %d scans; want none", n)
	}
}

// Another task hangs first and is paged; when the main scan hangs too, the
// alarms have stopped, which that page did not say: it is paged as well.
func TestAMainHangAfterAnotherTasksIsPaged(t *testing.T) {
	t.Parallel()
	h := &scanHang{at: "logic", hung: make(chan struct{}), gate: make(chan struct{})}
	rt, alarms := hungRig(t, hungProject("Side"), h)
	// Past the start, where the side task's first scan is part of main's.
	pairWait(t, "the side task on its own loop", 10*time.Second, func() bool { return rt.Stats().Tasks[0].Count > 1 })
	h.armed.Store(true)
	<-h.hung
	pairWait(t, "the side task's page", 10*time.Second, func() bool { return len(levels(t, alarms, ScanHungAlarmID)) == 1 })
	name := func() string { r, _ := alarms.Engine.Lookup(ScanHungAlarmID); return r.Name }
	if strings.Contains(name(), "task main") {
		t.Fatalf("main is said to hang already: %q", name())
	}
	first := func() string { r, _ := alarms.Engine.Lookup(ScanHungAlarmID); return r.Occurrence }()

	stop := make(chan struct{}) // the main scan now hangs, in an observer of its end
	defer close(stop)
	rt.OnScan(func(*runtime.Tags) { <-stop })
	pairWait(t, "the main task's page", 10*time.Second, func() bool { return len(levels(t, alarms, ScanHungAlarmID)) == 2 })
	if r, _ := alarms.Engine.Lookup(ScanHungAlarmID); !strings.Contains(r.Name, "task main does not end") || r.Occurrence == first {
		t.Errorf("the alarm: %q, occurrence %s (the side task's was %s)", r.Name, r.Occurrence, first)
	}
}
