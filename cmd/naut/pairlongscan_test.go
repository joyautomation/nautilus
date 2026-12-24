package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
)

// A pair whose scans run past the leader's own limit (a quarter of the
// lease) and up to the lease (#2141): the write gate shuts in every scan.

// longScanFiles is a pair of one task whose scan computes for Busy ms.
// Op is an operator's setpoint, retained; Mode is one no program reads,
// not retained.
func longScanFiles(a, b, w string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml": &fstest.MapFile{Data: []byte(fmt.Sprintf(`name: pairlongscan
retain: {}
tasks:
  - program: main.st
    scan: 300ms
tags:
  - { name: Busy, role: setpoint, init: 0 }
  - { name: Op, role: setpoint, init: 1 }
  - { name: Mode, role: state, init: 1 }
  - { name: N, role: state, init: 0 }
redundancy:
  peers:
    a: %s
    b: %s
  witness: %s
  lease: %s
`, a, b, w, pairLease))},
		"main.st": &fstest.MapFile{Data: []byte(`PROGRAM Main
VAR_EXTERNAL Busy : DINT; N : DINT; END_VAR
VAR clk : LOCAL_TIME; began : DINT; ms : DINT; i : DINT; x : DINT; END_VAR
clk();
began := ((clk.HOUR * 60 + clk.MINUTE) * 60 + clk.SECOND) * 1000 + clk.MILLISECOND;
ms := began;
WHILE (ms - began + 86400000) MOD 86400000 < Busy DO
  FOR i := 1 TO 20000 DO x := x + 1; IF x > 1000 THEN x := 0; END_IF; END_FOR;
  clk();
  ms := ((clk.HOUR * 60 + clk.MINUTE) * 60 + clk.SECOND) * 1000 + clk.MILLISECOND;
END_WHILE;
N := N + 1;
END_PROGRAM
`)},
	}
}

// writeUntilTaken writes through the tag API, as an operator does, until
// a controller answers 204, and names it.
func (r *pairRig) writeUntilTaken(t *testing.T, tag string, v int) (by string) {
	t.Helper()
	pairWait(t, fmt.Sprintf("%s = %d to be taken", tag, v), 15*time.Second, func() bool {
		for _, n := range []string{"a", "b"} {
			if !r.nodes[n].m.q.IsLeader() {
				continue
			}
			code, _, _ := r.call(n, "POST", "/api/tags", fmt.Sprintf(`{"name":%q,"value":%d}`, tag, v))
			if code == http.StatusNoContent {
				by = n
				return true
			}
		}
		return false
	})
	return by
}

// With scans of 0.7 of the lease the lead stays. The standby stays in sync,
// and a write the leader answered 204 stands after the leader is killed,
// retained or not. stream_by_the_write_gate and ack_by_the_write_gate turn
// it red.
func TestPairLongScansKeepAnAcknowledgedWrite(t *testing.T) {
	testPairFiles = longScanFiles
	t.Cleanup(func() { testPairFiles = nil })
	r := newPairRigFull(t, nil, nil)
	lead := r.leader()
	r.shadowed(t, lead)
	r.set(t, lead, "Busy", int(pairLease/time.Millisecond)*7/10)
	n := r.num(lead, "N")
	pairWait(t, "four long scans", 15*time.Second, func() bool { return r.num(lead, "N") >= n+4 })

	lead = r.writeUntilTaken(t, "Op", 42)
	if by := r.writeUntilTaken(t, "Mode", 7); by != lead {
		t.Fatalf("setup: the lead moved from %s to %s between two writes", lead, by)
	}
	stand := other(lead)
	n = r.num(lead, "N")
	pairWait(t, "three scans after the write", 15*time.Second, func() bool { return r.num(lead, "N") >= n+3 })
	s := r.streamStatus(stand)
	t.Logf("before the kill the standby is %s, its image %d ms old (%s)", s.State, s.AgeMs, s.Detail)
	if s.State != "in-sync" {
		t.Errorf("the standby is %s (%s), want in-sync", s.State, s.Detail)
	}
	r.nodes[lead].crash()
	pairWait(t, "the new leader's takeover", 15*time.Second, func() bool {
		s := r.streamStatus(stand)
		return s != nil && s.Takeover != ""
	})
	s = r.streamStatus(stand)
	t.Logf("takeover %s (%s), image %d ms old", s.Takeover, s.TakeoverCold, s.TakeoverImageAgeMs)
	if s.Takeover != "hot" {
		t.Errorf("takeover %q (%s), want hot", s.Takeover, s.TakeoverCold)
	}
	if v := r.num(stand, "Op"); v != 42 {
		t.Errorf("Op %d on the new leader, want 42: the write was answered 204", v)
	}
	if v := r.num(stand, "Mode"); v != 7 {
		t.Errorf("Mode %d on the new leader, want 7: the write was answered 204", v)
	}
}

// heldDriver is a member's field driver whose read waits while held is
// set: a main scan that ends when the test says so.
type heldDriver struct {
	held, in atomic.Bool
	sent     atomic.Int64
}

func (d *heldDriver) ReadInputs() (nio.Values, error) {
	for d.held.Load() {
		d.in.Store(true)
		time.Sleep(time.Millisecond)
	}
	d.in.Store(false)
	return nio.Values{"Level": 1.0, "Hot": false}, nil
}

func (d *heldDriver) WriteOutputs(nio.Values) error { d.sent.Add(1); return nil }

// hold keeps the driver's next read, and the scan it is in, from ending.
func (d *heldDriver) hold(t *testing.T) {
	t.Helper()
	d.held.Store(true)
	pairWait(t, "a scan to be held", 5*time.Second, d.in.Load)
}

func newHeldRig(t *testing.T) (*pairRig, map[string]*heldDriver) {
	t.Helper()
	testPairFiles = scanStallFiles
	t.Cleanup(func() { testPairFiles = nil })
	ds := map[string]*heldDriver{"a": {}, "b": {}}
	t.Cleanup(func() { ds["a"].held.Store(false); ds["b"].held.Store(false) })
	return newPairRigFull(t, func(n string, p *project.Project) { p.Runtime.Driver = ds[n] }, nil), ds
}

// lastSent is the last image s's leader side sent, and lastAcked the last
// its standby acknowledged.
func (s *pairStream) lastSent() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sentSeq
}

func (s *pairStream) lastAcked() uint64 {
	s.markMu.Lock()
	defer s.markMu.Unlock()
	return s.acks.acked
}

// taken is the newest image this standby applied.
func (s *pairStream) taken() (term, seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.term, s.seq
}

// A leader whose own slow scan shut its write gate sends its standby the
// image of that scan's end and takes the acknowledgement, and nothing
// else passes: no output reaches the field, and a client's write is
// refused (#2141).
func TestPairAShutWriteGatePassesOnlyTheStateStream(t *testing.T) {
	r, ds := newHeldRig(t)
	try := func() (done bool) {
		lead := r.leader()
		r.shadowed(t, lead)
		s, q, d := r.nodes[lead].m.stream, r.nodes[lead].m.q, ds[lead]
		ok := r.healthy(lead)
		defer ok.Store(true)
		term := q.Term()
		d.hold(t)
		defer d.held.Store(false)
		ok.Store(false) // what Liveness says of that scan, until the lease ends
		pairWait(t, "the write gate to shut", 5*time.Second, func() bool { return !q.IsLeader() })
		seq, sent := s.lastSent(), d.sent.Load()
		if code, body, _ := r.call(lead, "POST", "/api/tags", `{"name":"SP","value":5}`); code != http.StatusServiceUnavailable {
			t.Fatalf("a write with the gate shut: %d %s, want 503", code, body)
		}
		if got := r.get(lead, "SP"); got == "5" {
			t.Fatal("a write with the gate shut landed")
		}
		d.held.Store(false)
		for q.Node().StreamGate(term) && s.lastAcked() <= seq {
			time.Sleep(time.Millisecond)
		}
		if q.IsLeader() {
			t.Fatal("setup: the write gate opened again")
		}
		if n := d.sent.Load(); n != sent {
			t.Fatalf("%d output pushes with the gate shut", n-sent)
		}
		return s.lastAcked() > seq
	}
	// The lease runs out within a second of the last renewal: a slow
	// machine gets more than one try.
	for i := 0; i < 5; i++ {
		if try() {
			return
		}
	}
	t.Fatal("no image of the slow scan's end was sent and acknowledged while the lease held")
}

// A leader whose lease ends in the middle of a scan sends no image of that
// scan's end and takes no acknowledgement. The standby refuses such a late
// image too while it sees no live lease, and once it has seen an image of a
// later term (#2141). Between the two, with the same peer elected again and
// no image of the new term seen yet, only the sender's own term check
// (StreamGate) keeps the old term's image out. For a standby that has led
// itself, see TestImageTermBoundAcrossADeposedLeader in quorum.
// stream_sends_unled turns the sender's part red, stream_old_term_applied
// the refusal with no live lease.
func TestPairALateImageOfAnEndedLeaseIsNotTaken(t *testing.T) {
	r, ds := newHeldRig(t)
	lead := r.leader()
	stand := other(lead)
	r.shadowed(t, lead)
	ls, ss, q := r.nodes[lead].m.stream, r.nodes[stand].m.stream, r.nodes[lead].m.q
	leadOK, standOK := r.healthy(lead), r.healthy(stand)
	standOK.Store(false) // it does not campaign, so its stream stays connected
	term := q.Term()
	ds[lead].hold(t)
	leadOK.Store(false)
	pairWait(t, "the lease to end in the scan", 5*time.Second, func() bool { return !q.HoldsLease() })
	time.Sleep(pairLease / 4) // the standby's view of that lease ends a moment later
	if !ss.following() {
		t.Fatal("setup: the standby follows no stream")
	}
	ack := func(epoch, seq uint64) int {
		w := httptest.NewRecorder()
		ls.serveAck(w, httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"epoch":%d,"seq":%d}`, epoch, seq))))
		return w.Code
	}
	seq := ls.lastSent()
	if code := ack(term, seq); code != http.StatusServiceUnavailable {
		t.Errorf("an acknowledgement after the lease ended: %d, want 503", code)
	}
	tookTerm, tookSeq := ss.taken()
	lamp := r.num(lead, "Lamp") // the program counts its scans in it
	ds[lead].held.Store(false)
	pairWait(t, "the held scan to end", 5*time.Second, func() bool { return r.num(lead, "Lamp") > lamp })
	time.Sleep(200 * time.Millisecond)
	if got := ls.lastSent(); got != seq {
		t.Errorf("the old leader sent image %d after its lease ended (the last before: %d)", got, seq)
	}

	// The late image itself, put to the standby.
	late, err := r.nodes[lead].rt.ImageNow()
	if err != nil {
		t.Fatal(err)
	}
	late.Term, late.Seq, late.Build = term, tookSeq+100, ls.build
	refused := func(when string) {
		t.Helper()
		wasTerm, wasSeq := ss.taken()
		ss.take(late, time.Now(), 100, 1)
		if gotTerm, gotSeq := ss.taken(); gotTerm == term && gotSeq == late.Seq {
			t.Errorf("%s: the standby took the late image (it stood at %d, %d)", when, wasTerm, wasSeq)
		}
	}
	refused("with no live lease")
	if a, b := ss.taken(); a != tookTerm || b != tookSeq {
		t.Errorf("the standby stands at (%d, %d), want (%d, %d) as before the lease ended", a, b, tookTerm, tookSeq)
	}

	// The same controller leads again, in a later term.
	leadOK.Store(true)
	r.waitLeads(t, lead)
	if q.Term() <= term {
		t.Fatalf("setup: term %d after %d", q.Term(), term)
	}
	r.shadowed(t, lead)
	refused("in a later term")
	if code := ack(term, ls.lastSent()); code != http.StatusConflict {
		t.Errorf("an acknowledgement of the ended term: %d, want 409", code)
	}
}

// A frame copy is waited for as long as a scan can take within a lease,
// and from a 4 s lease on for less than the standby waits for an image (2
// leases and 1 s).
func TestCaptureWaitCoversAScanOfALease(t *testing.T) {
	for _, l := range []time.Duration{time.Second, 4 * time.Second, 15 * time.Second, time.Minute} {
		if w := captureWait(l); w < l || l >= 4*time.Second && w >= 2*l+time.Second {
			t.Errorf("lease %s: a copy is waited for %s", l, w)
		}
	}
}
