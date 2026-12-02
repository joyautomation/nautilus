package live

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

// writeCPU is a fake CPU with a web user that may write, and three
// writable variables: Speed INT 7, Valve BOOL false, Setpt REAL 2.5.
func writeCPU(t *testing.T, perms ...string) (*webapitest.Server, string, string) {
	t.Helper()
	if perms == nil {
		perms = []string{"read_value", "write_value", "read_diagnostics"}
	}
	s := webapitest.New()
	s.Users["naut"] = webapitest.User{Password: "pw", Permissions: perms}
	s.Put(`"W".Speed`, &webapitest.Var{Datatype: "int", Value: 7})
	s.Put(`"W".Valve`, &webapitest.Var{Datatype: "bool", Value: false})
	s.Put(`"W".Setpt`, &webapitest.Var{Datatype: "real", Value: 2.5})
	s.Put(`"W".Level`, &webapitest.Var{Datatype: "real", Value: 1.5})
	url, cert := s.Start(t)
	return s, url, cert
}

var writeTags = Manifest{Tags: []Tag{
	{Name: "Speed", Symbol: `"W".Speed`, Type: "INT", Writable: true, Area: "DB"},
	{Name: "Valve", Symbol: `"W".Valve`, Type: "BOOL", Writable: true, Area: "DB"},
	{Name: "Setpt", Symbol: `"W".Setpt`, Type: "REAL", Writable: true, Area: "DB"},
	{Name: "Level", Symbol: `"W".Level`, Type: "REAL", Area: "DB"},
}}

// cpuValues is the program's view equal to the fake's start values.
var cpuValues = nio.Values{"Speed": int64(7), "Valve": false, "Setpt": 2.5}

func newWriter(t *testing.T, url, cert string, opts ...Option) *Driver {
	t.Helper()
	d := newDriver(t, url, cert, writeTags, append([]Option{WithScanRate(100 * time.Millisecond)}, opts...)...)
	return d
}

func start(t *testing.T, d *Driver) {
	t.Helper()
	d.Start(context.Background())
	t.Cleanup(d.Stop)
}

// waitWritable waits until the CPU takes writes and every class has been
// read: what the baseline waits for.
func waitWritable(t *testing.T, d *Driver) {
	t.Helper()
	waitUntil(t, "the CPU in RUN and read", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		if !d.writableLocked() {
			return false
		}
		for _, c := range d.classes {
			if !c.live {
				return false
			}
		}
		return true
	})
}

// settle lets a few rounds pass (writes would have gone out by then).
func settle() { time.Sleep(350 * time.Millisecond) }

func with(base nio.Values, kv ...any) nio.Values {
	out := nio.Values{}
	for k, v := range base {
		out[k] = v
	}
	for i := 0; i < len(kv); i += 2 {
		out[kv[i].(string)] = kv[i+1]
	}
	return out
}

func push(t *testing.T, d *Driver, v nio.Values) {
	t.Helper()
	if err := d.WriteOutputs(v); err != nil {
		t.Fatalf("WriteOutputs: %v (it never fails)", err)
	}
}

func waitWrites(t *testing.T, s *webapitest.Server, want ...string) {
	t.Helper()
	var got []string
	waitUntil(t, "writes "+strings.Join(want, ","), func() bool {
		got = append(got, s.Writes()...)
		return len(got) >= len(want)
	})
	settle()
	got = append(got, s.Writes()...)
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("writes %v, want %v", got, want)
	}
}

// waitWriteSet is waitWrites where a value may repeat.
func waitWriteSet(t *testing.T, s *webapitest.Server, want ...string) {
	t.Helper()
	seen := map[string]bool{}
	var got []string
	waitUntil(t, "writes "+strings.Join(want, ","), func() bool {
		for _, w := range s.Writes() {
			got = append(got, w)
			seen[w] = true
		}
		return len(seen) >= len(want)
	})
	settle()
	for _, w := range s.Writes() {
		got = append(got, w)
		seen[w] = true
	}
	for _, w := range want {
		delete(seen, w)
	}
	if len(seen) != 0 || len(got) == 0 {
		t.Fatalf("writes %v, want each of %v", got, want)
	}
}

