package alarm

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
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
	if want := "Pump.HiAlm is not readable: the controller refuses to serve it"; rec.Reason != want {
		t.Errorf("reason %q, want %q", rec.Reason, want)
	}
	// What the alarm list serves (GET /api/alarms) says so, never just quiet.
	js, _ := json.Marshal(rec)
	for _, want := range []string{`"suppression":"unreadable"`, `the controller refuses to serve it`} {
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
	if rec.Suppression != SuppressUnreadable || rec.Reason != "enable Pump.Enabled is not readable: the controller refuses to serve it" {
		t.Errorf("refused enable: %q %q, want unreadable with the enable named", rec.Suppression, rec.Reason)
	}
}

// A carried occurrence (restored after a restart) whose member is refused
// when it comes back is held, as for any unreadable condition: the zero
// neither ends it nor journals a return to normal, and once the member is
// readable and still true the same occurrence continues.
func TestARefusedMemberHoldsACarriedOccurrence(t *testing.T) {
	r := newRig(t, def("A", "Pump.HiAlm"))
	r.tags["Pump.HiAlm"] = true
	r.Evaluate()
	old := r.rec(t, "A").Occurrence
	snap := r.Snapshot()

	refused := true
	clk, tg, ring := &clock{t: r.clk.t}, tags{"Pump.HiAlm": false}, NewRing(100)
	e, err := New(Options{Defs: []Def{def("A", "Pump.HiAlm")}, Read: tg.read, Now: clk.now, Journal: ring,
		Refused: func(p string) (string, bool) { return p, refused && p == "Pump.HiAlm" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	e.Restore(snap)
	r2 := &rig{Engine: e, clk: clk, tags: tg, ring: ring}
	r2.Evaluate()
	r2.clk.advance(time.Second)
	r2.Evaluate()
	if rec := r2.rec(t, "A"); rec.State != Suppressed || rec.Suppression != SuppressUnreadable {
		t.Errorf("after the restart, refused: %v %q", rec.State, rec.Suppression)
	}
	if slices.Contains(r2.kinds(t), KindRTN) {
		t.Errorf("journal %v: the zero ended the carried occurrence", r2.kinds(t))
	}
	refused = false
	r2.tags["Pump.HiAlm"] = true
	r2.Evaluate()
	if rec := r2.rec(t, "A"); rec.Occurrence != old || (rec.State != UnackActive && rec.State != AckActive) {
		t.Errorf("readable again: occurrence %q state %v, want the carried %q active", rec.Occurrence, rec.State, old)
	}
}

// A shelved alarm whose member becomes refused journals no return to
// normal on the zero either.
func TestARefusedMemberDoesNotClearAShelvedAlarm(t *testing.T) {
	refused := false
	clk, tg := newClock(), tags{"Pump.HiAlm": true}
	e, err := New(Options{Defs: []Def{def("A", "Pump.HiAlm")}, Read: tg.read, Now: clk.now,
		Refused: func(p string) (string, bool) { return p, refused && p == "Pump.HiAlm" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	r := &rig{Engine: e, clk: clk, tags: tg}
	r.Evaluate()
	if err := r.Shelve("A", r.clk.at(time.Hour), "op"); err != nil {
		t.Fatal(err)
	}
	refused, r.tags["Pump.HiAlm"] = true, false
	r.Evaluate()
	if slices.Contains(r.kinds(t), KindRTN) {
		t.Errorf("journal %v: the zero returned a shelved alarm to normal", r.kinds(t))
	}
	if rec := r.rec(t, "A"); rec.Suppression != SuppressUnreadable {
		t.Errorf("shelved and refused: %v %q, want the refusal said", rec.State, rec.Suppression)
	}
}

// The hold is bounded, as for any unreadable condition: a member still
// refused after CarryHold ends the carried occurrence (it could not be
// read), so a member refused for good never pins an old occurrence open
// forever; readable and true later, it is a new occurrence.
func TestARefusedMemberHoldsACarryOnlyUntilCarryHold(t *testing.T) {
	r := newRig(t, def("A", "Pump.HiAlm"))
	r.tags["Pump.HiAlm"] = true
	r.Evaluate()
	old := r.rec(t, "A").Occurrence
	snap := r.Snapshot()

	refused := true
	clk, tg, ring := &clock{t: r.clk.t}, tags{"Pump.HiAlm": false}, NewRing(100)
	e, err := New(Options{Defs: []Def{def("A", "Pump.HiAlm")}, Read: tg.read, Now: clk.now, Journal: ring, CarryHold: time.Minute,
		Refused: func(p string) (string, bool) { return p, refused && p == "Pump.HiAlm" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.Close() })
	e.Restore(snap)
	r2 := &rig{Engine: e, clk: clk, tags: tg, ring: ring}
	r2.Evaluate()
	r2.clk.advance(2 * time.Minute)
	r2.Evaluate()
	refused = false
	r2.tags["Pump.HiAlm"] = true
	r2.Evaluate()
	if rec := r2.rec(t, "A"); rec.Occurrence == old {
		t.Errorf("refused past CarryHold, the carried occurrence %q continued: it should have ended", old)
	}
}
