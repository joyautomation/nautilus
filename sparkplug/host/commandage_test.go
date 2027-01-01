package host

// A command is sent within CommandMaxAge of being handed over, or never
// (commandage.go). The clock here is the test's own, so "200 s later" takes
// no time and "within the limit" does not depend on how fast the test runs.

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/sparkplug/internal/linkcut"
)

// testClock stands still until the test advances it: waiting for the driver
// ages nothing.
type testClock struct {
	start time.Time
	ahead atomic.Int64
}

func newTestClock() *testClock { return &testClock{start: time.Now()} }

func (c *testClock) now() time.Time          { return c.start.Add(time.Duration(c.ahead.Load())) }
func (c *testClock) advance(d time.Duration) { c.ahead.Add(int64(d)) }

// lockedBuf is a log the driver writes while the test reads it.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// ageHost is a started host with the default limit, the test's clock, W6 and
// its PLC1 born, and the baseline taken.
type ageHost struct {
	*Driver
	clock *testClock
	w     *stateLog
	log   *lockedBuf
	addr  string
	bd    int64
	edge  mqtt.Client
	birth func()
	die   func()
}

func startAgeHost(t *testing.T, id string, via func(addr string) string, install func(*Driver)) *ageHost {
	t.Helper()
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	hostAddr := addr
	if via != nil {
		hostAddr = via(addr)
	}
	cfg := testConfig(hostAddr, id)
	cfg.NoRebirthOnStart = true
	h := &ageHost{clock: newTestClock(), w: watchHost(t, addr, "watch-"+id, id), log: &lockedBuf{}, addr: addr}
	d, err := New(testManifest(), cfg, WithLogger(slog.New(slog.NewTextHandler(h.log, nil))))
	if err != nil {
		t.Fatal(err)
	}
	if d.cfg.CommandMaxAge != 10*time.Second {
		t.Fatalf("CommandMaxAge = %v when it is not set, want 10s", d.cfg.CommandMaxAge)
	}
	d.ages.clock = h.clock.now
	if install != nil {
		install(d)
	}
	h.Driver = d
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitConnected(t, d)
	edge := edgePublisher(t, addr, "edge-"+id)
	h.edge = edge
	h.birth = func() {
		h.bd++
		birthW6AndPLC1(t, d, edge, h.bd)
	}
	h.die = func() {
		publishPayload(t, edge, "spBv1.0/G/NDEATH/W6", ndeath(h.bd))
		waitForValue(t, d, "W6__Online", func(v any) bool { return v == false })
	}
	h.birth()
	baselineScan(t, d)
	return h
}

// wantCommands flushes, and waits for all the driver has sent.
func (h *ageHost) wantCommands(t *testing.T, why string, want ...float64) {
	t.Helper()
	waitQueuedOnW6(t, h.Driver, 0)
	barrier(t, h.Driver, h.w)
	got := h.w.commands(t)
	if len(got) != len(want) {
		t.Fatalf("commands = %v, want %v: %s", got, want, why)
	}
	for i := range want {
		if got[i] != any(want[i]) {
			t.Fatalf("commands = %v, want %v: %s", got, want, why)
		}
	}
}

func (h *ageHost) wantExpired(t *testing.T, n uint64) {
	t.Helper()
	// The count is raised under the lock and the line logged after it, so
	// wait for both.
	waitUntil(t, "the expiry to be counted and logged", func() bool {
		st := h.Status()
		return st.WriteExpired == n && st.Nodes[0].WriteExpired == n && st.QueuedWrites == 0 &&
			strings.Count(h.log.String(), "commands expired") >= int(n)
	})
	if got := strings.Count(h.log.String(), "commands expired"); got != int(n) {
		t.Fatalf("%d log lines about %d expired commands:\n%s", got, n, h.log.String())
	}
}

