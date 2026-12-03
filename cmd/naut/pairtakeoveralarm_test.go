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
// the new leader reports how long after the old leader's last image it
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
		return s != nil && s.Takeover != "" && s.TakeoverSinceLastImageMs != nil
	})
	s := r.streamStatus(stand)
	led := time.Since(killed) + 5*time.Second // the image is up to an interval before the kill
	if s.Takeover != "hot" || *s.TakeoverSinceLastImageMs <= 0 || time.Duration(*s.TakeoverSinceLastImageMs)*time.Millisecond > led {
		t.Fatalf("takeover %q, %d ms since the last image; want hot, measured, under %s", s.Takeover, *s.TakeoverSinceLastImageMs, led)
	}
	if line := streamLine(s); !strings.Contains(line, fmt.Sprintf("leading %s after the old leader's last image", time.Duration(*s.TakeoverSinceLastImageMs)*time.Millisecond)) {
		t.Errorf("naut redundancy status line %q does not say the time", line)
	}
	pairWait(t, "the takeover in the journal, measured", 5*time.Second, func() bool {
		for _, e := range jr.entries() {
			if e.Action == "redundancy.takeover" && e.Detail["sinceLastImageMs"] != nil {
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
	want := fmt.Sprintf("Redundancy: %s took over from %s by failover, hot, leading ", stand, lead)
	if !strings.HasPrefix(rec.Name, want) || !strings.Contains(rec.Name, "after the old leader's last image") {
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
	if s := r.streamStatus(stand); s.TakeoverSinceLastImageMs != nil {
		t.Errorf("takeover measured %d ms since the last image: no image reached this process", *s.TakeoverSinceLastImageMs)
	}
	pairWait(t, "the takeover in the journal, not measured", 5*time.Second, func() bool {
		for _, e := range jr.entries() {
			if e.Action == "redundancy.takeover" {
				return e.Detail["sinceLastImageMs"] == nil && strings.HasPrefix(fmt.Sprint(e.Detail["sinceLastImage"]), "not measured")
			}
		}
		return false
	})
	pairWait(t, "the takeover alarm, not measured", 5*time.Second, func() bool {
		rec, on := r.takeoverRecord(stand)
		return on && strings.Contains(rec.Name, "time not measured")
	})
}

// The alarm's text names who took over from whom, how, the time, and the
// global instances a hot takeover reset.
func TestTakeoverAlarmText(t *testing.T) {
	rep := runtime.TakeoverReport{Hot: true, InstancesReset: []string{"GC reset and restored from retain: the image held no copy of it", "T1 reset to its declaration: the image held no copy of it"}}
	got := takeoverAlarmText("b", "a", "failover", rep, 1234*time.Millisecond)
	want := "Redundancy: b took over from a by failover, hot, leading 1.234s after the old leader's last image; 2 global block instance(s) reset: GC, T1"
	if got != want {
		t.Errorf("text\n got %q\nwant %q", got, want)
	}
	got = takeoverAlarmText("a", "b", "switchover", runtime.TakeoverReport{Reason: "the image is of another nautilus build"}, -1)
	want = "Redundancy: a took over from b by switchover, cold (the image is of another nautilus build), time not measured (no image from the old leader reached this controller since it started)"
	if got != want {
		t.Errorf("text\n got %q\nwant %q", got, want)
	}
}
