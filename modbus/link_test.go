package modbus

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/modbus/slave"
)

// ── #1531: sources at one address share one link ─────────────────────────

// wire is a dialer that counts dials, logs every request frame with its
// time and unit, and can be cut (every connection closed, dials refused)
// and restored.
type wireLog struct {
	mu     sync.Mutex
	dials  int
	down   bool
	conns  []net.Conn
	frames []wireFrame
}

type wireFrame struct {
	at   time.Time
	unit byte
	fc   byte
	addr uint16
}

func (w *wireLog) dial(ctx context.Context, addr string) (net.Conn, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.dials++
	if w.down {
		return nil, errors.New("link down")
	}
	var d net.Dialer
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	w.conns = append(w.conns, nc)
	return &wireConn{Conn: nc, w: w}, nil
}

type wireConn struct {
	net.Conn
	w *wireLog
}

func (c *wireConn) Write(b []byte) (int, error) {
	if len(b) >= 10 {
		c.w.mu.Lock()
		c.w.frames = append(c.w.frames, wireFrame{at: time.Now(), unit: b[6], fc: b[7], addr: binary.BigEndian.Uint16(b[8:10])})
		c.w.mu.Unlock()
	}
	return c.Conn.Write(b)
}

func (w *wireLog) dialCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dials
}

func (w *wireLog) cut() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.down = true
	for _, c := range w.conns {
		_ = c.Close()
	}
	w.conns = nil
}

func (w *wireLog) restore() {
	w.mu.Lock()
	w.down = false
	w.mu.Unlock()
}

// sent is the first frame (unit, fc, addr) sent at or after t0.
func (w *wireLog) sent(t0 time.Time, unit, fc byte, addr uint16) (time.Time, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, f := range w.frames {
		if !f.at.Before(t0) && f.unit == unit && f.fc == fc && f.addr == addr {
			return f.at, true
		}
	}
	return time.Time{}, false
}

func (w *wireLog) count(unit, fc byte, addr uint16) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, f := range w.frames {
		if f.unit == unit && f.fc == fc && f.addr == addr {
			n++
		}
	}
	return n
}

// unitSource is a source at addr for one unit, with timeout to.
func unitSource(id, addr string, unit uint8, to time.Duration) Source {
	s := fastSource(id, addr)
	s.UnitID = unit
	s.Timeout = to
	return s
}

// polled is a holding register read as V<id>.
func polled(id string) TagBinding {
	return TagBinding{Name: "V" + id, Source: id, Table: TableHolding, Address: 0, Format: "uint16"}
}

func online(d *Driver, ids ...string) bool {
	v, _ := d.ReadInputs()
	for _, id := range ids {
		if v[id+"__Online"] != true {
			return false
		}
	}
	return true
}

func offline(d *Driver, id string) bool {
	v, _ := d.ReadInputs()
	return v[id+"__Online"] == false
}

// The proof (#1531): a device that serves one connection, with three
// polled units and a write-only one behind it. Every source is online and
// Good on the one connection the driver opens, the write lands, and the
// device refused nothing. Before #1531 each source dialled its own, and
// three of the four were refused.
func TestLinkOneConnectionForEveryUnit(t *testing.T) {
	srv := newSlave(t)
	srv.SetMaxConnections(1)
	for u := uint8(1); u <= 3; u++ {
		srv.Unit(u).SetHolding(0, uint16(10*u))
	}
	wo := srv.Unit(4)
	w := &wireLog{}
	m := Manifest{
		Sources: []Source{
			unitSource("A", srv.Addr(), 1, 300*time.Millisecond),
			unitSource("B", srv.Addr(), 2, 300*time.Millisecond),
			unitSource("C", srv.Addr(), 3, 300*time.Millisecond),
			unitSource("D", srv.Addr(), 4, 300*time.Millisecond),
		},
		Tags: []TagBinding{polled("A"), polled("B"), polled("C"),
			{Name: "CMD", Source: "D", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}},
	}
	d, err := New(m, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "every unit read", func() bool {
		v, _ := d.ReadInputs()
		return v["VA"] == int64(10) && v["VB"] == int64(20) && v["VC"] == int64(30) && online(d, "A", "B", "C", "D")
	})
	if q := d.Quality(); len(q) != 0 {
		t.Errorf("quality %v, want every tag Good", q)
	}
	d.WriteOutputs(nio.Values{"CMD": uint16(0)}) // the baseline
	d.WriteOutputs(nio.Values{"CMD": uint16(7)})
	waitFor(t, "the write-only unit's command", func() bool { return wo.Holding(5) == 7 })
	if n := srv.Refused(); n != 0 {
		t.Errorf("the device refused %d connections", n)
	}
	if n := w.dialCount(); n != 1 {
		t.Errorf("%d dials, want one connection for the four sources", n)
	}
	for _, h := range d.Health().Sources {
		if h.LinkSources != 4 {
			t.Errorf("%s: LinkSources %d, want 4", h.ID, h.LinkSources)
		}
	}
}

