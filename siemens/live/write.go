// write.go is the siemens driver's write half (#1500 PR5a): the program's
// outputs reach the CPU through the write gate, the OPC UA client's
// contract ported to a stateless HTTP API (lead-approved plan on #1500).
//
// The rules:
//
//  1. GATE. While the write gate is closed (naut run's plain gate: the
//     scans are not live) nothing is queued, and a queued command is
//     dropped and forgotten. The gate is read right before every request
//     that carries writes, so a batch split over several requests stops
//     at the first request after it closes. Reopened, the driver forgets
//     what it wrote and asks for every output (#600); one that has seen
//     it closed has no start-up baseline (#606).
//  2. HOLD. The CPU takes writes only in RUN. While it is not in RUN, its
//     mode cannot be read (a web user without read_diagnostics, a busy
//     answer), or it does not answer, commands wait in the queue (the
//     latest value per tag) and nothing is sent; Health and the status
//     row say why, and the log says when a hold starts and ends. Every
//     request that writes reads the mode first, in the same bulk: the
//     writes are not conditional on it (a bulk runs every call), but a
//     reply that is not RUN holds the rest at once. A write can still land
//     up to one round after the CPU left RUN; RUN entry re-sends them.
//  3. BASELINE. The first push after Start is not a set of commands for
//     an output the CPU already holds: each is decided against the value
//     read from the CPU, once the CPU is in RUN and every class has been
//     read on this session (#1121/#1123, BeginScan-aware). Equal:
//     recorded, nothing sent. Different, or unreadable: one command.
//  4. CHANGE. Thereafter a value equal to the last one handed over is not
//     a command.
//  5. REASSERT. Over HTTP there is no session to re-establish, so two
//     events stand for one: the CPU entering RUN (it restarted from its
//     start values: always), and <name>__Online coming back after an
//     outage (the CPU may have restarted: reassert-on-reconnect, default
//     on). Either forgets what was written and asks for every output. A
//     new TCP connection or a fresh login is neither.
//  6. FAILURE. A write request that gets no answer, or an error for one,
//     is a failed round (driver.go): the next request opens a fresh
//     connection, and two in a row take __Online down. Its commands
//     stay queued for the next request (a level written twice is the
//     same level). A value the tag's type cannot hold (ConvertWrite) is
//     never queued, and a write the CPU refuses is not retried until the
//     value changes; both are logged once, counted and named in Health.
//     WriteOutputs never fails: what it cannot send it says, as the OPC
//     UA client does.
//  7. SHARING. Writes and rounds share the one session: after a write
//     request a due round goes first, so an output that changes as fast
//     as a write takes does not starve the reads. The scan-rate floor
//     prices the rounds only; Health's write times show the rest.
//  8. EVENTS. An event command (Tag.Event, #1500 PR5b) is a trigger: its
//     press (TRUE) goes out only if the CPU took writes when it was
//     raised and has taken them since, and never twice. A press in the
//     start-up baseline push, or in a push made after the driver asked
//     for every output and before the runtime took the ask, is recorded,
//     never sent (the runtime takes the first value after either as a
//     baseline too). A press still queued when a hold ends (RUN entry,
//     the CPU answering again, a failed round, the mode read again, a
//     login taken) is dropped: never sent late. That takes in a press
//     whose write request failed (it may have fired) or did not go out:
//     it is put back with the hold that failure starts. Its written
//     value stays, so the same value pushed again is no change and only
//     its next change goes out; a reassert keeps it too. A press pushed
//     while the output still waits for the CPU's value to be read on
//     this session (part of the baseline) is dropped the same way. A drop is
//     logged and counted (Health.DroppedEvents). The release (FALSE) goes
//     out as any level: dropping it would leave the variable set.
//
// Known limits: a STOP and RUN again between two mode reads (faster than
// the fastest class's period) is not seen, so nothing is re-sent; and a
// write request that timed out can still land after the newer value sent
// on the fresh connection, leaving the older level until the next change.
// The Web API's own re-login inside a request (a token found expired)
// re-sends that request with no second look at the gate.
package live

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/siemens/webapi"
)

