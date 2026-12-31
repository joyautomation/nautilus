package runtime

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Liveness: are this runtime's scans completing? A redundancy elector asks
// before it renews its lease (leader.Elector.SetHealth), so a replica whose
// scan is hung (a program that never returns, a driver call that blocks)
// stops renewing and a standby takes over (#621). Scan diagnostics cannot
// answer this: lateness and overruns are recorded when a scan FINISHES, and
// a hung scan never does.
//
// Each of Run's loops counts its scan edges, one atomic add as a scan
// begins and one as it ends, so an odd count means a scan is in progress.
// Liveness keeps, per loop, the count it saw last and the caller's time it
// first saw it. A loop whose count is odd and unchanged for longer than its
// bound is stuck: a scan that does not end. A loop between scans is
// sleeping to its next slot, and a 10 s task that idles for 9.99 s is
// healthy; but one whose count is even and unchanged for longer than its
// period plus its bound has missed that slot by more than the bound: it is
// starved, not sleeping (a higher-priority thread on its core, a priority
// inversion; #858), and is stuck too. Either way the bound is capped by
// max, so a starved leader is flagged within max of its missed slot.
//
// All timing of Liveness is in the caller's clock (the now it passes), so the elector's lease arithmetic and this check cannot
// disagree, and a test drives both with the same synthetic times.

// loopLive is one Run loop's scan-edge counter and the checker's memory of
// it. edges is written by the loop; seen and seenAt only by Liveness, under
// Runtime.liveMu.
type loopLive struct {
	name   string
	period time.Duration
	edges  atomic.Uint64
	// edgeAt is when edges last moved, on processNow's clock, stored just
	// before it does: a reader that loads edges first never takes a new
	// scan's age from an old edge (StuckScans).
	edgeAt atomic.Int64
	// step is the task whose first scan the main loop runs in its start
	// pass (startpass.go), nil outside one. It moves only between two scans,
	// so a reader loads it before the edges or edgeAt: then a scan that is
	// old by those is that task's.
	step atomic.Pointer[taskRun]
	// exited: the loop returned (Run's context ended). Its count stays
	// even and frozen from then on, which is an orderly stop, not a loop
	// starved between scans: Run itself is still finishing (the saver's
	// last tick, the final retained save), and the elector keeps ticking
	// through that on purpose (#531).
	exited atomic.Bool

	seen   uint64
	seenAt time.Time
	stuck  bool // the last answer called it stuck (scanstall.go)
}

// begin and end bracket one scan: the count is odd between them. Two
// clock reads and four atomics a scan, no allocation.
func (l *loopLive) begin() { l.edge() }
func (l *loopLive) end()   { l.edge() }

// scanPeriod is the period a scan in progress is judged by: the loop's own,
// or in a start pass that of the task it scans (step), when longer.
func (l *loopLive) scanPeriod(step *taskRun) time.Duration {
	if step == nil {
		return l.period
	}
	return max(l.period, step.scan)
}

func (l *loopLive) edge() {
	l.edgeAt.Store(int64(processNow()))
	l.edges.Add(1)
}

// processStart anchors processNow: a monotonic clock, so a step of the
// wall clock neither makes a scan look stuck nor hides one that is.
var processStart = time.Now()

func processNow() time.Duration { return time.Since(processStart) }

// ErrStopped is what Liveness reports once Run has returned: an orderly
// stop, not a hang. It wraps context.Canceled, so a caller that tells the
// two apart (the elector logs it at info) needs no import of this package.
var ErrStopped = fmt.Errorf("runtime: the scan loops have stopped: %w", context.Canceled)

// Run's lifecycle, as Liveness sees it.
const (
	runNotStarted int32 = iota
	runRunning
	runStopped
)

// liveness is the Runtime's share of this: the loops, Run's lifecycle and
// the start-up grace.
type liveness struct {
	loops []*loopLive // main first, then tasks in declaration order
	state atomic.Int32

	mu         sync.Mutex
	firstAsked time.Time // when Liveness was first asked before Run began
}

// StallBound is how long one scan of a task with this period may be in
// progress before Liveness calls it stuck, and how far past its slot a loop
// between scans may be before it counts as starved (#858): twice the
// period, at least half of max and at most max. Twice the period is an overrun of a whole slot;
// the floor keeps a fast task that overruns now and then (a 10 ms task
// whose read takes 40 ms) from looking hung; the cap keeps a slow task's
// bound under the lease, whatever its period. The elector passes max as
// half its lease (2 s of the 4 s lease: a bound of 1 to 2 s).
func StallBound(period, max time.Duration) time.Duration {
	b := 2 * period
	if b < max/2 {
		b = max / 2
	}
	if b > max {
		b = max
	}
	return b
}

// startGrace is how long Liveness answers live before Run has started its
// loops, from the first time it is asked: twice the lease (max is half of
// it), so the elector's first decision (up to one lease of retries) and
// naut run's wait for it (5 s) fit, and a runtime whose loops never start
// does not hold a lease for longer than that.
func startGrace(max time.Duration) time.Duration { return 4 * max }

