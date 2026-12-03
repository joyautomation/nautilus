package main

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/runtime"
)

// hotPairAlarmsProject is hotPairProject with an alarms: section, so the
// members build an alarm engine and raise their system alarms.
func hotPairAlarmsProject(a, b, w string) fstest.MapFS {
	fs := hotPairProject(a, b, w)
	y := string(fs["nautilus.yaml"].Data)
	fs["nautilus.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(y, "redundancy:\n", "alarms:\n  defs:\n    - { id: Done, tag: TonDone }\nredundancy:\n", 1))}
	return fs
}

// takeoverRecord is member n's takeover alarm record, if it has one in the
// list.
func (r *pairRig) takeoverRecord(n string) (alarm.Record, bool) {
	for _, rec := range r.nodes[n].eng.Records() {
		if rec.ID == TakeoverAlarmID {
			return rec, rec.State != alarm.Normal
		}
	}
	return alarm.Record{}, false
}

// A takeover is measured and alarmed (naut-lead, for the redundancy demo):
// the new leader reports how long after the old leader's last state it
// led, in status, the journal and the alarm, and raises one low-priority
// system alarm naming the takeover, which stays until acknowledged.
func TestPairTakeoverIsMeasuredAndAlarmed(t *testing.T) {
	testPairFiles = hotPairAlarmsProject
	t.Cleanup(func() { testPairFiles = nil })
	r := newPairRigFull(t, nil, nil)
	lead := r.leader()
	stand := other(lead)
	jr := &recJournal{}
	r.nodes[stand].m.SetJournal(jr)
	r.inSync(t, stand)
	r.shadowed(t, lead)
	if _, on := r.takeoverRecord(lead); on {
		t.Fatal("the pair's first start raised the takeover alarm: a start is no takeover")
	}
	killed := time.Now()
	r.nodes[lead].crash()
	if got := r.leader(); got != stand {
		t.Fatalf("after the kill: leader %q, want %s", got, stand)
	}
	pairWait(t, "the new leader's takeover report", 5*time.Second, func() bool {
		s := r.streamStatus(stand)
		return s != nil && s.Takeover != "" && s.TakeoverSinceLastStateMs != nil
	})
	s := r.streamStatus(stand)
	led := time.Since(killed) + 5*time.Second // the image is up to an interval before the kill
	if s.Takeover != "hot" || *s.TakeoverSinceLastStateMs <= 0 || time.Duration(*s.TakeoverSinceLastStateMs)*time.Millisecond > led {
		t.Fatalf("takeover %q, %d ms since the last image; want hot, measured, under %s", s.Takeover, *s.TakeoverSinceLastStateMs, led)
	}
	if s.TakeoverElectedAfterMs == nil || *s.TakeoverElectedAfterMs > *s.TakeoverSinceLastStateMs {
		t.Errorf("elected after %v ms, leading after %d ms: want elected measured, and no later than leading", s.TakeoverElectedAfterMs, *s.TakeoverSinceLastStateMs)
	}
	if line := streamLine(s); !strings.Contains(line, fmt.Sprintf("leading %s after it", time.Duration(*s.TakeoverSinceLastStateMs)*time.Millisecond)) || !strings.Contains(line, "elected ") {
		t.Errorf("naut redundancy status line %q does not say the time", line)
	}
	pairWait(t, "the takeover in the journal, measured", 5*time.Second, func() bool {
		for _, e := range jr.entries() {
			if e.Action == "redundancy.takeover" && e.Detail["sinceLastStateMs"] != nil && e.Detail["electedAfterMs"] != nil {
				return true
			}
		}
		return false
	})
	var rec alarm.Record
	pairWait(t, "the takeover alarm on the new leader", 5*time.Second, func() bool {
		var on bool
		rec, on = r.takeoverRecord(stand)
		return on
	})
	want := fmt.Sprintf("Redundancy: %s took over from %s by failover, hot: elected ", stand, lead)
	if !strings.HasPrefix(rec.Name, want) || !strings.Contains(rec.Name, "after the old leader's last state, leading ") || strings.Contains(rec.Name, "\n") {
		t.Errorf("the alarm reads %q, want it to begin %q and say the time", rec.Name, want)
	}
	if rec.Priority != alarm.Low || !rec.State.Unacked() {
		t.Errorf("the alarm: priority %v, state %v; want low, unacknowledged", rec.Priority, rec.State)
	}
	// It is the event's, not a condition: it stays only until acknowledged.
	pairWait(t, "the alarm to return to normal, still unacknowledged", 5*time.Second, func() bool {
		rec, _ = r.takeoverRecord(stand)
		return rec.State == alarm.UnackRTN
	})
	if code, b, _ := r.call(stand, "POST", "/api/alarms/ack", fmt.Sprintf(`{"ids":[%q],"by":"op"}`, TakeoverAlarmID)); code != 200 {
		t.Fatalf("ack: %d %s", code, b)
	}
	pairWait(t, "the acknowledged takeover alarm to leave the list", 5*time.Second, func() bool {
		_, on := r.takeoverRecord(stand)
		return !on
	})
}

// A standby that restarted and received no image from the leader since
// does not measure its takeover from its retain file's older image (from
// an earlier life of this process): it says the time was not measured
// (naut-lead's check).
func TestPairTakeoverAfterARestartIsNotMeasured(t *testing.T) {
	testPairFiles = hotPairAlarmsProject
	t.Cleanup(func() { testPairFiles = nil })
	r := newPairRigFull(t, nil, nil)
	lead := r.leader()
	stand := other(lead)
	r.inSync(t, stand) // its retain file holds images
	r.nodes[stand].crash()
	r.nodes[lead].m.stream.hold.Store(true) // the leader sends nothing from here
	r.restart(stand)
	jr := &recJournal{}
	r.nodes[stand].m.SetJournal(jr)
	time.Sleep(2 * pairLease)
	r.nodes[lead].crash()
	if got := r.leader(); got != stand {
		t.Fatalf("after the kill: leader %q, want %s", got, stand)
	}
	pairWait(t, "the new leader's takeover report", 5*time.Second, func() bool {
		s := r.streamStatus(stand)
		return s != nil && s.Takeover != ""
	})
	if s := r.streamStatus(stand); s.TakeoverSinceLastStateMs != nil {
		t.Errorf("takeover measured %d ms since the last state: no state reached this process", *s.TakeoverSinceLastStateMs)
	}
	pairWait(t, "the takeover in the journal, not measured", 5*time.Second, func() bool {
		for _, e := range jr.entries() {
			if e.Action == "redundancy.takeover" {
				return e.Detail["sinceLastStateMs"] == nil && strings.HasPrefix(fmt.Sprint(e.Detail["sinceLastState"]), "not measured")
			}
		}
		return false
	})
	pairWait(t, "the takeover alarm, not measured", 5*time.Second, func() bool {
		rec, on := r.takeoverRecord(stand)
		return on && strings.Contains(rec.Name, "time not measured")
	})
}

// The alarm's text names who took over from whom, how, its times (elected
// and leading, after the old leader's last state, and the waits between
// that are worth naming), and the global instances a hot takeover reset.
func TestTakeoverAlarmText(t *testing.T) {
	rep := runtime.TakeoverReport{Hot: true, InstancesReset: []string{"GC reset and restored from retain: the image held no copy of it", "T1 reset to its declaration: the image held no copy of it"}}
	times := takeoverTimes{measured: true, since: 1600 * time.Millisecond, elected: 1100 * time.Millisecond,
		waits: runtime.TakeoverWaits{Prepare: 3 * time.Millisecond, Inputs: 480 * time.Millisecond, Log: 20 * time.Millisecond}}
	got := takeoverAlarmText("b", "a", "failover", rep, times)
	want := "Redundancy: b took over from a by failover, hot: elected 1.1s after the old leader's last state, leading 1.6s after it (480ms waiting for live inputs, 20ms catching up the operator log); 2 global block instance(s) reset: GC, T1"
	if got != want {
		t.Errorf("text\n got %q\nwant %q", got, want)
	}
	got = takeoverAlarmText("a", "b", "switchover", runtime.TakeoverReport{Reason: "the image is of another nautilus build"}, takeoverTimes{})
	want = "Redundancy: a took over from b by switchover, cold (the image is of another nautilus build): time not measured (no state from the old leader reached this controller since it started)"
	if got != want {
		t.Errorf("text\n got %q\nwant %q", got, want)
	}
	// The split comes from the report: elected and leading from the newest
	// state's arrival, a takeover with no timed edge leading only.
	heard := time.Unix(100, 0)
	m := measureTakeover(heard, runtime.TakeoverReport{ElectedAt: heard.Add(time.Second), LedAt: heard.Add(1500 * time.Millisecond), Waits: runtime.TakeoverWaits{Inputs: 400 * time.Millisecond}})
	if !m.measured || m.elected != time.Second || m.since != 1500*time.Millisecond || m.waits.Inputs != 400*time.Millisecond {
		t.Errorf("measured %+v", m)
	}
	if m := measureTakeover(heard, runtime.TakeoverReport{LedAt: heard.Add(time.Second)}); m.elected != -1 || m.text() != "leading 1s after the old leader's last state" {
		t.Errorf("no timed edge: %+v %q", m, m.text())
	}
}
