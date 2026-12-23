package runtime_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// holdDriver's read blocks while hold is set; in says one is blocked.
type holdDriver struct{ hold, in atomic.Bool }

func (d *holdDriver) ReadInputs() (nio.Values, error) {
	for d.hold.Load() {
		d.in.Store(true)
		time.Sleep(time.Millisecond)
	}
	d.in.Store(false)
	return nio.Values{}, nil
}
func (d *holdDriver) WriteOutputs(nio.Values) error { return nil }

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

const (
	stallMax    = 500 * time.Millisecond // half a 1 s lease
	stallPeriod = 5 * time.Millisecond
	stallBound  = stallMax / 2 // a fast task's: a quarter of the lease
)

// slowMain has one main scan run past its bound at at: Liveness flags it
// (when looked), the gate shuts, and the scan ends into the shut gate.
func slowMain(t *testing.T, rt *runtime.Runtime, d *holdDriver, lead *leadFlag, at time.Time, looked bool) {
	t.Helper()
	d.hold.Store(true)
	eventually(t, "a read to block", d.in.Load)
	if looked {
		_ = rt.Liveness(at.Add(-stallBound-time.Millisecond), stallMax)
		if rt.Liveness(at, stallMax) == nil {
			t.Fatal("the slow scan reads as live")
		}
	}
	lead.lead.Store(false)
	n := rt.Stats().Count
	d.hold.Store(false)
	eventually(t, "the slow scan to end", func() bool { return rt.Stats().Count > n })
	if looked {
		// The count moves just before the loop's own mark does.
		eventually(t, "the scans to read as live", func() bool { return rt.Liveness(at.Add(time.Millisecond), stallMax) == nil })
	}
	lead.lead.Store(true)
	n = rt.Stats().Count
	eventually(t, "scans again", func() bool { return rt.Stats().Count > n })
}

func newStallRuntime(t *testing.T) (*runtime.Runtime, *holdDriver, *leadFlag) {
	d, lead := &holdDriver{}, &leadFlag{}
	lead.lead.Store(true)
	rt := newHangRuntime(t, d, lead, stallPeriod)
	startRun(t, rt, func() { d.hold.Store(false) })
	waitScans(t, rt, 1)
	return rt, d, lead
}

func TestScanStallRaisesAtTheSecondAndClears(t *testing.T) {
	rt, d, lead := newStallRuntime(t)
	t0 := time.Now()
	slowMain(t, rt, d, lead, t0, true)
	if got := rt.ScanStalls(t0); got != nil {
		t.Fatalf("one slow scan is reported: %v", got)
	}
	// The second comes over a window later: still one in any window.
	t1 := t0.Add(61 * time.Second)
	slowMain(t, rt, d, lead, t1, true)
	if got := rt.ScanStalls(t1); got != nil {
		t.Fatalf("two slow scans over a window apart are reported: %v", got)
	}
	t2 := t1.Add(59 * time.Second)
	slowMain(t, rt, d, lead, t2, true)
	got := rt.ScanStalls(t2.Add(time.Minute))
	if len(got) != 1 || got[0] != (runtime.StalledTask{Name: runtime.MainTaskName, Bound: stallBound, Window: time.Minute}) {
		t.Fatalf("two slow scans within a window: %+v, want main with its own bound %s", got, stallBound)
	}
	if got := rt.ScanStalls(t2.Add(time.Minute + time.Millisecond)); got != nil {
		t.Fatalf("still reported a window after the last stall: %v", got)
	}
}

// The gate shut mid-scan by a plain loss of the lead is no stall, however
// often.
func TestLosingTheLeadIsNoScanStall(t *testing.T) {
	rt, d, lead := newStallRuntime(t)
	for range 3 {
		slowMain(t, rt, d, lead, time.Time{}, false)
	}
	if got := rt.ScanStalls(time.Now()); got != nil {
		t.Fatalf("losing the lead reads as a scan stall: %v", got)
	}
}