// gateLook is the longest the run loop waits without looking at the write
// gate, so a reopen is seen (and the outputs asked for) when no class is
// due for longer.
const gateLook = time.Second

// WithReassertOnReconnect sets whether the CPU answering again after an
// outage (__Online FALSE → TRUE) re-sends every output (default true): a
// CPU that restarted holds its start values. Entering RUN always re-sends
// them.
func WithReassertOnReconnect(on bool) Option { return func(d *Driver) { d.reassert = on } }

// ReassertOnReconnect reports the reassert-on-reconnect setting.
func (d *Driver) ReassertOnReconnect() bool { return d.reassert }

type writeCounters struct {
	writes, errors, reasserts, droppedEvents uint64
}

// ── io.PlainGated ────────────────────────────────────────────────────────

// SetWriteGate installs the gate commands must pass: closed, nothing is
// sent and a queued command is dropped; reopened, every output goes out
// again with the program's value (#600). The driver looks at it on every
// WriteOutputs, right before every request that writes, and at least once
// a second while it runs.
func (d *Driver) SetWriteGate(gate func() bool) {
	d.gateMu.Lock()
	d.writeGate = gate
	d.gateMu.Unlock()
}

// PlainWriteGate marks the write gate as only a gate (io.PlainGated):
// open, the driver acts as with none. naut run gives it one in every
// project, open while the scans are live (#625).
func (d *Driver) PlainWriteGate() {}

// gateOpen reads the gate. A look that finds it closed disarms the
// start-up baseline; the first that finds it open again forgets every
// written and queued value and asks for the outputs. Callers do not hold
// d.mu.
func (d *Driver) gateOpen() bool {
	d.gateMu.Lock()
	gate := d.writeGate
	d.gateMu.Unlock()
	if gate == nil {
		return true
	}
	open := gate()
	if d.gateShut.Load() == open {
		d.turnMu.Lock()
		switch {
		case !open && !d.gateShut.Load():
			d.gateShut.Store(true)
			d.sawShut.Store(true)
			d.mu.Lock()
			d.baseline = false // a replica that saw the gate shut has none (#606)
			d.mu.Unlock()
		case open && d.gateShut.Load():
			d.mu.Lock() // the bump and the clear together: flush takes its queue and gen under mu
			d.reopens.Add(1)
			clear(d.written)
			clear(d.pending)
			clear(d.undecided)
			d.mu.Unlock()
			// The ask before the gate reads open: a push that finds it open
			// then also finds the ask (rule 8).
			d.wanted.Store(true)
			d.gateShut.Store(false)
			d.log.Info("siemens: write gate open again; every output goes out with the next push", "driver", d.name)
		}
		d.turnMu.Unlock()
	}
	return open
}

// OutputsWanted is io.OutputsRequester: true once after the driver forgot
// what it wrote (the gate reopened, the CPU entered RUN or answers again,
// a command was dropped), so the runtime hands it every output.
func (d *Driver) OutputsWanted() bool { return d.wanted.Load() && d.wanted.Swap(false) }

// Started is io.StartReporter.
func (d *Driver) Started() bool { return d.started.Load() }

// DisarmBaseline makes the next push commands, not the start-up baseline
// (io.BaselineDisarmer: a driver swapped into a running program).
func (d *Driver) DisarmBaseline() {
	d.mu.Lock()
	d.baseline = false
	d.mu.Unlock()
}

// HoldBaseline makes the start-up baseline record and never send,
// whatever the CPU holds (io.BaselineHolder: a held swap).
func (d *Driver) HoldBaseline() {
	d.mu.Lock()
	d.holdBaseline = true
	d.mu.Unlock()
}

// ── WriteOutputs ─────────────────────────────────────────────────────────

