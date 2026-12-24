package main

import (
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// The lead-moving condition: slow scans took the lease twice within the
// stall's window; it ends a window after the last time (#2103).
func TestLeadMoves(t *testing.T) {
	const (
		lease = time.Second
		never = -time.Hour
	)
	t0 := time.Unix(1_800_000_000, 0)
	// A look at `at`, a task last found stuck at `stuck`.
	type look struct {
		at    time.Duration
		holds bool
		term  uint64
		stuck time.Duration
		want  bool
	}
	s := time.Second
	for _, c := range []struct {
		name   string
		window time.Duration
		looks  []look
	}{
		{"the lead stays", time.Minute, []look{{0, true, 5, 0, false}, {s, true, 5, s, false}, {50 * s, true, 5, 50 * s, false}}},
		{"one loss is a takeover", time.Minute, []look{{0, true, 5, 0, false}, {s, false, 5, s, false}, {2 * s, false, 5, 2 * s, false}}},
		{"a standby loses nothing", time.Minute, []look{{0, false, 0, 0, false}, {s, false, 0, s, false}, {2 * s, true, 7, 2 * s, false}}},
		{"two losses, then a window without one", time.Minute, []look{{0, true, 5, 0, false}, {s, false, 5, s, false},
			{2 * s, true, 7, s, false}, {3 * s, false, 7, 3 * s, true},
			{63 * s, false, 7, 3 * s, true}, {64 * s, false, 7, 3 * s, false}}},
		{"the scan ended just before the lease did", time.Minute, []look{{0, true, 5, 0, false}, {s, false, 5, s / 10, false},
			{2 * s, true, 7, s / 10, false}, {3 * s, false, 7, 2 * s, true}}},
		{"lost and won again between two looks", time.Minute, []look{{0, true, 5, 0, false}, {s, true, 7, s, false}, {2 * s, true, 9, 2 * s, true}}},
		{"two losses further apart than the window", time.Minute, []look{{0, true, 5, 0, false}, {s, false, 5, s, false},
			{2 * s, true, 7, s, false}, {62 * s, false, 7, 62 * s, false}}},
		{"a slow task's longer window", 5 * time.Minute, []look{{0, true, 5, 0, false}, {s, false, 5, s, false},
			{2 * s, true, 7, s, false}, {200 * s, false, 7, 200 * s, true}}},
		{"no scan was ever stuck", time.Minute, []look{{0, true, 5, never, false}, {s, false, 5, never, false},
			{2 * s, true, 7, never, false}, {3 * s, false, 7, never, false}}},
		{"two losses with fast scans, then a steady lead with a slow one", time.Minute, []look{{0, true, 5, never, false}, {s, false, 5, never, false},
			{2 * s, true, 7, never, false}, {3 * s, false, 7, never, false}, {4 * s, true, 9, never, false},
			{50 * s, true, 9, 50 * s, false}, {60 * s, true, 9, 60 * s, false}}},
		{"a switchover long after a slow scan is not its doing", time.Minute, []look{{0, true, 5, 0, false}, {s, false, 5, s, false},
			{2 * s, true, 7, s, false}, {20 * s, false, 7, s, false}}},
	} {
		var l leadMoves
		for i, k := range c.looks {
			var at time.Time
			var stuck []runtime.StalledTask
			if k.stuck != never {
				at, stuck = t0.Add(k.stuck), []runtime.StalledTask{{Name: "main", Bound: lease / 2, Window: c.window}}
			}
			if got := l.look(t0.Add(k.at), lease, k.holds, k.term, at, stuck); got != k.want {
				t.Errorf("%s: look %d (at %s) says %v, want %v", c.name, i, k.at, got, k.want)
			}
		}
	}
}

// Each raise is a spell of its own, so its page starts at level 1 again;
// staying up is not.
func TestLeadMovingSpells(t *testing.T) {
	var l leadMoving
	for i, c := range []struct {
		up    bool
		spell uint64
	}{{false, 0}, {true, 1}, {true, 1}, {false, 1}, {true, 2}} {
		if l.set(c.up); l.up.Load() != c.up || l.spell.Load() != c.spell {
			t.Errorf("step %d: up %v spell %d, want %v %d", i, l.up.Load(), l.spell.Load(), c.up, c.spell)
		}
	}
}

// leadMovingFiles is the scan-stall project with a second level.
func leadMovingFiles(a, b, w string) fstest.MapFS {
	files := scanStallFiles(a, b, w)
	const l1 = "        - { after: 0s, notify: [roster:ops], via: [log] }\n"
	y := strings.Replace(string(files["nautilus.yaml"].Data), l1, l1+"        - { after: 4s, notify: [roster:ops], via: [log] }\n", 1)
	files["nautilus.yaml"] = &fstest.MapFile{Data: []byte(y)}
	return files
}

// leadMovingPages counts member n's lead-moving pages by level.
func (r *pairRig) leadMovingPages(t *testing.T, n string) map[int]int {
	t.Helper()
	evs, err := r.nodes[n].alarms.LeadMoving.Engine.Journal(time.Time{}, time.Time{}, alarm.Filter{Kinds: []string{alarm.KindNotify}})
	if err != nil {
		t.Fatal(err)
	}
	c := map[int]int{}
	for _, e := range evs {
		c[e.Level]++
	}
	return c
}

// A pair whose every main scan outlasts the lease moves its lead on about
// every one, and its scan's engines page nobody (#2103). Each controller
// then raises the lead-moving alarm and pages it, once at each level,
// though the lead goes on moving. Slow scans that keep the lead raise none.
//
// The mutant lead_moving_none (nobody is paged) turns it red, as do
// pair_alarms_unshown (no HMI lists it) and lead_moving_shown_untold (the
// list does not say which task).
func TestPairLeadMovingPagesFromEach(t *testing.T) {
	testPairFiles = leadMovingFiles
	t.Cleanup(func() { testPairFiles = nil })
	d := slowDriver{read: &atomic.Int64{}, hot: &atomic.Bool{}, sent: &atomic.Int64{}}
	r := newPairRigFull(t, func(_ string, p *project.Project) { p.Runtime.Driver = d }, nil)
	r.leader()
	terms := func() [2]uint64 { return [2]uint64{r.nodes["a"].m.q.Term(), r.nodes["b"].m.q.Term()} }
	for _, n := range []string{"a", "b"} {
		if al := r.nodes[n].alarms; al == nil || al.LeadMoving == nil {
			t.Fatalf("%s has no lead-moving alarm: nobody is paged when the lead moves on every scan", n)
		}
	}

	// A slow scan that keeps the lead raises none, over many scans. A
	// controller that a loaded machine did cost the lead twice may.
	d.read.Store(int64(pairLease * 7 / 10))
	pairWait(t, "a page for the scan stall", 20*time.Second, func() bool {
		return r.pages(t, "a", ScanStallAlarmID, false)+r.pages(t, "b", ScanStallAlarmID, false) > 0
	})
	lost, held := map[string]int{}, map[string]bool{}
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		for _, n := range []string{"a", "b"} {
			h := r.nodes[n].m.q.HoldsLease()
			if held[n] && !h {
				lost[n]++
			}
			held[n] = h
		}
	}
	for _, n := range []string{"a", "b"} {
		if p := r.leadMovingPages(t, n); lost[n] == 0 && len(p) != 0 {
			t.Errorf("%s paged the lead-moving alarm (%v) while it kept the lead it had", n, p)
		}
		if lost[n] > 0 {
			t.Logf("%s lost the lease %d times at 0.7 of it: a loaded machine; not judged", n, lost[n])
		}
	}

	d.read.Store(int64(pairLease * 13 / 10))
	pairWait(t, "a page at each level from each controller", 40*time.Second, func() bool {
		a, b := r.leadMovingPages(t, "a"), r.leadMovingPages(t, "b")
		return a[1] > 0 && a[2] > 0 && b[1] > 0 && b[2] > 0
	})
	led := terms()
	pairWait(t, "the lead to move on", 20*time.Second, func() bool { now := terms(); return now[0] > led[0] && now[1] > led[1] })
	time.Sleep(2 * project.PairAlarmEvery)
	for _, n := range []string{"a", "b"} {
		if p := r.leadMovingPages(t, n); len(p) != 2 || p[1] != 1 || p[2] != 1 {
			t.Errorf("%s's pages by level: %v, want one at each of two levels", n, p)
		}
		rec, ok := r.nodes[n].alarms.LeadMoving.Engine.Lookup(PairLeadMovingAlarmID)
		if !ok || !rec.Cond || rec.Priority != alarm.Critical || rec.AckRequired {
			t.Errorf("%s's record: %+v; want it up, critical, with no acknowledgement", n, rec)
		}
		for _, want := range []string{"the lead keeps moving", "outputs may not be sent", "other alarms may not be paged", "A write made now may be undone", "task main took longer than", "redundancy.lease, now " + pairLease.String()} {
			if !strings.Contains(rec.Name, want) {
				t.Errorf("%s's alarm reads %q, want it to say %q", n, rec.Name, want)
			}
		}
		if !r.hasWarning(n, "A write made now may be undone, even one that was accepted.") {
			t.Errorf("%s's /api/cluster warnings do not say that a write may be undone: %q", n, r.nodes[n].m.q.Status().Warnings)
		}
		if !r.hasWarning(n, rec.Name) {
			t.Errorf("%s's /api/cluster warnings do not say what its alarm says: %q", n, r.nodes[n].m.q.Status().Warnings)
		}
		if _, ok := r.nodes[n].eng.Lookup(PairLeadMovingAlarmID); ok {
			t.Errorf("%s has the alarm in the scan's engine, which pages nobody here", n)
		}
		// Its HMI lists it, whichever controller answers.
		pairWait(t, n+"'s alarm list to show it, with the task named", 10*time.Second, func() bool {
			rec, sum, ok := r.listed(n, PairLeadMovingAlarmID)
			return ok && rec.State == alarm.AckActive && sum.Worst == alarm.Critical && strings.Contains(rec.Name, "task main took longer than")
		})
	}
}

