package escalate

import (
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
