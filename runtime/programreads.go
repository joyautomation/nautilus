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

// Locals returns the current values of the program's retained VAR slots.
// It waits for a scan in progress, but not for one that does not end:
// after a tenth of a second it answers the values as of the last scan that
// did, or none if none was read since the last install. A reader learns
// that a scan is stuck, and since when, from Runtime.StuckScans.
func (p *Program) Locals() map[string]any {
	if mutRuntime("locals_wait_for_the_scan") {
		p.mu.Lock()
		defer p.mu.Unlock()
		return maps.Clone(p.copyLocalsLocked())
	}
	if m, ok := p.tryLocals(); ok {
		return m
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
				return m
			}
		}
		p.waitedOut.Store(run)
	}
	if m := p.lastLocals.Load(); m != nil {
		return maps.Clone(*m)
	}
	return map[string]any{}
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
	p.lastLocals.Store(&out)
	return out
}