// WriteOutputs takes the program's outputs off the scan: what is to be
// sent is queued for the run loop, which sends it between rounds (one
// request at a time on the CPU's one session). It never fails; see the
// rules at the top of this file.
func (d *Driver) WriteOutputs(vals nio.Values) error {
	if len(d.outputs) == 0 {
		return nil
	}
	d.mu.Lock()
	baseline := d.baseline
	recordOnly := baseline && d.holdBaseline
	d.baseline = false
	d.mu.Unlock()
	aware := d.scanAware.Load()
	if !d.gateOpen() {
		return nil
	}
	// The driver asked for every output (the gate reopened, the CPU
	// entered RUN or answers again, a command was dropped) and the runtime
	// has not taken the ask yet: this push was built before it. Read after
	// the gate, whose reopen asks.
	asked := d.wanted.Load()
	queued := false
	d.mu.Lock()
	for _, name := range d.outputs {
		v, ok := vals[name]
		if !ok {
			continue
		}
		p := d.byName[name]
		if _, err := ConvertWrite(p.Type, v); err != nil {
			d.refuseLocked(name, v, err)
			continue
		}
		if _, was := d.refusedVal[name]; was {
			delete(d.refusedVal, name)
			d.clearWriteErrLocked(name)
		}
		if d.pressLocked(name, v) && (baseline || asked) {
			// Rule 8: the first value after a start or an ask is a
			// baseline, and a press there is recorded, never sent.
			d.written[name] = v
			delete(d.undecided, name)
			continue
		}
		if _, waiting := d.undecided[name]; waiting {
			// still waiting to be decided: the latest value decides
			d.undecided[name] = v
			if d.decidableLocked(name, aware) {
				queued = d.decideLocked(name) || queued
			} else if d.pressLocked(name, v) {
				// Rule 8: a press that cannot be decided now (a class not
				// read yet on this session) would go out late.
				delete(d.undecided, name)
				d.written[name] = v
				d.droppedLocked([]string{name}, "it was raised before the CPU's value was read on this session, and a trigger is never sent late")
			}
			continue
		}
		switch {
		case recordOnly:
			// Record, never send. A tag with a command already queued
			// keeps it: that one was asked for.
			if _, q := d.pending[name]; !q {
				d.written[name] = v
			}
		case baseline:
			if _, q := d.pending[name]; q {
				continue
			}
			d.undecided[name] = v
			queued = d.decidableLocked(name, aware) && d.decideLocked(name) || queued
		default:
			if prev, ok := d.written[name]; ok && same(p.Type, prev, v) {
				continue // unchanged since the last value handed over
			}
			d.written[name] = v
			d.pending[name] = v
			queued = true
		}
	}
	d.mu.Unlock()
	if queued {
		nudge(d.kick)
	}
	return nil
}

// refuseLocked says, once per tag and value, that a value cannot be sent.
func (d *Driver) refuseLocked(name string, v any, err error) {
	key := fmt.Sprintf("%T %v", v, v)
	if d.refusedVal[name] == key {
		return
	}
	d.refusedVal[name] = key
	d.w.errors++
	d.lastWriteErr, d.errTag = fmt.Sprintf("write %s = %v not sent: %v", name, v, err), name
	d.log.Warn("siemens: write not sent", "driver", d.name, "tag", name, "value", v, "err", err)
}

// clearWriteErrLocked clears the last write error when it is name's:
// that tag now writes, so the status row stops naming it.
func (d *Driver) clearWriteErrLocked(name string) {
	if d.errTag == name {
		d.lastWriteErr, d.errTag = "", ""
	}
}

// writableLocked: the CPU takes writes now (online, its last request
// answered, in RUN, its mode read in the last round).
func (d *Driver) writableLocked() bool {
	return d.c != nil && d.online && d.fails == 0 && d.run && d.runErr == ""
}

// holdWhyLocked is why writes are held, "" when they are not.
func (d *Driver) holdWhyLocked() string {
	switch {
	case d.c == nil:
		return "no password for the web user"
	case d.refused != "":
		return "the CPU refused the login"
	case !d.online && !d.everUp:
		return "the CPU has not answered yet"
	case !d.online || d.fails > 0:
		return "the CPU is not answering"
	case d.runErr != "":
		return "the CPU's operating mode is unknown: " + d.runErr
	case !d.run:
		if d.mode == "" {
			return "the CPU's operating mode is not read yet"
		}
		return "the CPU is in " + strings.ToUpper(d.mode) + ", not RUN"
	}
	return ""
}