func noWrites(t *testing.T, s *webapitest.Server, why string) {
	t.Helper()
	settle()
	if got := s.Writes(); len(got) != 0 {
		t.Fatalf("writes %v: %s", got, why)
	}
}

func TestWriteOutputsAreTheWritableTags(t *testing.T) {
	_, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	if got := strings.Join(d.OutputNames(), ","); got != "Setpt,Speed,Valve" {
		t.Fatalf("outputs %s", got)
	}
	if got := strings.Join(d.InputNames(), ","); !strings.Contains(got, "Speed") || !strings.Contains(got, "Level") {
		t.Fatalf("inputs %s: a writable tag is read too", got)
	}
	// naut run installs its plain gate by interface assertion: a driver
	// missing it would run ungated, silently.
	if n := nio.SetPlainGate(d, func() bool { return true }); n != 1 {
		t.Fatalf("SetPlainGate took %d drivers, want the siemens driver", n)
	}
}

// #1121: the first push is not a set of commands for values the CPU
// already holds; a changed value afterwards is one write.
func TestWriteBaselineEqualSendsNothingThenChangeWrites(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	noWrites(t, s, "the baseline equals the CPU's values")
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitWrites(t, s, `"W".Speed=9`)
	push(t, d, with(cpuValues, "Speed", int64(9)))
	noWrites(t, s, "an unchanged value is no command")
	if h := d.Health(); h.Writes != 1 || h.WriteErrors != 0 || h.WritesHeld != "" {
		t.Fatalf("health %+v", h)
	}
}

func TestWriteBaselineDifferentWritesOnce(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	push(t, d, with(cpuValues, "Valve", true, "Setpt", 2.5000001)) // a REAL equal at 32 bits is equal
	waitWrites(t, s, `"W".Valve=true`)
	push(t, d, with(cpuValues, "Valve", true))
	noWrites(t, s, "decided once")
}

// #1123: a push made before the CPU is read is never decided against
// nothing: it waits for the CPU in RUN, then is decided.
//
// Here the CPU in STOP holds the program's value, and its restart puts
// the start value back: decided in STOP, the output would be taken as
// held, and nothing would send it.
func TestWriteBaselineWaitsForTheCPUInRun(t *testing.T) {
	s, url, cert := writeCPU(t)
	s.SetMode("stop")
	s.Set(`"W".Speed`, 9)
	d := newWriter(t, url, cert)
	start(t, d)
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitUntil(t, "online", func() bool { return d.Health().Online })
	noWrites(t, s, "the CPU is in STOP")
	if h := d.Health(); !strings.Contains(h.WritesHeld, "STOP") || h.Queued != 3 {
		t.Fatalf("held %q queued %d, want STOP and the three baseline outputs", h.WritesHeld, h.Queued)
	}
	s.Set(`"W".Speed`, 7) // the restart's start value
	s.SetMode("run")
	waitWrites(t, s, `"W".Speed=9`) // no push needed: the baseline was waiting
}

// A runtime driving the driver: the baseline is decided only on a push
// made after BeginScan found the CPU live (#1123).
func TestWriteBaselineScanAware(t *testing.T) {
	s, url, cert := writeCPU(t)
	s.StopAnswering()
	d := newWriter(t, url, cert)
	start(t, d)
	d.BeginScan()
	push(t, d, with(cpuValues, "Speed", int64(9))) // init values, before any read
	if d.OutputsWanted() {
		t.Fatal("asked for the outputs before the CPU was read")
	}
	s.Answer()
	waitWritable(t, d)
	push(t, d, with(cpuValues, "Speed", int64(9))) // still computed before a scan saw the CPU
	noWrites(t, s, "the baseline is decided on a push after BeginScan")
	d.BeginScan()
	if !d.OutputsWanted() {
		t.Fatal("BeginScan with the CPU live did not ask for the waiting baseline")
	}
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitWrites(t, s, `"W".Speed=9`)
}

