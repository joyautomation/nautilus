package project

import (
	"fmt"
	"testing"

	"github.com/joyautomation/nautilus/alarm"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// End to end: the driver reports a member it could not read Bad (a member
// the controller refuses, #1629), and the project's alarm engine sees it
// through the runtime — the alarm on that member is suppressed, unreadable,
// even with its value in alarm, while its neighbour alarms as usual.
func TestAnAlarmOnAMemberTheDriverCannotReadIsSuppressed(t *testing.T) {
	proj, err := Load(alarmFS(alarmTags+`
alarms:
  rules:
    - match: { type: AnalogInput, member: HH }
      priority: high
`, nil), "")
	if err != nil {
		t.Fatal(err)
	}
	mem := nio.NewMemory()
	mem.SetQuality("RTU9_ZONE15_FIT_001.HH", nio.Bad)
	proj.Runtime.Driver = mem
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := proj.AlarmEngine(rt)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	rt.Tags().SetPath("RTU9_ZONE15_FIT_001.PV", 150.0)
	rt.Scan()
	var found bool
	for _, rec := range eng.Records() {
		if rec.Tag != "RTU9_ZONE15_FIT_001.HH" {
			continue
		}
		found = true
		if rec.State != alarm.Suppressed || rec.Suppression != alarm.SuppressUnreadable {
			t.Errorf("%s: %v %q, want suppressed, unreadable", rec.ID, rec.State, rec.Suppression)
		}
	}
	if !found {
		t.Fatal("no alarm on RTU9_ZONE15_FIT_001.HH")
	}
	if got := eng.Summary().Active; got != 0 {
		t.Errorf("active = %d: the refused member alarmed", got)
	}
}

// refusedCache: covering at member boundaries without regard to case, the
// list re-read once a second of clock, no allocation while nothing is
// refused.
func TestRefusedCache(t *testing.T) {
	var now int64 = 10_000
	list := []string{"Pump.Span", "Tank[2].Lvl"}
	reads := 0
	f := refusedCache(func() []string { reads++; return list }, func() int64 { return now })
	for path, want := range map[string]string{
		"Pump.Span": "Pump.Span", "pump.span.Hi": "Pump.Span", "Pump.Span[1]": "Pump.Span",
		"Tank[2].Lvl": "Tank[2].Lvl", "Pump.SpanX": "", "Pump": "", "Pump.Raw": "",
	} {
		if addr, ok := f(path); addr != want || ok != (want != "") {
			t.Errorf("%q → %q %v, want %q", path, addr, ok, want)
		}
	}
	if reads != 1 {
		t.Errorf("the list was read %d times inside one second, want once", reads)
	}
	list = nil
	if _, ok := f("Pump.Span"); !ok {
		t.Error("forgot the list before a second passed")
	}
	now += 1000
	if _, ok := f("Pump.Span"); ok {
		t.Error("still refused a second after the driver stopped saying so")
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
