package modbus

import (
	"context"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/fence"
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
	for i := range m.Sources {
		m.Sources[i].RetryMin, m.Sources[i].RetryMax = 100*time.Millisecond, 100*time.Millisecond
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
	time.Sleep(500 * time.Millisecond) // one dial per 100 ms step: about 5 (one per source would be 15)
	if n := w.dialCount() - before; n > 7 {
		t.Errorf("%d dials in 500 ms while down, want one per backoff step for the link (≤ 7), not one per source", n)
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
// declared dead, and it reconnects once for all three. With a 100 ms
// timeout it takes about 1.2 s (12 timeouts); the bound is 4 s (40) for
// loaded runners.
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
	deadline := t0.Add(4 * time.Second)
	for w.dialCount() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("the link was not declared dead within 4 s (40 timeouts) of every unit going silent (dials %d)", w.dialCount())
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("declared dead after %v", time.Since(t0))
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

func newHandRig(t *testing.T, m Manifest, opts ...Option) *handRig {
	t.Helper()
	r := &handRig{w: &wireLog{}, h: map[string]*linkConn{}, sv: map[string]*source{}}
	d, err := New(m, append([]Option{WithDialer(r.w.dial)}, opts...)...)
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
	time.Sleep(20 * time.Millisecond)
	// Three writes queued behind the read (by hand: a source's loop has one
	// request out at a time, but three sources' writes queue the same way).
	for i := range 3 {
		wg.Add(1)
		go func() { defer wg.Done(); writeSingleRegister(ctx, r.h["A"], 1, uint16(10+i), 1) }()
		time.Sleep(20 * time.Millisecond)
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
		m.Sources[i].RetryMin, m.Sources[i].RetryMax = 50*time.Millisecond, 50*time.Millisecond
	}
	d, err := New(m, WithScanRate(10*time.Millisecond), WithScanClass("slow", time.Hour), WithTagClass("slow", "VA"), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	// Three cuts: A's own idle check (every second) lands within 100 ms
	// of B's loss by chance about one time in ten, so all three only
	// pass by chance about once in a thousand runs.
	for range 3 {
		waitFor(t, "online", func() bool { return online(d, "A", "B") })
		time.Sleep(300 * time.Millisecond) // past quietCloseAfter: A wakes only for its idle check
		w.cut()
		waitFor(t, "B offline", func() bool { return offline(d, "B") })
		t0 := time.Now()
		waitFor(t, "A offline", func() bool { return offline(d, "A") })
		if lag := time.Since(t0); lag > 100*time.Millisecond {
			t.Errorf("A went offline %v after B: it waited for its own idle check", lag)
		}
		w.restore()
	}
}

// ── review fixes ──────────────────────────────────────────────────────────

// A unit that misses its fenced send budget every time resets the link
// each time it writes; the reset does not start the ladder over even
// though the others answered, so the resets slow to one per RetryMax
// instead of one per RetryMin + budget.
func TestLinkFencedResetsClimbTheLadder(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetSilent(true) // never answers its keep-alive
	srv.Unit(2).SetHolding(0, 2)
	w := &wireLog{}
	a := unitSource("A", srv.Addr(), 1, 500*time.Millisecond)
	b := unitSource("B", srv.Addr(), 2, 500*time.Millisecond)
	for _, s := range []*Source{&a, &b} {
		s.RetryMin, s.RetryMax = 50*time.Millisecond, 800*time.Millisecond
	}
	d, err := New(Manifest{
		Sources: []Source{a, b},
		Tags: []TagBinding{polled("B"),
			{Name: "KA", Source: "A", Table: TableHolding, Address: 9, Format: "uint16", Writable: true, WriteOnly: true, Rewrite: 30 * time.Millisecond}},
	}, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	d.SetSendGate(func() (bool, time.Duration, uint64) { return true, 60 * time.Millisecond, 1 })
	startDriver(t, d)
	d.WriteOutputs(nio.Values{"KA": int64(1)}) // a keep-alive is sent at the baseline
	time.Sleep(2500 * time.Millisecond)
	if n := w.dialCount(); n > 8 {
		t.Errorf("%d dials in 2.5 s: the fenced resets kept the ladder at RetryMin", n)
	}
}

// When the line clears a write is passed by at most one clean read.
func TestLinkWriteIsPassedByOneCleanRead(t *testing.T) {
	l := &hostLink{members: map[*source]bool{{}: true, {}: true}, conn: newTCPConn(newScript(nil), 0)}
	wr := &waiter{kind: turnWrite, seq: 1, ready: make(chan struct{})}
	c1 := &waiter{kind: turnClean, seq: 2, ready: make(chan struct{})}
	c2 := &waiter{kind: turnClean, seq: 3, ready: make(chan struct{})}
	l.waiters = []*waiter{wr, c1, c2}
	l.scheduleLocked()
	if !c1.granted {
		t.Fatal("the first clean read did not go first")
	}
	l.busy = false
	l.scheduleLocked()
	if !wr.granted || c2.granted {
		t.Errorf("after one clean read the write did not go (write %v, second clean %v)", wr.granted, c2.granted)
	}
}

// A request whose context ended before it went out is not a connection
// failure, fenced or not: the write reports errNotSent and the link stays.
func TestLinkNotStartedIsNotAFailure(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2)
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, time.Second), unitSource("B", srv.Addr(), 2, time.Second)},
		Tags:    []TagBinding{polled("A"), polled("B")},
	})
	h := r.h["A"]
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	ctx = fence.WithDevice(ctx, "A")
	fctx, fcancel := fence.Context(context.Background(), time.Now().Add(-time.Millisecond))
	defer fcancel()
	for _, c := range []context.Context{ctx, fctx} {
		_, err := h.l.do(c, h, h.l.conn, 1, FCWriteSingleRegister, u16pair(5, 1))
		if !errors.Is(err, errNotSent) {
			t.Errorf("err %v, want errNotSent", err)
		}
	}
	if !h.l.alive(h.epoch) {
		t.Error("the link failed for a request that never went out")
	}
}