// A unit that holds the line (its device answers past the timeout) or
// never answers costs only itself: the others stay online on the same
// connection, their reads and writes keep landing behind it, it alone goes
// offline, and the connection is never redialled.
func TestLinkOneUnitHeldOrSilentKeepsTheOthers(t *testing.T) {
	for _, mode := range []string{"held", "silent"} {
		t.Run(mode, func(t *testing.T) {
			srv := newSlave(t)
			srv.SetMaxConnections(1)
			a, b, c := srv.Unit(1), srv.Unit(2), srv.Unit(3)
			a.SetHolding(0, 1)
			b.SetHolding(0, 2)
			c.SetHolding(0, 3)
			w := &wireLog{}
			const to = 200 * time.Millisecond
			m := Manifest{
				Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
				Tags: []TagBinding{polled("A"), polled("B"), polled("C"),
					{Name: "CMD", Source: "A", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}},
			}
			d, err := New(m, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
			if err != nil {
				t.Fatal(err)
			}
			startDriver(t, d)
			waitFor(t, "every unit online", func() bool { return online(d, "A", "B", "C") })
			d.WriteOutputs(nio.Values{"CMD": uint16(0)}) // the baseline

			if mode == "held" {
				c.SetLatency(300 * time.Millisecond) // past its timeout, then it answers
			} else {
				c.SetSilent(true)
			}
			var fell atomic.Int32
			stop := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				for {
					select {
					case <-stop:
						return
					case <-time.After(5 * time.Millisecond):
					}
					if !online(d, "A", "B") {
						fell.Add(1)
					}
				}
			}()
			waitFor(t, "C offline", func() bool { return offline(d, "C") })
			a.SetHolding(0, 41)
			b.SetHolding(0, 42)
			waitFor(t, "A and B read behind the held line", func() bool {
				v, _ := d.ReadInputs()
				return v["VA"] == int64(41) && v["VB"] == int64(42)
			})
			d.WriteOutputs(nio.Values{"CMD": uint16(9)})
			waitFor(t, "A's write behind the held line", func() bool { return a.Holding(5) == 9 })
			time.Sleep(500 * time.Millisecond)
			close(stop)
			<-done
			if n := fell.Load(); n != 0 {
				t.Errorf("A or B was offline %d times while only C did not answer", n)
			}
			if n := w.dialCount(); n != 1 {
				t.Errorf("%d dials, want the one connection kept", n)
			}
			if n := srv.Refused(); n != 0 {
				t.Errorf("refused %d", n)
			}
		})
	}
}

// A gateway's 0x0B for one unit takes only that unit offline.
func TestLinkGatewayNoAnswerOnOneUnit(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	srv.Unit(3).SetHolding(0, 3) // unit 2 is absent: the slave answers 0x0B
	w := &wireLog{}
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, 200*time.Millisecond), unitSource("B", srv.Addr(), 2, 200*time.Millisecond), unitSource("C", srv.Addr(), 3, 200*time.Millisecond)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	}
	d, err := New(m, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "A and C online", func() bool { return online(d, "A", "C") })
	time.Sleep(300 * time.Millisecond)
	if !offline(d, "B") || !online(d, "A", "C") {
		v, _ := d.ReadInputs()
		t.Errorf("online: %v %v %v, want only B offline", v["A__Online"], v["B__Online"], v["C__Online"])
	}
	if n := w.dialCount(); n != 1 {
		t.Errorf("%d dials", n)
	}
}