// The incident: a command given in a 200 s break used to go out at the birth.
// It expires while the site is still dark, which shows then, and neither the
// birth nor a program that repeats the value each scan sends it. A changed
// value does go out. The tag is not Good while the site has another value.
func TestParkedCommandExpires(t *testing.T) {
	h := startAgeHost(t, "h-age-park", nil, nil)
	h.die()
	writeSpeed(t, h.Driver, 33)
	waitQueuedOnW6(t, h.Driver, 1)
	h.clock.advance(200 * time.Second)
	h.wantExpired(t, 1) // before any birth
	if l := h.log.String(); !strings.Contains(l, "level=WARN") || !strings.Contains(l, "W6_PLC1_Pump_SpeedSP") ||
		!strings.Contains(l, "node=W6") || !strings.Contains(l, "command-max-age=10s") {
		t.Fatalf("the log does not say which command expired:\n%s", l)
	}

	h.birth()
	for range 3 {
		writeSpeed(t, h.Driver, 33)
	}
	h.wantCommands(t, "33 expired, and repeating it is no new command")
	if q := h.Quality()["W6_PLC1_Pump_SpeedSP"]; q == nio.Good {
		t.Fatal("the tag shows the 33 that was never sent as Good")
	}
	writeSpeed(t, h.Driver, 44)
	h.wantCommands(t, "a changed value is a new command", 44)
	h.wantExpired(t, 1)
}

// Either clock ages a command. The monotonic one stops while the machine is
// suspended, so a VM paused for ten minutes wakes with its wall clock ahead
// and its held commands seconds old by the other: they expire. A wall clock
// stepped back does not make one younger.
func TestCommandAgesByEitherClock(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mono, wall time.Duration
	}{
		{"suspended: the wall clock moves alone", 0, 11 * time.Second},
		{"the wall clock stepped back", 11 * time.Second, -time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wall := &testClock{}
			h := startAgeHost(t, "h-age-wall", nil, func(d *Driver) {
				wall.start = d.ages.clock()
				d.ages.wall = wall.now
			})
			h.die()
			writeSpeed(t, h.Driver, 33)
			waitQueuedOnW6(t, h.Driver, 1)
			h.clock.advance(tc.mono)
			wall.advance(tc.wall)
			h.wantExpired(t, 1)
			if l := h.log.String(); !strings.Contains(l, "age=11s") {
				t.Fatalf("the log does not give the 11 s age:\n%s", l)
			}
			h.birth()
			h.wantCommands(t, "33 is 11 s old by one of the clocks")
		})
	}
}

// Within the limit nothing changes: the command goes out once at the birth.
func TestParkedCommandWithinItsAgeIsSentOnce(t *testing.T) {
	h := startAgeHost(t, "h-age-within", nil, nil)
	h.die()
	writeSpeed(t, h.Driver, 33)
	waitQueuedOnW6(t, h.Driver, 1)
	h.clock.advance(8 * time.Second)
	h.expireCommands()
	h.birth()
	h.wantCommands(t, "33 was 8 s old", 33)
	h.wantExpired(t, 0)
}

// A newer value has its own age, not that of the one it replaced.
func TestNewerParkedCommandHasItsOwnAge(t *testing.T) {
	h := startAgeHost(t, "h-age-newer", nil, nil)
	h.die()
	writeSpeed(t, h.Driver, 33)
	waitQueuedOnW6(t, h.Driver, 1)
	h.clock.advance(8 * time.Second)
	writeSpeed(t, h.Driver, 44)
	h.clock.advance(8 * time.Second)
	h.expireCommands()
	h.birth()
	h.wantCommands(t, "44 was 8 s old", 44)
	h.wantExpired(t, 0)
}

// The rule has no side: the value that would stop a pump expires too.
func TestParkedStopExpires(t *testing.T) {
	h := startAgeHost(t, "h-age-stop", nil, nil)
	writeSpeed(t, h.Driver, 50)
	h.wantCommands(t, "the site is up", 50)
	h.die()
	writeSpeed(t, h.Driver, 0)
	waitQueuedOnW6(t, h.Driver, 1)
	h.clock.advance(11 * time.Second)
	h.wantExpired(t, 1)
	h.birth()
	h.wantCommands(t, "the 0 expired", 50)
}

