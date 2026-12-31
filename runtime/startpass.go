package runtime

import "time"

// The start pass: at a start, and at a cold takeover, the main loop runs
// every task once before any task scans on its own, and sends no output
// until the last of them has scanned. Main reads the inputs and runs its
// logic, each other task then scans once in list order, and main pushes.
// Without it every loop's first scan raced the others, so a task could act
// on the start value of a tag that the task before it was about to write,
// on some starts and not on others.
//
// The other loops keep ticking meanwhile and skip the slots due before the
// pass was over. Run counts every loop's slots from one instant, so a task
// at main's rate has its first slot in main's, inside the pass, and scans
// next a whole period later; every later slot stays where it was. A first
// scan that faults counts as done. A task the gate refuses (leadership
// lost) cuts the pass short: nothing is pushed, and main's next scan starts
// it over. A switchover is refused while Run owes a pass (BeginSwitch).
//
// A hot takeover and a leadership resumed in the same term carry the frames
// on, so they run no pass. Scan and ScanTask run none either: whoever calls
// them orders the scans. ScanStart is the pass for such a caller.

// startsAgain asks for a pass: the frames were reset. Called under leadMu.
func (r *Runtime) startsAgain() { r.startWant.Add(1) }

// startsCarried drops a pass still owed: a hot takeover's frames have
// scanned already. Called under leadMu.
func (r *Runtime) startsCarried() { r.startDone.Store(r.startWant.Load()) }

// startOwed reports whether Run still owes a start pass, or is in one.
func (r *Runtime) startOwed() bool {
	return r.live.state.Load() == runRunning && r.startDone.Load() != r.startWant.Load()
}

// startHolds answers, for a task's own slot past its gate, whether the
// start pass has it: the pass is still owed or running, or the slot was due
// before it ended.
func (r *Runtime) startHolds(due time.Time) bool {
	if r.startDone.Load() != r.startWant.Load() {
		return true
	}
	end := r.startEnd.Load()
	return end != nil && due.Before(*end)
}

// scanFirst scans each of tasks once, in order, inside a main scan whose
// logic has run. It answers false at the first one the gate refuses. live,
// when Run drives the pass, is main's loop: each first scan counts there as
// a scan of its own, held to its own task's period, so the stall check and
// the priority guard judge the scan that is running and not the sum.
func (r *Runtime) scanFirst(tasks []*taskRun, live *loopLive) bool {
	if live != nil {
		// Main's own scan goes on after the last: timed from here.
		defer func() {
			live.end()
			live.step.Store(nil)
			live.begin()
		}()
	}
	for _, tr := range tasks {
		if live != nil {
			live.end()
			live.step.Store(tr)
			live.begin()
		}
		if !r.scanTaskAt(tr, time.Time{}) {
			return false
		}
	}
	return true
}

// ScanStart is Scan with a start pass in it, for a scheduler of your own
// (Run does this by itself): the main task reads the inputs and runs, each
// named task then scans once in list order whatever the order of the names,
// and the outputs go out after the last. A name that is no task is ignored.
// It reports whether the whole pass ran: false while the first scan still
// waits for the drivers' inputs, on a standby, and when leadership was lost
// on the way, all of which a later call may mend.
//
// Experimental.
func (r *Runtime) ScanStart(tasks ...string) bool {
	first := make([]*taskRun, 0, len(tasks))
	for _, tr := range r.tasks {
		for _, name := range tasks {
			if tr.name == name {
				first = append(first, tr)
				break
			}
		}
	}
	return r.scanAt(time.Time{}, first)
}