// noteHoldLocked logs a hold starting or ending, for a driver with
// outputs.
func (d *Driver) noteHoldLocked() {
	if len(d.outputs) == 0 {
		return
	}
	why := d.holdWhyLocked()
	if why == d.heldWhy {
		return
	}
	if why == "" {
		// The hold ends: a press raised during it would fire late.
		d.dropPressesLocked("it was raised while writes were held (" + d.heldWhy + "), or its write request failed and it may have fired; a trigger is never sent late or twice")
	}
	d.heldWhy = why
	if why != "" {
		d.log.Warn("siemens: writes held", "driver", d.name, "why", why, "queued", len(d.pending)+len(d.undecided))
	} else {
		d.log.Info("siemens: writes resume: the CPU is in RUN", "driver", d.name, "queued", len(d.pending)+len(d.undecided))
	}
}

// reassertLocked forgets what was written and asks for every output, so
// the next push commands them all. An event command's written press
// stays: a trigger is never re-commanded, so the same value handed again
// is no change (rule 8). Its release is forgotten like a level: sent
// again, it is harmless, and the CPU may have restarted with it set.
func (d *Driver) reassertLocked(why string) {
	if len(d.outputs) == 0 {
		return
	}
	for n, v := range d.written {
		if !d.pressLocked(n, v) {
			delete(d.written, n)
		}
	}
	d.wanted.Store(true)
	d.w.reasserts++
	d.log.Info("siemens: every output goes out with the next push", "driver", d.name, "why", why)
}

// pressLocked: v is a press of the event command name, a TRUE (rule 8).
func (d *Driver) pressLocked(name string, v any) bool {
	b, ok := v.(bool)
	return ok && b && d.events[name]
}

// dropPressesLocked drops every press still queued and says why (rule
// 8). None waits undecided: WriteOutputs drops a press it cannot decide.
func (d *Driver) dropPressesLocked(why string) {
	var dropped []string
	for n, v := range d.pending {
		if d.pressLocked(n, v) {
			delete(d.pending, n)
			d.written[n] = v // the same value pushed again is no change
			dropped = append(dropped, n)
		}
	}
	d.droppedLocked(dropped, why)
}

// droppedLocked counts and logs the presses dropped.
func (d *Driver) droppedLocked(names []string, why string) {
	if len(names) == 0 {
		return
	}
	sort.Strings(names)
	d.w.droppedEvents += uint64(len(names))
	d.log.Warn("siemens: event command dropped: "+why, "driver", d.name, "tags", names)
}

// ── baseline ─────────────────────────────────────────────────────────────

// decidableLocked: name's undecided output may be decided now. With a
// runtime driving the driver, only when BeginScan found the CPU live for
// this scan; without one, once the CPU is in RUN and name's class has been
// read on this session.
func (d *Driver) decidableLocked(name string, aware bool) bool {
	if aware {
		return d.scanLive[name]
	}
	c := d.cls[name]
	return d.writableLocked() && c.live && !c.failed
}

// decideLocked settles one undecided output against the CPU's value:
// recorded when equal, queued as one command when not, or when the
// CPU's value is unreadable. Reports whether it queued.
func (d *Driver) decideLocked(name string) bool {
	v, ok := d.undecided[name]
	if !ok {
		return false
	}
	delete(d.undecided, name)
	d.written[name] = v
	if cv, have := d.values[name]; have && !d.failing[name] && same(d.byName[name].Type, cv, v) {
		return false
	}
	d.pending[name] = v
	return true
}

// decideReadLocked decides, after a round, the undecided outputs that
// have become decidable (no runtime driving: BeginScan does it then).
func (d *Driver) decideReadLocked() {
	if len(d.undecided) == 0 || d.scanAware.Load() {
		return
	}
	for _, name := range d.outputs {
		if _, ok := d.undecided[name]; ok && d.decidableLocked(name, false) {
			d.decideLocked(name)
		}
	}
}

// BeginScan is io.ScanBeginner: the runtime calls it before it reads this
// scan's inputs. Once the CPU is in RUN and every class has been read on
// this session, the start-up baseline's outputs are decidable on the push
// this scan makes (never one computed before the first read, #1123), and
// the runtime is asked for the outputs when one is waiting.
func (d *Driver) BeginScan() {
	if len(d.outputs) == 0 {
		return
	}
	d.scanAware.Store(true)
	d.mu.Lock()
	defer d.mu.Unlock()
	clear(d.scanLive)
	if !d.baseline && len(d.undecided) == 0 {
		return
	}
	if !d.writableLocked() {
		return
	}
	for _, c := range d.classes {
		if !c.live || c.failed {
			return // part of the CPU is still unread on this session
		}
	}
	for _, name := range d.outputs {
		d.scanLive[name] = true
	}
	if len(d.undecided) > 0 {
		d.wanted.Store(true)
	}
}

