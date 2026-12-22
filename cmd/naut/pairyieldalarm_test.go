package main

import (
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/alarm"
)

// takeoverEntry waits for jr's redundancy.takeover entry and returns its
// cause.
func takeoverEntry(t *testing.T, jr *recJournal) any {
	t.Helper()
	var cause any
	pairWait(t, "the takeover in the journal", 10*time.Second, func() bool {
		for _, e := range jr.entries() {
			if e.Action == "redundancy.takeover" {
				cause = e.Detail["cause"]
				return true
			}
		}
		return false
	})
	return cause
}

// A new pair whose unvouched controller leads first: it gives way to the
// vouched one within seconds. That is part of the pair's start: the
// takeover is journalled as a yield, never as a failover, and raises no
// alarm. yield_untold and yield_at_start_alarmed turn it red.
func TestPairYieldThatEndsTheFirstStartRaisesNoAlarm(t *testing.T) {
	testPairFiles = hotPairAlarmsProject
	jr := &recJournal{}
	solo := make(chan time.Duration, 1) // how long b led
	testPairCommissioning = func(r *pairRig) {
		// a, which the commissioning vouches for, can't lead until b does.
		ok := r.healthy("a")
		ok.Store(false)
		r.nodes["a"].m.SetJournal(jr)
		b := r.nodes["b"].m.q
		go func() {
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && !b.IsLeader(); {
				time.Sleep(2 * time.Millisecond)
			}
			led := time.Now()
			ok.Store(true)
			for end := led.Add(20 * time.Second); time.Now().Before(end) && b.IsLeader(); {
				time.Sleep(2 * time.Millisecond)
			}
			solo <- time.Since(led)
		}()
	}
	t.Cleanup(func() { testPairFiles, testPairCommissioning = nil, nil })
	r := newPairRigFull(t, nil, nil)
	cause := takeoverEntry(t, jr)
	// The yield comes a second or two into b's leadership and the bound is
	// 16 leases: only b's leadership counts, not the rig's own time. Past
	// it the test fails rather than skip, so it never passes unproven.
	if d := <-solo; d > 16*pairLease {
		t.Fatalf("b led %s before it gave way: not the brief start this test is about", d)
	}
	if cause != causeYield {
		t.Fatalf("a's first takeover is journalled as %v, want %q", cause, causeYield)
	}
	if c := r.streamStatus("a").TakeoverCause; c != causeYield {
		t.Errorf("a's status says %q, want %q", c, causeYield)
	}
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if rec, on := r.takeoverRecord("a"); on {
			t.Fatalf("the pair's first start raised the takeover alarm: %q", rec.Name)
		}
	}
}

// A controller that ran the plant alone, for longer than a start lasts,
// and then gave way was taken over from: the alarm is raised, and says
// yield, not failover. yield_start_unbounded turns it red.
func TestPairYieldAfterALongSoloRaisesTheAlarm(t *testing.T) {
	testPairFiles = hotPairAlarmsProject
	jr := &recJournal{}
	testPairCommissioning = func(r *pairRig) {
		ok := r.healthy("a")
		ok.Store(false)
		r.nodes["a"].m.SetJournal(jr)
		b := r.nodes["b"].m.q
		go func() {
			for end := time.Now().Add(20 * time.Second); time.Now().Before(end) && !b.IsLeader(); {
				time.Sleep(2 * time.Millisecond)
			}
			time.Sleep(16*pairLease + time.Second) // past the bound: b leads alone
			ok.Store(true)
		}()
	}
	t.Cleanup(func() { testPairFiles, testPairCommissioning = nil, nil })
	r := newPairRigFull(t, nil, nil)
	if cause := takeoverEntry(t, jr); cause != causeYield {
		t.Fatalf("the takeover is journalled as %v, want %q", cause, causeYield)
	}
	var rec alarm.Record
	pairWait(t, "the takeover alarm on the new leader", 5*time.Second, func() bool {
		var on bool
		rec, on = r.takeoverRecord("a")
		return on
	})
	if want := "Redundancy: a took over from b by yield (b's operator log was unsynced), "; !strings.HasPrefix(rec.Name, want) {
		t.Errorf("the alarm reads %q, want it to begin %q", rec.Name, want)
	}
}
