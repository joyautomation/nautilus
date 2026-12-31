package runtime

import (
	"context"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/retain"
)

// passDriver records every push, and calls onRead inside each read.
type passDriver struct {
	pushes []nio.Values
	onRead func()
}

func (d *passDriver) ReadInputs() (nio.Values, error) {
	if d.onRead != nil {
		d.onRead()
	}
	return nio.Values{}, nil
}

func (d *passDriver) WriteOutputs(v nio.Values) error {
	c := nio.Values{}
	for k, x := range v {
		c[k] = x
	}
	d.pushes = append(d.pushes, c)
	return nil
}

// passOptions is main and two tasks, a then b. Each writes the order it
// scanned in (N counts scans of all three) to an output of its own.
func passOptions(d nio.Driver) Options {
	prog := func(name string) string {
		return "PROGRAM P" + name + " VAR_EXTERNAL N : DINT; Out" + name + " : DINT; END_VAR\nN := N + 1;\nOut" + name + " := N;\nEND_PROGRAM"
	}
	return Options{
		Program: prog("M"), Scan: 100 * time.Millisecond, Driver: d,
		Tags: []TagDef{
			{Name: "N", Role: RoleState, Init: int64(0)},
			{Name: "OutM", Role: RoleOutput, Init: int64(0)},
			{Name: "OutA", Role: RoleOutput, Init: int64(0)},
			{Name: "OutB", Role: RoleOutput, Init: int64(0)},
		},
		Tasks: []Task{
			{Name: "a", Scan: time.Second, Program: prog("A")},
			{Name: "b", Scan: 10 * time.Millisecond, Program: prog("B")},
		},
	}
}

func newPass(t *testing.T, o Options) *Runtime {
	t.Helper()
	rt, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func wantOrder(t *testing.T, rt *Runtime, m, a, b int64) {
	t.Helper()
	if gm, ga, gb := globalI(t, rt, "OutM"), globalI(t, rt, "OutA"), globalI(t, rt, "OutB"); gm != m || ga != a || gb != b {
		t.Fatalf("scanned at main %d, a %d, b %d; want %d, %d, %d", gm, ga, gb, m, a, b)
	}
}

// Run's loops, with the last task's first slot made to come first: it still
// scans after the task listed before it, so it never acts on the start
// value that task overwrites.
func TestStartPassRunsTasksInListOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ticked := make(chan struct{}) // control's first slot is over
	var mu sync.Mutex
	calls := map[string]int{}
	rt := newPass(t, Options{
		Program: "PROGRAM M VAR_EXTERNAL N : DINT; END_VAR\nN := N + 1;\nEND_PROGRAM",
		Scan:    20 * time.Millisecond,
		Tags: []TagDef{
			{Name: "N", Role: RoleState, Init: int64(0)},
			{Name: "High", Role: RoleState, Init: true},
			{Name: "Called", Role: RoleState, Init: false},
		},
		Tasks: []Task{
			{Name: "instruments", Scan: 20 * time.Millisecond, Program: "PROGRAM I VAR_EXTERNAL High : BOOL; END_VAR\nHigh := FALSE;\nEND_PROGRAM"},
			{Name: "control", Scan: 20 * time.Millisecond, Program: "PROGRAM C VAR_EXTERNAL High : BOOL; Called : BOOL; END_VAR\nIF High THEN Called := TRUE; END_IF;\nEND_PROGRAM"},
		},
		LoopSleep: func(task string, ctx context.Context, due time.Time) bool {
			mu.Lock()
			calls[task]++
			n := calls[task]
			mu.Unlock()
			if task != "control" {
				select {
				case <-ticked:
				case <-ctx.Done():
					return false
				}
			} else if n == 2 {
				close(ticked)
			}
			if n > 5 {
				cancel()
				return false
			}
			select {
			case <-ctx.Done():
				return false
			case <-time.After(time.Until(due)):
				return true
			}
		},
	})
	rt.Run(ctx)
	if globalI(t, rt, "N") == 0 {
		t.Fatal("main never scanned")
	}
	if rt.Tags().Bool("Called") {
		t.Fatal("control scanned High's start value before instruments had scanned once")
	}
}

// Tasks slower and faster than main: no slot runs before main's first, the
// pass runs both once in list order, the first push comes after the last of
// them, and a slot due before the pass ended does not scan a task again.
func TestStartPassMixedRates(t *testing.T) {
	d := &passDriver{}
	rt := newPass(t, passOptions(d))
	a, b := rt.tasks[0], rt.tasks[1]
	early := time.Now()
	if rt.scanTaskAt(b, early) || globalI(t, rt, "N") != 0 {
		t.Fatal("b scanned before main's first slot")
	}
	if !rt.scanAt(early, nil) {
		t.Fatal("the pass did not run")
	}
	wantOrder(t, rt, 1, 2, 3)
	if len(d.pushes) != 1 || d.pushes[0]["OutB"] != int64(3) {
		t.Fatalf("pushes %v; want one, after b's scan", d.pushes)
	}
	if rt.scanTaskAt(b, early) || rt.scanTaskAt(a, early) {
		t.Error("a slot due before the pass ended scanned again")
	}
	if !rt.scanTaskAt(b, time.Now()) || !rt.scanTaskAt(a, time.Now()) {
		t.Error("a slot after the pass did not scan")
	}
	rt.scanAt(time.Now(), nil)
	wantOrder(t, rt, 6, 5, 4)
}