// ── the send ─────────────────────────────────────────────────────────────

// flushDue: commands wait and the CPU takes them now.
func (d *Driver) flushDue() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.pending) > 0 && d.writableLocked()
}

// flush sends the queued commands, one request at a time, each request
// the mode read and as many writes as the client's limits allow, the gate
// read right before it. Runs on the loop goroutine.
func (d *Driver) flush(ctx context.Context) {
	d.mu.Lock()
	if len(d.pending) == 0 || !d.writableLocked() {
		d.mu.Unlock()
		return
	}
	gen := d.reopens.Load() // with the queue, under mu: a reopen clears both at once
	work := d.pending
	d.pending = map[string]any{}
	d.mu.Unlock()

	// forget drops commands unsent: not recorded as written, so the same
	// value is a command again, and the outputs are asked for (#601).
	forget := func(names []string) {
		d.mu.Lock()
		for _, n := range names {
			delete(d.written, n)
		}
		d.mu.Unlock()
		d.wanted.Store(true)
	}
	// requeue puts commands back for the next request, unless the gate
	// reopened since this flush took them (they are the old opening's),
	// or a newer value was queued meanwhile. Every requeue comes with a
	// hold (a failed request, a login that failed, a reply not in RUN), so
	// a press put back is dropped when the hold ends (rule 8).
	requeue := func(names []string) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.reopens.Load() != gen {
			return
		}
		for _, n := range names {
			if _, newer := d.pending[n]; !newer {
				d.pending[n] = work[n]
			}
		}
	}

	names := make([]string, 0, len(work))
	for n := range work {
		names = append(names, n)
	}
	sort.Strings(names)
	sent := make([]string, 0, len(names))
	calls := make([]webapi.Call, 0, len(names))
	for _, n := range names {
		p := d.byName[n]
		v, err := ConvertWrite(p.Type, work[n])
		if err != nil { // WriteOutputs refuses these; a guard
			d.mu.Lock()
			d.refuseLocked(n, work[n], err)
			d.mu.Unlock()
			continue
		}
		sent = append(sent, n)
		calls = append(calls, webapi.Call{Method: "PlcProgram.Write", Params: map[string]any{"var": p.Symbol, "value": v}})
	}
	chunks, err := d.c.Chunks([]webapi.Call{{Method: "Plc.ReadOperatingMode"}}, calls)
	if err != nil {
		d.mu.Lock()
		d.w.errors += uint64(len(sent))
		for _, n := range sent {
			delete(d.written, n) // not sent: a later push of the same value tries again
		}
		d.errTag = ""
		d.lastWriteErr = fmt.Sprintf("writes %v not sent: %v", sent, err)
		d.mu.Unlock()
		d.log.Warn("siemens: writes not sent", "driver", d.name, "tags", sent, "err", err)
		return
	}
	at := 0
	for _, chunk := range chunks {
		batch := sent[at : at+len(chunk)-1]
		if issued, _ := d.c.Session(); issued.IsZero() {
			// Log in first, so the gate is read right before the writes
			// leave, not before a login that may take seconds.
			lctx, cancel := context.WithTimeout(ctx, loginAllowance)
			err := d.c.Login(lctx)
			timedOut := lctx.Err() == context.DeadlineExceeded
			cancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				d.mu.Lock()
				if code := webapi.Code(err); code == webapi.CodeLoginFailed || code == webapi.CodePasswordExpired {
					d.loginRefused(nil, err, d.now())
				} else {
					d.failed(nil, err, timedOut, loginAllowance, d.now())
					d.probeSoonLocked()
				}
				d.noteHoldLocked()
				d.mu.Unlock()
				requeue(sent[at:])
				return
			}
		}
		// The gate right before the request, the first too: a gate that
		// closed while an earlier request was out stops the rest.
		if !d.gateOpen() {
			forget(sent[at:])
			d.log.Warn("siemens: write gate closed mid-batch; the rest dropped", "driver", d.name, "sent", at, "dropped", sent[at:])
			return
		}
		if d.reopens.Load() != gen {
			forget(sent[at:])
			d.log.Warn("siemens: the write gate reopened since this batch began; the rest dropped and the outputs asked for again", "driver", d.name, "dropped", sent[at:])
			return
		}
		timeout := minTimeout
		start := d.now()
		rctx, cancel := context.WithTimeout(ctx, timeout)
		replies, err := d.c.Do(rctx, chunk...)
		timedOut := rctx.Err() == context.DeadlineExceeded
		cancel()
		if ctx.Err() != nil {
			return // stopping
		}
		end := d.now()
		d.mu.Lock()
		d.lastWrite = end.Sub(start)
		d.maxWrite = max(d.maxWrite, d.lastWrite)
		switch code := webapi.Code(err); {
		case code == webapi.CodeLoginFailed || code == webapi.CodePasswordExpired:
			d.loginRefused(nil, err, end)
		case err != nil || timedOut || len(replies) != len(chunk):
			if err == nil && !timedOut {
				err = fmt.Errorf("%d replies to %d calls", len(replies), len(chunk))
			}
			d.failed(nil, err, timedOut, timeout, end)
			d.probeSoonLocked()
		default:
			d.noteModeLocked(replies[0], false)
			for i, n := range batch {
				r := replies[i+1]
				werr := r.Err
				if werr == nil && string(r.Result) != "true" {
					werr = fmt.Errorf("the CPU answered %s", r.Result)
				}
				if werr != nil {
					d.w.errors++
					d.lastWriteErr, d.errTag = fmt.Sprintf("write %s (%s): %v", n, d.byName[n].Symbol, werr), n
					d.log.Warn("siemens: write refused", "driver", d.name, "tag", n, "symbol", d.byName[n].Symbol, "err", werr)
					continue
				}
				d.w.writes++
				d.clearWriteErrLocked(n)
			}
			at += len(batch)
			d.noteHoldLocked()
			held := !d.writableLocked()
			d.mu.Unlock()
			if held && at < len(sent) {
				// The CPU is not in RUN: the rest waits for RUN entry,
				// which re-sends this request's writes too.
				requeue(sent[at:])
				return
			}
			continue
		}
		// The request failed: its commands, and the rest, wait for the
		// next request.
		d.noteHoldLocked()
		d.mu.Unlock()
		requeue(sent[at:])
		return
	}
}

