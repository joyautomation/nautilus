package node

import (
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/quorum"
)

// yieldTo makes leader l's log unsynced and stuck and waits for its peer
// to lead.
func (c *cluster) yieldTo(l quorum.NodeID) quorum.NodeID {
	c.t.Helper()
	o := c.other(l)
	c.ctl[l].logUnsynced.Store(true)
	c.ctl[l].logStuck.Store(true)
	c.waitFor("the synced peer to lead", leases(20), func() bool { return c.leader() == o })
	return o
}

// A yield is known as one at the new leader, and with it whether the
// leadership given up was a start that had only just begun; one that ran
// longer than a hello interval is not. A failover after the yield is a
// failover. yield_untold and yield_start_unbounded turn it red.
func TestLoopbackATakeoverFromAYieldIsKnownAsOne(t *testing.T) {
	t.Run("a brief start", func(t *testing.T) { testYieldKnown(t, false) })
	t.Run("a long solo", func(t *testing.T) { testYieldKnown(t, true) })
}

func testYieldKnown(t *testing.T, long bool) {
	c, l := logCluster(t)
	e := c.elector(l)
	e.mu.Lock()
	e.tookOver.Store(false) // a start, whichever way the pair settled
	e.ledAt = e.now()
	if long {
		e.ledAt = e.ledAt.Add(-helloEvery(e.o.Lease) - time.Second)
	}
	e.mu.Unlock()
	o := c.yieldTo(l)
	if y, brief := c.elector(o).FromYield(); !y || brief == long {
		t.Fatalf("the takeover from a yield reads yielded %v, brief start %v", y, brief)
	}
	if long {
		return
	}
	c.ctl[l].logUnsynced.Store(false)
	c.ctl[l].logStuck.Store(false)
	c.steady(o, 4)
	c.kill(o)
	c.waitFor("the survivor to lead", leases(20), func() bool { return c.leader() == l })
	if y, _ := c.elector(l).FromYield(); y || !c.elector(l).IsTakeover() {
		t.Fatal("a failover after a yield reads as a yield")
	}
}

// A yielder's shortest way back to leading is longer than its word
// counts (resignWindow): otherwise a peer that yielded, led again unheard
// and died would read as a yield, a real failover with a wrong name and
// perhaps no alarm (noteFromYield). one_lease_backoff turns it red.
func TestAYielderCannotLeadAgainWithinItsWord(t *testing.T) {
	const lease = time.Second
	c, err := quorum.NewCandidate(quorum.Config{Self: "a", Peer: "b", Witness: "w", Lease: lease, Rho: 0.01, Incarnation: 7, Nonce: 1}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	// lead answers a's campaign at once, its own voter's and the witness's
	// grants a millisecond later.
	lead := func(now quorum.Instant) quorum.Instant {
		for ; now < quorum.Instant(time.Minute); now = now.Add(time.Millisecond) {
			r := c.Tick(now, "", 0, true)
			if r == nil {
				continue
			}
			now = now.Add(time.Millisecond)
			for _, v := range []quorum.NodeID{"a", "w"} {
				c.OnReply(now, quorum.Reply{From: v, To: "a", Term: r.Term, Nonce: r.Nonce, ID: r.ID, Granted: true, Promised: r.Term, Incarnation: 7})
			}
			if !c.Leading(now) {
				t.Fatal("two grants did not make a leader")
			}
			return now
		}
		t.Fatal("never campaigned")
		return 0
	}
	lead(0)
	// The yield: no renewal from here. The word goes until the lease ends.
	end := c.LeaseEnd()
	if back := lead(end).Sub(end); back <= resignWindow*lease {
		t.Fatalf("a yielder leads again %v after its lease, within the %v its word counts", back, resignWindow*lease)
	}
}

// A yield's word never names a later takeover: not once the peer led or
// campaigned again, not when it is old, and not twice. Then the takeover
// is a failover, which pages. yield_word_kept turns it red.
func TestAStaleYieldWordIsAFailover(t *testing.T) {
	c, l := logCluster(t)
	e := c.elector(c.other(l))
	word := func(term string) { e.heardYield(url.Values{"yield": {term}, "yield-start": {"1"}}) }
	e.mu.Lock()
	base := e.peerLed + 1000 // past every term of the running pair
	e.mu.Unlock()
	term := func(n uint64) string { return strconv.FormatUint(base+n, 10) }
	for _, tc := range []struct {
		name string
		then func(now quorum.Instant) quorum.Instant // under mu, after the word of term base+1; returns when the lead is taken
		want bool
	}{
		{"at once", func(now quorum.Instant) quorum.Instant { return now }, true},
		{"after its own late renewal", func(now quorum.Instant) quorum.Instant {
			e.notePeerLeads(quorum.Request{Renewal: true, Term: base + 1, Epoch: base + 1})
			return now
		}, true},
		{"after the peer led again", func(now quorum.Instant) quorum.Instant {
			e.notePeerLeads(quorum.Request{Renewal: true, Term: base + 2, Epoch: base + 2})
			return now
		}, false},
		{"after the peer campaigned again", func(now quorum.Instant) quorum.Instant {
			e.notePeerLeads(quorum.Request{Term: base + 2})
			return now
		}, false},
		{"too late", func(now quorum.Instant) quorum.Instant { return now.Add(resignWindow*e.o.Lease + time.Second) }, false},
	} {
		word(term(1))
		e.mu.Lock()
		e.peerLed = 0 // each case on its own
		e.noteFromYield(tc.then(e.now()), base+9)
		again := e.peerYield
		e.mu.Unlock()
		if y, brief := e.FromYield(); y != tc.want || brief != tc.want {
			t.Errorf("%s: yielded %v, brief start %v; want %v", tc.name, y, brief, tc.want)
		}
		if again.term != 0 {
			t.Errorf("%s: the word is kept for the next leadership", tc.name)
		}
	}
	for _, bad := range []string{"", "0", "-1", "x"} {
		word(bad)
		e.mu.Lock()
		got := e.peerYield.term
		e.mu.Unlock()
		if got != 0 {
			t.Errorf("the word %q is taken as term %d", bad, got)
		}
	}
}