// A replace recorded after Stop does not leave its pre-attached source on
// the link: the last real detach closes the connection.
func TestLinkReplaceAfterStopLeavesNoMember(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	w := &wireLog{}
	d, err := New(Manifest{Sources: []Source{unitSource("A", srv.Addr(), 1, time.Second)}, Tags: []TagBinding{polled("A")}},
		WithScanRate(10*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d.Start(ctx)
	waitFor(t, "online", func() bool { return online(d, "A") })
	l := d.bySource["A"].link.Load()
	d.Stop()
	if err := d.ReplaceSource(unitSource("A", srv.Addr(), 2, time.Second), []TagBinding{polled("A")}, ReplaceOptions{}); err != nil {
		t.Fatal(err)
	}
	if n := l.sources.Load(); n != 0 {
		t.Errorf("%d sources still on the link after Stop and a replace", n)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.conn != nil {
		t.Error("the connection is still open")
	}
}

// A quiet redial forgets the old connection's timeouts: they say nothing
// about the new one, whose heard starts at zero.
func TestLinkQuietRedialForgetsTimeouts(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2)
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, time.Second), unitSource("B", srv.Addr(), 2, time.Second)},
		Tags:    []TagBinding{polled("A"), polled("B")},
	})
	h := r.h["A"]
	l := h.l
	l.mu.Lock()
	l.timedOut[1] = time.Now()
	c := l.conn
	l.mu.Unlock()
	if err := l.redialQuiet(h, c); err != nil {
		t.Fatal(err)
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.timedOut) != 0 {
		t.Errorf("timeouts kept across a quiet redial: %v", l.timedOut)
	}
}

