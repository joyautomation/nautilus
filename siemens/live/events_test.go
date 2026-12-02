package live

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

// Event commands (Tag.Event, write.go rule 8): a press (TRUE) goes out
// only while the CPU takes writes, never late, never twice; the release
// (FALSE) goes out as any level.

// eventCPU is writeCPU with an event command, "W".Reset, BOOL FALSE.
func eventCPU(t *testing.T) (*webapitest.Server, string, string) {
	t.Helper()
	s, url, cert := writeCPU(t)
	s.Put(`"W".Reset`, &webapitest.Var{Datatype: "bool", Value: false})
	return s, url, cert
}

var eventTags = Manifest{Tags: append([]Tag{
	{Name: "Reset", Symbol: `"W".Reset`, Type: "BOOL", Writable: true, Event: true, Area: "DB"},
}, writeTags.Tags...)}

// eventValues is the program's view equal to eventCPU's start values.
var eventValues = with(cpuValues, "Reset", false)

func newEventWriter(t *testing.T, url, cert string, opts ...Option) *Driver {
	t.Helper()
	return newDriver(t, url, cert, eventTags, append([]Option{WithScanRate(100 * time.Millisecond)}, opts...)...)
}

// startEvents starts d, waits until the CPU takes writes, and hands it
// the baseline (equal: nothing sent).
func startEvents(t *testing.T, s *webapitest.Server, d *Driver) {
	t.Helper()
	start(t, d)
	waitWritable(t, d)
	push(t, d, eventValues)
	noWrites(t, s, "the baseline equals the CPU")
}

func dropped(t *testing.T, d *Driver, want uint64) {
	t.Helper()
	if got := d.Health().DroppedEvents; got != want {
		t.Fatalf("DroppedEvents %d, want %d", got, want)
	}
}

func TestEventManifestRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		tag  Tag
		want string
	}{
		{"writable BOOL", Tag{Name: "R", Symbol: `"W".R`, Type: "BOOL", Writable: true, Event: true}, ""},
		{"not BOOL", Tag{Name: "R", Symbol: `"W".R`, Type: "INT", Writable: true, Event: true}, "event on a INT: an event command is a BOOL"},
		{"not writable", Tag{Name: "R", Symbol: `"W".R`, Type: "BOOL", Event: true}, "event without writable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Manifest{Tags: []Tag{tc.tag}}.Validate()
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("Validate = %v, want %q", err, tc.want)
			}
		})
	}
	// No manifest key: struct wiring sets it (#1458).
	_, err := ParseManifest([]byte("tags:\n  - name: R\n    symbol: '\"W\".R'\n    type: BOOL\n    writable: true\n    event: true\n"))
	if err == nil || !strings.Contains(err.Error(), "event") {
		t.Fatalf("an event: key = %v, want it refused as unknown", err)
	}
}

// While the CPU takes writes, a press and its release go out like any
// change.
func TestEventPressAndReleaseGoOut(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	startEvents(t, s, d)
	push(t, d, with(eventValues, "Reset", true))
	waitWrites(t, s, `"W".Reset=true`)
	push(t, d, eventValues)
	waitWrites(t, s, `"W".Reset=false`)
	dropped(t, d, 0)
}

// The start-up baseline: a press in it is recorded, never sent, even
// where the CPU holds FALSE; the next change (the release) goes out.
func TestEventPressInTheBaselineIsRecorded(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	start(t, d)
	waitWritable(t, d)
	push(t, d, with(eventValues, "Reset", true))
	noWrites(t, s, "a press in the baseline")
	push(t, d, with(eventValues, "Reset", true))
	noWrites(t, s, "the same press again is no change")
	push(t, d, eventValues)
	waitWrites(t, s, `"W".Reset=false`)
}

// A push made after the driver asked for every output (here a gate
// reopen) and before the runtime took the ask: its press is recorded,
// never sent; its levels go out.
func TestEventPressInAPushBeforeTheAskIsRecorded(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	var open atomic.Bool
	open.Store(true)
	d.SetWriteGate(open.Load)
	startEvents(t, s, d)
	open.Store(false)
	waitUntil(t, "the gate seen shut", d.gateShut.Load)
	open.Store(true)
	waitUntil(t, "the ask", d.wanted.Load)
	push(t, d, with(eventValues, "Reset", true))
	waitWrites(t, s, `"W".Setpt=2.5`, `"W".Speed=7`, `"W".Valve=false`)
	push(t, d, eventValues)
	waitWrites(t, s, `"W".Reset=false`)
	dropped(t, d, 0)
}

