package main

import (
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/runtime"
)

// TakeoverAlarmID is the system alarm a pair member raises when it takes
// over from its peer (a failover, a switchover, a failback, a hand-back
// or a yield; never the pair's first start, a yield that ends it included): one occurrence per takeover,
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

// takeoverAlarmText is what the alarm says of one takeover, on one line:
// who took over from whom, how, its times (takeoverTimes.text), and the
// global instances it reset.
func takeoverAlarmText(self, peer, cause string, rep runtime.TakeoverReport, times takeoverTimes) string {
	how := "hot"
	if !rep.Hot {
		how = "cold (" + rep.Reason + ")"
	}
	if cause == causeYield {
		cause += " (" + peer + "'s operator log was unsynced)"
	}
	t := fmt.Sprintf("Redundancy: %s took over from %s by %s, %s: %s", self, peer, cause, how, times.text())
	if n := len(rep.InstancesReset); n > 0 {
		names := make([]string, n)
		for i, l := range rep.InstancesReset {
			names[i], _, _ = strings.Cut(l, " ")
		}
		t += fmt.Sprintf("; %d global block instance(s) reset: %s", n, strings.Join(names, ", "))
	}
	return t
}

// takeoverTimes is one takeover's times, measured from the newest state
// this process received from the old leader (heard): until it was elected
// (elected, -1 when the edge was not timed) and until it led (since), and
// what it waited for between. measured is false when no state from the
// old leader reached this process: then nothing is.
type takeoverTimes struct {
	measured       bool
	since, elected time.Duration
	waits          runtime.TakeoverWaits
}

// measureTakeover is rep's times from heard.
func measureTakeover(heard time.Time, rep runtime.TakeoverReport) takeoverTimes {
	if heard.IsZero() || rep.LedAt.IsZero() {
		return takeoverTimes{}
	}
	t := takeoverTimes{measured: true, since: rep.LedAt.Sub(heard), elected: -1, waits: rep.Waits}
	if !rep.ElectedAt.IsZero() && !mutNaut("takeover_elected_unsplit") {
		t.elected = max(rep.ElectedAt.Sub(heard), 0)
	}
	return t
}

// waitedMin is the shortest wait a takeover's text names.
const waitedMin = 10 * time.Millisecond

// text is the times in words: "elected 1.1s after the old leader's last
// state, leading 1.6s after it (0.5s waiting for live inputs)".
func (t takeoverTimes) text() string {
	if !t.measured {
		return "time not measured (no state from the old leader reached this controller since it started)"
	}
	r := func(d time.Duration) string { return d.Round(time.Millisecond).String() }
	if t.elected < 0 {
		return "leading " + r(t.since) + " after the old leader's last state"
	}
	s := "elected " + r(t.elected) + " after the old leader's last state, leading " + r(t.since) + " after it"
	var w []string
	for _, x := range []struct {
		d    time.Duration
		what string
	}{{t.waits.Prepare, "flushing the state and reading the store"}, {t.waits.Inputs, "waiting for live inputs"}, {t.waits.Log, "catching up the operator log"}} {
		if x.d >= waitedMin {
			w = append(w, r(x.d)+" "+x.what)
		}
	}
	if len(w) > 0 {
		s += " (" + strings.Join(w, ", ") + ")"
	}
	return s
}

// journal puts the times in a redundancy.takeover entry's detail.
func (t takeoverTimes) journal(detail map[string]any) {
	if !t.measured {
		detail["sinceLastState"] = "not measured: no state from the old leader reached this controller since it started"
		return
	}
	detail["sinceLastStateMs"] = t.since.Milliseconds()
	if t.elected >= 0 {
		detail["electedAfterMs"] = t.elected.Milliseconds()
		detail["waits"] = map[string]int64{"prepareMs": t.waits.Prepare.Milliseconds(), "inputsMs": t.waits.Inputs.Milliseconds(), "logMs": t.waits.Log.Milliseconds()}
	}
}

// status puts the times in the stream's status.
func (t takeoverTimes) status(st *leader.StreamStatus) {
	if !t.measured {
		return
	}
	since := t.since.Milliseconds()
	st.TakeoverSinceLastStateMs = &since
	if t.elected >= 0 {
		e := t.elected.Milliseconds()
		st.TakeoverElectedAfterMs = &e
		st.TakeoverWaitPrepareMs, st.TakeoverWaitInputsMs, st.TakeoverWaitLogMs = t.waits.Prepare.Milliseconds(), t.waits.Inputs.Milliseconds(), t.waits.Log.Milliseconds()
	}
}

// takeoverTimesOf reads the times back from a status (naut redundancy
// status, which has only the status).
func takeoverTimesOf(st *leader.StreamStatus) (takeoverTimes, bool) {
	if st.TakeoverSinceLastStateMs == nil {
		return takeoverTimes{}, false
	}
	ms := func(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
	t := takeoverTimes{measured: true, since: ms(*st.TakeoverSinceLastStateMs), elected: -1,
		waits: runtime.TakeoverWaits{Prepare: ms(st.TakeoverWaitPrepareMs), Inputs: ms(st.TakeoverWaitInputsMs), Log: ms(st.TakeoverWaitLogMs)}}
	if st.TakeoverElectedAfterMs != nil {
		t.elected = ms(*st.TakeoverElectedAfterMs)
	}
	return t, true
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