// A first scan that faults counts as done.
func TestStartPassGoesOnPastAFault(t *testing.T) {
	d := &passDriver{}
	o := passOptions(d)
	o.Tasks[0].Program = "PROGRAM PA VAR_EXTERNAL N : DINT; END_VAR VAR x : ARRAY[0..1] OF DINT; END_VAR\nx[N + 5] := 1;\nEND_PROGRAM"
	rt := newPass(t, o)
	if !rt.scanAt(time.Now(), nil) || rt.Stats().Tasks[0].LogicErrors != 1 {
		t.Fatalf("a's faults %d; want the pass done with 1", rt.Stats().Tasks[0].LogicErrors)
	}
	wantOrder(t, rt, 1, 0, 2)
	if len(d.pushes) != 1 || !rt.scanTaskAt(rt.tasks[1], time.Now()) {
		t.Errorf("pushes %d; want 1, and b's next slot to scan", len(d.pushes))
	}
}

// A start with a retained value: the task that overwrites it scans before
// the one that acts on it, as on a start without.
func TestStartPassAfterRetainedValues(t *testing.T) {
	store := &memStore{st: retain.State{Tags: map[string]any{"High": true}}}
	rt := newPass(t, Options{
		Program: "PROGRAM M VAR_EXTERNAL Seen : BOOL; High : BOOL; END_VAR\nSeen := High;\nEND_PROGRAM",
		Scan:    100 * time.Millisecond, Retain: store,
		Tags: []TagDef{
			{Name: "High", Role: RoleState, Init: false, Retain: true},
			{Name: "Seen", Role: RoleState, Init: false},
			{Name: "Called", Role: RoleState, Init: false},
		},
		Tasks: []Task{
			{Name: "instruments", Scan: 100 * time.Millisecond, Program: "PROGRAM I VAR_EXTERNAL High : BOOL; END_VAR\nHigh := FALSE;\nEND_PROGRAM"},
			{Name: "control", Scan: 100 * time.Millisecond, Program: "PROGRAM C VAR_EXTERNAL High : BOOL; Called : BOOL; END_VAR\nIF High THEN Called := TRUE; END_IF;\nEND_PROGRAM"},
		},
	})
	// control's gate loads the store, and still leaves the scan to the pass.
	if rt.scanTaskAt(rt.tasks[1], time.Now()) || !rt.scanAt(time.Now(), nil) {
		t.Fatal("control scanned before the pass, or the pass did not run")
	}
	if !rt.Tags().Bool("Seen") {
		t.Fatal("setup: the retained value was not loaded")
	}
	if rt.Tags().Bool("Called") {
		t.Error("control acted on the retained value instruments overwrites")
	}
}

// A cold takeover runs the pass again; the same leadership resumed does not.
func TestStartPassOnAColdTakeoverOnly(t *testing.T) {
	coord := &keepTerm{}
	coord.term.Store(1)
	o := passOptions(&passDriver{})
	o.Coordinator = coord
	rt := newPass(t, o)
	b := rt.tasks[1]
	if rt.scanAt(time.Now(), nil) {
		t.Fatal("a standby ran the pass")
	}
	coord.lead.Store(true)
	if rt.scanTaskAt(b, time.Now()) || !rt.scanAt(time.Now(), nil) {
		t.Fatal("the first leadership did not start with the pass")
	}
	wantOrder(t, rt, 1, 2, 3)

	coord.lead.Store(false)
	rt.scanAt(time.Now(), nil)
	coord.lead.Store(true) // the same term: resumed
	if !rt.scanTaskAt(b, time.Now()) {
		t.Fatal("a resumed leadership held b for a pass")
	}
	rt.scanAt(time.Now(), nil)
	wantOrder(t, rt, 5, 2, 4)

	coord.term.Store(2) // another controller may have led
	if rt.scanTaskAt(b, time.Now()) || !rt.scanAt(time.Now(), nil) {
		t.Fatal("the cold takeover did not start with the pass")
	}
	wantOrder(t, rt, 6, 7, 8)
}

