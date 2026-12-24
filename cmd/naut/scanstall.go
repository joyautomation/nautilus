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
	lease  time.Duration // a pair's; 0 off a pair
	raised atomic.Bool
	moving *leadMoving // a pair's lead-moving alarm (#2103); nil off a pair
	// eng and side are the engines whose alarms run names: the scan's, and
	// the lead-moving alarm's own; shown is the one the alarm list shows
	// that alarm from. Nil without an alarms: section.
	eng, side, shown *alarm.Engine
}

func newScanStall(proj *project.Project, rt *runtime.Runtime) *scanStall {
	if proj.Runtime.Coordinator == nil || mutNaut("scan_stall_unwatched") {
		return nil
	}
	s := &scanStall{rt: rt, advice: "Shorten the scan (a Kubernetes lease's time is fixed)"}
	if proj.Redundancy.Pair() {
		s.moving, s.lease = &leadMoving{}, proj.Redundancy.LeaseTime()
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

// use takes the engines of alarms, nil without an alarms: section. Call it
// before run.
func (s *scanStall) use(alarms *project.Alarms) {
	if s == nil || alarms == nil {
		return
	}
	s.eng = alarms.Engine
	if alarms.LeadMoving != nil {
		s.side, s.shown = alarms.LeadMoving.Engine, alarms.Shown()
	}
}

// run keeps the warnings and the alarms until ctx ends.
func (s *scanStall) run(ctx context.Context, el runtime.Coordinator) {
	if s == nil {
		return
	}
	lease, _ := el.(interface {
		HoldsLease() bool
		Term() uint64
	})
	cond, _ := el.(interface{ SetCondition(key, msg string) })
	t := time.NewTicker(scanStallEvery)
	defer t.Stop()
	was, wasMoving := "", ""
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			tasks := s.rt.ScanStalls(now)
			if s.moving != nil && lease != nil {
				msg := ""
				at, stuck := s.rt.LastStuck()
				if s.moving.moves.look(now, s.lease, lease.HoldsLease(), lease.Term(), at, stuck) &&
					(len(tasks) > 0 || !mutNaut("lead_moving_needs_outputs")) {
					msg = s.movingText(stuck)
				}
				if msg != wasMoving {
					wasMoving = msg
					if cond != nil {
						cond.SetCondition("lead-moving", msg)
					}
					if s.side != nil && msg != "" {
						_ = s.side.Rename(PairLeadMovingAlarmID, msg) // before it is raised
					}
					if s.shown != nil && msg != "" && !mutNaut("lead_moving_shown_untold") {
						_ = s.shown.Rename(PairLeadMovingAlarmID, msg)
					}
					s.moving.set(msg != "")
				}
			}
			msg := s.text(tasks)
			if msg == was {
				continue
			}
			was = msg
			if cond != nil {
				cond.SetCondition("scan-stall", msg)
			}
			if s.eng != nil && msg != "" {
				_ = s.eng.Rename(ScanStallAlarmID, msg) // before it is raised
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
	return "Redundancy: outputs are not being sent: " + stallWhat(tasks) + ", which shuts this controller's write gate. " + s.advice
}

// movingText is the lead-moving alarm's text (#2103).
func (s *scanStall) movingText(tasks []runtime.StalledTask) string {
	return "Redundancy: scans take too long for the lease, so the lead keeps moving between the controllers: " +
		"outputs may not be sent, and the project's other alarms may not be paged. " +
		leadMovingWrites + " On this controller " + stallWhat(tasks) + ". " + s.advice
}

// leadMovingWrites warns of what no controller can promise while the lead
// moves in the middle of scans: the takeovers soon go cold, and the first
// scan after a cold one sends the standby no image before it ends (#2141).
const leadMovingWrites = "A write made now may be undone, even one that was accepted."

// stallWhat says which tasks stalled, and by what limit.
func stallWhat(tasks []runtime.StalledTask) string {
	var what []string
	for _, t := range tasks {
		if t.Starved {
			what = append(what, fmt.Sprintf("task %s started a scan more than %s late", t.Name, t.Bound))
		} else {
			what = append(what, fmt.Sprintf("a scan of task %s took longer than %s", t.Name, t.Bound))
		}
	}
	return strings.Join(what, ", ")
}