// The connection lost: every source goes offline by its own path, each
// counting one outage, the others saying who saw it; the link redials once
// per backoff step for all of them, not once per source.
func TestLinkLostTakesEverySourceOfflineAndRedialsOnce(t *testing.T) {
	srv := newSlave(t)
	for u := uint8(1); u <= 3; u++ {
		srv.Unit(u).SetHolding(0, uint16(u))
	}
	w := &wireLog{}
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, 200*time.Millisecond), unitSource("B", srv.Addr(), 2, 200*time.Millisecond), unitSource("C", srv.Addr(), 3, 200*time.Millisecond)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	}
	d, err := New(m, WithScanRate(10*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B", "C") })
	w.cut()
	waitFor(t, "all offline", func() bool { return offline(d, "A") && offline(d, "B") && offline(d, "C") })
	seen := 0
	for _, h := range d.Health().Sources {
		if strings.Contains(h.LastError, "(seen by ") {
			seen++
		}
	}
	if seen < 2 {
		t.Errorf("%d sources name who saw the loss, want the two bystanders: %+v", seen, d.Health().Sources)
	}
	before := w.dialCount()
	time.Sleep(500 * time.Millisecond) // the ladder: 20, 40, 80, 80, ... ms
	if n := w.dialCount() - before; n > 9 {
		t.Errorf("%d dials in 500 ms while down, want one per backoff step for the link (≤ 9), not one per source", n)
	}
	w.restore()
	waitFor(t, "back online", func() bool { return online(d, "A", "B", "C") })
	v, _ := d.ReadInputs()
	for _, id := range []string{"A", "B", "C"} {
		if v[id+"__Outages"] != int64(1) {
			t.Errorf("%s__Outages %v, want 1", id, v[id+"__Outages"])
		}
	}
}

// Case 1 of the clean-resend rule: every unit goes silent. The first
// timeout is the only one sent on a clear line; the rest are blind, and
// are resent alone, so each unit's silence is soon counted, the link is
// declared dead (within 2 s here, about ten periods of the 100 ms
// timeout), and it reconnects once for all three.
func TestLinkAllUnitsSilentReconnectsOnce(t *testing.T) {
	srv := newSlave(t)
	us := []*slave.Unit{srv.Unit(1), srv.Unit(2), srv.Unit(3)}
	w := &wireLog{}
	const to = 100 * time.Millisecond
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	}
	for i := range m.Sources {
		m.Sources[i].RetryMin = 300 * time.Millisecond // room to see one reconnect
		m.Sources[i].RetryMax = 300 * time.Millisecond
	}
	d, err := New(m, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B", "C") })
	t0 := time.Now()
	for _, u := range us {
		u.SetSilent(true)
	}
	deadline := t0.Add(2 * time.Second)
	for w.dialCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the link was not declared dead within 2 s of every unit going silent (dials %d)", w.dialCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if n := w.dialCount(); n != 2 {
		t.Errorf("%d dials at the reconnect, want exactly one redial for the link", n)
	}
	if online(d, "A") || online(d, "B") || online(d, "C") {
		t.Error("a source is still online after the link was declared dead")
	}
}

