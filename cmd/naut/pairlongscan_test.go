package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/quorum"
	"github.com/joyautomation/nautilus/quorum/node"
	"github.com/joyautomation/nautilus/runtime"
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

// With scans of 0.7 of the lease the lead stays and the standby stays in
// sync. A 204 does not promise that the standby holds the write. A write
// that reached it survives a hot takeover, and a retained tag's write
// survives any takeover, once streamed. A cold takeover sets a tag that is
// not retained back to its initial value. The takeover here may go cold
// only because the old leader's last word was that the standby was behind.
// stream_by_the_write_gate turns it red.
func TestPairLongScansKeepAnAcknowledgedWrite(t *testing.T) {
	testPairFiles = longScanFiles
	t.Cleanup(func() { testPairFiles = nil })
	r := newPairRigFull(t, nil, nil)
	lead := r.leader()
	r.shadowed(t, lead)
	busy := int(pairLease/time.Millisecond) * 7 / 10
	r.set(t, lead, "Busy", busy)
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
	was := r.nodes[stand].rt.LastTakeover().At
	r.nodes[lead].crash()
	s = r.tookOverSince(t, stand, was)
	t.Logf("takeover %s (%s), image %d ms old", s.Takeover, s.TakeoverCold, s.TakeoverImageAgeMs)
	mode := 7
	// A broken stream or acknowledgement would go cold for this same reason,
	// so only the in-sync check before the kill guards against one here.
	switch {
	case s.Takeover == "hot":
	case s.Takeover == "cold" && strings.Contains(s.TakeoverCold, coldWhy(quorum.ColdNotCurrent)):
		mode = 1 // its initial value
	default:
		t.Errorf("takeover %q (%s), want hot, or cold: %s", s.Takeover, s.TakeoverCold, coldWhy(quorum.ColdNotCurrent))
	}
	if v := r.num(stand, "Busy"); v != busy {
		t.Errorf("Busy %d on the new leader, want %d: it is retained", v, busy)
	}
	if v := r.num(stand, "Op"); v != 42 {
		t.Errorf("Op %d on the new leader, want 42: it is retained and was streamed", v)
	}
	if v := r.num(stand, "Mode"); v != mode {
		t.Errorf("Mode %d on the new leader after a %s takeover, want %d", v, s.Takeover, mode)
	}
}