// The age runs from the hand-over, not from the park: a command held for a
// lost broker parks only once the host is back, and must not start over.
func TestCommandAgeSpansABrokerBreak(t *testing.T) {
	var px *linkcut.Proxy
	h := startAgeHost(t, "h-age-broker", func(addr string) string {
		px = linkcut.New(t, addr)
		return px.Addr()
	}, nil)
	px.Cut()
	waitUntil(t, "the host to notice the cut", func() bool { return !h.Status().Connected && h.publisher() == nil })
	writeSpeed(t, h.Driver, 33)
	h.flushWrites()
	if n := h.Status().QueuedWrites; n != 0 {
		t.Fatalf("%d commands parked with no broker session, want the 33 held until there is one", n)
	}
	h.clock.advance(8 * time.Second)
	px.Restore()
	waitConnected(t, h.Driver)
	h.flushWrites()
	waitQueuedOnW6(t, h.Driver, 1) // parked at 8 s
	h.clock.advance(4 * time.Second)
	h.wantExpired(t, 1)
	h.birth()
	h.wantCommands(t, "33 was 12 s old, whatever held it")
}

// A closed gate (the scans hang) holds commands for an online site; they
// expire the same way, also when the gate opens before the timer has looked.
func TestCommandHeldByAClosedGateExpires(t *testing.T) {
	var open atomic.Bool
	open.Store(true)
	h := startAgeHost(t, "h-age-gate", nil, func(d *Driver) { nio.SetPlainGate(d, open.Load) })
	open.Store(false)
	writeSpeed(t, h.Driver, 33)
	h.clock.advance(11 * time.Second)
	open.Store(true)
	h.wantCommands(t, "33 was 11 s old when the gate opened")
	h.wantExpired(t, 1)
}

// A failed publish puts the command back with the age it had.
func TestRequeuedCommandKeepsItsAge(t *testing.T) {
	h := startAgeHost(t, "h-age-requeue", nil, nil)
	var tries atomic.Int32
	fail := func() error { tries.Add(1); return errors.New("broker lost") }
	testHookPublish.Store(&fail)
	t.Cleanup(func() { testHookPublish.Store(nil) })
	writeSpeed(t, h.Driver, 33)
	// The hook counts the try before the flush puts the command back: wait
	// for it to be held again, or the flush below may find nothing to send.
	waitUntil(t, "a failed publish put back", func() bool {
		h.wmu.Lock()
		defer h.wmu.Unlock()
		_, held := h.pending["W6_PLC1_Pump_SpeedSP"]
		return tries.Load() > 0 && held
	})
	h.clock.advance(8 * time.Second)
	n := tries.Load()
	h.flushWrites() // fails again, at 8 s
	if tries.Load() == n {
		t.Fatal("the command was not put back")
	}
	h.clock.advance(4 * time.Second)
	testHookPublish.Store(nil)
	h.wantCommands(t, "33 was 12 s old")
	h.wantExpired(t, 1)
}

// An earlier publish of the same flush may block: the age is read again just
// before each command is published.
func TestCommandAgeIsCheckedAtThePublish(t *testing.T) {
	h := startAgeHost(t, "h-age-late", nil, nil)
	stall := func() { h.clock.advance(11 * time.Second) }
	testHookAfterSwap.Store(&stall)
	t.Cleanup(func() { testHookAfterSwap.Store(nil) })
	writeSpeed(t, h.Driver, 33)
	h.wantExpired(t, 1)
	testHookAfterSwap.Store(nil)
	h.wantCommands(t, "33 was 11 s old when its publish came")
}

// A command in flight while the program goes to another value and back: what
// is owed afterwards has an age too, and expires like the rest.
func TestValueOwedAgainStillAges(t *testing.T) {
	h := startAgeHost(t, "h-age-owed", nil, nil)
	writeSpeed(t, h.Driver, 11)
	h.wantCommands(t, "the site is up", 11)
	fired := false
	back := func() {
		if !fired {
			fired = true
			writeSpeed(t, h.Driver, 11) // the site holds 11, so 22 is withdrawn, but it is on its way
		}
	}
	testHookAfterSwap.Store(&back)
	t.Cleanup(func() { testHookAfterSwap.Store(nil) })
	var sends atomic.Int32
	onlyOne := func() error {
		if sends.Add(1) > 1 {
			return errors.New("broker lost") // after the 22: the 11 is held
		}
		return nil
	}
	testHookPublish.Store(&onlyOne)
	t.Cleanup(func() { testHookPublish.Store(nil) })
	writeSpeed(t, h.Driver, 22)
	waitUntil(t, "the 11 to be tried again", func() bool { return sends.Load() > 1 })
	h.clock.advance(11 * time.Second)
	h.wantExpired(t, 1)
	testHookPublish.Store(nil)
	h.wantCommands(t, "the 11 owed again was held past its age", 11, 22)
}