// Raised while the CPU is in STOP: dropped at RUN entry, never sent late.
// The reassert that follows does not re-command it (its written value
// stays); the levels go out; the release goes out.
func TestEventHeldInStopIsDroppedAtRunEntry(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	startEvents(t, s, d)
	s.SetMode("stop")
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	push(t, d, with(eventValues, "Reset", true, "Speed", int64(9)))
	noWrites(t, s, "the CPU is in STOP")
	s.SetMode("run")
	waitUntil(t, "RUN entry asks for the outputs", d.OutputsWanted)
	push(t, d, with(eventValues, "Reset", true, "Speed", int64(9)))
	waitWriteSet(t, s, `"W".Setpt=2.5`, `"W".Speed=9`, `"W".Valve=false`)
	dropped(t, d, 1)
	push(t, d, with(eventValues, "Speed", int64(9)))
	waitWrites(t, s, `"W".Reset=false`)
}

// The release pushed during the same hold replaces the press: it goes
// out at RUN entry, so the variable is never left set; nothing dropped.
func TestEventReleasedDuringAHoldGoesOut(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	startEvents(t, s, d)
	push(t, d, with(eventValues, "Reset", true))
	waitWrites(t, s, `"W".Reset=true`)
	s.SetMode("stop")
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	push(t, d, eventValues) // the release, held
	s.SetMode("run")
	waitUntil(t, "RUN entry asks for the outputs", d.OutputsWanted)
	push(t, d, eventValues)
	waitWriteSet(t, s, `"W".Reset=false`, `"W".Setpt=2.5`, `"W".Speed=7`, `"W".Valve=false`)
	dropped(t, d, 0)
}

// Raised while the CPU does not answer: dropped when it answers again,
// whatever reassert-on-reconnect says.
func TestEventHeldInAnOutageIsDroppedWhenTheCPUAnswers(t *testing.T) {
	for _, on := range []bool{true, false} {
		t.Run(map[bool]string{true: "reassert on", false: "reassert off"}[on], func(t *testing.T) {
			s, url, cert := eventCPU(t)
			d := newEventWriter(t, url, cert, WithReassertOnReconnect(on))
			startEvents(t, s, d)
			s.StopAnswering()
			waitUntil(t, "offline", func() bool { return !d.Health().Online })
			push(t, d, with(eventValues, "Reset", true))
			s.Answer()
			waitWritable(t, d)
			if on {
				waitUntil(t, "the ask", d.OutputsWanted)
				push(t, d, with(eventValues, "Reset", true))
				waitWrites(t, s, `"W".Setpt=2.5`, `"W".Speed=7`, `"W".Valve=false`)
			} else {
				noWrites(t, s, "a press raised in an outage")
			}
			dropped(t, d, 1)
		})
	}
}

// One failed round holds the writes (__Online stays TRUE): a press raised
// in it is dropped when the next round answers.
func TestEventHeldAfterOneFailedRoundIsDropped(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert, WithScanRate(2*time.Second))
	startEvents(t, s, d)
	s.StopAnswering()
	waitUntil(t, "one failed round", func() bool { return d.Health().PollErrors >= 1 })
	push(t, d, with(eventValues, "Reset", true))
	s.Answer()
	waitUntil(t, "the hold over", func() bool { h := d.Health(); return h.Online && h.WritesHeld == "" })
	if h := d.Health(); h.PollErrors != 1 {
		t.Fatalf("%d failed rounds: this is the one-failed-round case", h.PollErrors)
	}
	noWrites(t, s, "a press raised after a failed round")
	dropped(t, d, 1)
}

// Raised while the mode cannot be read: dropped once it is read again.
func TestEventHeldWhileTheModeIsUnknownIsDropped(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	startEvents(t, s, d)
	s.FailMode(503)
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	push(t, d, with(eventValues, "Reset", true))
	s.FailMode(0)
	waitUntil(t, "the hold over", func() bool { return d.Health().WritesHeld == "" })
	noWrites(t, s, "a press raised while the mode was unknown")
	dropped(t, d, 1)
}

