package node

import (
	"context"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/quorum"
)

// StreamGate follows the lease in one term through the leader's own slow
// scans, and is shut by everything else that shuts the write gate (#2141):
// a release, a hand-back, a spare. stream_gate_lease_only turns it red.
func TestLoopbackStreamGateIsShutByAllButSlowScans(t *testing.T) {
	c := newCluster(t)
	c.startAll()
	c.commission()
	id := c.settledLeader(leases(20))
	e := c.elector(id)
	if term := e.Term(); !e.StreamGate(term) || e.StreamGate(term-1) || e.StreamGate(term+1) {
		t.Fatalf("a leader in term %d streams in it %v, in the one before %v, in the one after %v; want only the first", term, e.StreamGate(term), e.StreamGate(term-1), e.StreamGate(term+1))
	}
	if s := c.elector(c.other(id)); s.StreamGate(s.Term()) || s.StreamGate(e.Term()) {
		t.Fatal("a standby streams")
	}

	// held runs shut on a leader and reports the stream's gate with the
	// write gate shut and the lease still held; a slow machine may let the
	// lease lapse meanwhile, and it is tried again.
	held := func(what string, shut func(e *Elector, term uint64), undo func(e *Elector)) bool {
		t.Helper()
		for try := 0; try < 5; try++ {
			e := c.elector(c.settledLeader(leases(40)))
			term := e.Term()
			shut(e, term)
			for end := time.Now().Add(leases(4)); e.IsLeader() && time.Now().Before(end); {
				time.Sleep(time.Millisecond)
			}
			got, ok := e.StreamGate(term), e.gate.Load().end.Sub(e.now()) > e.Fence()
			undo(e)
			if ok {
				return got
			}
		}
		t.Fatalf("%s: the lease lapsed at every try", what)
		return false
	}
	sick := func(e *Elector, v bool) { c.ctl[e.o.Self].sick.Store(v) }
	if !held("slow scans", func(e *Elector, _ uint64) { sick(e, true) }, func(e *Elector) { sick(e, false) }) {
		t.Error("the leader's own slow scan shut the stream too")
	}
	spare := func(v bool) func(e *Elector) {
		return func(e *Elector) {
			e.mu.Lock()
			defer e.mu.Unlock()
			e.spare.Store(v)
			e.publish(e.now())
		}
	}
	if held("a spare", func(e *Elector, _ uint64) { spare(true)(e) }, spare(false)) {
		t.Error("a spare streams")
	}
	if held("a hand-back", func(e *Elector, term uint64) {
		if err := e.HandBack(context.Background(), term, leases(1), "test"); err != nil {
			t.Fatal(err)
		}
	}, func(*Elector) {}) {
		t.Error("a controller that hands the lead back streams")
	}
	if held("a release", func(e *Elector, _ uint64) { e.Release() }, func(*Elector) {}) {
		t.Error("a controller that released the lead streams")
	}
}

// The lease's end shuts the stream when the gate is read, not at the
// elector's next look, and the fence margin before it, as the write gate.
// stream_gate_past_the_lease turns it red.
func TestStreamGateShutsAtTheFenceMargin(t *testing.T) {
	c := newCluster(t)
	c.startAll()
	c.commission()
	id := c.settledLeader(leases(20))
	src := c.elector(id)
	var e Elector // only what the gate reads: no look republishes it
	e.o, e.now = src.o, func() quorum.Instant { return quorum.Instant(time.Hour) }
	at := func(left time.Duration) bool {
		e.gate.Store(&gateState{epoch: 7, end: e.now().Add(left), stream: true})
		return e.StreamGate(7)
	}
	if !at(e.Fence() + time.Millisecond) {
		t.Error("shut with more than the fence margin left")
	}
	for _, left := range []time.Duration{e.Fence(), e.Fence() / 2, 0, -time.Second} {
		if at(left) {
			t.Errorf("open with %s of the lease left, the fence margin is %s", left, e.Fence())
		}
	}
}
