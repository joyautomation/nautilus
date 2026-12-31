package main

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// ScanHungAlarmID is the system alarm of a controller without redundancy
// whose scan does not end (#2098). The project's alarms are evaluated at
// the end of each main scan, so a main scan that hangs stops them all, this
// one included, unless something off the scan evaluates it: scanHung does.
//
// A redundant controller has none: its hung leader stops renewing and the
// other takes over, which has alarms of its own.
const ScanHungAlarmID = "nautilus.scan-hung"

// scanHungAfter is how long a scan runs before the alarm: 10 s, or a third
// of systemd's WatchdogSec if that is less. systemd kills a hung controller
// WatchdogSec after its last heartbeat, and the last one may have left up
// to half of it before the hang was seen, a second or two into the scan.
// That is half of WatchdogSec and a second after the scan began at the
// earliest; a third leaves the page time to go out.
func scanHungAfter(watchdog time.Duration) time.Duration {
	const most = 10 * time.Second
	if watchdog <= 0 || mutNaut("scan_hung_ignores_watchdog") {
		return most
	}
	return min(watchdog/3, most)
}

const (
	// scanHungEvery is how often the scans are looked at.
	scanHungEvery = 50 * time.Millisecond
	// scanHungTick is how often, while one is hung, the alarm is evaluated
	// and escalation looks: the scan's own part in it, done for it.
	scanHungTick = time.Second
)

// scanHung raises the alarm. What it runs takes no lock a scan holds while
// a program or a driver runs: the condition is atomics (StuckScans), and
// the engine's and the dispatcher's locks are taken in a scan only while
// it evaluates the alarms.
type scanHung struct {
	stuck func(least time.Duration) []runtime.StuckScan // Runtime.StuckScans
	after time.Duration
	up    atomic.Bool
}

// newScanHung is nil for a redundant controller.
func newScanHung(proj *project.Project, rt *runtime.Runtime, after time.Duration) *scanHung {
	if proj.Runtime.Coordinator != nil || mutNaut("scan_hung_none") {
		return nil
	}
	return &scanHung{stuck: rt.StuckScans, after: after}
}

func (s *scanHung) alarms() []project.SystemAlarm {
	if s == nil {
		return nil
	}
	return []project.SystemAlarm{{
		Def: alarm.Def{
			ID: ScanHungAlarmID, Tag: "__nautilus.scan-hung",
			// Lent the hang's own text before it is raised.
			Name:     "A scan does not end: its task's logic is not running (the log names the task)",
			Priority: alarm.Critical, Class: "system",
			AutoClear: true,
		},
		Active: s.up.Load,
	}}
}

// run watches the scans until ctx ends. alarms is nil without an alarms:
// section, and then there is nothing to raise.
func (s *scanHung) run(ctx context.Context, alarms *project.Alarms) {
	if s == nil || alarms == nil {
		return
	}
	t := time.NewTicker(scanHungEvery)
	defer t.Stop()
	var last time.Time
	was, wasMain := "", false
	next, nextAt := "", time.Time{} // seen once
	failed := false
	evaluate := func() {
		if err := alarms.EvaluateNow(ScanHungAlarmID); err != nil && !failed {
			failed = true
			slog.Error("the hung scan's alarm cannot be evaluated", "err", err)
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		stuck := s.stuck(s.after)
		msg, mainHung := scanHungText(stuck)
		if msg == was {
			next = ""
			if msg != "" && time.Since(last) >= scanHungTick && !mutNaut("scan_hung_looks_once") {
				last = time.Now()
				evaluate()
			}
			continue
		}
		// Resumed after a freeze (SIGSTOP, a paused container or VM), every
		// loop looks overdue until it has run, so a hang must still be there
		// when they have had the time to: at the next look, but one that did
		// not come at once, as a ticker's first two do then.
		if msg != "" && !mutNaut("scan_hung_one_look") {
			if msg != next {
				next, nextAt = msg, time.Now()
				continue
			}
			if time.Since(nextAt) < scanHungEvery/2 {
				continue
			}
		}
		if was != "" && mainHung && !wasMain && !mutNaut("scan_hung_main_unsaid") {
			// Another task hung first and was paged; that the alarms have
			// stopped as well is news: an occurrence of its own.
			s.up.Store(false)
			evaluate()
		}
		if msg != "" {
			_ = alarms.Engine.Rename(ScanHungAlarmID, msg) // before it is raised
		}
		s.up.Store(msg != "")
		was, wasMain, last = msg, mainHung, time.Now()
		evaluate()
	}
}

// scanHungText names the hung tasks and what has stopped with them, and
// says whether the main task is one; "" for none.
func scanHungText(stuck []runtime.StuckScan) (string, bool) {
	if len(stuck) == 0 {
		return "", false
	}
	var what []string
	mainHung := false
	for _, t := range stuck {
		mainHung = mainHung || t.Task == runtime.MainTaskName
		if t.First != "" {
			what = append(what, fmt.Sprintf("the first scan of task %s does not end, and the start waits for it", t.First))
		} else if t.Late {
			what = append(what, fmt.Sprintf("task %s does not start its scans", t.Task))
		} else {
			what = append(what, fmt.Sprintf("a scan of task %s does not end", t.Task))
		}
	}
	msg := "Controller hung: " + strings.Join(what, ", ") + "."
	if mainHung {
		return msg + " Inputs are not read, outputs are not written, and the project's alarms are not evaluated until it does. Restart the controller", true
	}
	return msg + " Its logic is not running, and what it writes keeps its last values. Restart the controller", false
}