// Case 2: two dead units next to each other, one live. Both dead ones go
// offline after their counted misses; the live one stays online and Good
// throughout, and the connection is kept.
func TestLinkTwoDeadUnitsOneLive(t *testing.T) {
	srv := newSlave(t)
	live := srv.Unit(1)
	live.SetHolding(0, 1)
	srv.Unit(2).SetSilent(true)
	srv.Unit(3).SetSilent(true)
	w := &wireLog{}
	const to = 100 * time.Millisecond
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	}
	d, err := New(m, WithScanRate(200*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "A online", func() bool { return online(d, "A") })
	var bad atomic.Int32
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			case <-time.After(5 * time.Millisecond):
			}
			if q, ok := d.Quality()["VA"]; ok || !online(d, "A") {
				_ = q
				bad.Add(1)
			}
		}
	}()
	waitFor(t, "B and C offline", func() bool { return offline(d, "B") && offline(d, "C") })
	time.Sleep(500 * time.Millisecond)
	close(stop)
	<-done
	if n := bad.Load(); n != 0 {
		t.Errorf("the live unit was not online and Good %d times", n)
	}
	if n := w.dialCount(); n != 1 {
		t.Errorf("%d dials, want the connection kept", n)
	}
}

// A held line, its unit answering at 2.5× the timeout, is slow, not dead:
// its late replies are frames heard on the link, so the connection is
// never declared dead.
func TestLinkHeldLineIsNeverDead(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	srv.Unit(2).SetHolding(0, 2)
	held := srv.Unit(3)
	w := &wireLog{}
	const to = 100 * time.Millisecond
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	}
	d, err := New(m, WithScanRate(50*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B", "C") })
	held.SetLatency(250 * time.Millisecond)
	time.Sleep(3 * time.Second)
	if n := w.dialCount(); n != 1 {
		t.Errorf("%d dials: a line held 2.5× the timeout was declared dead", n)
	}
}

// A read on a shared link whose block is overdue by more than
// max(rate, Timeout) is Stale while its source is still online: it waits
// behind the others on the line, and its value is not current.
func TestLinkOverdueBlockIsStale(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	slow := srv.Unit(2)
	w := &wireLog{}
	const to = 100 * time.Millisecond
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to)},
		Tags:    []TagBinding{polled("A"), polled("B")},
	}
	d, err := New(m, WithScanRate(50*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B") })
	slow.SetLatency(2 * time.Second) // holds the line well past every timeout
	waitFor(t, "VA Stale while A is online", func() bool {
		v, _ := d.ReadInputs()
		return d.Quality()["VA"] == nio.Stale && v["A__Online"] == true
	})
}

// A same-address replace keeps the connection: no redial, even for a
// source alone on its link (the new one joins before the old one leaves).
func TestLinkReplaceAtTheSameAddressKeepsTheConnection(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(2).SetHolding(0, 2)
	srv.Unit(5).SetHolding(0, 5)
	w := &wireLog{}
	m := Manifest{
		Sources: []Source{unitSource("B", srv.Addr(), 2, 200*time.Millisecond)},
		Tags:    []TagBinding{polled("B")},
	}
	d, err := New(m, WithScanRate(10*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "B") })
	if err := d.ReplaceSource(unitSource("B", srv.Addr(), 5, 200*time.Millisecond), []TagBinding{polled("B")}, ReplaceOptions{}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "B reads unit 5", func() bool { v, _ := d.ReadInputs(); return v["VB"] == int64(5) })
	if n := w.dialCount(); n != 1 {
		t.Errorf("%d dials, want the connection kept across a same-address replace", n)
	}
}

// ── the queue, driven by hand ──────────────────────────────────────────────

// handRig is a driver that is never started: its sources' handles on one
// link are driven by the test, so the order of requests is the test's.
type handRig struct {
	d  *Driver
	w  *wireLog
	h  map[string]*linkConn
	sv map[string]*source
}

func newHandRig(t *testing.T, m Manifest) *handRig {
	t.Helper()
	r := &handRig{w: &wireLog{}, h: map[string]*linkConn{}, sv: map[string]*source{}}
	d, err := New(m, WithDialer(r.w.dial))
	if err != nil {
		t.Fatal(err)
	}
	r.d = d
	for _, s := range d.sources {
		h, err := d.linkOf(s).connect(context.Background(), s)
		if err != nil {
			t.Fatal(err)
		}
		r.h[s.cfg.ID], r.sv[s.cfg.ID] = h, s
	}
	t.Cleanup(func() {
		for _, s := range d.sources {
			d.linkOf(s).detach(s)
		}
	})
	return r
}

