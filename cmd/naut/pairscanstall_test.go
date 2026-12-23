package main

import (
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
)

// slowDriver is a field driver whose read takes as long as the test says:
// a main scan of a known length, whatever the machine's speed.
type slowDriver struct {
	read *atomic.Int64 // ns
	hot  *atomic.Bool
	sent *atomic.Int64 // output pushes, over both members
}

func (d slowDriver) ReadInputs() (nio.Values, error) {
	time.Sleep(time.Duration(d.read.Load()))
	return nio.Values{"Level": 1.0, "Hot": d.hot.Load()}, nil
}

func (d slowDriver) WriteOutputs(nio.Values) error { d.sent.Add(1); return nil }

// scanStallFiles is the leaderless project with an output, so a scan has
// something to send, and an alarm on an input the driver raises.
func scanStallFiles(a, b, w string) fstest.MapFS {
	files := leaderlessFiles(a, b, w)
	y := string(files["nautilus.yaml"].Data)
	y = strings.Replace(y, "tags:\n", "tags:\n  - { name: Hot, role: input, type: BOOL, init: false }\n  - { name: Lamp, role: output, type: DINT, init: 0 }\n", 1)
	y = strings.Replace(y, "    - { id: Trip, tag: Trip }\n", "    - { id: Trip, tag: Trip }\n    - { id: Hot, tag: Hot, priority: high, class: system }\n", 1)
	files["nautilus.yaml"] = &fstest.MapFile{Data: []byte(y)}
	files["main.st"] = &fstest.MapFile{Data: []byte("PROGRAM Main\nVAR_EXTERNAL Lamp : DINT; END_VAR\nLamp := Lamp + 1;\nEND_PROGRAM\n")}
	return files
}

// stallRecord is member n's scan-stall alarm.
func (r *pairRig) stallRecord(n string) (rec alarm.Record, cond bool) {
	rec, _ = r.nodes[n].eng.Lookup(ScanStallAlarmID)
	return rec, rec.Cond
}

// A pair whose every main scan runs past its bound sends no outputs, and
// says so (#2096): the alarm, naming the task, its own limit and the
// lease; the same line in /api/cluster's warnings; and pages, for this
// alarm and for the project's own. A lead that moves keeps all three.
//
// The mutants scan_stall_unwatched (no alarm, no warning) and
// owed_look_never (nobody paged) turn it red.
func TestPairScanStallIsAlarmedAndPages(t *testing.T) {
	testPairFiles = scanStallFiles
	t.Cleanup(func() { testPairFiles = nil })
	d := slowDriver{read: &atomic.Int64{}, hot: &atomic.Bool{}, sent: &atomic.Int64{}}
	r := newPairRigFull(t, func(_ string, p *project.Project) { p.Runtime.Driver = d }, nil)
	first := r.leader()
	terms := func() [2]uint64 { return [2]uint64{r.nodes["a"].m.q.Term(), r.nodes["b"].m.q.Term()} }
	led := terms()
	pairWait(t, "an output push while the scans are fast", 10*time.Second, func() bool { return d.sent.Load() > 0 })
	for _, n := range []string{"a", "b"} {
		if _, on := r.stallRecord(n); on || r.hasWarning(n, "outputs are not being sent") {
			t.Fatalf("%s reports a scan stall with fast scans", n)
		}
	}

	d.read.Store(int64(pairLease * 7 / 10)) // past the bound (a quarter of the lease) and a look
	var on string
	pairWait(t, "the scan-stall alarm on the leader", 20*time.Second, func() bool {
		for _, n := range []string{"a", "b"} {
			if _, up := r.stallRecord(n); up {
				on = n
				return true
			}
		}
		return false
	})
	rec, _ := r.stallRecord(on)
	for _, want := range []string{"outputs are not being sent", "task main took longer than " + (pairLease / 4).String(), "redundancy.lease, now " + pairLease.String()} {
		if !strings.Contains(rec.Name, want) {
			t.Errorf("the alarm reads %q, want it to say %q", rec.Name, want)
		}
	}
	if rec.Priority != alarm.High || !rec.State.Unacked() {
		t.Errorf("the alarm: priority %v, state %v; want high, unacknowledged", rec.Priority, rec.State)
	}
	if !r.hasWarning(on, rec.Name) {
		t.Errorf("%s's /api/cluster warnings do not say what its alarm says: %q", on, r.nodes[on].m.q.Status().Warnings)
	}
	paged := func(id string) int { return r.pages(t, "a", id, false) + r.pages(t, "b", id, false) }
	pairWait(t, "a page for the scan stall", 20*time.Second, func() bool { return paged(ScanStallAlarmID) > 0 })
	d.hot.Store(true)
	pairWait(t, "a page for the project's own alarm", 20*time.Second, func() bool { return paged("Hot") > 0 })

	// Only the leader pages, and each alarm once. (On a loaded machine the
	// lead may move meanwhile, and the next leader pages again.)
	time.Sleep(pairLease)
	if a, b := r.pages(t, first, "", false), r.pages(t, other(first), "", false); terms() == led && (a != 2 || b != 0) {
		t.Errorf("%s led throughout: %d pages from it and %d from the standby, want 2 and 0", first, a, b)
	}

	// That controller stops: the other has the same slow scans, and says so
	// itself. (r.leader waits for a steady leader, which these scans never
	// give.)
	stand := other(on)
	r.nodes[on].crash()
	pairWait(t, "the scan-stall alarm on the new leader", 30*time.Second, func() bool {
		_, up := r.stallRecord(stand)
		return up && r.hasWarning(stand, "outputs are not being sent")
	})
	pairWait(t, "the new leader's page", 20*time.Second, func() bool { return r.pages(t, stand, ScanStallAlarmID, false) > 0 })
}