// #606: a replica that saw the gate shut has no baseline: its first push
// after the gate opens commands every output.
func TestWriteGateShutAtStartMeansNoBaseline(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	var open atomic.Bool
	d.SetWriteGate(open.Load)
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	noWrites(t, s, "the gate is closed")
	open.Store(true)
	waitUntil(t, "the reopen asks for the outputs", d.OutputsWanted)
	push(t, d, cpuValues)
	waitWrites(t, s, `"W".Setpt=2.5`, `"W".Speed=7`, `"W".Valve=false`)
}

// #600: while the gate is closed nothing is sent; reopened, every output
// goes out again, changed or not.
func TestWriteGateClosedSendsNothingAndReopenResends(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	var open atomic.Bool
	open.Store(true)
	d.SetWriteGate(open.Load)
	start(t, d)
	waitWritable(t, d)
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitWrites(t, s, `"W".Speed=9`)
	open.Store(false)
	push(t, d, with(cpuValues, "Speed", int64(10)))
	noWrites(t, s, "the gate is closed")
	open.Store(true)
	waitUntil(t, "the reopen asks for the outputs", d.OutputsWanted)
	push(t, d, with(cpuValues, "Speed", int64(10)))
	waitWrites(t, s, `"W".Setpt=2.5`, `"W".Speed=10`, `"W".Valve=false`)
}

// The gate is read right before every request: a batch split over
// several requests stops at the first one after the gate closed, and
// what it dropped goes out once the gate reopens.
func TestWriteGateReadBeforeEveryRequest(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, withMaxBatch(2)) // the mode and one write per request
	var open atomic.Bool
	open.Store(true)
	d.SetWriteGate(open.Load)
	d.DisarmBaseline()
	start(t, d)
	d.DisarmBaseline() // Start arms it
	waitWritable(t, d)
	held, release := s.HoldWrites()
	before := s.WriteRequests()
	push(t, d, with(cpuValues, "Speed", int64(9), "Valve", true, "Setpt", 4.0))
	<-held // the first request is at the CPU
	open.Store(false)
	release()
	waitUntil(t, "the first write", func() bool { return d.Health().Writes == 1 })
	settle()
	if got := s.Writes(); len(got) != 1 || got[0] != `"W".Setpt=4` {
		t.Fatalf("writes %v, want the first request's alone", got)
	}
	if n := s.WriteRequests() - before; n != 1 {
		t.Fatalf("%d write requests: the gate closed after the first", n)
	}
	d.OutputsWanted() // the mid-batch drop asked: drain it, so the next wait is the reopen's
	open.Store(true)
	waitUntil(t, "the reopen asks for the outputs", d.OutputsWanted)
	push(t, d, with(cpuValues, "Speed", int64(9), "Valve", true, "Setpt", 4.0))
	waitWrites(t, s, `"W".Setpt=4`, `"W".Speed=9`, `"W".Valve=true`)
}

// The CPU leaves RUN: commands wait, visibly; it enters RUN again: every
// output goes out (its program restarted from its start values), the
// queued one included.
func TestWriteHeldOutsideRunAndReassertedOnRunEntry(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitWrites(t, s, `"W".Speed=9`)
	s.SetMode("stop")
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	push(t, d, with(cpuValues, "Speed", int64(9), "Valve", true))
	noWrites(t, s, "the CPU is in STOP")
	if h := d.Health(); h.WritesHeld != "the CPU is in STOP, not RUN" || h.Queued != 1 {
		t.Fatalf("held %q queued %d", h.WritesHeld, h.Queued)
	}
	// The restart puts the start values back.
	s.Set(`"W".Speed`, 7)
	s.SetMode("run")
	waitUntil(t, "RUN entry asks for the outputs", d.OutputsWanted)
	push(t, d, with(cpuValues, "Speed", int64(9), "Valve", true))
	// The held command may go out on its own first, then again with the
	// push: a level written twice is the same level.
	waitWriteSet(t, s, `"W".Setpt=2.5`, `"W".Speed=9`, `"W".Valve=true`)
	if h := d.Health(); h.Reasserts != 1 || h.WritesHeld != "" {
		t.Fatalf("health %+v", h)
	}
}