// timeOut has id's unit leave a timed-out request outstanding: a read it
// does not answer in time.
func (r *handRig) timeOut(t *testing.T, id string) {
	t.Helper()
	s := r.sv[id]
	_, err := readRegisters(context.Background(), r.h[id], s.cfg.UnitID, FCReadHoldingRegisters, 0, 1)
	var lt *linkTimeout
	if !errors.As(err, &lt) || lt.blind {
		t.Fatalf("%s's read: %v, want a counted no-answer on a kept link", id, err)
	}
}

// The write hold lives in the link's queue, not under the connection's
// lock: while a write waits for a timed-out request to be accounted for,
// another source's read still goes on the wire at once.
func TestLinkReadGoesPastAHeldWrite(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2).SetLatency(600 * time.Millisecond) // holds the line past its timeout
	srv.Unit(3).SetHolding(0, 3)
	const to = 200 * time.Millisecond
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
		Tags: []TagBinding{polled("A"), polled("B"), polled("C"),
			{Name: "CMD", Source: "A", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}},
	})
	r.timeOut(t, "B") // outstanding until its deadline + its timeout
	sa := r.sv["A"]
	sa.pending["CMD"] = uint16(5)
	flushed := make(chan struct{})
	go func() { defer close(flushed); r.d.flushWrites(context.Background(), sa, r.h["A"]) }()
	time.Sleep(30 * time.Millisecond) // the write is held
	t0 := time.Now()
	go readRegisters(context.Background(), r.h["C"], 3, FCReadHoldingRegisters, 0, 1)
	waitFor(t, "C's read on the wire", func() bool { _, ok := r.w.sent(t0, 3, FCReadHoldingRegisters, 0); return ok })
	at, _ := r.w.sent(t0, 3, FCReadHoldingRegisters, 0)
	if lag := at.Sub(t0); lag > 80*time.Millisecond {
		t.Errorf("C's read went on the wire %v after it was asked for: it waited behind the held write", lag)
	}
	<-flushed
	waitFor(t, "the held write lands", func() bool { return srv.Unit(1).Holding(5) == 5 })
}

// A bit's read-modify-write whose write is held reads the register after
// the hold, not before: the value it merges into is current, not a
// Timeout old.
func TestLinkBitWriteRereadsAfterTheHold(t *testing.T) {
	srv := newSlave(t)
	dev := srv.Unit(1)
	srv.Unit(2).SetLatency(500 * time.Millisecond)
	const to = 200 * time.Millisecond
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to)},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "BIT", Source: "A", Table: TableHolding, Address: 7, Format: "bit:3", Writable: true, WriteOnly: true}},
	})
	r.timeOut(t, "B")
	sa := r.sv["A"]
	sa.pending["BIT"] = true
	flushed := make(chan struct{})
	go func() { defer close(flushed); r.d.flushWrites(context.Background(), sa, r.h["A"]) }()
	time.Sleep(80 * time.Millisecond)
	dev.SetHolding(7, 0x0100) // the device's own bit moves during the hold
	<-flushed
	if got := dev.Holding(7); got != 0x0108 {
		t.Errorf("register 7 = %#04x, want 0x0108: the bit merged into a read from before the hold", got)
	}
}

// A write whose send budget runs out while it waits for the line is not
// sent: it is dropped and asked for again, the link is kept and nothing is
// counted against the device.
func TestLinkQueuedWriteOutOfBudgetIsDropped(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2).SetLatency(500 * time.Millisecond)
	const to = 200 * time.Millisecond
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to)},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "CMD", Source: "A", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}},
	})
	r.d.SetSendGate(func() (bool, time.Duration, uint64) { return true, 50 * time.Millisecond, 1 })
	r.timeOut(t, "B")
	l := r.h["A"].l
	l.mu.Lock()
	epoch := l.epoch
	l.mu.Unlock()
	sa := r.sv["A"]
	sa.pending["CMD"] = int64(5)
	sa.written["CMD"] = int64(5)
	if !r.d.flushWrites(context.Background(), sa, r.h["A"]) {
		t.Fatal("the flush reports a broken connection")
	}
	if n := r.w.count(1, FCWriteSingleRegister, 5); n != 0 {
		t.Errorf("%d writes went out after their budget ran out", n)
	}
	if !r.d.OutputsWanted() {
		t.Error("the dropped write is not asked for again")
	}
	sa.mu.Lock()
	_, kept := sa.written["CMD"]
	errs := sa.retries
	sa.mu.Unlock()
	if kept || errs != 0 {
		t.Errorf("written kept %v, retries %d: want the drop forgotten and nothing counted", kept, errs)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.epoch != epoch || l.conn == nil {
		t.Error("the link was taken down by a write that was never sent")
	}
}