// A hot takeover goes on from the old leader's frames: no pass.
func TestNoStartPassOnAHotTakeover(t *testing.T) {
	r := newHotRig(t, hotMain, hotMain)
	r.stream(t, 5)
	r.coord.term.Store(4)
	r.coord.lead.Store(true)
	eventually(t, "the takeover", func() bool {
		r.stby.scanAt(time.Now(), nil)
		_, lead := r.stby.LeadingTerm()
		return lead
	})
	if rep := r.stby.LastTakeover(); !rep.Hot {
		t.Fatalf("setup: the takeover was cold: %+v", rep)
	}
	aux := r.stby.tasks[0]
	if n := r.stby.Stats().Tasks[0].Count; n != 0 {
		t.Errorf("aux scanned %d times in main's scan; want none", n)
	}
	if !r.stby.scanTaskAt(aux, time.Now()) {
		t.Error("aux's own slot was held for a pass")
	}
}

// Leadership lost during the pass: nothing is pushed, and the pass starts
// over when this controller leads on.
func TestStartPassCutShortStartsOver(t *testing.T) {
	coord := &keepTerm{}
	coord.term.Store(1)
	coord.lead.Store(true)
	d := &passDriver{}
	d.onRead = func() { coord.lead.Store(false) }
	o := passOptions(d)
	o.Coordinator = coord
	rt := newPass(t, o)
	if rt.scanAt(time.Now(), nil) || len(d.pushes) != 0 {
		t.Fatalf("the pass counted as run without its tasks; pushes %v", d.pushes)
	}
	wantOrder(t, rt, 1, 0, 0)
	d.onRead = nil
	coord.lead.Store(true)
	if rt.scanTaskAt(rt.tasks[1], time.Now()) {
		t.Fatal("b scanned with the pass still owed")
	}
	if !rt.scanAt(time.Now(), nil) || len(d.pushes) != 1 {
		t.Fatalf("the pass did not start over; pushes %v", d.pushes)
	}
	wantOrder(t, rt, 2, 3, 4)
}

// Tasks refused by a switchover begun during the pass, on a controller that
// still leads: main's outputs wait with them.
func TestStartPassCutShortBySwitchoverPushesNothing(t *testing.T) {
	d := &passDriver{}
	rt := newPass(t, passOptions(d))
	d.onRead = func() { rt.sw.term.Store(1) }
	if rt.scanAt(time.Now(), nil) || len(d.pushes) != 0 {
		t.Fatalf("pushes %v with a and b not scanned; want none", d.pushes)
	}
	d.onRead = nil
	rt.switchEnded()
	if !rt.scanAt(time.Now(), nil) || len(d.pushes) != 1 {
		t.Fatalf("the pass did not start over; pushes %v", d.pushes)
	}
}

// passClock notes the period main's loop is judged by at each reading.
type passClock struct {
	l    *loopLive
	seen map[int64]bool
}

func (c *passClock) Now() time.Time {
	if c.l != nil {
		c.seen[c.l.step.Load()] = true
	}
	return time.Now()
}

// Scan leaves the other tasks to its caller; ScanStart runs those named, in
// list order.
func TestScanStart(t *testing.T) {
	d := &passDriver{}
	rt := newPass(t, passOptions(d))
	rt.Scan()
	wantOrder(t, rt, 1, 0, 0)
	if !rt.ScanStart("b", "a") {
		t.Fatal("ScanStart did not run")
	}
	wantOrder(t, rt, 2, 3, 4)
	rt.ScanStart("b")
	wantOrder(t, rt, 5, 3, 6)
	if last := d.pushes[len(d.pushes)-1]; last["OutB"] != int64(6) {
		t.Errorf("pushed %v; want b's scan in it", last)
	}
}

// During the pass main's loop is judged by the task it scans: a slow task's
// first scan does not cost a fast main its priority, and each first scan is
// timed alone.
func TestStartPassGuardsEachFirstScan(t *testing.T) {
	o, clk := passOptions(&passDriver{}), &passClock{seen: map[int64]bool{}}
	o.Clock = clk
	rt := newPass(t, o)
	l := rt.live.loops[0]
	clk.l = l
	l.begin()
	rt.scanAt(time.Now(), nil)
	l.end()
	if n := l.edges.Load(); n != 6 || l.step.Load() != 0 {
		t.Errorf("edges %d, step %d; want 6 (main, a and b) and 0", n, l.step.Load())
	}
	if !clk.seen[int64(time.Second)] || !clk.seen[int64(10*time.Millisecond)] {
		t.Errorf("a and b scanned under the periods %v; want their own", clk.seen)
	}
	g := &guarded{live: l, bound: 2 * time.Second, tid: tid7(), held: heldBy7}
	now := time.Now()
	l.begin()
	l.step.Store(int64(time.Second)) // ten times main's period
	g.check(now)
	if why := g.check(now.Add(19 * time.Second)); why != "" {
		t.Errorf("demoted within a's own bound: %s", why)
	}
	if g.check(now.Add(21*time.Second)) == "" {
		t.Error("a first scan past a's own bound kept the priority")
	}
}