// A write request's reply says the CPU is not in RUN (it left between two
// rounds): the hold starts at once, and the rest of the batch waits.
func TestWriteReplyOutsideRunHoldsTheRest(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, withMaxBatch(2), WithScanRate(5*time.Second))
	start(t, d)
	waitWritable(t, d)
	d.DisarmBaseline()
	s.SetMode("stop") // no round reads it for 5 s
	before := s.WriteRequests()
	push(t, d, with(cpuValues, "Speed", int64(9), "Valve", true))
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	settle()
	if n := s.WriteRequests() - before; n != 1 {
		t.Fatalf("%d write requests: the first reply said STOP", n)
	}
	if h := d.Health(); h.Queued != 2 {
		t.Fatalf("queued %d, want the rest of the batch (Speed, Valve)", h.Queued)
	}
}

// No read_diagnostics: the mode is unknown, and writes never go out.
func TestWriteHeldWhileTheModeIsUnreadable(t *testing.T) {
	s, url, cert := writeCPU(t, "read_value", "write_value")
	d := newWriter(t, url, cert)
	start(t, d)
	waitUntil(t, "online", func() bool { return d.Health().Online })
	push(t, d, with(cpuValues, "Speed", int64(9)))
	noWrites(t, s, "the mode is unknown")
	if h := d.Health(); !strings.Contains(h.WritesHeld, "read_diagnostics") {
		t.Fatalf("held %q: name the right the web user lacks", h.WritesHeld)
	}
}

// The CPU answering again after an outage: every output again
// (reassert-on-reconnect), or not when it is off.
func TestWriteReassertWhenTheCPUAnswersAgain(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(map[bool]string{true: "on", false: "off"}[on], func(t *testing.T) {
			s, url, cert := writeCPU(t)
			d := newWriter(t, url, cert, WithReassertOnReconnect(on))
			start(t, d)
			waitWritable(t, d)
			push(t, d, with(cpuValues, "Speed", int64(9)))
			waitWrites(t, s, `"W".Speed=9`)
			s.StopAnswering()
			waitUntil(t, "offline", func() bool { return !d.Health().Online })
			s.Answer()
			waitWritable(t, d)
			if got := d.OutputsWanted(); got != on {
				t.Fatalf("OutputsWanted %v", got)
			}
			push(t, d, with(cpuValues, "Speed", int64(9)))
			if on {
				waitWrites(t, s, `"W".Setpt=2.5`, `"W".Speed=9`, `"W".Valve=false`)
			} else {
				noWrites(t, s, "reassert-on-reconnect is off")
			}
		})
	}
}

// A write that gets no answer is a failed round: it goes out again on a
// fresh connection.
func TestWriteUnansweredIsSentAgain(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	held, release := s.HoldWrites()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	<-held
	waitUntil(t, "the write timed out", func() bool { return d.Health().Timeouts == 1 })
	release() // the held one lands late, after the timeout
	waitUntil(t, "sent again", func() bool { return d.Health().Writes == 1 })
	// The fake records the late one and the one sent again in either
	// order.
	var got []string
	waitUntil(t, "both writes recorded", func() bool { got = append(got, s.Writes()...); return len(got) >= 2 })
	if len(got) != 2 || got[0] != `"W".Speed=9` || got[1] != `"W".Speed=9` {
		t.Fatalf("writes %v, want the late one and the one sent again", got)
	}
}

// A value the type cannot hold is never queued; said once per value.
func TestWriteValueOutOfRangeIsNotSent(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	d.DisarmBaseline()
	push(t, d, with(cpuValues, "Speed", int64(70000)))
	push(t, d, with(cpuValues, "Speed", int64(70000)))
	waitWrites(t, s, `"W".Setpt=2.5`, `"W".Valve=false`)
	h := d.Health()
	if h.WriteErrors != 1 || !strings.Contains(h.LastWriteError, "Speed") || !strings.Contains(h.LastWriteError, "outside INT") {
		t.Fatalf("errors %d %q: one, naming the tag", h.WriteErrors, h.LastWriteError)
	}
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitWrites(t, s, `"W".Speed=9`)
	if h := d.Health(); h.LastWriteError != "" {
		t.Fatalf("last write error %q: the tag writes now", h.LastWriteError)
	}
}

