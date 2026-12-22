package runtime

import (
	"testing"
	"time"
)

// The copies made between two scans of a slow task (CopyIdleTasks, #2093):
// a standby waits about 3 s for an image, so one that waited for the next
// scan of a task with a period of seconds came too late.

// idleRuntime is imgMain every mainScan beside aux every hour, led by coord
// (nil: on its own).
func idleRuntime(t *testing.T, clk Clock, mainScan time.Duration, coord Coordinator) *Runtime {
	t.Helper()
	o := imgOptions(clk, imgMain)
	o.Scan, o.Coordinator = mainScan, coord
	rt, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

const idleSlower = 100 * time.Millisecond

// An image is complete with no scan of the slow task since the request: its
// frame and the tags it writes as they stand, at the copy's own time. The
// scan that comes next makes no second copy for a request already served.
// The fast task is never copied but by its own scans: it would pay for a
// lock taken ten times a second. idle_copy_of_fast_tasks turns it red.
func TestIdleCopyOfOnlyTheSlowTasks(t *testing.T) {
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	rt := idleRuntime(t, clk, idleSlower, nil)
	scanBoth(t, rt, clk, 3)
	acc := local(t, rt.TaskProgram("aux"), "acc").F
	rt.RequestImage()
	clk.step(2 * time.Second)
	if n := rt.CopyIdleTasks(0, idleSlower); n != 1 {
		t.Fatalf("%d tasks copied between scans, want the slow one alone", n)
	}
	copied := clk.Now().UnixMilli()
	if n := rt.CopyIdleTasks(0, idleSlower); n != 0 {
		t.Fatalf("%d copies for a request already served", n)
	}
	var img Image
	if rt.TakeImage(&img) {
		t.Fatal("an image without the fast task's copy")
	}
	clk.step(50 * time.Millisecond)
	rt.Scan()
	if !rt.TakeImage(&img) {
		// The fast task copied last: only the slow one is asked again.
		if n := rt.CopyIdleTasks(0, idleSlower); n != 1 {
			t.Fatalf("%d tasks copied in the second round, want the slow one", n)
		}
		copied = clk.Now().UnixMilli()
		if !rt.TakeImage(&img) {
			t.Fatal("no image once the fast task scanned and the slow one was copied")
		}
	}
	aux := img.Tasks[1]
	if aux.Scans != 3 || aux.NowMs != copied {
		t.Errorf("aux's copy: %d scans, at %d ms; want its 3 scans, at the copy's %d", aux.Scans, aux.NowMs, copied)
	}
	sh := newImgRuntime(t, clk, imgMain)
	s := sh.NewShadow()
	img.Term = 1
	if rep, err := s.Apply(&img); err != nil || !rep.InSync() {
		t.Fatalf("apply: %+v, %v", rep, err)
	}
	i := slotOf(t, rt.TaskProgram("aux"), "acc")
	if got := s.tasks["aux"].frame.Slots[i].F; got != acc || acc == 0 {
		t.Errorf("acc in the image %v, want the slow task's %v", got, acc)
	}
}

// A task in the middle of a scan (its lock is held) is left alone, at once:
// its frame is half written, and the scan copies it at its end. Waiting
// would hold the stream for the whole scan. idle_copy_mid_scan and
// idle_copy_waits_for_the_scan turn it red.
func TestIdleCopyLeavesAScanInProgressAlone(t *testing.T) {
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	rt := idleRuntime(t, clk, idleSlower, nil)
	scanBoth(t, rt, clk, 1)
	aux := rt.TaskProgram("aux")
	rt.RequestImage()
	aux.mu.Lock() // as Run holds it
	got := make(chan int, 1)
	go func() { got <- rt.CopyIdleTasks(0, idleSlower) }()
	select {
	case n := <-got:
		aux.mu.Unlock()
		if n != 0 {
			t.Fatal("a task was copied in the middle of its scan")
		}
	case <-time.After(3 * time.Second):
		aux.mu.Unlock()
		<-got
		t.Fatal("the copy waited for the scan in progress")
	}
	if n := rt.CopyIdleTasks(0, idleSlower); n != 1 {
		t.Fatalf("%d copies once the scan was over, want 1: the request still stands", n)
	}
}

// Only a leader whose takeover in the stream's term is done has state to
// copy, and only of tasks that scanned since it started over: a cold
// takeover's frame before its first scan is initial values, and a standby
// going on from it would never see FIRST_SCAN(). A step-down ends it: a
// controller that led before still holds its old frames, and must not send
// them as its next leadership's. idle_copy_before_first_scan and
// idle_copy_not_leading turn it red.
func TestIdleCopyNeedsAScanAndALeadership(t *testing.T) {
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	coord := &keepTerm{}
	rt := idleRuntime(t, clk, time.Hour, coord)
	idle := func(what string, term uint64, want int) {
		t.Helper()
		rt.RequestImage()
		if n := rt.CopyIdleTasks(term, idleSlower); n != want {
			t.Errorf("%s: %d tasks copied, want %d", what, n, want)
		}
	}
	scan := func(aux bool) {
		t.Helper()
		clk.step(100 * time.Millisecond)
		rt.Scan()
		if aux {
			if err := rt.ScanTask("aux"); err != nil {
				t.Fatal(err)
			}
		}
	}
	coord.term.Store(4)
	coord.lead.Store(true)
	pairLead := func(term uint64) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			scan(false)
			if got, lead := rt.LeadingTerm(); lead && got == term {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("never led in term %d", term)
			}
		}
	}
	pairLead(4)
	idle("a cold start, aux not scanned yet", 4, 1)
	scan(true)
	idle("leading, both scanned", 4, 2)
	idle("another term's stream", 3, 0)
	coord.lead.Store(false)
	scan(true)
	idle("stood down", 4, 0)
	coord.term.Store(6)
	coord.lead.Store(true)
	idle("elected again, the takeover not done", 6, 0)
	pairLead(6)
	idle("led again, aux not scanned since", 6, 1)
}

// Right after a hot takeover the slow task's frame is the image's, its
// state in full: it is copied before its first scan here, so the next
// standby need not wait out a period without one. Its timers, off the old
// clock and carried twice, still count from where they started.
func TestIdleCopyRightAfterAHotTakeover(t *testing.T) {
	r := newHotRig(t, hotMain, hotMain)
	r.stream(t, 5)
	r.coord.term.Store(4)
	r.coord.lead.Store(true)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
		r.stby.Scan()
		if _, lead := r.stby.LeadingTerm(); lead {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the standby never took over")
		}
	}
	if rep := r.stby.LastTakeover(); !rep.Hot {
		t.Fatalf("takeover: %+v, want hot", rep)
	}
	r.stby.RequestImage()
	if n := r.stby.CopyIdleTasks(4, idleSlower); n != 2 {
		t.Fatalf("%d tasks copied after a hot takeover, want both", n)
	}
	img := &Image{}
	for range 3 { // the second round, for the one that copied first
		if r.stby.TakeImage(img) {
			break
		}
		r.stby.CopyIdleTasks(4, idleSlower)
	}
	if len(img.Tasks) != 2 || len(img.Tasks[1].Leaves) == 0 {
		t.Fatalf("no image after a hot takeover: %+v", img.Tasks)
	}
}
