package main

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// TakeoverAlarmID is the system alarm a pair member raises when it takes
// over from its peer (a failover, a switchover, a failback or a
// hand-back; never the pair's first start): one occurrence per takeover,
// low priority, latched until an operator acknowledges it, its text that
// takeover's (takeoverAlarmText). The new leader raises it once it leads,
// so it outlives the takeover that caused it.
const TakeoverAlarmID = "nautilus.pair-takeover"

// takeoverAlarm is the member's side of TakeoverAlarmID: the engine to lend
// the text to, and the one-shot raise the engine's next evaluation takes.
type takeoverAlarm struct {
	eng   atomic.Pointer[alarm.Engine]
	raise atomic.Bool
}

// takeoverAlarms is the takeover alarm on a pair member, nil outside one.
func takeoverAlarms(m *pairMember) []project.SystemAlarm {
	if m == nil {
		return nil
	}
	leading := m.q.IsLeader // lock-free (as holdAlarms)
	return []project.SystemAlarm{{
		Def: alarm.Def{
			ID: TakeoverAlarmID, Tag: "__nautilus.pair-takeover",
			Name:     "Redundancy: this controller took over from its peer (naut redundancy status, or the journal's redundancy.takeover entry, say how)",
			Priority: alarm.Low, Class: "system",
			AckRequired: true, AutoClear: false,
		},
		// True for the one evaluation that takes the raise: the alarm
		// activates, returns to normal at the next, and stays in the list
		// until acknowledged.
		Active: func() bool { return leading() && m.takeover.raise.Swap(false) },
	}}
}

// takeoverAlarmText is what the alarm says of one takeover: who took over
// from whom, how, how long after the old leader's last image, and the
// global instances it reset.
func takeoverAlarmText(self, peer, cause string, rep runtime.TakeoverReport, since time.Duration) string {
	how := "hot"
	if !rep.Hot {
		how = "cold (" + rep.Reason + ")"
	}
	t := fmt.Sprintf("Redundancy: %s took over from %s by %s, %s, ", self, peer, cause, how)
	if since >= 0 {
		t += fmt.Sprintf("leading %s after the old leader's last image", since.Round(time.Millisecond))
	} else {
		t += "time not measured (no image from the old leader reached this controller since it started)"
	}
	if n := len(rep.InstancesReset); n > 0 {
		names := make([]string, n)
		for i, l := range rep.InstancesReset {
			names[i], _, _ = strings.Cut(l, " ")
		}
		t += fmt.Sprintf("; %d global block instance(s) reset: %s", n, strings.Join(names, ", "))
	}
	return t
}

// raiseTakeover lends the takeover's text to the alarm and raises it at
// the engine's next evaluation. Not under the engine's lock.
func (m *pairMember) raiseTakeover(text string) {
	if mutNaut("takeover_alarm_never") {
		return
	}
	if e := m.takeover.eng.Load(); e != nil {
		_ = e.Rename(TakeoverAlarmID, text)
	}
	m.takeover.raise.Store(true)
}