// A press whose write got no answer may have fired: it is not sent again
// (a level is: TestWriteUnansweredIsSentAgain).
func TestEventUnansweredIsNotSentAgain(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	startEvents(t, s, d)
	held, release := s.HoldWrites()
	push(t, d, with(eventValues, "Reset", true))
	<-held
	waitUntil(t, "the write timed out", func() bool { return d.Health().Timeouts == 1 })
	release() // it lands late: it did fire
	waitUntil(t, "the hold over", func() bool { return d.Health().WritesHeld == "" })
	waitWrites(t, s, `"W".Reset=true`)
	dropped(t, d, 1)
	if h := d.Health(); h.Writes != 0 {
		t.Fatalf("Writes %d: the press was not sent again", h.Writes)
	}
}

// A batch split over requests whose first fails: the press in the failed
// request (it may have fired) and the one in the request that never went
// out (it would fire late) are both dropped; the level is sent again.
func TestEventInAFailedBatchIsDropped(t *testing.T) {
	s, url, cert := eventCPU(t)
	s.Put(`"W".Reset2`, &webapitest.Var{Datatype: "bool", Value: false})
	m := Manifest{Tags: append([]Tag{
		{Name: "Reset2", Symbol: `"W".Reset2`, Type: "BOOL", Writable: true, Event: true, Area: "DB"},
	}, eventTags.Tags...)}
	d := newDriver(t, url, cert, m, WithScanRate(100*time.Millisecond), withMaxBatch(2))
	start(t, d)
	waitWritable(t, d)
	push(t, d, with(eventValues, "Reset2", false))
	noWrites(t, s, "the baseline equals the CPU")
	held, release := s.HoldWrites()
	// Two calls a request, the mode read leading each: Reset; Reset2;
	// Speed. The first is held until it times out.
	push(t, d, with(eventValues, "Reset", true, "Reset2", true, "Speed", int64(9)))
	<-held
	waitUntil(t, "the write timed out", func() bool { return d.Health().Timeouts == 1 })
	waitUntil(t, "the level sent again", func() bool { return d.Health().Writes == 1 })
	release()
	waitWriteSet(t, s, `"W".Reset=true`, `"W".Speed=9`)
	dropped(t, d, 2)
}

// A press sent, then STOP and RUN with the program still holding it: the
// reassert at RUN entry does not re-command the trigger; the levels go
// out.
func TestEventNotReassertedAtRunEntry(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	startEvents(t, s, d)
	push(t, d, with(eventValues, "Reset", true))
	waitWrites(t, s, `"W".Reset=true`)
	s.SetMode("stop")
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	s.SetMode("run")
	waitUntil(t, "RUN entry asks for the outputs", d.OutputsWanted)
	push(t, d, with(eventValues, "Reset", true))
	waitWrites(t, s, `"W".Setpt=2.5`, `"W".Speed=7`, `"W".Valve=false`)
	dropped(t, d, 0)
}

// With a runtime driving the driver (BeginScan), the baseline waits in
// the undecided set for a scan that finds the CPU live. A press raised
// there while the CPU is in STOP is dropped, not decided and sent on the
// first live scan.
func TestEventUndecidedPressInStopIsDropped(t *testing.T) {
	s, url, cert := eventCPU(t)
	s.SetMode("stop")
	d := newEventWriter(t, url, cert)
	d.BeginScan() // a runtime drives it
	start(t, d)
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld == "the CPU is in STOP, not RUN" })
	push(t, d, eventValues)                      // the baseline: undecided
	push(t, d, with(eventValues, "Reset", true)) // a press, undecided too
	s.SetMode("run")
	waitWritable(t, d)
	d.BeginScan()
	d.OutputsWanted() // the runtime takes the ask, then pushes
	push(t, d, with(eventValues, "Reset", true))
	noWrites(t, s, "a press raised in STOP before the baseline was decided")
	dropped(t, d, 1)
}

