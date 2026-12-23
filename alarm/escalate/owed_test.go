package escalate

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// owe raises TT1 and has the scan's look find the gate shut, as a scan
// long enough to shut its own gate does (#2096).
func owe(t *testing.T) *rig {
	t.Helper()
	r := newRig(t, true)
	r.set("TT1", true)
	r.advance(2 * time.Second)
	r.gate.Store(false)
	r.eng.Evaluate()
	r.d.Tick(r.now)
	r.d.Drain()
	if got := r.sent(); len(got) != 0 {
		t.Fatalf("sent %v with the gate shut", got)
	}
	return r
}

func TestOwedLookPagesOnceTheGateOpens(t *testing.T) {
	r := owe(t)
	r.gate.Store(true)
	r.d.LookOwed()
	r.d.Drain()
	if got := r.sent(); len(got) != 2 {
		t.Fatalf("sent %v once the gate opened, want level 1 to both on call", got)
	}
	r.d.LookOwed() // nothing owed any more
	r.d.Drain()
	if got := r.sent(); len(got) != 2 {
		t.Fatalf("sent %v: a second owed look paged again", got)
	}
}

// With the gate shut nothing leaves, and the look is still owed.
func TestOwedLookWaitsForTheGate(t *testing.T) {
	r := owe(t)
	r.d.LookOwed()
	r.d.Drain()
	if got := r.sent(); len(got) != 0 {
		t.Fatalf("sent %v with the gate shut", got)
	}
	r.gate.Store(true)
	r.d.LookOwed()
	r.d.Drain()
	if got := r.sent(); len(got) != 2 {
		t.Fatalf("sent %v, want the look still owed once the gate opened", got)
	}
}

// A look owed in one term is never the next leadership's first look: that
// one has evaluated nothing yet. It pages after its own scan.
func TestOwedLookIsNotTheNextLeaderships(t *testing.T) {
	r := owe(t)
	r.term.Store(2)
	r.gate.Store(true)
	r.d.LookOwed()
	r.d.Drain()
	if got := r.sent(); len(got) != 0 {
		t.Fatalf("sent %v in term 2 before its first evaluation", got)
	}
	r.run(2 * time.Second)
	if got := r.sent(); len(got) != 2 {
		t.Fatalf("sent %v after term 2's own scans, want level 1", got)
	}
}

// A page leaves only from the controller that leads, in the term that
// queued it: one queued behind a slow send stays when the gate shuts, or
// the term moves with the gate open again.
func TestAQueuedPageLeavesOnlyFromTheLeader(t *testing.T) {
	for name, lose := range map[string]func(r *rig){
		"gate shut":  func(r *rig) { r.gate.Store(false) },
		"term moved": func(r *rig) { r.term.Store(2) },
	} {
		t.Run(name, func(t *testing.T) {
			r := owe(t)
			h := &holdChannel{rec: r.email, started: make(chan struct{}), release: make(chan struct{})}
			r.d.channels["email"] = h
			r.gate.Store(true)
			r.d.LookOwed() // queues level 1's two emails
			<-h.started    // the first is leaving
			lose(r)
			close(h.release)
			r.d.Drain()
			if got := r.sent(); len(got) != 1 {
				t.Fatalf("sent %v: want only the page already leaving", got)
			}
		})
	}
}

// The next Tick with the gate open looks at once, though less than Every
// has passed since the one that found it shut: that one looked at nothing.
// The pair's side dispatcher has no LookOwed timer and relies on it.
func TestALookThatFoundTheGateShutSpendsNoInterval(t *testing.T) {
	r := owe(t)
	r.gate.Store(true)
	r.advance(100 * time.Millisecond)
	r.eng.Evaluate()
	r.d.Tick(r.now)
	r.d.Drain()
	if got := r.sent(); len(got) != 2 {
		t.Fatalf("sent %v a tenth of a second after the gate opened, want level 1", got)
	}
}

// A leader whose every scan shuts its gate sends between them, and counts
// what fails: the shut gate at each Tick ends the count only once the lease
// is gone too.
func TestFailingCountsOnWhileTheLeaseIsHeld(t *testing.T) {
	var holds atomic.Bool
	holds.Store(true)
	r := newRigWith(t, true, func(o *Options) { o.Holds = holds.Load })
	r.sms.SetErr(errors.New("provider down"))
	r.set("TT1", true)
	r.set("DR1", true)
	for range 31 * 60 {
		r.advance(time.Second)
		r.gate.Store(false) // the scan ran past its limit
		r.eng.Evaluate()
		r.d.Tick(r.now)
		r.gate.Store(true) // and ended
		r.d.LookOwed()
		r.d.Drain()
	}
	if !r.d.AnyFailing() {
		t.Fatal("three sends in a row failed on a leader with slow scans, and Failing never rose")
	}
	r.gate.Store(false)
	r.eng.Evaluate()
	r.advance(time.Second)
	r.d.Tick(r.now)
	if !r.d.AnyFailing() {
		t.Fatal("a shut gate ended the count though the lease is held")
	}
	holds.Store(false) // the lease runs out with the look still owed
	r.d.LookOwed()
	if r.d.AnyFailing() || len(r.d.Failing()) != 0 {
		t.Fatal("a controller that lost the lease still reports a failing channel")
	}
}