// A write the CPU refuses is counted and named, and not retried until the
// value changes.
func TestWriteRefusedByTheCPUIsNotRetried(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	s.FailWrites(205)
	before := s.WriteRequests()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitUntil(t, "the refusal", func() bool { return d.Health().WriteErrors == 1 })
	push(t, d, with(cpuValues, "Speed", int64(9)))
	settle()
	if n := s.WriteRequests() - before; n != 1 {
		t.Fatalf("%d write requests: a refused write is not retried", n)
	}
	if h := d.Health(); !strings.Contains(h.LastWriteError, "Speed") || !d.Health().Online {
		t.Fatalf("health %+v: name the tag; a refusal is no outage", h)
	}
}

// HoldBaseline: the start-up push records, whatever the CPU holds.
func TestWriteHeldBaselineRecordsOnly(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	d.HoldBaseline()
	waitWritable(t, d)
	push(t, d, with(cpuValues, "Speed", int64(9)))
	noWrites(t, s, "a held baseline only records")
	push(t, d, with(cpuValues, "Speed", int64(10)))
	waitWrites(t, s, `"W".Speed=10`)
}

// A command goes out at once, not on the next round of a slow class.
func TestWriteGoesOutAtOnce(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, WithScanRate(5*time.Second))
	start(t, d)
	waitWritable(t, d)
	d.DisarmBaseline()
	time.Sleep(100 * time.Millisecond) // the loop is waiting for a round 5 s away
	t0 := time.Now()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitUntil(t, "the write", func() bool { return d.Health().Writes > 0 })
	if took := time.Since(t0); took > 500*time.Millisecond {
		t.Fatalf("the write took %v: a command waits for nothing", took)
	}
	s.Writes()
}

// The loop looks at the gate while nothing is due or pushed, so a reopen
// asks for the outputs within about a second.
func TestWriteGateLookedAtWhileIdle(t *testing.T) {
	_, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, WithScanRate(5*time.Second))
	var open atomic.Bool
	d.SetWriteGate(open.Load)
	start(t, d)
	waitWritable(t, d)
	open.Store(true)
	deadline := time.Now().Add(2500 * time.Millisecond)
	for !d.OutputsWanted() {
		if time.Now().After(deadline) {
			t.Fatal("the reopen was not seen: the loop must look at the gate at least once a second")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The gate closes and reopens while a batch is out: the rest of it is the
// old opening's and is dropped; the push after the reopen sends each
// output once.
func TestWriteReopenMidBatchDropsTheOldRest(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, withMaxBatch(2), WithScanRate(5*time.Second))
	var open atomic.Bool
	open.Store(true)
	d.SetWriteGate(open.Load)
	start(t, d)
	waitWritable(t, d)
	d.DisarmBaseline()
	held, release := s.HoldWrites()
	all := with(cpuValues, "Speed", int64(9), "Valve", true, "Setpt", 4.0)
	push(t, d, all)
	<-held
	open.Store(false)
	push(t, d, all) // a look: closed
	open.Store(true)
	push(t, d, all) // a look: reopened; every output queued again
	release()
	waitWrites(t, s, `"W".Setpt=4`, `"W".Setpt=4`, `"W".Speed=9`, `"W".Valve=true`)
}

// STOP, then an outage, then the CPU answers in RUN: that is a RUN entry
// (the program restarted), and every output goes out, whatever
// reassert-on-reconnect says.
func TestWriteRunEntryAcrossAnOutage(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, WithReassertOnReconnect(false))
	start(t, d)
	waitWritable(t, d)
	push(t, d, with(cpuValues, "Speed", int64(9)))
	waitWrites(t, s, `"W".Speed=9`)
	s.SetMode("stop")
	waitUntil(t, "STOP read", func() bool { return d.Health().Mode == "stop" })
	s.StopAnswering()
	waitUntil(t, "offline", func() bool { return !d.Health().Online })
	s.SetMode("run")
	s.Answer()
	waitWritable(t, d)
	if !d.OutputsWanted() {
		t.Fatal("a RUN entry across an outage did not ask for the outputs")
	}
}

