package runtime

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Scan stalls (#2096). On a redundant controller a scan that Liveness calls
// stuck shuts the write gate, and what the main scan would have sent
// meanwhile is not sent. When the scan does end, the gate opens again and
// everything looks well: this counts the stalls that cost outputs, so that
// an alarm can say so.
//
// A stall is counted once, from two facts: Liveness flagged a loop while
// this controller led, and then a main scan with outputs to send found the
// gate shut, at its start (a side task's stall) or at its push (its own).
// Losing the lead alone is no stall, and nor is a slow scan that cost
// nothing.

// scanStallWindow is the least time without a stall that ends a report,
// and the longest between two that begins one; three periods of the
// stalled task when that is longer.
const scanStallWindow = time.Minute

// StalledTask is one task that Liveness found stuck.
//
// Experimental.
type StalledTask struct {
	Name string
	// Bound is the limit it passed (StallBound). Starved: its next scan was
	// overdue by more than Bound; otherwise one scan ran longer than it.
	Bound   time.Duration
	Starved bool
	// Window is how long without a stall ends a report: a minute, or three
	// of the task's periods if longer.
	Window time.Duration
}

type stall struct {
	at     time.Time
	window time.Duration
	tasks  []StalledTask
}

// scanStalls is the Runtime's record of its stalls.
type scanStalls struct {
	pending atomic.Pointer[stall] // flagged, no output lost to it yet

	mu     sync.Mutex
	last   *stall // the newest that cost outputs
	raised bool

	// The newest Liveness finding, whatever it cost (LastStuck).
	stuckAt    time.Time
	stuckTasks []StalledTask
}

// flag notes what one Liveness call found: fresh are the loops it flagged
// for the first time, any whether some loop is stuck. Once none is, the
// gate opens again and a stall that cost nothing is forgotten.
func (s *scanStalls) flag(now time.Time, fresh []StalledTask, period time.Duration, any, leads bool) {
	w := max(scanStallWindow, 3*period)
	for i := range fresh {
		fresh[i].Window = w
	}
	if any {
		s.mu.Lock()
		s.stuckAt = now
		if len(fresh) > 0 {
			s.stuckTasks = fresh
		}
		s.mu.Unlock()
	}
	switch {
	case !any:
		s.pending.Store(nil)
	case len(fresh) > 0 && leads:
		s.pending.Store(&stall{at: now, window: w, tasks: fresh})
	}
}

// unsent notes that a main scan's outputs were not sent as the gate was
// shut: the pending stall's doing, if there is one, and counted once.
func (s *scanStalls) unsent() {
	p := s.pending.Load()
	if p == nil {
		if !mutRuntime("stall_counts_lead_loss") {
			return
		}
		p = &stall{at: time.Now(), window: scanStallWindow, tasks: []StalledTask{{Name: MainTaskName}}}
	} else if !s.pending.CompareAndSwap(p, nil) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	near := s.last != nil && p.at.Sub(s.last.at) <= p.window
	s.raised = near || mutRuntime("stall_one_raises")
	s.last = p
}

// ScanStalls reports the tasks whose stalls keep this controller's outputs
// from being sent, or nil: from the second stall within a window (a minute,
// or three of the task's periods if longer) until a window passes without
// one. A single slow scan is not reported. The record is this process's
// own and outlives a loss of the lead. now is the clock Liveness is asked
// on. Always nil without a Coordinator.
//
// Experimental.
func (r *Runtime) ScanStalls(now time.Time) []StalledTask {
	s := &r.stalls
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.raised && now.Sub(s.last.at) > s.last.window {
		s.raised = false
	}
	if !s.raised {
		return nil
	}
	return slices.Clone(s.last.tasks)
}

// LastStuck is when Liveness last found a task stuck, and the tasks it
// flagged then: whether or not the stall cost outputs, unlike ScanStalls,
// so it also speaks for a project that has none (#2103). Zero and nil
// before the first. The time is on the clock Liveness is asked on. Always
// zero without a Coordinator.
//
// Experimental.
func (r *Runtime) LastStuck() (at time.Time, tasks []StalledTask) {
	s := &r.stalls
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stuckAt, slices.Clone(s.stuckTasks)
}

// outputsHeldShut notes a main scan that found the gate shut with outputs
// it would have sent.
func (r *Runtime) outputsHeldShut() {
	if r.driver != nil && (len(r.outputs) > 0 || r.tags.instPush > 0) {
		r.stalls.unsent()
	}
}