// A pair that only reads and alarms, with no output at all, is paged for
// just the same: nautilus.scan-stall never says a word there, as no output
// went unsent (#2106 review).
//
// The mutant lead_moving_needs_outputs turns it red.
func TestPairLeadMovingPagesWithoutOutputs(t *testing.T) {
	testPairFiles = func(a, b, w string) fstest.MapFS {
		files := leadMovingFiles(a, b, w)
		y := string(files["nautilus.yaml"].Data)
		if !strings.Contains(y, "{ name: Lamp, role: output,") {
			t.Fatal("the project's output is not where this test takes it out")
		}
		y = strings.Replace(y, "{ name: Lamp, role: output,", "{ name: Lamp, role: state,", 1)
		files["nautilus.yaml"] = &fstest.MapFile{Data: []byte(y)}
		return files
	}
	t.Cleanup(func() { testPairFiles = nil })
	d := slowDriver{read: &atomic.Int64{}, hot: &atomic.Bool{}, sent: &atomic.Int64{}}
	r := newPairRigFull(t, func(_ string, p *project.Project) { p.Runtime.Driver = d }, nil)
	r.leader()
	d.read.Store(int64(pairLease * 13 / 10))
	pairWait(t, "a page from each controller", 30*time.Second, func() bool {
		return r.leadMovingPages(t, "a")[1] > 0 && r.leadMovingPages(t, "b")[1] > 0
	})
	for _, n := range []string{"a", "b"} {
		if !r.hasWarning(n, "the lead keeps moving") {
			t.Errorf("%s's /api/cluster warnings do not say so: %q", n, r.nodes[n].m.q.Status().Warnings)
		}
		if _, up := r.stallRecord(n); up {
			t.Errorf("%s says outputs are not being sent; the project has none", n)
		}
	}
	if n := d.sent.Load(); n != 0 {
		t.Errorf("%d output pushes from a project with no output", n)
	}
}
