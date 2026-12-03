package runtime

import "time"

// TakeoverWaits is how long a takeover edge waited between this
// controller's election and its takeover, by what it waited for. The
// waits run alongside each other: Inputs counts from when the edge had
// read the store (Prepare done), Log from when the inputs were live too.
type TakeoverWaits struct {
	Prepare time.Duration // the flush of the newest state, the I/O restore's read, the hand-back check
	Inputs  time.Duration // the drivers' live inputs
	Log     time.Duration // the operator-intent log's catch-up, past the other two
}

// edgeTimes are one takeover edge's times: when it first saw the lease,
// and when the store was read, the inputs were live and the log caught up
// (zero until then). Under leadMu.
type edgeTimes struct {
	at, stored, inputs, synced time.Time
}

// saw notes now as the edge's start, the first time.
func (e *edgeTimes) saw(now time.Time) {
	if e.at.IsZero() {
		e.at = now
	}
}

// passed notes the first time each wait is done.
func (e *edgeTimes) passed(now time.Time, stored, ready, synced bool) {
	if stored && e.stored.IsZero() {
		e.stored = now
	}
	if ready && e.inputs.IsZero() {
		e.inputs = now
	}
	if synced && e.synced.IsZero() {
		e.synced = now
	}
}

// report is when the edge was elected and what it waited for, the waits
// ending at led for one still open at the takeover (a resume). The zero
// time and no waits when no edge was timed.
func (e edgeTimes) report(led time.Time) (time.Time, TakeoverWaits) {
	if e.at.IsZero() {
		return time.Time{}, TakeoverWaits{}
	}
	or := func(t time.Time) time.Time {
		if t.IsZero() {
			return led
		}
		return t
	}
	stored, inputs, synced := or(e.stored), or(e.inputs), or(e.synced)
	// Each wait is at least 0: the edge asks for the inputs only once the
	// store is read today, but a wait never reads negative whatever the
	// order the times were noted in.
	done := inputs // the log's wait counts past both others
	if stored.After(done) {
		done = stored
	}
	w := TakeoverWaits{Prepare: max(stored.Sub(e.at), 0), Inputs: max(inputs.Sub(stored), 0), Log: max(synced.Sub(done), 0)}
	if mutRuntime("takeover_waits_unreported") {
		w = TakeoverWaits{}
	}
	return e.at, w
}