// Liveness reports whether Run's scans are completing, and starting on
// schedule, at now: nil when they are, else an error naming every stuck
// task. A loop is stuck when one scan has been in progress for longer than
// StallBound(period, max), or, between scans, when its next slot is
// overdue by more than that bound (starved, #858), each measured from the
// first call that saw its count (so up to one call interval short; the
// elector calls once a tick). A loop that has returned (an orderly stop
// still finishing) is neither. Not in a browser tab, whose throttled
// timers miss slots by design (overdue_js.go).
// Before Run has started, Liveness answers nil for a start-up grace of
// 4·max from its first call, then an error; after Run has returned, an
// error. It watches Run's loops only: a runtime driven by Scan from a
// scheduler of its own reads as not live once the grace is over. It is
// meant for one caller (the elector); it allocates only when it reports a
// problem.
func (r *Runtime) Liveness(now time.Time, max time.Duration) error {
	lv := &r.live
	lv.mu.Lock()
	defer lv.mu.Unlock()
	switch lv.state.Load() {
	case runNotStarted:
		if lv.firstAsked.IsZero() {
			lv.firstAsked = now
		}
		if g := startGrace(max); now.Sub(lv.firstAsked) > g {
			return fmt.Errorf("runtime: no scan loop has started %s after the first liveness check", g)
		}
		return nil
	case runStopped:
		return ErrStopped
	}
	var stuck []string
	var fresh []StalledTask
	var period time.Duration
	flag := func(l *loopLive, name string, b time.Duration, starved bool) {
		if !l.stuck {
			l.stuck = true
			fresh = append(fresh, StalledTask{Name: name, Bound: b, Starved: starved})
			if l.period > period {
				period = l.period
			}
		}
	}
	for _, l := range lv.loops {
		if l.exited.Load() {
			continue // stopping, not stuck
		}
		step := l.step.Load() // before the edges
		v := l.edges.Load()
		if v != l.seen || l.seenAt.IsZero() {
			l.seen, l.seenAt, l.stuck = v, now, false
			continue
		}
		b := StallBound(l.scanPeriod(step), max)
		if v&1 == 0 {
			// Between scans: sleeping to its next slot, which is at most a
			// period after the count last moved. Unchanged for longer than
			// that plus the bound means the slot is overdue by more than
			// the bound: the loop is starved, not sleeping (#858). A slow
			// task waiting for a slot still to come is not overdue, and a
			// standby's gated ticks move the count like any scan.
			if checkOverdue && now.Sub(l.seenAt) > l.period+b {
				stuck = append(stuck, fmt.Sprintf("task %s: its next scan is overdue by more than %s", l.name, b))
				flag(l, l.name, b, true)
			}
			continue
		}
		if now.Sub(l.seenAt) > b {
			// No running duration in the text: the elector logs a change
			// of answer, and this one must read the same every tick.
			name, what := l.name, "a scan"
			if step != nil {
				name, what = step.name, "its first scan, which the start waits for,"
			}
			stuck = append(stuck, fmt.Sprintf("task %s: %s has not finished within %s", name, what, b))
			flag(l, name, b, false)
		}
	}
	if r.coord != nil {
		r.stalls.flag(now, fresh, period, len(stuck) > 0, len(fresh) > 0 && r.coord.IsLeader())
	}
	if len(stuck) > 0 {
		return fmt.Errorf("runtime: scans are not completing: %s", strings.Join(stuck, "; "))
	}
	return nil
}

// StuckScan is one task that is not scanning now (StuckScans).
//
// Experimental.
type StuckScan struct {
	Task string
	// Since is when the scan that does not end began, or, with Late, when
	// the next one was due.
	Since time.Time
	// Late: no scan is in progress, but the next is overdue (starved).
	Late bool
	// First is the task whose first scan it is, when the main task's loop
	// is held up in the start pass: that program does not end, and main,
	// which waits for it, sends no outputs. "" otherwise.
	First string
	// LocalsAt is when the task's locals were as Program.Locals answers
	// them: before Since by as long as nobody read them. Zero when nobody
	// has, and it answers none.
	LocalsAt time.Time
}

// stuckBound is the longest a scan runs before StuckScans names it, the
// write gate's own limit with its default lease (StallBound).
const stuckBound = 2 * time.Second

// StuckScans lists the tasks of Run that are not scanning now: one scan has
// been in progress, or the next is overdue, for longer than least, and in
// any case for longer than StallBound allows the task (1 to 2 s). Nil while
// every task scans, before Run and after it. Until a task it lists scans
// again, every tag it writes and, for the main task, the inputs are as they
// were at Since or just before, and its locals as they were at LocalsAt.
//
// It takes no lock and asks nothing of a scan, so it answers whatever a
// scan is stuck in; unlike Liveness it keeps nothing, and any number of
// callers may ask.
//
// Experimental.
func (r *Runtime) StuckScans(least time.Duration) []StuckScan {
	if r.live.state.Load() != runRunning {
		return nil
	}
	var out []StuckScan
	for _, l := range r.live.loops {
		step := l.step.Load()   // before edgeAt
		edges := l.edges.Load() // likewise
		if edges == 0 || l.exited.Load() {
			continue
		}
		age := processNow() - time.Duration(l.edgeAt.Load())
		late := edges&1 == 0
		if late {
			if !checkOverdue {
				continue
			}
			age -= l.period
		}
		if age > max(least, StallBound(l.scanPeriod(step), stuckBound)) {
			s := StuckScan{Task: l.name, Since: time.Now().Add(-age), Late: late}
			if step != nil && !late {
				s.First = step.name
			}
			if c := r.TaskProgram(l.name).lastLocals.Load(); c != nil {
				s.LocalsAt = c.at
				if mutRuntime("locals_age_unsaid") {
					s.LocalsAt = s.Since
				}
			}
			out = append(out, s)
		}
	}
	return out
}