// A park while the link's dial hangs (a black-holed host) is prompt: the
// dial is the link's, not the parking source's.
func TestLinkParkDuringADialIsPrompt(t *testing.T) {
	dialing := make(chan struct{}, 1)
	hang := func(ctx context.Context, addr string) (net.Conn, error) {
		select {
		case dialing <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	src := unitSource("A", "192.0.2.1:502", 1, 3*time.Second)
	src.Enable = "A_EN"
	d, err := New(Manifest{Sources: []Source{src}, Tags: []TagBinding{polled("A")}}, WithDialer(hang))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	<-dialing
	t0 := time.Now()
	d.WriteOutputs(nio.Values{"A_EN": false})
	waitFor(t, "parked", func() bool { return d.Health().Sources[0].State == "parked" })
	if el := time.Since(t0); el > time.Second {
		t.Errorf("parked %v after the enable fell: it waited for the dial", el)
	}
}

// A source joining a link the device closed while idle looks before it
// sends: the link redials quietly and nobody takes an outage.
func TestLinkJoinAfterAnIdleCloseIsQuiet(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	srv.Unit(2).SetHolding(0, 2)
	ic := newIdleCloser(t, srv.Addr(), 200*time.Millisecond)
	b := unitSource("B", ic.addr(), 2, time.Second)
	b.Enable = "B_EN"
	d, err := New(Manifest{
		Sources: []Source{unitSource("A", ic.addr(), 1, time.Second), b},
		Tags:    []TagBinding{polled("A"), polled("B")},
	}, WithScanRate(10*time.Millisecond), WithScanClass("slow", time.Hour), WithTagClass("slow", "VA"))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B") })
	d.WriteOutputs(nio.Values{"B_EN": true}) // the baseline
	d.WriteOutputs(nio.Values{"B_EN": false})
	waitFor(t, "B parked", func() bool { return offline(d, "B") })
	time.Sleep(300 * time.Millisecond) // the device hangs up the quiet connection
	d.WriteOutputs(nio.Values{"B_EN": true})
	waitFor(t, "B back", func() bool { return online(d, "B") })
	if v, _ := d.ReadInputs(); v["A__Outages"] != int64(0) {
		t.Errorf("A__Outages %v: B's join sent into the closed connection", v["A__Outages"])
	}
}

// A source offline by no-answer on a shared link holds its writes until
// its probe is answered: none goes on the line meanwhile. A press raised
// while it was offline is dropped when it comes back.
func TestLinkOfflineUnitHoldsItsWrites(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 1)
	dead := srv.Unit(2)
	dead.SetHolding(0, 2)
	w := &wireLog{}
	b := unitSource("B", srv.Addr(), 2, 50*time.Millisecond)
	b.RetryMin, b.RetryMax = 100*time.Millisecond, 100*time.Millisecond
	d, err := New(Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, 50*time.Millisecond), b},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "SP", Source: "B", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true},
			{Name: "GO", Source: "B", Table: TableCoil, Address: 1, Writable: true, WriteOnly: true, Event: true}},
	}, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "online", func() bool { return online(d, "A", "B") })
	d.WriteOutputs(nio.Values{"SP": int64(0), "GO": false}) // the baseline: write-only, so sent once
	waitFor(t, "the baseline written", func() bool {
		return w.count(2, FCWriteSingleRegister, 5) == 1 && w.count(2, FCWriteSingleCoil, 1) == 1
	})
	dead.SetSilent(true)
	waitFor(t, "B offline", func() bool { return offline(d, "B") })
	d.WriteOutputs(nio.Values{"SP": int64(7), "GO": true})
	time.Sleep(300 * time.Millisecond)
	if n := w.count(2, FCWriteSingleRegister, 5) + w.count(2, FCWriteSingleCoil, 1); n != 2 {
		t.Errorf("%d writes to the dead unit while it was offline", n-2)
	}
	dead.SetSilent(false)
	waitFor(t, "B back and its setpoint written", func() bool { return online(d, "B") && dead.Holding(5) == 7 })
	time.Sleep(100 * time.Millisecond)
	if dead.Coil(1) {
		t.Error("the press raised while B was offline went out late")
	}
}

