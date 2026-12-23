package node

import (
	"testing"
	"time"
)

// GateOpenFor counts from the first opening of the gate in the current
// term: through a gate that closed and opened again within it, and afresh
// in a later term. A standby that never led reads 0. What hot-max-age is
// judged on (#2093). gate_opened_at_reopen and gate_opened_of_first_term
// turn it red.
func TestLoopbackGateOpenForCountsFromTheElection(t *testing.T) {
	c := newCluster(t)
	c.startAll()
	c.commission()
	old := c.settledLeader(leases(20))
	e, stand := c.elector(old), c.other(old)
	if d := c.elector(stand).GateOpenFor(); d != 0 {
		t.Fatalf("a standby that never led: its gate has been open %v, want 0", d)
	}
	c.steady(old, 4)
	if !e.HoldsLease() || c.elector(stand).HoldsLease() {
		t.Fatal("the leader holds the lease, the standby does not")
	}

	// The gate closed and open again in one term. A slow machine may let
	// the lease lapse meanwhile: then the term moved, and it is tried again.
	same := false
	for try := 0; try < 5 && !same; try++ {
		c.waitFor(string(old)+" to lead", leases(40), e.IsLeader)
		term, before, at := e.Term(), e.GateOpenFor(), time.Now()
		c.ctl[old].sick.Store(true)
		c.waitFor("the gate to close", leases(4), func() bool { return !e.IsLeader() })
		held := e.HoldsLease()
		c.ctl[old].sick.Store(false)
		for end := time.Now().Add(leases(4)); !e.IsLeader() && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
		}
		if !e.IsLeader() || e.Term() != term {
			c.ctl[stand].sick.Store(true) // the lead back to old
			c.waitFor(string(old)+" to lead again", leases(40), e.IsLeader)
			c.ctl[stand].sick.Store(false)
			time.Sleep(leases(2))
			continue
		}
		same = true
		if !held {
			t.Fatal("its scans shut the gate and it led on in the same term, but it did not hold the lease meanwhile")
		}
		if d, want := e.GateOpenFor(), before+time.Since(at); d < want-200*time.Millisecond || d > want+200*time.Millisecond {
			t.Fatalf("open %v after the gate opened again in term %d, want %v: from the first opening", d, term, want)
		}
	}
	if !same {
		t.Skip("the lease lapsed at every try: this machine is too slow to reopen the gate within a term")
	}

	// A later term counts afresh.
	first := e.Term()
	c.ctl[old].sick.Store(true)
	c.waitFor(string(stand)+" to lead", leases(40), c.elector(stand).IsLeader)
	c.ctl[old].sick.Store(false)
	at := time.Now()
	c.ctl[stand].sick.Store(true)
	c.waitFor(string(old)+" to lead a later term", leases(40), func() bool { return e.IsLeader() && e.Term() > first })
	if d, most := e.GateOpenFor(), time.Since(at); d <= 0 || d > most {
		t.Fatalf("open %v in a term won within the last %v", d, most)
	}
}