// A leader that loses its lease and wins it back is handed every output again
// (the runtime pushes the whole set). A value it never sent is still the old
// command; anything else is judged afresh.
func TestRewonLeaseDoesNotRenewAnUnsentCommand(t *testing.T) {
	for _, tc := range []struct {
		name    string
		expired bool // before the lease moves
		push    float64
		want    []float64
	}{
		{"expired before", true, 33, nil},
		{"expires meanwhile", false, 33, nil},
		{"changed meanwhile", true, 44, []float64{44}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var term atomic.Uint64
			term.Store(5)
			h := startAgeHost(t, "h-age-term", nil, func(d *Driver) {
				open := func() bool { return true }
				d.SetWriteGate(open)
				d.SetSendGate(func() (bool, time.Duration, uint64) { return true, time.Second, term.Load() })
			})
			h.flushWrites() // sees term 5
			h.die()
			writeSpeed(t, h.Driver, 33)
			waitQueuedOnW6(t, h.Driver, 1)
			if tc.expired {
				h.clock.advance(11 * time.Second)
				h.wantExpired(t, 1)
				term.Store(9)
			} else {
				term.Store(9)
				h.flushWrites() // drops what the earlier term parked
				h.clock.advance(11 * time.Second)
			}
			writeSpeed(t, h.Driver, tc.push)
			h.birth()
			h.wantCommands(t, "33 was asked for 11 s ago", tc.want...)
			h.wantExpired(t, 1)
		})
	}
}

// A host's first hand-over is its baseline, sent to nobody: neither a
// restarted host nor a standby promoted for the first time (the runtime hands
// a standby's driver nothing) commands a value it did not see change.
func TestFirstHandOverAfterAStartCommandsNothing(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	w := watchHost(t, addr, "watch-age-first", "h-age-first")
	d := startHostDriver(t, testManifest(), testConfig(addr, "h-age-first"))
	waitConnected(t, d)
	birthW6AndPLC1(t, d, edgePublisher(t, addr, "edge-age-first"), 1)
	writeSpeed(t, d, 33)
	writeSpeed(t, d, 33)
	barrier(t, d, w)
	if c := w.commands(t); len(c) != 0 {
		t.Fatalf("commands = %v, want none", c)
	}
}

// A passive host sends no commands, so none of its expire.
func TestPassiveHostExpiresNothing(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	c := newTestClock()
	d.ages.clock = c.now
	d.log = quietLogger()
	d.wkick = make(chan struct{}, 1)
	writeSpeed(t, d, 33)
	c.advance(time.Hour)
	d.expireCommands()
	if n := d.expiredCounts()["W6"]; n != 0 {
		t.Fatalf("%d commands expired on a host that sends none", n)
	}
}

// A value parked for a dark site that the program has since replaced never
// goes out: the replacement withdraws it, wherever the replacement is held,
// and however that one ends. Here the STOP is held for a lost broker and
// expires; the START parked before it must not go out at the birth.
func TestSupersededParkedValueIsNotSent(t *testing.T) {
	for _, tc := range []struct {
		name string
		cut  func(h *ageHost, px *linkcut.Proxy)
		back func(t *testing.T, h *ageHost, px *linkcut.Proxy)
		gate bool
	}{
		{"broker break", func(h *ageHost, px *linkcut.Proxy) {
			px.Cut()
			waitUntil(t, "the host to notice the cut", func() bool { return !h.Status().Connected && h.publisher() == nil })
		}, func(t *testing.T, h *ageHost, px *linkcut.Proxy) {
			px.Restore()
			waitConnected(t, h.Driver)
		}, false},
		{"closed gate", nil, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var px *linkcut.Proxy
			var open atomic.Bool
			open.Store(true)
			h := startAgeHost(t, "h-age-super", func(addr string) string {
				px = linkcut.New(t, addr)
				return px.Addr()
			}, func(d *Driver) {
				if tc.gate {
					nio.SetPlainGate(d, open.Load)
				}
			})
			h.die()
			writeSpeed(t, h.Driver, 33) // a START, parked for the dark site
			waitQueuedOnW6(t, h.Driver, 1)
			h.clock.advance(2 * time.Second)
			if tc.gate {
				open.Store(false)
			} else {
				tc.cut(h, px)
			}
			writeSpeed(t, h.Driver, 0) // a STOP, held: no session, or a closed gate
			if n := h.Status().QueuedWrites; n != 0 {
				t.Fatalf("%d commands still parked after the program replaced the START", n)
			}
			h.flushWrites()
			h.clock.advance(300 * time.Second)
			h.wantExpired(t, 1) // the STOP, and nothing else
			if tc.gate {
				open.Store(true)
			} else {
				tc.back(t, h, px)
			}
			h.birth()
			h.wantCommands(t, "the START was replaced, and the STOP expired")
			h.wantExpired(t, 1)
		})
	}
}