// A press waits for the line at most one Timeout: past that it is dropped
// and counted, never sent late, and not asked for again.
func TestLinkPressDoesNotWaitPastItsTimeout(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2).SetLatency(800 * time.Millisecond)
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, 200*time.Millisecond), unitSource("B", srv.Addr(), 2, 300*time.Millisecond)},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "GO", Source: "A", Table: TableCoil, Address: 1, Writable: true, WriteOnly: true, Event: true}},
	})
	r.timeOut(t, "B") // the line is held until ~600 ms
	sa := r.sv["A"]
	sa.pending["GO"], sa.written["GO"] = true, true
	if !r.d.flushWrites(context.Background(), sa, r.h["A"]) {
		t.Fatal("the flush reports a broken connection")
	}
	if n := r.w.count(1, FCWriteSingleCoil, 1); n != 0 {
		t.Errorf("the press went out %d times after waiting past its timeout", n)
	}
	sa.mu.Lock()
	defer sa.mu.Unlock()
	if _, kept := sa.written["GO"]; sa.dropped != 1 || !kept {
		t.Errorf("dropped %d, written kept %v: want the press dropped and counted, not asked for", sa.dropped, kept)
	}
}

// A press dropped for a busy line is visible to an operator: one log line
// per press naming its source, tag and "line busy", and the count in the
// source's health (SourceHealth.DroppedEvents, which the device card and
// the status page show).
func TestLinkDroppedPressIsLoggedAndCounted(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2).SetLatency(800 * time.Millisecond)
	logs := &syncBuf{}
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, 200*time.Millisecond), unitSource("B", srv.Addr(), 2, 300*time.Millisecond)},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "GO", Source: "A", Table: TableCoil, Address: 1, Writable: true, WriteOnly: true, Event: true},
			{Name: "GO2", Source: "A", Table: TableCoil, Address: 2, Writable: true, WriteOnly: true, Event: true}},
	}, WithLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo}))))
	r.timeOut(t, "B")
	sa := r.sv["A"]
	for _, n := range []string{"GO", "GO2"} {
		sa.pending[n], sa.written[n] = true, true
	}
	r.d.flushWrites(context.Background(), sa, r.h["A"])
	out := logs.String()
	for _, tag := range []string{"GO", "GO2"} {
		want := "line busy"
		var line string
		for _, l := range strings.Split(out, "\n") {
			if strings.Contains(l, "tag="+tag) {
				line = l
			}
		}
		if !strings.Contains(line, want) || !strings.Contains(line, "source=A") {
			t.Errorf("no log line naming source A, tag %s and %q:\n%s", tag, want, out)
		}
	}
	if got := r.d.Health().Sources[0].DroppedEvents; got != 2 {
		t.Errorf("DroppedEvents = %d, want 2", got)
	}
}

// A dial that fails is the link's one attempt, reported to every source on
// it: each counts the retry and has had its first attempt (InputsReady).
func TestLinkFailedDialIsReportedToEverySource(t *testing.T) {
	w := &wireLog{down: true}
	m := Manifest{
		Sources: []Source{unitSource("A", "127.0.0.1:9", 1, time.Second), unitSource("B", "127.0.0.1:9", 2, time.Second), unitSource("C", "127.0.0.1:9", 3, time.Second)},
		Tags:    []TagBinding{polled("A"), polled("B"), polled("C")},
	}
	for i := range m.Sources {
		m.Sources[i].RetryMin, m.Sources[i].RetryMax = 2*time.Second, 2*time.Second
	}
	d, err := New(m, WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "every source told of the failed dial", func() bool {
		for _, h := range d.Health().Sources {
			if h.Retries == 0 {
				return false
			}
		}
		return d.InputsReady()
	})
	if n := w.dialCount(); n != 1 {
		t.Errorf("%d dials for the first attempt, want the link's one", n)
	}
}

// ── re-check fixes ────────────────────────────────────────────────────────

