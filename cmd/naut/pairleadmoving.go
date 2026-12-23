package main

import (
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// PairLeadMovingAlarmID is the system alarm a pair member raises while its
// scans take so long that the lead keeps moving (#2103). From about 1.2
// leases a scan, the lease is gone whenever a scan ends and its alarms are
// evaluated, so nautilus.scan-stall and the project's own alarms are
// recorded and page nobody. This one is judged and paged off the scan, on
// an engine of its own (project.PairAlarm).
//
// Each member raises it for itself, from its own scans and its own lease,
// so a pair pages it twice, once from each: nothing need be agreed over a
// link, and no fault leaves it unpaged. Not acknowledged: it ends itself.
const PairLeadMovingAlarmID = "nautilus.pair-lead-moving"

// leadMoves judges the condition: this member's scan stall is reported
// (runtime.ScanStalls), and it lost the lease twice within the stall's
// window. It ends a window after the last loss, or with the stall report.
// A pair that slow scans don't take the lead from pages through its leader
// as ever; one loss is a takeover, which has an alarm of its own.
type leadMoves struct {
	held   bool
	term   uint64
	last   time.Time // the last loss
	window time.Duration
	moving bool // two losses within a window, and none has passed since
}

// look is one look at the member: whether it holds the lease, the last
// term it led, and its reported stalls.
func (l *leadMoves) look(now time.Time, holds bool, term uint64, stalls []runtime.StalledTask) bool {
	l.window = max(l.window, time.Minute)
	if len(stalls) > 0 {
		l.window = time.Minute
		for _, s := range stalls {
			l.window = max(l.window, s.Window)
		}
	}
	// A new term while it holds: lost and won again between two looks.
	if l.held && (!holds || term != l.term) {
		l.moving = (!l.last.IsZero() && now.Sub(l.last) <= l.window) || mutNaut("lead_moving_one_loss")
		l.last = now
	}
	l.held, l.term = holds, term
	if l.moving && now.Sub(l.last) > l.window && !mutNaut("lead_moving_never_ends") {
		l.moving = false
	}
	return l.moving && (len(stalls) > 0 || mutNaut("lead_moving_without_stall"))
}

// leadMoving is a pair member's side of the alarm: the flag and the spell
// its engine and dispatcher read.
type leadMoving struct {
	moves leadMoves
	up    atomic.Bool
	spell atomic.Uint64
}

func (l *leadMoving) alarm() *project.PairAlarm {
	return &project.PairAlarm{
		Def: alarm.Def{
			ID: PairLeadMovingAlarmID, Tag: "__nautilus.pair-lead-moving",
			// Lent the spell's own text (scanStall.movingText) before it
			// is raised.
			Name:     "Redundancy: scans take too long for the lease, so the lead keeps moving between the controllers: outputs may not be sent, and the project's other alarms may not be paged",
			Priority: alarm.Critical, Class: "system",
			AutoClear: true,
		},
		Active: l.up.Load, Episode: l.spell.Load,
	}
}

// set raises or ends the alarm; each raise is a new spell, so it pages
// afresh, from level 1.
func (l *leadMoving) set(up bool) {
	if up && !l.up.Load() {
		l.spell.Add(1)
	}
	l.up.Store(up)
}