// A held value of a plain tag with no age on record is no value the program
// asked for last: it is dropped and counted, never sent.
func TestHeldValueWithNoAgeIsDropped(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{Primary: true})
	c := newTestClock()
	d.ages.clock = c.now
	d.log = quietLogger()
	d.wkick = make(chan struct{}, 1)
	writeSpeed(t, d, 0) // the baseline
	writeSpeed(t, d, 44)
	d.wmu.Lock()
	d.queued = map[string]map[string]any{"W6": {"W6_PLC1_Pump_SpeedSP": 33.0}}
	d.pending = map[string]any{}
	d.wmu.Unlock()
	d.expireCommands()
	if n := d.queuedDepths()["W6"]; n != 0 {
		t.Fatalf("the 33 with no age is still parked (%d)", n)
	}
	if n := d.expiredCounts()["W6"]; n != 1 {
		t.Fatalf("%d expired, want the 33 counted", n)
	}
}

// A lease lost and won back: a value the host has held since its baseline was
// never a command, and the push answering the takeover does not make it one.
func TestRewonLeaseDoesNotSendTheBaseline(t *testing.T) {
	var term atomic.Uint64
	term.Store(5)
	h := startAgeHost(t, "h-age-term-base", nil, func(d *Driver) {
		d.SetWriteGate(func() bool { return true })
		d.SetSendGate(func() (bool, time.Duration, uint64) { return true, time.Second, term.Load() })
	})
	h.flushWrites() // sees term 5
	h.clock.advance(time.Hour)
	term.Store(9)
	baselineScan(t, h.Driver) // the runtime hands every output over again
	h.wantCommands(t, "nothing of the baseline was ever commanded")
	h.wantExpired(t, 0)
	writeSpeed(t, h.Driver, 44)
	h.wantCommands(t, "a change is a command", 44)
}

// A standby promoted for the first time: its gate opens under its first term,
// and the first push it is handed is its baseline, sent to nobody.
func TestFirstPromotionCommandsNothing(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	w := watchHost(t, addr, "watch-age-promo", "h-age-promo")
	var leader atomic.Bool
	d, err := New(testManifest(), testConfig(addr, "h-age-promo"), WithLogger(quietLogger()))
	if err != nil {
		t.Fatal(err)
	}
	d.SetWriteGate(leader.Load)
	d.SetSendGate(func() (bool, time.Duration, uint64) {
		if !leader.Load() {
			return false, time.Second, 0
		}
		return true, time.Second, 3
	})
	d.Start(context.Background())
	t.Cleanup(d.Stop)
	waitConnected(t, d)
	birthW6AndPLC1(t, d, edgePublisher(t, addr, "edge-age-promo"), 1)
	d.flushWrites() // a standby: no term yet
	leader.Store(true)
	writeSpeed(t, d, 33) // the first push, after the promotion
	writeSpeed(t, d, 33)
	barrier(t, d, w)
	if c := w.commands(t); len(c) != 0 {
		t.Fatalf("commands = %v after a first promotion, want none", c)
	}
	writeSpeed(t, d, 44)
	waitUntil(t, "the change to go out", func() bool { barrier(t, d, w); return len(w.commands(t)) == 1 })
}