// A press pushed while its output still waits in the baseline for its
// class to be read on this session (RUN entered, the slow class not read
// again yet): no hold ends in between, so it is dropped on the push, not
// decided and sent when that class is read.
func TestEventPressWhileItsClassIsUnreadIsDropped(t *testing.T) {
	s, url, cert := eventCPU(t)
	s.SetMode("stop")
	m := Manifest{Tags: append([]Tag(nil), eventTags.Tags...)}
	m.Tags[0].ScanClass = "slow" // Reset
	d := newDriver(t, url, cert, m, WithScanRate(100*time.Millisecond), WithScanClass("slow", 10*time.Second))
	s.SetDelay(150 * time.Millisecond) // a loaded runner: each reply late
	start(t, d)
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld == "the CPU is in STOP, not RUN" })
	push(t, d, eventValues) // the baseline: undecided while in STOP
	// The slow class's first round is due at start, not 10 s out: let it
	// run in STOP (its next is then 10 s away) before RUN, or on a loaded
	// machine it runs after RUN entry and is live, which is not this case.
	waitUntil(t, "the slow class read once", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return classOf(t, d, "slow").live
	})
	s.SetMode("run")
	waitUntil(t, "the hold over", func() bool { return d.Health().WritesHeld == "" })
	waitUntil(t, "RUN entry asks for the outputs", d.OutputsWanted) // the runtime takes the ask
	d.mu.Lock()
	slowRead := classOf(t, d, "slow").live
	d.mu.Unlock()
	if slowRead {
		t.Fatal("the slow class was read again already: this is the unread-class case")
	}
	push(t, d, with(eventValues, "Reset", true))
	dropped(t, d, 1)
	d.mu.Lock()
	_, waiting := d.undecided["Reset"]
	d.mu.Unlock()
	if waiting {
		t.Fatal("the press still waits to be decided: it would go out when the slow class is read")
	}
	noWrites(t, s, "a press raised before its class was read on this session")
}

// A release written, then the CPU restarts (STOP, RUN) with the variable
// set: the reassert sends the release again, as a level.
func TestEventReleaseReassertedAtRunEntry(t *testing.T) {
	s, url, cert := eventCPU(t)
	d := newEventWriter(t, url, cert)
	startEvents(t, s, d)
	push(t, d, with(eventValues, "Reset", true))
	waitWrites(t, s, `"W".Reset=true`)
	push(t, d, eventValues)
	waitWrites(t, s, `"W".Reset=false`)
	s.SetMode("stop")
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	s.Set(`"W".Reset`, true) // the restart's start value
	s.SetMode("run")
	waitUntil(t, "RUN entry asks for the outputs", d.OutputsWanted)
	push(t, d, eventValues)
	waitWrites(t, s, `"W".Reset=false`, `"W".Setpt=2.5`, `"W".Speed=7`, `"W".Valve=false`)
}

// A write reply says STOP: the rest of the batch waits, and a press in
// that rest is dropped at RUN entry, not sent late.
func TestEventInTheRestAfterAStopReplyIsDropped(t *testing.T) {
	s, url, cert := eventCPU(t)
	s.Put(`"W".Trip`, &webapitest.Var{Datatype: "bool", Value: false})
	m := Manifest{Tags: append([]Tag{
		{Name: "Trip", Symbol: `"W".Trip`, Type: "BOOL", Writable: true, Event: true, Area: "DB"},
	}, eventTags.Tags...)}
	d := newDriver(t, url, cert, m, WithScanRate(5*time.Second), withMaxBatch(2))
	start(t, d)
	waitWritable(t, d)
	push(t, d, with(eventValues, "Trip", false))
	noWrites(t, s, "the baseline equals the CPU")
	s.SetMode("stop") // no round reads it for 5 s
	// Two calls a request, the mode read leading each: Speed; Trip.
	push(t, d, with(eventValues, "Speed", int64(9), "Trip", true))
	waitUntil(t, "the hold", func() bool { return d.Health().WritesHeld != "" })
	if got := s.Writes(); strings.Join(got, " ") != `"W".Speed=9` {
		t.Fatalf("writes %v: the first request only", got)
	}
	s.SetMode("run")
	waitUntil(t, "RUN entry asks for the outputs", d.OutputsWanted)
	push(t, d, with(eventValues, "Speed", int64(9), "Trip", true))
	// Reset's release is reasserted as a level; Trip's press is not.
	waitWriteSet(t, s, `"W".Reset=false`, `"W".Setpt=2.5`, `"W".Speed=9`, `"W".Valve=false`)
	dropped(t, d, 1)
}