// The gate closed and reopened with nothing pushed: no baseline is left,
// so the first push after it commands every output (#606), and a replica
// that looked at a closed gate before Start has none either.
func TestWriteNoBaselineAfterTheGateWasSeenShut(t *testing.T) {
	for _, before := range []bool{false, true} {
		t.Run(map[bool]string{false: "while running", true: "before start"}[before], func(t *testing.T) {
			s, url, cert := writeCPU(t)
			d := newWriter(t, url, cert)
			var open atomic.Bool
			open.Store(!before)
			d.SetWriteGate(open.Load)
			if before {
				d.gateOpen() // a look before Start: a standby
			}
			start(t, d)
			waitWritable(t, d)
			if !before {
				open.Store(false)
				d.gateOpen()
			}
			open.Store(true)
			d.gateOpen()
			push(t, d, cpuValues)
			waitWrites(t, s, `"W".Setpt=2.5`, `"W".Speed=7`, `"W".Valve=false`)
		})
	}
}

// A command held (the CPU in STOP) when the gate closes and reopens is
// the old opening's: it is forgotten, never sent once the CPU is in RUN.
func TestWriteReopenForgetsAHeldCommand(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	var open atomic.Bool
	open.Store(true)
	d.SetWriteGate(open.Load)
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	s.SetMode("stop")
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	push(t, d, with(cpuValues, "Speed", int64(9)))
	open.Store(false)
	d.gateOpen()
	open.Store(true)
	d.gateOpen()
	s.SetMode("run")
	waitUntil(t, "RUN", func() bool { return d.Health().WritesHeld == "" })
	noWrites(t, s, "the held command belonged to the gate's last opening")
}

// The mode read failed (busy): __Run holds its last value, but writes
// wait until the mode is read again.
func TestWriteHeldWhileTheModeReadFails(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	s.FailMode(503)
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	push(t, d, with(cpuValues, "Speed", int64(9)))
	noWrites(t, s, "the mode is unknown")
	if h := d.Health(); !h.Run || !strings.Contains(h.WritesHeld, "mode is unknown") {
		t.Fatalf("health %+v: __Run holds, writes wait", h)
	}
	s.FailMode(0)
	waitWrites(t, s, `"W".Speed=9`)
}

// The CPU answers in RUN, but the class holding the outputs has not been
// read on this session yet (another class's round came first): the
// baseline waits for that read rather than deciding against no value.
func TestWriteBaselineWaitsForItsClassRead(t *testing.T) {
	_, url, cert := writeCPU(t)
	m := Manifest{Tags: append([]Tag(nil), writeTags.Tags...)}
	for i := range m.Tags {
		if m.Tags[i].Writable {
			m.Tags[i].ScanClass = "slow"
		}
	}
	d := newDriver(t, url, cert, m)
	d.mu.Lock()
	d.baseline, d.online, d.everUp, d.run, d.mode, d.lastMode = true, true, true, true, "run", "run"
	classOf(t, d, DefaultClass).live = true // Level's class answered; slow not yet
	d.mu.Unlock()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	d.mu.Lock()
	pending, undecided := len(d.pending), len(d.undecided)
	d.mu.Unlock()
	if pending != 0 || undecided != 3 {
		t.Fatalf("%d queued, %d undecided: the outputs' class is unread, so the baseline waits", pending, undecided)
	}
	d.mu.Lock()
	classOf(t, d, "slow").live = true
	d.values["Speed"], d.values["Valve"], d.values["Setpt"] = int64(7), false, 2.5
	d.decideReadLocked()
	pending = len(d.pending)
	d.mu.Unlock()
	if pending != 1 {
		t.Fatalf("%d queued after the read, want Speed alone", pending)
	}
}

