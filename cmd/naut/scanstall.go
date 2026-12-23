package main

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// ScanStallAlarmID is the system alarm a redundant controller raises while
// its scans keep shutting its own write gate, so that outputs are not sent
// (#2096): from the second such stall within a window until a window passes
// without one (runtime.ScanStalls).
const ScanStallAlarmID = "nautilus.scan-stall"

// scanStallEvery is how often the stalls are looked at.
const scanStallEvery = 50 * time.Millisecond

// scanStall watches one redundant controller's stalls, for the alarm and
// the warning in /api/cluster. Nil without redundancy: a lone controller
// sends its outputs when the slow scan ends.
type scanStall struct {
	rt     *runtime.Runtime
	advice string
	raised atomic.Bool
}

func newScanStall(proj *project.Project, rt *runtime.Runtime) *scanStall {
	if proj.Runtime.Coordinator == nil || mutNaut("scan_stall_unwatched") {
		return nil
	}
	s := &scanStall{rt: rt, advice: "Shorten the scan (a Kubernetes lease's time is fixed)"}
	if proj.Redundancy.Pair() {
		s.advice = fmt.Sprintf("Shorten the scan or raise redundancy.lease, now %s (the witness takes the same --lease)", proj.Redundancy.LeaseTime())
	}
	return s
}

// alarms is the system alarm. Its name is lent the stall's own text
// (stallText) before it is raised.
func (s *scanStall) alarms() []project.SystemAlarm {
	if s == nil {
		return nil
	}
	return []project.SystemAlarm{{
		Def: alarm.Def{
			ID: ScanStallAlarmID, Tag: "__nautilus.scan-stall",
			Name:     "Redundancy: outputs are not being sent, as scans take too long for the lease (naut redundancy status says which task)",
			Priority: alarm.High, Class: "system",
			AckRequired: true, AutoClear: true,
		},
		Active: s.raised.Load,
	}}
}

// run keeps the warning and the alarm until ctx ends. eng is nil without
// an alarms: section.
func (s *scanStall) run(ctx context.Context, el runtime.Coordinator, eng *alarm.Engine) {
	if s == nil {
		return
	}
	cond, _ := el.(interface{ SetCondition(key, msg string) })
	t := time.NewTicker(scanStallEvery)
	defer t.Stop()
	was := ""
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			msg := s.text(s.rt.ScanStalls(now))
			if msg == was {
				continue
			}
			was = msg
			if cond != nil {
				cond.SetCondition("scan-stall", msg)
			}
			if eng != nil && msg != "" {
				_ = eng.Rename(ScanStallAlarmID, msg) // before it is raised
			}
			s.raised.Store(msg != "")
		}
	}
}

// text says which tasks stalled, by what limit, and what to do; "" for
// none.
func (s *scanStall) text(tasks []runtime.StalledTask) string {
	if len(tasks) == 0 {
		return ""
	}
	var what []string
	for _, t := range tasks {
		if t.Starved {
			what = append(what, fmt.Sprintf("task %s started a scan more than %s late", t.Name, t.Bound))
		} else {
			what = append(what, fmt.Sprintf("a scan of task %s took longer than %s", t.Name, t.Bound))
		}
	}
	return "Redundancy: outputs are not being sent: " + strings.Join(what, ", ") + ", which shuts this controller's write gate. " + s.advice
}