// probeSoonLocked brings the earliest class's round forward after a
// failed write request: the writes wait for a round that answers, and a
// slow class alone would hold them for its whole period. Online only: an
// offline driver keeps its backoff.
func (d *Driver) probeSoonLocked() {
	if !d.online || len(d.classes) == 0 {
		return
	}
	now := d.now()
	c := d.classes[0]
	for _, k := range d.classes[1:] {
		if k.next.Before(c.next) {
			c = k
		}
	}
	if c.next.After(now) {
		c.next = now
	}
}

func nudge(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

// same compares two values of an IEC type for on-change suppression and
// the baseline: the program's (bool, int64, float64 …) with the last one
// handed over, or with the CPU's. A REAL compares at 32 bits, as the CPU
// holds it.
func same(t string, a, b any) bool {
	if x, ok := a.(bool); ok {
		y, ok := b.(bool)
		return ok && x == y
	}
	if _, ok := b.(bool); ok {
		return false
	}
	x, xok := number(a)
	y, yok := number(b)
	if !xok || !yok {
		return false
	}
	if t == "REAL" {
		return float32(x) == float32(y)
	}
	return x == y
}

var (
	_ nio.PlainGated       = (*Driver)(nil)
	_ nio.OutputsRequester = (*Driver)(nil)
	_ nio.ScanBeginner     = (*Driver)(nil)
	_ nio.BaselineDisarmer = (*Driver)(nil)
	_ nio.BaselineHolder   = (*Driver)(nil)
	_ nio.StartReporter    = (*Driver)(nil)
)
