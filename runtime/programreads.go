package runtime

import (
	"maps"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// What the API reads of a program without waiting for its scan (#2098).
//
// Run holds Program.mu from the first statement to the last, so a scan
// that never ends holds it for ever, and whatever takes it waits as long:
// /api/state, the stream and /api/program did. Nothing here does. What
// only an install changes is published when it changes (progFacts), the
// scan count and the last error as they move, and the locals, which live
// in the frame the scan works on, are answered from their last copy while
// a scan is in progress for longer than a reader waits.

// progFacts is what an install (Swap, SwapWarm, Rollback) sets and nothing
// else changes: replaced whole, never written.
type progFacts struct {
	source      string
	prog        *ir.Program
	compiledAt  time.Time
	canRollback bool
}

// publishLocked publishes the program as now installed. Under p.mu, at the
// end of every install.
func (p *Program) publishLocked() {
	p.valuesAt = time.Now()
	p.facts.Store(&progFacts{source: p.source, prog: p.prog, compiledAt: p.compiledAt, canRollback: p.prevProg != nil})
	p.publishStatusLocked()
}

// publishStatusLocked publishes the scan count and the last error; free of
// allocation while the error stands. Under p.mu.
func (p *Program) publishStatusLocked() {
	p.pubScans.Store(p.scans)
	if old := p.pubErr.Load(); old == nil || *old != p.lastErr {
		e := p.lastErr
		p.pubErr.Store(&e)
	}
}

// installed is the program as last installed; its zero value before any.
func (p *Program) installed() progFacts {
	if f := p.facts.Load(); f != nil {
		return *f
	}
	return progFacts{}
}

// localsWait is how long Locals waits for a scan in progress to end.
const localsWait = 100 * time.Millisecond

// localsCopy is a program's locals as they were at a time: the end of the
// scan that left them, or the install. A copy is made when somebody reads,
// so with no reader it is older than the last scan, by any amount.
type localsCopy struct {
	vals map[string]any
	at   time.Time
}

// Locals returns the current values of the program's retained VAR slots.
// It waits for a scan in progress, but not for one that does not end:
// after a tenth of a second it answers the values as last read, which are
// older than the scan in progress by as long as nobody read them, or none
// if none was read since the last install. A reader learns that a scan is
// stuck, since when, and how old the locals are from Runtime.StuckScans.
func (p *Program) Locals() map[string]any {
	m, _, _ := p.readLocals()
	return m
}

// readLocals is Locals. old says that a scan in progress did not end, and
// that the values are a copy's, as they were at at: zero with no copy.
func (p *Program) readLocals() (vals map[string]any, at time.Time, old bool) {
	if mutRuntime("locals_wait_for_the_scan") {
		p.mu.Lock()
		defer p.mu.Unlock()
		return maps.Clone(p.copyLocalsLocked()), time.Time{}, false
	}
	if m, ok := p.tryLocals(); ok {
		return m, time.Time{}, false
	}
	// The scan in progress leaves a copy at its end, so a reader that
	// always comes during one is a scan behind at most.
	p.localsWant.Store(true)
	run := p.runs.Load()
	// A scan one reader waited out is waited for by no other: a stream
	// asks four times a second.
	if p.waitedOut.Load() != run {
		for deadline := time.Now().Add(localsWait); time.Now().Before(deadline); {
			time.Sleep(time.Millisecond)
			if m, ok := p.tryLocals(); ok {
				return m, time.Time{}, false
			}
		}
		p.waitedOut.Store(run)
	}
	c := p.lastLocals.Load()
	if c == nil {
		return map[string]any{}, time.Time{}, true
	}
	return maps.Clone(c.vals), c.at, true
}

// tryLocals is Locals when no scan is in progress.
func (p *Program) tryLocals() (map[string]any, bool) {
	if !p.mu.TryLock() {
		return nil, false
	}
	defer p.mu.Unlock()
	return maps.Clone(p.copyLocalsLocked()), true
}

// copyLocalsLocked copies the locals and keeps the copy. Under p.mu.
func (p *Program) copyLocalsLocked() map[string]any {
	out := map[string]any{}
	for i, s := range p.prog.Slots {
		if s.Kind == ir.VarLocal && i < len(p.frame.Slots) {
			out[s.Name] = plain(p.frame.Slots[i])
		}
	}
	p.localsWant.Store(false)
	p.lastLocals.Store(&localsCopy{vals: out, at: p.valuesAt})
	return out
}