// A press whose write gets no reply on a kept link may have fired: it is
// dropped and counted, never sent again; a release takes the not-run path
// and is resent.
func TestLinkTimedOutPressIsDropped(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	srv.Unit(2).SetSilent(true)
	const to = 150 * time.Millisecond
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("P", srv.Addr(), 2, to)},
		Tags: []TagBinding{polled("A"),
			{Name: "Start", Source: "P", Table: TableCoil, Address: 1, Writable: true, WriteOnly: true, Event: true}},
	})
	sp := r.sv["P"]
	sp.pending["Start"], sp.written["Start"] = true, true
	if !r.d.flushWrites(context.Background(), sp, r.h["P"]) {
		t.Fatal("a no-reply on a kept link broke the flush")
	}
	sp.mu.Lock()
	dropped, stuck := sp.dropped, sp.stuck["Start"]
	_, kept := sp.written["Start"]
	sp.mu.Unlock()
	if dropped != 1 || stuck != nil || !kept {
		t.Errorf("dropped %d, stuck %v, written kept %v: want the press dropped once, not retried", dropped, stuck, kept)
	}
	sp.pending["Start"] = false
	r.d.flushWrites(context.Background(), sp, r.h["P"])
	sp.mu.Lock()
	stuck = sp.stuck["Start"]
	sp.mu.Unlock()
	if stuck == nil || stuck.retryAt.IsZero() {
		t.Errorf("the release that got no reply is not set to be resent: %+v", stuck)
	}
	if n := r.w.count(2, FCWriteSingleCoil, 1); n != 2 {
		t.Errorf("%d coil writes, want the press and the release once each", n)
	}
}

// A fenced write that runs past its send deadline resets the shared
// socket: every source on it goes offline and counts the outage, the
// others saying whose deadline it was.
func TestLinkFencedTimeoutResetsEveryone(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	b := srv.Unit(2)
	b.SetHolding(0, 2)
	w := &wireLog{}
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, 500*time.Millisecond), unitSource("B", srv.Addr(), 2, 500*time.Millisecond)},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "CMD", Source: "B", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}},
	}
	for i := range m.Sources {
		m.Sources[i].RetryMin = time.Second // see them offline before the redial
		m.Sources[i].RetryMax = time.Second
	}
	d, err := New(m, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	d.SetSendGate(func() (bool, time.Duration, uint64) { return true, 100 * time.Millisecond, 1 })
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B") })
	d.WriteOutputs(nio.Values{"CMD": uint16(0)}) // the baseline
	b.SetLatency(250 * time.Millisecond)         // past the send budget, inside the timeout
	d.WriteOutputs(nio.Values{"CMD": uint16(3)})
	waitFor(t, "both offline", func() bool { return offline(d, "A") && offline(d, "B") })
	var aErr string
	for _, h := range d.Health().Sources {
		if h.ID == "A" {
			aErr = h.LastError
		}
	}
	if want := "connection reset by B's fenced write deadline"; !strings.Contains(aErr, want) {
		t.Errorf("A's error %q, want %q", aErr, want)
	}
	v, _ := d.ReadInputs()
	if v["A__Outages"] != int64(1) || v["B__Outages"] != int64(1) {
		t.Errorf("outages A %v B %v, want 1 each", v["A__Outages"], v["B__Outages"])
	}
}