// Fable on PR5a: outputs in a slow class, read while the CPU is in STOP;
// the CPU restarts (start value back) and a fast class's round sees RUN
// first. The baseline must wait for a read made in RUN.
func TestWriteBaselineNotDecidedOnValuesReadInStop(t *testing.T) {
	for _, aware := range []bool{false, true} {
		s, url, cert := writeCPU(t)
		s.SetMode("stop")
		s.Set(`"W".Speed`, 9)
		m := Manifest{Tags: append([]Tag(nil), writeTags.Tags...)}
		for i := range m.Tags {
			if m.Tags[i].Writable {
				m.Tags[i].ScanClass = "slow"
			}
		}
		d := newDriver(t, url, cert, m, WithScanRate(100*time.Millisecond), WithScanClass("slow", 3*time.Second))
		start(t, d)
		if aware {
			d.BeginScan()
		}
		push(t, d, with(cpuValues, "Speed", int64(9)))
		waitUntil(t, "slow read in STOP", func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return classOf(t, d, "slow").live && d.mode == "stop"
		})
		s.Set(`"W".Speed`, 7) // the restart's start value
		s.SetMode("run")
		deadline := time.Now().Add(6 * time.Second)
		var got []string
		for time.Now().Before(deadline) && len(got) == 0 {
			if aware {
				d.BeginScan()
			}
			if d.OutputsWanted() {
				push(t, d, with(cpuValues, "Speed", int64(9)))
			}
			time.Sleep(20 * time.Millisecond)
			got = append(got, s.Writes()...)
		}
		t.Logf("aware=%v writes=%v cpu Speed=%v health=%+v", aware, got, s.Value(`"W".Speed`), d.Health())
		if len(got) == 0 {
			t.Errorf("aware=%v: the program wants Speed=9, the CPU holds %v, and nothing was written", aware, s.Value(`"W".Speed`))
		}
	}
}

// An output that changes as fast as a write request takes: the rounds
// still run (a due round goes after each write request).
func TestWriteDoesNotStarveTheReads(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	d.DisarmBaseline()
	s.SetDelay(15 * time.Millisecond)
	stop := make(chan struct{})
	go func() {
		for i := int64(0); ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			_ = d.WriteOutputs(with(cpuValues, "Speed", i%1000))
			time.Sleep(5 * time.Millisecond)
		}
	}()
	time.Sleep(300 * time.Millisecond)
	p0 := d.Health().Polls
	time.Sleep(2 * time.Second)
	h := d.Health()
	close(stop)
	t.Logf("polls in 2 s at a 100 ms class: %d; writes %d; quality %v", h.Polls-p0, h.Writes, d.Quality())
	if h.Polls-p0 < 10 {
		t.Errorf("only %d rounds in 2 s (want ~20): writes starve the reads", h.Polls-p0)
	}
}

// Stop, the CPU goes to STOP, a push while stopped, Start: no write may
// reach the CPU on the mode read before the Stop.
func TestWriteRestartForgetsTheOldMode(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	d.Start(context.Background())
	waitWritable(t, d)
	push(t, d, cpuValues)
	d.Stop()
	s.SetMode("stop")
	s.Writes()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	start(t, d)
	time.Sleep(500 * time.Millisecond)
	if got := s.Writes(); len(got) != 0 {
		t.Errorf("writes %v reached a CPU in STOP after a restart (mode %q held from before the Stop)", got, "run")
	}
}

// A write request that fails while the gate closes and reopens in flight:
// what it carried is the old opening's and is not put back.
func TestWriteFailedRequestAcrossAReopenIsNotRequeued(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	var open atomic.Bool
	open.Store(true)
	d.SetWriteGate(open.Load)
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	held, release := s.HoldWrites()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	<-held
	open.Store(false)
	d.gateOpen()
	open.Store(true)
	d.gateOpen() // reopened while the request is out
	waitUntil(t, "the write timed out", func() bool { return d.Health().Timeouts == 1 })
	release() // it lands late
	waitWritable(t, d)
	settle()
	if got := s.Writes(); len(got) != 1 {
		t.Fatalf("writes %v: only the late one; the old opening's command is not sent again", got)
	}
}

// STOP, an outage, then RUN with reassert-on-reconnect on: one event, one
// reassert.
func TestWriteOneReassertForStopOutageRun(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	s.SetMode("stop")
	waitUntil(t, "STOP read", func() bool { return d.Health().Mode == "stop" })
	s.StopAnswering()
	waitUntil(t, "offline", func() bool { return !d.Health().Online })
	s.SetMode("run")
	s.Answer()
	waitWritable(t, d)
	if h := d.Health(); h.Reasserts != 1 || h.Reconnects != 1 {
		t.Fatalf("reasserts %d reconnects %d, want 1 and 1", h.Reasserts, h.Reconnects)
	}
}

