package alarm

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A member the controller refuses to serve (External Access None, #1629)
// arrives as a zero nobody read. An alarm on it is suppressed, unreadable,
// with the reason on its record (what the alarm list and the HMI show): it
// neither activates nor returns to normal on that zero.
func TestAnAlarmOnARefusedMemberIsSuppressedNotCleared(t *testing.T) {
	refused := map[string]string{}
	clk, tg := newClock(), tags{"Pump.HiAlm": true, "Tank.HiAlm": true}
	e, err := New(Options{Defs: []Def{def("PumpHi", "Pump.HiAlm"), def("TankHi", "Tank.HiAlm")}, Read: tg.read, Now: clk.now,
		Refused: func(p string) (string, bool) { a, ok := refused[p]; return a, ok }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	r := &rig{Engine: e, clk: clk, tags: tg}
	r.Evaluate()
	if st := r.state(t, "PumpHi"); st != UnackActive {
		t.Fatalf("before: %v, want unack-active", st)
	}

	// The member becomes refused: from now on the driver serves its zero.
	refused["Pump.HiAlm"] = "Pump.HiAlm"
	tg["Pump.HiAlm"] = false
	for range 3 {
		r.Evaluate()
	}
	rec := r.rec(t, "PumpHi")
	if rec.State != Suppressed || rec.Suppression != SuppressUnreadable {
		t.Errorf("refused: state %v suppression %q, want suppressed, unreadable", rec.State, rec.Suppression)
	}
	if want := "Pump.HiAlm is not readable on the controller (External Access None)"; rec.Reason != want {
		t.Errorf("reason %q, want %q", rec.Reason, want)
	}
	// What the alarm list serves (GET /api/alarms) says so, never just quiet.
	js, _ := json.Marshal(rec)
	for _, want := range []string{`"suppression":"unreadable"`, `not readable on the controller`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("the record as served lacks %s: %s", want, js)
		}
	}
	if slices.Contains(r.kinds(t), KindRTN) {
		t.Errorf("journal %v: the fake zero returned the alarm to normal", r.kinds(t))
	}
	if st := r.state(t, "TankHi"); st != UnackActive {
		t.Errorf("the other alarm: %v, want unack-active", st)
	}

	// Readable again and still in alarm: it shows as in alarm.
	delete(refused, "Pump.HiAlm")
	tg["Pump.HiAlm"] = true
	r.Evaluate()
	if st := r.state(t, "PumpHi"); st != UnackActive {
		t.Errorf("readable again: %v, want unack-active", st)
	}
}

// A refused member never activates an alarm either: a definition whose
// condition is refused from the start stays suppressed, whatever the zero.
func TestAnAlarmOnARefusedMemberNeverActivates(t *testing.T) {
	clk, tg := newClock(), tags{"Pump.HiAlm": true} // even a "true" it was handed
	e, err := New(Options{Defs: []Def{def("PumpHi", "Pump.HiAlm")}, Read: tg.read, Now: clk.now,
		Refused: func(p string) (string, bool) { return p, p == "Pump.HiAlm" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	r := &rig{Engine: e, clk: clk, tags: tg}
	r.Evaluate()
	if st := r.state(t, "PumpHi"); st != Suppressed {
		t.Errorf("%v, want suppressed", st)
	}
	if slices.Contains(r.kinds(t), KindActive) {
		t.Errorf("journal %v: a refused condition activated", r.kinds(t))
	}
}

// A refused ENABLE reads a zero too. That is not "enable false" (a designed
// suppression an operator reads as "by design"): it is nothing to read.
func TestARefusedEnableIsUnreadableNotDesigned(t *testing.T) {
	d := def("PumpHi", "Pump.HiAlm")
	d.Enable = "Pump.Enabled"
	clk, tg := newClock(), tags{"Pump.HiAlm": true, "Pump.Enabled": false}
	e, err := New(Options{Defs: []Def{d}, Read: tg.read, Now: clk.now,
		Refused: func(p string) (string, bool) { return p, p == "Pump.Enabled" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	r := &rig{Engine: e, clk: clk, tags: tg}
	r.Evaluate()
	rec := r.rec(t, "PumpHi")
	if rec.Suppression != SuppressUnreadable || rec.Reason != "enable Pump.Enabled is not readable on the controller (External Access None)" {
		t.Errorf("refused enable: %q %q, want unreadable with the enable named", rec.Suppression, rec.Reason)
	}
}
