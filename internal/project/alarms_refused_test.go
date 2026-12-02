package project

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

const refusedAlarms = alarmTags + `
alarms:
  rules:
    - match: { type: AnalogInput, member: HH }
      priority: high
`

const hhTag = "RTU9_ZONE15_FIT_001.HH"

// refusedRig is the project's alarm engine over a runtime whose driver is
// a Memory one: a test sets values, member qualities and refusals on it.
func refusedRig(t *testing.T) (*runtime.Runtime, *nio.Memory, *alarm.Engine) {
	t.Helper()
	proj, err := Load(alarmFS(refusedAlarms, nil), "")
	if err != nil {
		t.Fatal(err)
	}
	mem := nio.NewMemory()
	proj.Runtime.Driver = mem
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := proj.AlarmEngine(rt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	return rt, mem, eng
}

func hhRecord(t *testing.T, eng *alarm.Engine) alarm.Record {
	t.Helper()
	for _, rec := range eng.Records() {
		if rec.Tag == hhTag {
			return rec
		}
	}
	t.Fatalf("no alarm on %s", hhTag)
	return alarm.Record{}
}

func journalKinds(t *testing.T, eng *alarm.Engine) []string {
	t.Helper()
	evs, err := eng.Journal(time.Time{}, time.Time{}, alarm.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range evs {
		out = append(out, e.Kind)
	}
	return out
}

// THE SAFETY CASE (Fable review of #1637): a member that is Bad for any
// reason but a refusal — a comms fault, a failed read, an instance member
// the driver marks Bad — is a reading gone wrong, and its alarm keeps
// annunciating. Only a refusal (io.RefusalReporter) suppresses. Hiding a
// real alarm on a comms fault would be worse than the false zero.
func TestABadMemberThatIsNotRefusedStillAlarms(t *testing.T) {
	rt, mem, eng := refusedRig(t)
	mem.SetQuality(hhTag, nio.Bad)
	mem.SetQuality("RTU9_ZONE15_FIT_001", nio.Stale)
	rt.Tags().SetPath("RTU9_ZONE15_FIT_001.PV", 150.0)
	rt.Scan()
	rec := hhRecord(t, eng)
	if rec.State == alarm.Suppressed {
		t.Fatalf("a Bad, unrefused member suppressed its alarm: %q %q", rec.Suppression, rec.Reason)
	}
	if got := eng.Summary().Active; got != 1 {
		t.Errorf("active = %d, want 1: the alarm must annunciate", got)
	}
}

// End to end: the driver says the member is refused, and the project's
// alarm engine sees it through the runtime — suppressed, unreadable, with
// the reason, even with its value in alarm.
func TestAnAlarmOnARefusedMemberIsSuppressed(t *testing.T) {
	rt, mem, eng := refusedRig(t)
	mem.SetRefused(hhTag)
	rt.Tags().SetPath("RTU9_ZONE15_FIT_001.PV", 150.0)
	rt.Scan()
	rec := hhRecord(t, eng)
	if rec.State != alarm.Suppressed || rec.Suppression != alarm.SuppressUnreadable {
		t.Errorf("%v %q, want suppressed, unreadable", rec.State, rec.Suppression)
	}
	if want := hhTag + " is not readable: the controller refuses to serve it"; rec.Reason != want {
		t.Errorf("reason %q, want %q", rec.Reason, want)
	}
	if got := eng.Summary().Active; got != 0 {
		t.Errorf("active = %d: the refused member alarmed", got)
	}
}

// A refusal arriving MID-RUN, while the alarm is active, in the same poll
// that first serves the zero: the scan that reads the zero is evaluated
// knowing the member is refused, so no `rtn` (an all-clear to the
// notifiers) is ever journalled. The time-based cache this replaced let
// that through for up to a second (Fable review of #1637, reproduced).
func TestARefusalMidRunNeverClearsTheAlarm(t *testing.T) {
	rt, mem, eng := refusedRig(t)
	rt.Tags().SetPath("RTU9_ZONE15_FIT_001.PV", 150.0)
	rt.Scan()
	if got := eng.Summary().Active; got != 1 {
		t.Fatalf("before: active = %d, want 1", got)
	}
	// The poll that meets the refusal: the driver marks it, then publishes
	// the member's zero (here: the condition reads false from now on).
	mem.SetRefused(hhTag)
	rt.Tags().SetPath("RTU9_ZONE15_FIT_001.PV", 0.0)
	for range 3 {
		rt.Scan()
	}
	if kinds := journalKinds(t, eng); slices.Contains(kinds, alarm.KindRTN) {
		t.Errorf("journal %v: the zero cleared the alarm", kinds)
	}
	if rec := hhRecord(t, eng); rec.State != alarm.Suppressed || rec.Suppression != alarm.SuppressUnreadable {
		t.Errorf("%v %q, want suppressed, unreadable", rec.State, rec.Suppression)
	}
}

// refusedCache: re-read only when the revision moves, covering at member
// boundaries without regard to case, no allocation while nothing is
// refused.
func TestRefusedCache(t *testing.T) {
	var rev uint64 = 1
	list := []string{"Pump.Span", "Tank[2].Lvl"}
	reads := 0
	f := refusedCache(func() uint64 { return rev }, func() []string { reads++; return list })
	for path, want := range map[string]string{
		"Pump.Span": "Pump.Span", "pump.span.Hi": "Pump.Span", "Pump.Span[1]": "Pump.Span",
		"Tank[2].Lvl": "Tank[2].Lvl", "Pump.SpanX": "", "Pump": "", "Pump.Raw": "",
	} {
		if addr, ok := f(path); addr != want || ok != (want != "") {
			t.Errorf("%q → %q %v, want %q", path, addr, ok, want)
		}
	}
	if reads != 1 {
		t.Errorf("the list was read %d times at one revision, want once", reads)
	}
	list = nil
	if _, ok := f("Pump.Span"); !ok {
		t.Error("forgot the list without the revision moving")
	}
	rev++
	if _, ok := f("Pump.Span"); ok {
		t.Error("still refused after the revision moved and the list emptied")
	}
	// Fresh paths each call: a cache would hide an allocation per new path.
	paths := make([]string, 200)
	for i := range paths {
		paths[i] = fmt.Sprintf("Tag%d.Member", i)
	}
	i := 0
	if allocs := testing.AllocsPerRun(100, func() { f(paths[i%len(paths)]); i++ }); allocs != 0 {
		t.Errorf("%v allocations per call while nothing is refused", allocs)
	}
}