// logBuf is a log sink tests can read while the driver writes to it.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *logBuf) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// One round failed (the CPU stopped answering): __Online is still TRUE,
// but the mode it holds is older than the failure, so nothing is written
// until a round answers again. The hold is logged from that first failed
// round, and its end when a round answers.
func TestWriteHeldAfterAFailedRound(t *testing.T) {
	s, url, cert := writeCPU(t)
	var logs logBuf
	d := newWriter(t, url, cert, WithScanRate(time.Second), WithLogger(slog.New(slog.NewTextHandler(&logs, nil))))
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	s.StopAnswering()
	waitUntil(t, "one failed round", func() bool { return d.Health().PollErrors >= 1 })
	before := s.WriteRequests()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	time.Sleep(200 * time.Millisecond)
	if h := d.Health(); !h.Online || h.WritesHeld != "the CPU is not answering" {
		t.Fatalf("online %v held %q: one failed round holds the writes, __Online stays", h.Online, h.WritesHeld)
	}
	if n := s.WriteRequests() - before; n != 0 {
		t.Fatalf("%d write requests after a failed round", n)
	}
	if h := d.Health(); h.PollErrors != 1 {
		t.Fatalf("%d failed rounds: this is the one-failed-round case", h.PollErrors)
	}
	const held = `msg="siemens: writes held" driver=cpu1 why="the CPU is not answering"`
	if !strings.Contains(logs.String(), held) {
		t.Fatalf("one failed round holds the writes, and the log says so:\n%s", logs.String())
	}
	s.Answer()
	waitWrites(t, s, `"W".Speed=9`)
	// After the hold's line: the start-up resume comes before it.
	if _, after, _ := strings.Cut(logs.String(), held); !strings.Contains(after, `msg="siemens: writes resume`) {
		t.Fatalf("the hold's end is logged:\n%s", logs.String())
	}
}

// Right after a restart, before its first round, the mode is unknown: a
// push then is held, whatever the CPU was in before the Stop.
func TestWriteRestartHoldsUntilTheFirstRound(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, WithScanRate(2*time.Second))
	d.Start(context.Background())
	waitWritable(t, d)
	push(t, d, cpuValues)
	d.Stop()
	s.SetMode("stop")
	s.SetDelay(300 * time.Millisecond) // the first round takes a while
	start(t, d)
	if v := values(t, d); v["cpu1__Online"] != false || v["cpu1__Run"] != false || d.Health().Mode != "" {
		t.Fatalf("companions %v %v mode %q before the restart's first round: nothing is known yet", v["cpu1__Online"], v["cpu1__Run"], d.Health().Mode)
	}
	d.DisarmBaseline()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	time.Sleep(700 * time.Millisecond) // a write sent at once would have landed by now
	if got := s.Writes(); len(got) != 0 {
		t.Fatalf("writes %v before the restart's first round: the mode from before the Stop is no guide", got)
	}
}

// A command queued while the driver was stopped is the last run's: a
// restart does not send it.
func TestWriteRestartDropsTheLastRunsQueue(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert)
	d.Start(context.Background())
	waitWritable(t, d)
	push(t, d, cpuValues)
	d.Stop()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	start(t, d)
	waitWritable(t, d)
	noWrites(t, s, "nothing was pushed since the restart")
}

// A write request that fails with only a slow class: the round that
// lets the writes resume comes at once, not a whole period later.
func TestWriteFailedRequestBringsTheRoundForward(t *testing.T) {
	s, url, cert := writeCPU(t)
	d := newWriter(t, url, cert, WithScanRate(5*time.Second))
	start(t, d)
	waitWritable(t, d)
	push(t, d, cpuValues)
	held, release := s.HoldWrites()
	push(t, d, with(cpuValues, "Speed", int64(9)))
	<-held
	waitUntil(t, "the write timed out", func() bool { return d.Health().Timeouts == 1 })
	release()
	t0 := time.Now()
	waitUntil(t, "sent again", func() bool { return d.Health().Writes == 1 })
	if took := time.Since(t0); took > 2*time.Second {
		t.Fatalf("the retry took %v: a failed write waits for a round, which must come at once", took)
	}
	s.Writes()
}