// One link per host and port as spelled, the host case-blind.
func TestLinkKey(t *testing.T) {
	if a, b := linkKey(Source{Host: "PLC.local"}), linkKey(Source{Host: "plc.LOCAL", Port: 502}); a != b {
		t.Errorf("%q != %q", a, b)
	}
	if a, b := linkKey(Source{Host: "localhost"}), linkKey(Source{Host: "127.0.0.1"}); a == b {
		t.Errorf("localhost and 127.0.0.1 share a link")
	}
}

// A source offline because its unit does not answer, on a shared link,
// polls only its first due block, once per backoff: its dead blocks do
// not spend the others' line every period.
func TestLinkOfflineUnitProbesOncePerBackoff(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	srv.Unit(2).SetSilent(true)
	w := &wireLog{}
	const to = 50 * time.Millisecond
	b := unitSource("B", srv.Addr(), 2, to)
	b.RetryMin, b.RetryMax = 200*time.Millisecond, 200*time.Millisecond
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), b},
		Tags: []TagBinding{polled("A"),
			{Name: "B0", Source: "B", Table: TableHolding, Address: 0, Format: "uint16"},
			{Name: "B1", Source: "B", Table: TableHolding, Address: 100, Format: "uint16"},
			{Name: "B2", Source: "B", Table: TableHolding, Address: 200, Format: "uint16"}},
	}
	d, err := New(m, WithScanRate(20*time.Millisecond), WithBlockGap(0), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "B offline", func() bool { return offline(d, "B") })
	t0 := time.Now()
	time.Sleep(time.Second)
	w.mu.Lock()
	n := 0
	for _, f := range w.frames {
		if f.unit == 2 && !f.at.Before(t0) {
			n++
		}
	}
	w.mu.Unlock()
	if n > 7 {
		t.Errorf("%d requests to the dead unit in 1 s, want about one per 200 ms backoff", n)
	}
	if !online(d, "A") {
		t.Error("A went offline")
	}
}

// A waiting read is passed by at most N-1 writes (N: the sources on the
// link): writes go first, but cannot starve the reads.
func TestLinkReadIsPassedByAtMostNMinusOneWrites(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2).SetLatency(150 * time.Millisecond) // a request in flight to queue behind
	srv.Unit(3).SetHolding(0, 3)
	const to = time.Second
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	})
	ctx := context.Background()
	go readRegisters(ctx, r.h["B"], 2, FCReadHoldingRegisters, 0, 1) // holds the turn ~150 ms
	time.Sleep(30 * time.Millisecond)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); readRegisters(ctx, r.h["C"], 3, FCReadHoldingRegisters, 0, 1) }()
	time.Sleep(10 * time.Millisecond)
	for i := range 3 {
		wg.Add(1)
		go func() { defer wg.Done(); writeSingleRegister(ctx, r.h["A"], 1, uint16(10+i), 1) }()
		time.Sleep(10 * time.Millisecond)
	}
	wg.Wait()
	read, _ := r.w.sent(time.Time{}, 3, FCReadHoldingRegisters, 0)
	writes := 0
	r.w.mu.Lock()
	for _, f := range r.w.frames {
		if f.fc == FCWriteSingleRegister && f.at.Before(read) {
			writes++
		}
	}
	r.w.mu.Unlock()
	if writes != 2 {
		t.Errorf("the read went after %d writes, want 2 (N-1 for 3 sources)", writes)
	}
}