// tookOverSince waits for n's first takeover after the one at was: it may
// have led before the test's leader did.
func (r *pairRig) tookOverSince(t *testing.T, n string, was time.Time) *leader.StreamStatus {
	t.Helper()
	pairWait(t, "the new leader's takeover", 15*time.Second, func() bool { return r.nodes[n].rt.LastTakeover().At.After(was) })
	return r.streamStatus(n)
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

// longScans has the leader's main scan compute for busy.
func (r *pairRig) longScans(t *testing.T, busy time.Duration) (lead string) {
	t.Helper()
	lead = r.leader()
	r.shadowed(t, lead)
	r.set(t, lead, "Busy", int(busy/time.Millisecond))
	n := r.num(lead, "N")
	pairWait(t, "four long scans", 15*time.Second, func() bool { return r.num(lead, "N") >= n+4 })
	return lead
}

// A write the leader answers 204 in the middle of a scan, and that reached
// the standby, stands after a hot takeover from a leader that died before
// that scan ended: a retained tag, one that is not, and one the program
// itself counts up in that scan. The image that carries it is sent during
// the scan. With a pause between the scans, and with scans back to back.
func TestPairAWriteDuringAScanStandsWhenTheLeaderDiesInThatScan(t *testing.T) {
	for _, busy := range []time.Duration{pairLease * 7 / 10, pairLease * 4 / 10} {
		t.Run(busy.String(), func(t *testing.T) {
			testPairFiles = longScanFiles
			t.Cleanup(func() { testPairFiles = nil })
			r := newPairRigFull(t, nil, nil)
			lead := r.longScans(t, busy)
			stand := other(lead)
			ls, ss := r.nodes[lead].m.stream, r.nodes[stand].m.stream
			scans := func() uint64 { return r.nodes[lead].rt.TaskProgram(runtime.MainTaskName).Status().Scans }
			// try writes in a scan and reports whether two images made
			// after the write reached the standby before that scan ended.
			try := func(v int) bool {
				at := scans()
				pairWait(t, "a scan to end", 5*time.Second, func() bool { return scans() > at })
				if busy > 300*time.Millisecond+pairLease/10 {
					time.Sleep(200 * time.Millisecond) // the pause until the next one begins
				}
				at = scans()
				time.Sleep(20 * time.Millisecond)
				for tag, v := range map[string]int{"Op": v, "Mode": v, "N": 1000 * v} {
					if code, body, _ := r.call(lead, "POST", "/api/tags", fmt.Sprintf(`{"name":%q,"value":%d}`, tag, v)); code != http.StatusNoContent {
						t.Logf("%s: %d %s", tag, code, body)
						return false
					}
				}
				seq := ls.lastSent()
				for scans() == at {
					if _, got := ss.taken(); got >= seq+2 {
						ls.m.streamStop() // a power cut: the scan's end sends nothing
						return scans() == at
					}
					time.Sleep(time.Millisecond)
				}
				return false
			}
			v := 0
			for i := 1; v == 0 && i <= 6; i++ {
				if try(i) {
					v = i
				}
			}
			if v == 0 {
				t.Fatal("no image of a write reached the standby before the scan it came in ended")
			}
			was := r.nodes[stand].rt.LastTakeover().At
			r.nodes[lead].crash()
			s := r.tookOverSince(t, stand, was)
			t.Logf("takeover %s (%s), image %d ms old", s.Takeover, s.TakeoverCold, s.TakeoverImageAgeMs)
			if s.Takeover != "hot" {
				t.Errorf("takeover %q (%s), want hot", s.Takeover, s.TakeoverCold)
			}
			if got := r.num(stand, "Op"); got != v {
				t.Errorf("Op %d on the new leader, want %d", got, v)
			}
			if got := r.num(stand, "Mode"); got != v {
				t.Errorf("Mode %d on the new leader, want %d", got, v)
			}
			if got := r.num(stand, "N"); got < 1000*v || got > 1000*v+50 {
				t.Errorf("N %d on the new leader, want it counted on from %d", got, 1000*v)
			}
		})
	}
}

// A pair in sync whose scans turn longer than the lease: here a write the
// leader answered 204 in a scan is on the next leader. A 204 does not
// promise it: Mode is not retained, so a cold takeover would lose it.
// (Only the first move is checked: the takeovers after it can go cold.)
func TestPairAWriteStandsWithScansOverTheLease(t *testing.T) {
	testPairFiles = longScanFiles
	t.Cleanup(func() { testPairFiles = nil })
	r := newPairRigFull(t, nil, nil)
	lead := r.leader()
	r.shadowed(t, lead)
	r.set(t, lead, "Busy", int(pairLease/time.Millisecond)*13/10)
	lead = r.writeUntilTaken(t, "Mode", 7)
	next := other(lead)
	s := r.tookOverSince(t, next, r.nodes[next].rt.LastTakeover().At)
	t.Logf("takeover %s (%s), image %d ms old", s.Takeover, s.TakeoverCold, s.TakeoverImageAgeMs)
	if got := r.num(next, "Mode"); got != 7 {
		t.Errorf("Mode %d on the next leader, want 7", got)
	}
}

// A standby of an earlier nautilus asks for the formats it reads, and is
// sent the newest of them in the middle of a scan too: the frames it knows,
// of a kind it knows. (It takes the retained values from them.) This checks
// the leader's side: no older binary reads them here.
func TestPairLongScanImagesInTheFormatsAnOlderStandbyAsksFor(t *testing.T) {
	testPairFiles = longScanFiles
	t.Cleanup(func() { testPairFiles = nil })
	r := newPairRigFull(t, nil, nil)
	lead := r.longScans(t, pairLease*7/10)
	stand := r.nodes[other(lead)]
	client, url, token := stand.m.stream.client, stand.m.stream.url, stand.m.o.Token
	stand.crash() // the older one stands in for it
	for _, c := range []struct {
		asks string
		want byte
	}{{"1,2,3", 3}, {"", 1}} {
		func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set(node.TokenHeader, token)
			if c.asks != "" {
				req.Header.Set(streamFormatsHeader, c.asks)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("formats %q: %s", c.asks, resp.Status)
			}
			begun, seq := r.nodes[lead].rt.TaskProgram(runtime.MainTaskName).Status().Scans, uint64(0)
			for n := 0; n < 12; n++ {
				var hdr [9]byte
				if _, err := io.ReadFull(resp.Body, hdr[:]); err != nil {
					t.Fatal(err)
				}
				body := make([]byte, binary.BigEndian.Uint32(hdr[5:]))
				if _, err := io.ReadFull(resp.Body, body); err != nil {
					t.Fatal(err)
				}
				var img runtime.Image
				if err := runtime.DecodeImage(body, &img); err != nil || hdr[0] != streamImage || img.Format != c.want {
					t.Fatalf("formats %q: frame %q, format %d, %v; want an image of format %d", c.asks, hdr[0], img.Format, err, c.want)
				}
				if img.Seq <= seq || !strings.Contains(string(img.Retain), `"Op":`) {
					t.Fatalf("image %d after %d, retain %s", img.Seq, seq, img.Retain)
				}
				seq = img.Seq
			}
			if got := r.nodes[lead].rt.TaskProgram(runtime.MainTaskName).Status().Scans - begun; got > 6 {
				t.Errorf("formats %q: 12 images took %d scans, want some in the middle of one", c.asks, got)
			}
		}()
	}
}