// A polled unit whose fenced keep-alive reset the shared link reads first
// on the next connection, and holds its writes while it does not answer:
// one reset, not one per reconnect, and the others stay online.
func TestLinkSuspectUnitReadsBeforeItWrites(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetSilent(true)
	srv.Unit(2).SetHolding(0, 2)
	w := &wireLog{}
	a := unitSource("A", srv.Addr(), 1, 500*time.Millisecond)
	b := unitSource("B", srv.Addr(), 2, 500*time.Millisecond)
	for _, s := range []*Source{&a, &b} {
		s.RetryMin, s.RetryMax = 50*time.Millisecond, 800*time.Millisecond
	}
	d, err := New(Manifest{
		Sources: []Source{a, b},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "KA", Source: "A", Table: TableHolding, Address: 9, Format: "uint16", Writable: true, WriteOnly: true, Rewrite: 30 * time.Millisecond}},
	}, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	d.SetSendGate(func() (bool, time.Duration, uint64) { return true, 60 * time.Millisecond, 1 })
	startDriver(t, d)
	d.WriteOutputs(nio.Values{"KA": int64(1)}) // a keep-alive is sent at the baseline
	waitFor(t, "the first reset", func() bool { return w.dialCount() >= 2 })
	time.Sleep(2 * time.Second)
	if n := w.dialCount(); n > 2 {
		t.Errorf("%d dials: the silent unit's keep-alive reset the link at every reconnect", n)
	}
	if !online(d, "B") {
		t.Error("B is not online")
	}
}

// A lone source keeps the rule it always had: a connection that answered
// starts the ladder over after any loss, a fenced reset included. The
// ladder is first climbed by refused dials; after a healthy connection,
// one fenced reset redials at RetryMin, not at the height it had reached.
func TestLinkLoneSourceFencedResetRestartsTheLadder(t *testing.T) {
	srv := newSlave(t)
	u := srv.Unit(1)
	u.SetHolding(0, 1)
	w := &wireLog{down: true}
	a := unitSource("A", srv.Addr(), 1, time.Second)
	a.RetryMin, a.RetryMax = 50*time.Millisecond, 5*time.Second
	d, err := New(Manifest{
		Sources: []Source{a},
		Tags: []TagBinding{polled("A"),
			{Name: "CMD", Source: "A", Table: TableHolding, Address: 9, Format: "uint16", Writable: true, WriteOnly: true}},
	}, WithScanRate(20*time.Millisecond), WithDialer(w.dial))
	if err != nil {
		t.Fatal(err)
	}
	d.SetSendGate(func() (bool, time.Duration, uint64) { return true, 60 * time.Millisecond, 1 })
	startDriver(t, d)
	waitFor(t, "the ladder climbed", func() bool { return w.dialCount() >= 5 }) // 50, 100, 200, 400: next 800 ms
	w.restore()
	waitFor(t, "online", func() bool { return online(d, "A") })
	d.WriteOutputs(nio.Values{"CMD": int64(0)}) // the baseline: write-only, sent once
	waitFor(t, "the baseline written", func() bool { return u.Holding(9) == 0 && w.count(1, FCWriteSingleRegister, 9) == 1 })
	u.SetLatency(100 * time.Millisecond) // the next write misses its 60 ms budget
	n0 := w.dialCount()
	d.WriteOutputs(nio.Values{"CMD": int64(5)})
	waitFor(t, "the reset", func() bool { return offline(d, "A") })
	t0 := time.Now()
	waitFor(t, "the redial", func() bool { return w.dialCount() > n0 })
	if el := time.Since(t0); el > 400*time.Millisecond {
		t.Errorf("redialled %v after the reset: the ladder did not start over for a connection that answered", el)
	}
}