// A read sent while another unit's timed-out request is outstanding, that
// times out too, is blind: the gateway may have been busy with the other.
// It counts for nothing (no miss, the block not Bad), and the read is
// resent alone: only once nothing is outstanding.
func TestLinkBlindTimeoutCountsForNothing(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	srv.Unit(2).SetLatency(600 * time.Millisecond) // holds the line
	srv.Unit(3).SetHolding(0, 3)
	const to = 200 * time.Millisecond
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	})
	r.timeOut(t, "B") // outstanding from here to ~400 ms; the device answers B at ~600 ms
	sc := r.sv["C"]
	br := sc.blocks[0]
	if !r.d.pollBlock(context.Background(), sc, r.h["C"], br) {
		t.Fatal("a blind timeout broke the connection")
	}
	sc.mu.Lock()
	misses, bad := sc.gwMisses, br.bad
	sc.mu.Unlock()
	if misses != 0 || bad || !br.clean {
		t.Fatalf("after a blind timeout: misses %d, bad %v, clean %v; want nothing counted and a clean resend", misses, bad, br.clean)
	}
	t0 := time.Now()
	if !r.d.pollBlock(context.Background(), sc, r.h["C"], br) {
		t.Fatal("the clean resend broke the connection")
	}
	at, _ := r.w.sent(t0, 3, FCReadHoldingRegisters, 0)
	r.h["C"].l.mu.Lock()
	c := r.h["C"].l.conn
	r.h["C"].l.mu.Unlock()
	if c.outstandingNow() {
		t.Error("still outstanding after the clean resend")
	}
	sc.mu.Lock()
	got := sc.snapshot["VC"]
	sc.mu.Unlock()
	if got != int64(3) {
		t.Errorf("the clean resend read %v (sent %v after asking), want 3", got, at.Sub(t0))
	}
}

// When the line clears, a read waiting to be resent alone goes first,
// ahead of a write that waited longer: other units cannot keep it blind.
// Its worst wait is about one Timeout (the outstanding request's) plus
// the request in flight.
func TestLinkCleanReadGoesFirstWhenTheLineClears(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2).SetLatency(600 * time.Millisecond)
	srv.Unit(3).SetHolding(0, 3)
	const to = 200 * time.Millisecond
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to), unitSource("C", srv.Addr(), 3, to)},
		Tags: []TagBinding{polled("A"), polled("B"), polled("C"),
			{Name: "CMD", Source: "A", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}},
	})
	r.timeOut(t, "B")
	sc, br := r.sv["C"], r.sv["C"].blocks[0]
	r.d.pollBlock(context.Background(), sc, r.h["C"], br) // blind: resent alone next
	if !br.clean {
		t.Fatal("C's read did not time out blind")
	}
	t0 := time.Now()
	sa := r.sv["A"]
	sa.pending["CMD"] = int64(5)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); r.d.flushWrites(context.Background(), sa, r.h["A"]) }()
	time.Sleep(20 * time.Millisecond) // the write waits first
	go func() { defer wg.Done(); r.d.pollBlock(context.Background(), sc, r.h["C"], br) }()
	wg.Wait()
	read, ok1 := r.w.sent(t0, 3, FCReadHoldingRegisters, 0)
	write, ok2 := r.w.sent(t0, 1, FCWriteSingleRegister, 5)
	if !ok1 || !ok2 {
		t.Fatalf("read sent %v, write sent %v", ok1, ok2)
	}
	if !read.Before(write) {
		t.Errorf("the write went %v before the clean read", read.Sub(write))
	}
}

// A source with nothing due when another sees the link break goes offline
// at once, not at its next idle check.
func TestLinkIdleBystanderGoesOfflineAtOnce(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	srv.Unit(2).SetHolding(0, 2)
	w := &wireLog{}
	m := Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, 200*time.Millisecond), unitSource("B", srv.Addr(), 2, 200*time.Millisecond)},
		Tags:    []TagBinding{polled("A"), polled("B")},
	}
	for i := range m.Sources {
		m.Sources[i].RetryMin, m.Sources[i].RetryMax = 2*time.Second, 2*time.Second
	}
	d, err := New(m, WithScanRate(10*time.Millisecond), WithScanClass("slow", time.Hour), WithTagClass("slow", "VA"), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B") })
	time.Sleep(300 * time.Millisecond) // past quietCloseAfter: A wakes only for its idle check
	w.cut()
	waitFor(t, "B offline", func() bool { return offline(d, "B") })
	t0 := time.Now()
	waitFor(t, "A offline", func() bool { return offline(d, "A") })
	if lag := time.Since(t0); lag > 200*time.Millisecond {
		t.Errorf("A went offline %v after B: it waited for its own idle check", lag)
	}
}