// A slow task that costs no output is no stall: the gate stayed open.
func TestASlowScanThatStillSendsIsNoScanStall(t *testing.T) {
	rt, d, _ := newStallRuntime(t)
	t0 := time.Now()
	for i := range 3 {
		at := t0.Add(time.Duration(i) * time.Second)
		d.hold.Store(true)
		eventually(t, "a read to block", d.in.Load)
		_ = rt.Liveness(at.Add(-stallBound-time.Millisecond), stallMax)
		if rt.Liveness(at, stallMax) == nil {
			t.Fatal("the slow scan reads as live")
		}
		n := rt.Stats().Count
		d.hold.Store(false)
		eventually(t, "scans again", func() bool { return rt.Stats().Count > n+1 })
		_ = rt.Liveness(at.Add(time.Millisecond), stallMax)
	}
	if got := rt.ScanStalls(t0.Add(3 * time.Second)); got != nil {
		t.Fatalf("scans whose outputs were sent read as stalls: %v", got)
	}
}

// A side task's stall refuses the main scans at their start, so none of
// them reaches its push: it counts all the same, once however many main
// scans it cost.
func TestASlowSideTaskIsAScanStall(t *testing.T) {
	lead := &leadFlag{}
	lead.lead.Store(true)
	var park, parked atomic.Bool
	rt, err := runtime.New(runtime.Options{
		Program: countProgram, Driver: &holdDriver{}, Outputs: []string{"Out"}, Seed: nio.Values{"Out": int64(0)},
		Scan: stallPeriod, Coordinator: lead,
		Tasks: []runtime.Task{{Name: "side", Scan: stallPeriod, Program: `PROGRAM Side VAR n : DINT; END_VAR n := n + 1; END_PROGRAM`}},
		LoopSleep: func(task string, ctx context.Context, until time.Time) bool {
			for task == "side" && park.Load() && ctx.Err() == nil {
				parked.Store(true)
				time.Sleep(time.Millisecond)
			}
			parked.CompareAndSwap(task == "side", false)
			time.Sleep(time.Until(until))
			return ctx.Err() == nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	startRun(t, rt, func() { park.Store(false) })
	waitScans(t, rt, 1)
	stall := func(at time.Time) {
		park.Store(true)
		eventually(t, "the side task to park", parked.Load)
		_ = rt.Liveness(at.Add(-stallBound-stallPeriod-time.Millisecond), stallMax)
		waitScans(t, rt, rt.Stats().Count+2) // main is not on trial
		if rt.Liveness(at, stallMax) == nil {
			t.Fatal("the starved side task reads as live")
		}
		lead.lead.Store(false)
		time.Sleep(20 * stallPeriod) // several main scans are refused
		park.Store(false)
		eventually(t, "the side task to go on", func() bool { return !parked.Load() })
		eventually(t, "the scans to read as live", func() bool { return rt.Liveness(at.Add(time.Millisecond), stallMax) == nil })
		lead.lead.Store(true)
		waitScans(t, rt, rt.Stats().Count+2)
	}
	t0 := time.Now()
	stall(t0)
	if got := rt.ScanStalls(t0); got != nil {
		t.Fatalf("one stall that cost several main scans is reported: %v", got)
	}
	stall(t0.Add(time.Second))
	got := rt.ScanStalls(t0.Add(time.Second))
	if len(got) != 1 || got[0] != (runtime.StalledTask{Name: "side", Bound: stallBound, Starved: true, Window: time.Minute}) {
		t.Fatalf("a side task that stalls twice: %+v", got)
	}
}

// LastStuck is the newest scan found stuck, from the first one on, and
// stands when the scan has ended; a lead lost with no scan stuck is none.
func TestLastStuck(t *testing.T) {
	rt, d, lead := newStallRuntime(t)
	t0 := time.Now()
	slowMain(t, rt, d, lead, t0, false)
	if at, tasks := rt.LastStuck(); !at.IsZero() || tasks != nil {
		t.Fatalf("no scan was found stuck, and it says %v at %v", tasks, at)
	}
	slowMain(t, rt, d, lead, t0, true)
	at, tasks := rt.LastStuck()
	if !at.Equal(t0) || len(tasks) != 1 || tasks[0] != (runtime.StalledTask{Name: runtime.MainTaskName, Bound: stallBound, Window: time.Minute}) {
		t.Fatalf("%v at %v, want main at %v", tasks, at, t0)
	}
}
