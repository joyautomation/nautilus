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

// The lead-moving condition: two losses of the lease within the stall's
// window, while the stall is reported; it ends a window after the last
// loss, or with the report (#2103).
func TestLeadMoves(t *testing.T) {
	t0 := time.Unix(1_800_000_000, 0)
	slow := []runtime.StalledTask{{Name: "main", Bound: time.Second, Window: time.Minute}}
	long := []runtime.StalledTask{{Name: "main", Bound: time.Second, Window: 5 * time.Minute}}
	type look struct {
		at     time.Duration
		holds  bool
		term   uint64
		stalls []runtime.StalledTask
		want   bool
	}
	for _, c := range []struct {
		name  string
		looks []look
	}{
		{"the lead stays", []look{{0, true, 5, slow, false}, {time.Second, true, 5, slow, false}, {50 * time.Second, true, 5, slow, false}}},
		{"one loss is a takeover", []look{{0, true, 5, slow, false}, {time.Second, false, 5, slow, false}, {2 * time.Second, false, 5, slow, false}}},
		{"a standby loses nothing", []look{{0, false, 0, slow, false}, {time.Second, false, 0, slow, false}, {2 * time.Second, true, 7, slow, false}}},
		{"two losses, then a window without one", []look{{0, true, 5, slow, false}, {time.Second, false, 5, slow, false},
			{2 * time.Second, true, 7, slow, false}, {3 * time.Second, false, 7, slow, true},
			{63 * time.Second, false, 7, slow, true}, {64 * time.Second, false, 7, slow, false}}},
		{"lost and won again between two looks", []look{{0, true, 5, slow, false}, {time.Second, true, 7, slow, false}, {2 * time.Second, true, 9, slow, true}}},
		{"two losses further apart than the window", []look{{0, true, 5, slow, false}, {time.Second, false, 5, slow, false},
			{2 * time.Second, true, 7, slow, false}, {62 * time.Second, false, 7, slow, false}}},
		{"a slow task's longer window", []look{{0, true, 5, long, false}, {time.Second, false, 5, long, false},
			{2 * time.Second, true, 7, long, false}, {200 * time.Second, false, 7, long, true}}},
		{"no scan stall", []look{{0, true, 5, nil, false}, {time.Second, false, 5, nil, false},
			{2 * time.Second, true, 7, nil, false}, {3 * time.Second, false, 7, nil, false}}},
		{"the stall is reported after the losses, and ends", []look{{0, true, 5, nil, false}, {time.Second, false, 5, nil, false},
			{2 * time.Second, true, 7, nil, false}, {3 * time.Second, false, 7, nil, false},
			{4 * time.Second, false, 7, slow, true}, {5 * time.Second, false, 7, nil, false}}},
	} {
		var l leadMoves
		for i, k := range c.looks {
			if got := l.look(t0.Add(k.at), k.holds, k.term, k.stalls); got != k.want {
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
// The mutant lead_moving_none (nobody is paged) turns it red.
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

	led := terms()
	d.read.Store(int64(pairLease * 7 / 10))
	pairWait(t, "a page for the scan stall", 20*time.Second, func() bool {
		return r.pages(t, "a", ScanStallAlarmID, false)+r.pages(t, "b", ScanStallAlarmID, false) > 0
	})
	time.Sleep(2 * project.PairAlarmEvery)
	for _, n := range []string{"a", "b"} {
		// On a loaded machine the lead may have moved.
		if p := r.leadMovingPages(t, n); terms() == led && len(p) != 0 {
			t.Errorf("%s paged the lead-moving alarm (%v) while the lead stayed", n, p)
		}
	}

	d.read.Store(int64(pairLease * 13 / 10))
	pairWait(t, "a page at each level from each controller", 40*time.Second, func() bool {
		a, b := r.leadMovingPages(t, "a"), r.leadMovingPages(t, "b")
		return a[1] > 0 && a[2] > 0 && b[1] > 0 && b[2] > 0
	})
	led = terms()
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
		for _, want := range []string{"the lead keeps moving", "outputs may not be sent", "other alarms may not be paged", "task main took longer than", "redundancy.lease, now " + pairLease.String()} {
			if !strings.Contains(rec.Name, want) {
				t.Errorf("%s's alarm reads %q, want it to say %q", n, rec.Name, want)
			}
		}
		if !r.hasWarning(n, rec.Name) {
			t.Errorf("%s's /api/cluster warnings do not say what its alarm says: %q", n, r.nodes[n].m.q.Status().Warnings)
		}
		if _, ok := r.nodes[n].eng.Lookup(PairLeadMovingAlarmID); ok {
			t.Errorf("%s has the alarm in the scan's engine, which pages nobody here", n)
		}
	}
}