// Stop during the first dial is not a failure of the device's: after a new
// Start the source has had no attempt yet (InputsReady stays false).
func TestLinkStopDuringTheFirstDialIsNoAttempt(t *testing.T) {
	hang := func(ctx context.Context, addr string) (net.Conn, error) { <-ctx.Done(); return nil, ctx.Err() }
	d, err := New(Manifest{Sources: []Source{unitSource("A", "192.0.2.1:502", 1, 5*time.Second)}, Tags: []TagBinding{polled("A")}}, WithDialer(hang))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.Start(ctx)
	time.Sleep(50 * time.Millisecond)
	d.Stop()
	cancel()
	startDriver(t, d)
	time.Sleep(100 * time.Millisecond)
	if d.InputsReady() {
		t.Error("InputsReady after a restart with nothing read: the cancelled dial was reported as the first attempt")
	}
}

// With the line held, a write already passed by one clean read drains
// next, ahead of another clean read.
func TestLinkHeldWriteIsPassedByOneCleanRead(t *testing.T) {
	c := newTCPConn(newScript(nil), 0)
	c.outstanding = []abandoned{{txid: 1, expires: time.Now().Add(time.Hour)}}
	l := &hostLink{members: map[*source]bool{{}: true, {}: true}, conn: c}
	wr := &waiter{kind: turnWrite, seq: 1, ready: make(chan struct{})}
	c1 := &waiter{kind: turnClean, seq: 2, ready: make(chan struct{})}
	c2 := &waiter{kind: turnClean, seq: 3, ready: make(chan struct{})}
	l.waiters = []*waiter{wr, c1, c2}
	l.scheduleLocked()
	if !c1.granted {
		t.Fatal("the first clean read did not drain first")
	}
	l.busy = false
	l.scheduleLocked()
	if !wr.granted || c2.granted {
		t.Errorf("after one clean read the write did not drain next (write %v, second clean %v)", wr.granted, c2.granted)
	}
}

// A read inside a write turn (a bit's read-modify-write) whose context
// ended before it went out reports errNotSent: the write was not sent.
func TestLinkRMWReadNotStartedIsNotSent(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1)
	srv.Unit(2)
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, time.Second), unitSource("B", srv.Addr(), 2, time.Second)},
		Tags:    []TagBinding{polled("A"), polled("B")},
	})
	h := r.h["A"]
	err := h.l.exclusive(context.Background(), h, func(c conn) error {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := readRegisters(ctx, c, 1, FCReadHoldingRegisters, 0, 1)
		return err
	})
	if !errors.Is(err, errNotSent) || !h.l.alive(h.epoch) {
		t.Errorf("err %v, link alive %v: want errNotSent and the link kept", err, h.l.alive(h.epoch))
	}
}

// lateCtx is a context whose deadline has passed while its Err has not yet
// caught up: the lag ctxDeadlinePassed exists for.
type lateCtx struct{ context.Context }

func (lateCtx) Deadline() (time.Time, bool) { return time.Now().Add(-time.Second), true }
func (lateCtx) Done() <-chan struct{}       { return nil }
func (lateCtx) Err() error                  { return nil }

// #1662: a read granted the turn after its deadline passed, before its
// context's Err said so, got (nil conn, nil error) back from turn, and
// hostLink.do dereferenced the nil. It must be an error, and the turn must
// be given back (the next read goes through).
func TestLinkTurnReadPastDeadlineWithLaggingErrIsAnError(t *testing.T) {
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 7)
	srv.Unit(2)
	const to = 200 * time.Millisecond
	r := newHandRig(t, Manifest{
		Sources: []Source{unitSource("A", srv.Addr(), 1, to), unitSource("B", srv.Addr(), 2, to)},
		Tags:    []TagBinding{polled("A"), polled("B")},
	})
	h := r.h["A"]
	for _, kind := range []turnKind{turnRead, turnClean} {
		c, _, err := h.l.turn(lateCtx{context.Background()}, h, kind)
		if err == nil || c != nil {
			t.Fatalf("kind %d: turn returned conn %v, err %v: want a nil conn and an error", kind, c, err)
		}
	}
	// The turn went back: another read is granted and answered.
	if _, err := readRegisters(context.Background(), h, 1, FCReadHoldingRegisters, 0, 1); err != nil {
		t.Fatalf("a read after the late ones: %v", err)
	}
}
