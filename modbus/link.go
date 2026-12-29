// link.go is the connection a driver keeps per device address (#1531):
// every source whose Addr() names the same host and port talks over one
// TCP connection, the way a gateway fronting several units, or a device
// with a small connection table, wants to be talked to. The link owns the
// socket, the dial and its backoff ladder, the turn every request waits
// for, and the verdict on a request that got no reply. Each source keeps
// its own loop (run, serve, loop in driver.go), its own unit id, word and
// byte order, block size, enable tag and request timeout.
//
// A link carrying ONE unit id behaves as a source's own connection did
// before: a timeout ends the connection. With several unit ids a timeout
// is that unit's no-answer, counted like a gateway's 0x0B, and the link is
// only taken as dead when every unit that sends has timed out with nothing
// heard on the link since (see verdict).
package modbus

import (
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/joyautomation/nautilus/internal/fence"
)

// linkKey is the link a source belongs to: its dial address with the host
// lower-cased, as spelled (localhost and 127.0.0.1 are two links).
func linkKey(s Source) string { return s.LinkName() }

// linkSlot is the key of d.links: a serial port opened with other settings
// is another link, so a live replace that changes them reopens the port.
func linkSlot(s Source) string {
	if s.Serial == "" {
		return linkKey(s)
	}
	return linkKey(s) + " " + s.line().String()
}

// turnKind is what a request waiting for the link's turn is.
type turnKind int

const (
	// turnRead goes at once, even while a timed-out request is outstanding.
	turnRead turnKind = iota
	// turnClean is a read resent after a Blind timeout: it waits until
	// nothing is outstanding, so its own timeout has a known blame. When
	// the line clears, clean reads go first, ahead of writes.
	turnClean
	// turnWrite waits until nothing is outstanding (a write queued behind
	// a request the gateway may still be working on could run seconds
	// late). Writes go before reads, but a waiting read is passed by at
	// most N-1 writes (N: the sources on the link).
	turnWrite
)

// waiter is one request waiting for the link's turn.
type waiter struct {
	kind   turnKind
	seq    uint64 // arrival order
	passed int    // writes granted ahead of this read since it arrived
	// cleans: clean reads granted ahead of this write. One may pass it
	// ("that one slot"); after that the write goes when the line clears.
	cleans int
	ready  chan struct{}
	// set when granted, under link.mu:
	granted bool
	drain   bool // granted while a timed-out request is outstanding: wait it out
}

// link is one device address's connection, shared by the driver's sources
// on it. mu guards everything below it; it is never held while taking a
// source's mu, and never held across a request.
type hostLink struct {
	d    *Driver
	addr string
	// serial is the port's settings; nil on a TCP link.
	serial *lineSettings

	sources atomic.Int32 // members, for Health
	units   atomic.Int32 // distinct unit ids among members

	mu      sync.Mutex
	members map[*source]bool
	conn    transport
	epoch   uint64        // bumped when a connection ends
	lost    chan struct{} // closed when the current epoch's connection ends
	// cause is what bystanders report when the epoch ended, as their
	// lastErr: "connection to host:port lost: ... (seen by S)".
	cause    error
	answered bool // a device answered on this epoch's connection (resets the ladder)
	backoff  time.Duration
	nextDial time.Time
	dialing  chan struct{} // non-nil while a dial is in flight; closed when it ends
	dialFail uint64        // failed dials so far (each is reported to every member once)
	dialErr  error
	// spellFail: a dial has failed since the link was last up (or last
	// had no member): the failure a source that has had no attempt yet
	// is told of when it joins.
	spellFail bool
	timedOut  map[uint8]time.Time // each unit's last non-blind timeout, this epoch
	// line is a serial line's hold after a timeout. It is the link's, not
	// the connection's: the device's late reply still comes after a reopen.
	line lineHold

	// The connection's clocks, copied at each turn's end, so a source's
	// loop reads them without waiting for another's request in flight.
	lastSent, born, seen time.Time

	busy        bool
	seq         uint64
	waiters     []*waiter
	drainCancel context.CancelFunc // wakes a write draining the line (a read arrived)
}

// linkOf is s's link, made on first use.
func (d *Driver) linkOf(s *source) *hostLink {
	if l := s.link.Load(); l != nil {
		return l
	}
	key := linkSlot(s.cfg)
	d.linkMu.Lock()
	defer d.linkMu.Unlock()
	if d.links == nil {
		d.links = map[string]*hostLink{}
	}
	l := d.links[key]
	if l == nil {
		l = &hostLink{d: d, addr: s.cfg.Addr(), members: map[*source]bool{}, timedOut: map[uint8]time.Time{}}
		if s.cfg.Serial != "" {
			line := s.cfg.line()
			l.serial = &line
		}
		d.links[key] = l
	}
	s.link.Store(l)
	return l
}

// attachLocked makes s a member. Caller holds l.mu.
func (l *hostLink) attachLocked(s *source) {
	if l.members[s] {
		return
	}
	if len(l.members) == 0 {
		l.backoff = 0
		l.nextDial = time.Time{}
		l.spellFail = false
	}
	l.members[s] = true
	// A dial that failed before it joined is not its own, unless it has
	// had no attempt yet: then the link's latest failure is its first
	// (InputsReady), not a wait of a backoff step for the next.
	s.dialSeen = l.dialFail
	if !s.settled.Load() && l.spellFail && l.conn == nil && !mut("join_skips_failure") {
		s.dialSeen--
	}
	l.countLocked()
}

// attach makes s a member ahead of its loop (ReplaceSource at the same
// address: the link stays open across the swap).
func (l *hostLink) attach(s *source) {
	l.mu.Lock()
	l.attachLocked(s)
	l.mu.Unlock()
}

// detach takes s off the link; the last one off closes the connection.
func (l *hostLink) detach(s *source) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.members[s] {
		return
	}
	delete(l.members, s)
	l.countLocked()
	if len(l.members) > 0 || l.conn == nil {
		return
	}
	_ = l.conn.Close()
	l.endEpochLocked(nil)
	l.backoff = 0
	l.nextDial = time.Time{}
}

func (l *hostLink) countLocked() {
	units := map[uint8]bool{}
	for s := range l.members {
		units[s.cfg.UnitID] = true
	}
	l.sources.Store(int32(len(l.members)))
	l.units.Store(int32(len(units)))
}

// alive: epoch's connection is still the link's.
func (l *hostLink) alive(epoch uint64) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.epoch == epoch && l.conn != nil
}

// shared: the link carries several unit ids, so a timeout is one unit's
// no-answer and not the link's end.
func (l *hostLink) shared() bool { return l.units.Load() >= 2 }

// ladder is the backoff bounds: the smallest RetryMin and RetryMax among
// the members (naut check warns when they differ).
func (l *hostLink) ladderLocked() (lo, hi time.Duration) {
	for s := range l.members {
		if lo == 0 || s.cfg.RetryMin < lo {
			lo = s.cfg.RetryMin
		}
		if hi == 0 || s.cfg.RetryMax < hi {
			hi = s.cfg.RetryMax
		}
	}
	if lo == 0 {
		lo, hi = defaultRetryMin, defaultRetryMax
	}
	return lo, max(hi, lo)
}

// stepLocked schedules the next dial one backoff step from now and climbs
// the ladder.
func (l *hostLink) stepLocked() {
	lo, hi := l.ladderLocked()
	if l.backoff < lo {
		l.backoff = lo
	}
	l.nextDial = time.Now().Add(l.backoff)
	l.backoff = min(2*l.backoff, hi)
}

// retryIn is how long until the next dial, for the logs.
func (l *hostLink) retryIn() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return max(time.Until(l.nextDial), 0)
}

// dialTimeout is the largest member Timeout.
func (l *hostLink) dialTimeoutLocked() time.Duration {
	var t time.Duration
	for s := range l.members {
		t = max(t, s.cfg.Timeout)
	}
	if t == 0 {
		t = defaultTimeout
	}
	return t
}

// errKicked: the source's kick woke connect (an enable flip, a queued
// write); its loop looks again.
var errKicked = errors.New("modbus: woken")

// connect attaches s and returns a handle on the link's connection,
// dialling it if nobody has: the first comer dials, the others wait for
// the result. The dial waits out the link's backoff. A failed dial is
// reported to every member once, as its own error.
func (l *hostLink) connect(ctx context.Context, s *source) (*linkConn, error) {
	l.mu.Lock()
	l.attachLocked(s)
	for {
		if l.conn != nil {
			h := &linkConn{l: l, s: s, ctx: ctx, epoch: l.epoch, lost: l.lost}
			l.mu.Unlock()
			return h, nil
		}
		if s.dialSeen < l.dialFail {
			s.dialSeen = l.dialFail
			err := l.dialErr
			l.mu.Unlock()
			return nil, err
		}
		var wait <-chan struct{}
		var timer *time.Timer
		if l.dialing != nil {
			wait = l.dialing
		} else if until := time.Until(l.nextDial); until > 0 {
			timer = time.NewTimer(until)
		}
		if wait != nil || timer != nil {
			l.mu.Unlock()
			var tc <-chan time.Time
			if timer != nil {
				tc = timer.C
			}
			select {
			case <-ctx.Done():
			case <-s.kick:
				if timer != nil {
					timer.Stop()
				}
				return nil, errKicked
			case <-wait:
			case <-tc:
			}
			if timer != nil {
				timer.Stop()
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			l.mu.Lock()
			continue
		}
		// The dial is the link's, on its own goroutine and Start's
		// context: a park, replace or stop of the source that happened to
		// start it neither fails it for the rest nor waits for it. The
		// caller waits for it like any other member (above). The source's
		// loop is counted in wg, so adding the dial to it here is safe
		// against Stop's Wait.
		l.dialing = make(chan struct{})
		timeout := l.dialTimeoutLocked()
		l.d.wg.Add(1)
		go l.dialOnce(timeout)
	}
}

// dialOnce dials the link and records the result.
func (l *hostLink) dialOnce(timeout time.Duration) {
	defer l.d.wg.Done()
	ctx := l.d.linkCtx()
	c, err := l.d.dialTransport(ctx, l.addr, timeout, &l.line, l.serial)
	l.mu.Lock()
	defer l.mu.Unlock()
	close(l.dialing)
	l.dialing = nil
	switch {
	case err != nil && ctx.Err() != nil:
		// Stop ended it: not a failure of the device's, told to nobody.
	case err != nil:
		l.dialFail++
		l.dialErr = err
		l.spellFail = true
		l.stepLocked()
	case len(l.members) == 0:
		_ = c.Close() // everyone left while it dialled
	default:
		l.conn = c
		l.lost = make(chan struct{})
		l.answered = false
		l.spellFail = false
		l.lastSent, l.born, l.seen = c.clocks()
	}
}

// endEpochLocked ends the current connection's epoch: every handle on it
// is stale, waiters wake, and cause is what bystanders report. The caller
// has closed (or reset) the socket.
func (l *hostLink) endEpochLocked(cause error) {
	l.conn = nil
	l.epoch++
	l.cause = cause
	if l.lost != nil {
		close(l.lost)
		l.lost = nil
	}
	clear(l.timedOut)
	l.waiters = nil
	l.busy = false
	if l.drainCancel != nil {
		l.drainCancel()
		l.drainCancel = nil
	}
}

// fail ends epoch's connection after a failure seen by s: the socket
// closes, every source on the link goes offline by its own path, and the
// next dial is one backoff step away (the ladder starts over when a device
// answered on it). bystander is what the others report; nil words it
// "connection to <addr> lost: <err> (seen by <s>)". A failure of an epoch
// already over does nothing.
func (l *hostLink) fail(epoch uint64, s *source, err error, bystander error) {
	l.failAs(epoch, s, err, bystander, false)
}

// failAs is fail; fenced says a fenced write's deadline reset the socket.
// On a shared link that reset does not start the ladder over even when
// others answered on the connection (a link of one unit id keeps the rule
// it always had): a unit that misses its send budget every time would
// otherwise take the link down every RetryMin + Timeout for as long as it
// is silent; this way the resets slow to one per RetryMax.
func (l *hostLink) failAs(epoch uint64, s *source, err error, bystander error, fenced bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if epoch != l.epoch || l.conn == nil {
		return
	}
	_ = l.conn.Close()
	if bystander == nil {
		bystander = fmt.Errorf("connection to %s lost: %v (seen by %s)", l.addr, err, s.cfg.ID)
	}
	if l.answered && !(fenced && l.units.Load() >= 2 && !mut("fenced_resets_ladder")) {
		l.backoff = 0 // to RetryMin
	}
	l.endEpochLocked(bystander)
	l.stepLocked()
}

// lostError is a request, or a wait, on a connection that has ended.
type lostError struct{ cause error }

func (e *lostError) Error() string {
	if e.cause == nil {
		return "modbus: connection closed"
	}
	return e.cause.Error()
}
func (e *lostError) Unwrap() error { return e.cause }

// linkTimeout is a request on a shared link that got no reply by its
// timeout while the link is kept: other units on it still answer. Blind:
// it was sent while an earlier timed-out request was outstanding, so the
// blame is unknown; it counts toward nothing, and the read is resent
// clean (turnClean).
type linkTimeout struct {
	unit  uint8
	err   *timeoutError
	blind bool
}

func (e *linkTimeout) Error() string {
	if e.blind {
		return fmt.Sprintf("modbus: no reply from unit %d by its timeout, sent while an earlier request was still unanswered (blame unknown; resent alone): %v", e.unit, e.err)
	}
	return fmt.Sprintf("modbus: no reply from unit %d by its timeout (the connection is kept: other units on it answer): %v", e.unit, e.err)
}
func (e *linkTimeout) Unwrap() error { return e.err }

// ctx keys: a read resent clean, a write's gate re-look, and how long a
// press may wait for the line.
type cleanKey struct{}
type sendCheckKey struct{}
type queueByKey struct{}

// withQueueBy bounds how long the request may wait for the link's turn
// (the line held included); past it, errNotSent.
func withQueueBy(ctx context.Context, by time.Time) context.Context {
	return context.WithValue(ctx, queueByKey{}, by)
}

func withClean(ctx context.Context) context.Context { return context.WithValue(ctx, cleanKey{}, true) }
func cleanFrom(ctx context.Context) bool            { v, _ := ctx.Value(cleanKey{}).(bool); return v }

// withSendCheck attaches the look a write makes again when it got the
// turn only after waiting for it: the gate may have closed meanwhile.
func withSendCheck(ctx context.Context, f func() bool) context.Context {
	return context.WithValue(ctx, sendCheckKey{}, f)
}

// errGateWhileQueued: the write waited for the link's turn and the gate,
// looked at again when it got it, had closed. Nothing was sent.
var errGateWhileQueued = fmt.Errorf("%w (the write gate closed while it waited)", errNotSent)

// turn waits for the link's turn. waited says the turn was not free at
// once. For a write (or a clean read) granted while a timed-out request is
// outstanding, it waits that out holding the turn but reading the socket,
// and gives the turn back to any read that arrives meanwhile. A write
// whose ctx ends first returns errNotSent; a read, ctx.Err().
func (l *hostLink) turn(ctx context.Context, h *linkConn, kind turnKind) (c transport, waited bool, err error) {
	if by, ok := ctx.Value(queueByKey{}).(time.Time); ok {
		// A press waits for the line at most until by: one sent later
		// would fire late. The request itself keeps its own deadline.
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, by)
		defer cancel()
	}
	notSent := func() error {
		if kind == turnWrite {
			return errNotSent
		}
		// ctx.Err can lag a deadline that has passed (ctxDeadlinePassed):
		// never hand back a nil error with no connection (#1662).
		if err := ctx.Err(); err != nil {
			return err
		}
		return context.DeadlineExceeded
	}
	l.mu.Lock()
	if h.epoch != l.epoch || l.conn == nil {
		l.mu.Unlock()
		return nil, false, &lostError{l.causeFor(h)}
	}
	l.seq++
	w := &waiter{kind: kind, seq: l.seq, ready: make(chan struct{})}
	for {
		l.enqueueLocked(w)
		l.scheduleLocked()
		if !w.granted {
			waited = true
			ready := w.ready
			l.mu.Unlock()
			select {
			case <-ready:
			case <-ctx.Done():
			case <-h.lost:
			}
			l.mu.Lock()
		}
		if h.epoch != l.epoch || l.conn == nil {
			l.mu.Unlock()
			return nil, waited, &lostError{l.causeFor(h)}
		}
		if !w.granted {
			l.removeLocked(w)
			l.mu.Unlock()
			return nil, waited, notSent()
		}
		if ctx.Err() != nil || ctxDeadlinePassed(ctx) {
			l.releaseLocked()
			l.mu.Unlock()
			return nil, waited, notSent()
		}
		c = l.conn
		if !w.drain {
			l.mu.Unlock()
			return c, waited, nil
		}
		// Granted while the line is held: wait it out, reading the socket
		// (a late reply clears it), until a read arrives.
		waited = true
		dctx, cancel := context.WithCancel(ctx)
		l.drainCancel = cancel
		if slices.ContainsFunc(l.waiters, func(o *waiter) bool { return o.kind == turnRead }) {
			cancel()
		}
		l.mu.Unlock()
		derr := c.hold(dctx)
		cancel()
		l.mu.Lock()
		l.drainCancel = nil
		if h.epoch != l.epoch || l.conn == nil {
			l.mu.Unlock()
			return nil, waited, &lostError{l.causeFor(h)}
		}
		switch {
		case derr == nil && kind == turnWrite && !mut("clean_not_first") && w.cleans < 1 &&
			slices.ContainsFunc(l.waiters, func(o *waiter) bool { return o.kind == turnClean }):
			// The line is clear: a read waiting to be resent alone goes
			// first, so other units cannot keep it blind for ever; one,
			// so it cannot keep this write waiting for ever either.
			w.cleans++
			l.releaseLocked()
			w.granted, w.drain, w.ready = false, false, make(chan struct{})
			continue
		case derr == nil:
			l.mu.Unlock()
			return c, waited, nil
		case ctx.Err() != nil || ctxDeadlinePassed(ctx):
			l.releaseLocked()
			l.mu.Unlock()
			return nil, waited, notSent()
		case errors.Is(derr, errNotSent):
			// A read arrived: give it the turn, keep this place.
			l.releaseLocked()
			w.granted, w.drain, w.ready = false, false, make(chan struct{})
			continue
		}
		l.releaseLocked()
		l.mu.Unlock()
		l.fail(h.epoch, h.s, derr, nil)
		return nil, waited, derr
	}
}

// causeFor is what a handle reports for its ended epoch. Caller holds mu.
func (l *hostLink) causeFor(h *linkConn) error {
	if l.epoch == h.epoch+1 && l.cause != nil {
		return l.cause
	}
	return fmt.Errorf("connection to %s lost", l.addr)
}

func (l *hostLink) enqueueLocked(w *waiter) {
	i, _ := slices.BinarySearchFunc(l.waiters, w.seq, func(o *waiter, seq uint64) int {
		switch {
		case o.seq < seq:
			return -1
		case o.seq > seq:
			return 1
		}
		return 0
	})
	l.waiters = slices.Insert(l.waiters, i, w)
	if w.kind == turnRead && l.drainCancel != nil {
		l.drainCancel() // a read goes at once: wake the write holding the line
	}
}

func (l *hostLink) removeLocked(w *waiter) {
	l.waiters = slices.DeleteFunc(l.waiters, func(o *waiter) bool { return o == w })
}

// release ends a turn (its epoch still current) and grants the next.
func (l *hostLink) release(epoch uint64) {
	l.mu.Lock()
	if epoch == l.epoch && l.conn != nil {
		l.releaseLocked()
	}
	l.mu.Unlock()
}

func (l *hostLink) releaseLocked() {
	if c := l.conn; c != nil {
		l.lastSent, l.born, l.seen = c.clocks()
	}
	l.busy = false
	l.scheduleLocked()
}

// scheduleLocked grants the free turn (see turnKind for the order).
func (l *hostLink) scheduleLocked() {
	if l.busy || len(l.waiters) == 0 || l.conn == nil {
		return
	}
	held := l.conn.outstandingNow()
	first := func(k turnKind) int { return slices.IndexFunc(l.waiters, func(w *waiter) bool { return w.kind == k }) }
	pick, drain := -1, false
	if !held || mut("hold_under_conn") {
		n := len(l.members)
		starved := slices.IndexFunc(l.waiters, func(w *waiter) bool { return w.kind == turnRead && w.passed >= n-1 })
		if mut("reads_starve") {
			starved = -1
		}
		switch {
		case first(turnClean) >= 0 && !mut("clean_not_first") &&
			!slices.ContainsFunc(l.waiters, func(w *waiter) bool { return w.kind == turnWrite && w.cleans >= 1 }):
			pick = first(turnClean)
			for _, w := range l.waiters {
				if w.kind == turnWrite {
					w.cleans++
				}
			}
		case starved >= 0:
			pick = starved
		case first(turnWrite) >= 0:
			pick = first(turnWrite)
			for _, w := range l.waiters {
				if w.kind == turnRead {
					w.passed++
				}
			}
		case first(turnRead) >= 0:
			pick = first(turnRead)
		default:
			pick = first(turnClean)
		}
	} else {
		pick = first(turnRead)
		if pick < 0 {
			drain = true
			// A write already passed by a clean read drains next; else a
			// clean read, which then passes the writes waiting.
			pick = -1
			if !mut("held_clean_uncapped") {
				pick = slices.IndexFunc(l.waiters, func(w *waiter) bool { return w.kind == turnWrite && w.cleans >= 1 })
			}
			if pick < 0 {
				if pick = first(turnClean); pick >= 0 {
					for _, w := range l.waiters {
						if w.kind == turnWrite {
							w.cleans++
						}
					}
				} else {
					pick = first(turnWrite)
				}
			}
		}
	}
	w := l.waiters[pick]
	l.waiters = slices.Delete(l.waiters, pick, pick+1)
	w.granted, w.drain = true, drain
	l.busy = true
	close(w.ready)
}

// request is one request from h's source, through the turn and the verdict.
func (l *hostLink) request(ctx context.Context, h *linkConn, unit uint8, fc byte, pdu []byte) ([]byte, error) {
	kind := turnRead
	switch {
	case isWriteFC(fc):
		kind = turnWrite
	case cleanFrom(ctx):
		kind = turnClean
	}
	c, waited, err := l.turn(ctx, h, kind)
	if err != nil {
		return nil, err
	}
	defer l.release(h.epoch)
	if waited && kind == turnWrite {
		if check, ok := ctx.Value(sendCheckKey{}).(func() bool); ok && !check() {
			return nil, errGateWhileQueued
		}
	}
	return l.do(ctx, h, c, unit, fc, pdu)
}

// exclusive runs f holding a write turn: a bit's read-modify-write, so its
// read comes after any hold and no other source's write lands between the
// read and the write.
func (l *hostLink) exclusive(ctx context.Context, h *linkConn, f func(conn) error) error {
	c, waited, err := l.turn(ctx, h, turnWrite)
	if err != nil {
		return err
	}
	defer l.release(h.epoch)
	if waited {
		if check, ok := ctx.Value(sendCheckKey{}).(func() bool); ok && !check() {
			return errGateWhileQueued
		}
	}
	by, _ := ctx.Value(queueByKey{}).(time.Time)
	return f(turnConn{l: l, h: h, c: c, by: by})
}

// turnConn is a conn whose requests run inside a turn already held.
type turnConn struct {
	l *hostLink
	h *linkConn
	c transport
	// by is the turn's withQueueBy bound (zero: none), carried into its
	// requests: a serial line's hold is waited out there, not in the turn.
	by time.Time
}

func (t turnConn) Request(ctx context.Context, unit uint8, fc byte, pdu []byte) ([]byte, error) {
	if !t.by.IsZero() {
		ctx = withQueueBy(ctx, t.by)
	}
	data, err := t.l.do(ctx, t.h, t.c, unit, fc, pdu)
	if errors.Is(err, errNotStarted) {
		err = errNotSent // a read inside a write turn: the write was not sent either
	}
	return data, err
}

// do sends one request on c (the turn held) and gives the verdict.
func (l *hostLink) do(ctx context.Context, h *linkConn, c transport, unit uint8, fc byte, pdu []byte) ([]byte, error) {
	data, err := c.request(ctx, unit, fc, pdu, h.s.cfg.Timeout)
	if errors.Is(err, errNotStarted) {
		// Its context ended before it went out: nothing was sent, the
		// link is as it was.
		if isWriteFC(fc) {
			return nil, errNotSent
		}
		return nil, err
	}
	return data, l.verdict(ctx, h, c, unit, err)
}

// verdict decides what a request's failure means for the link:
//
//   - an answer (data, or an exception other than a gateway no-answer)
//     resets the ladder at the next loss;
//   - errNotSent: nothing was sent, nothing to decide;
//   - a fenced request's failure has reset the socket (fence.Reset): the
//     link fails, and the others report the fenced write's deadline;
//   - a timeout on a link of one unit id fails the link, as before #1531;
//   - a timeout on a shared link is that unit's no-answer (linkTimeout),
//     not counted when Blind; the link fails only when every unit that
//     sends has timed out (not blind) since the last frame of any kind
//     arrived on it;
//   - anything else (a reset, EOF, a desync) fails the link.
func (l *hostLink) verdict(ctx context.Context, h *linkConn, c transport, unit uint8, err error) error {
	var exc ExceptionError
	switch {
	case err == nil, errors.As(err, &exc) && !gatewayNoAnswer(err):
		l.mu.Lock()
		l.answered = true
		l.mu.Unlock()
		return err
	case errors.As(err, &exc), errors.Is(err, errNotSent):
		return err
	case fence.Fenced(ctx) && !mut("fenced_plain"):
		h.s.suspect.Store(true) // it reads before it writes again (prime)
		l.failAs(h.epoch, h.s, err, fmt.Errorf("connection reset by %s's fenced write deadline", h.s.cfg.ID), true)
		return err
	}
	var te *timeoutError
	if !errors.As(err, &te) || !l.shared() {
		l.fail(h.epoch, h.s, err, nil)
		return err
	}
	if te.Blind && !mut("blind_counted") {
		return &linkTimeout{unit: unit, err: te, blind: true}
	}
	heard := c.heardAt()
	l.mu.Lock()
	l.timedOut[unit] = time.Now()
	dead := l.allSilentLocked(heard)
	l.mu.Unlock()
	if dead {
		l.fail(h.epoch, h.s, fmt.Errorf("no unit on the connection answers: %w", err), nil)
		return err
	}
	return &linkTimeout{unit: unit, err: te}
}

// allSilentLocked: every unit id that sends (a member with blocks or
// rewrites; every member when none has) has timed out, not blind, since
// heard, the last frame of any kind on the connection.
func (l *hostLink) allSilentLocked(heard time.Time) bool {
	sending := map[uint8]bool{}
	for s := range l.members {
		if len(s.blocks) > 0 || len(s.rewrites) > 0 {
			sending[s.cfg.UnitID] = true
		}
	}
	if len(sending) == 0 {
		for s := range l.members {
			sending[s.cfg.UnitID] = true
		}
	}
	for u := range sending {
		at, ok := l.timedOut[u]
		if !ok || !at.After(heard) {
			return false
		}
	}
	return true
}

// linkConn is one source's handle on its link for one epoch: the conn its
// loop polls and writes through, and its idle checks.
type linkConn struct {
	l     *hostLink
	s     *source
	ctx   context.Context // the source loop's
	epoch uint64
	lost  <-chan struct{}
}

func (h *linkConn) Request(ctx context.Context, unit uint8, fc byte, pdu []byte) ([]byte, error) {
	return h.l.request(ctx, h, unit, fc, pdu)
}

// checkIdle is the idle check (tcpConn.checkIdle) in a read turn. A clean
// close by the device after it has kept the connection quietCloseAfter is
// answered here with a quiet redial, the link's and once: no epoch ends,
// nobody goes offline. Any other failure fails the link.
func (h *linkConn) checkIdle() error {
	l := h.l
	c, _, err := l.turn(h.ctx, h, turnRead)
	if err != nil {
		var le *lostError
		if errors.As(err, &le) {
			return err
		}
		return nil // the loop is ending
	}
	defer l.release(h.epoch)
	err = c.checkIdle()
	if err == nil {
		return nil
	}
	if errors.Is(err, errIdleClosed) {
		if c.heldFor() >= quietCloseAfter {
			return l.redialQuiet(h, c)
		}
		err = fmt.Errorf("%w before it had been held %v", err, quietCloseAfter)
	}
	l.fail(h.epoch, h.s, err, nil)
	return err
}

// redialQuiet replaces c, which the device closed while idle, holding the
// turn. A redial that fails fails the link (an outage, as before).
func (l *hostLink) redialQuiet(h *linkConn, c transport) error {
	_ = c.Close()
	l.mu.Lock()
	timeout := l.dialTimeoutLocked()
	l.mu.Unlock()
	nc, err := l.d.dialTransport(l.d.linkCtx(), l.addr, timeout, &l.line, l.serial)
	if err != nil {
		err = fmt.Errorf("reconnect after an idle close: %w", err)
		l.fail(h.epoch, h.s, err, nil)
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if h.epoch != l.epoch || l.conn != c {
		_ = nc.Close()
		return &lostError{l.causeFor(h)}
	}
	l.conn = nc
	clear(l.timedOut) // timeouts on the old connection say nothing of the new one's
	l.lastSent, l.born, l.seen = nc.clocks()
	l.d.log.Debug("modbus: device closed an idle connection; reconnected", "addr", l.addr, "source", h.s.cfg.ID)
	return nil
}

func (h *linkConn) quietFor() time.Duration {
	h.l.mu.Lock()
	defer h.l.mu.Unlock()
	return time.Since(h.l.lastSent)
}

func (h *linkConn) heldFor() time.Duration {
	h.l.mu.Lock()
	defer h.l.mu.Unlock()
	return h.l.seen.Sub(h.l.born)
}

func (h *linkConn) age() time.Duration {
	h.l.mu.Lock()
	defer h.l.mu.Unlock()
	return time.Since(h.l.born)
}

// linkCtx is the context a link dials under: Start's, so Stop ends a dial.
func (d *Driver) linkCtx() context.Context {
	d.srcMu.RLock()
	defer d.srcMu.RUnlock()
	if d.runCtx == nil {
		return context.Background()
	}
	return d.runCtx
}

// dialLink opens a link's TCP connection and wraps it in the framing
// layer: keepalive, and TCP_USER_TIMEOUT where the platform has it.
func (d *Driver) dialLink(ctx context.Context, addr string, timeout time.Duration) (*tcpConn, error) {
	dctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	nc, err := d.dial(dctx, addr)
	if err != nil {
		return nil, err
	}
	if tc, ok := nc.(*net.TCPConn); ok {
		// Best effort: a platform that refuses the counts keeps its own
		// keepalive, and the idle check still sees a closed or reset link.
		_ = tc.SetKeepAliveConfig(linkKeepAlive)
		_ = setUserTimeout(tc, userTimeout(timeout))
	}
	return newTCPConn(nc, timeout), nil
}

// dialTransport opens a link's connection: the serial line with RTU framing
// for a serial source (or when the driver has an opener for one), else TCP
// (dialLink). An error
// comes back with a nil transport, never a nil pointer inside one.
func (d *Driver) dialTransport(ctx context.Context, addr string, timeout time.Duration, hold *lineHold, line *lineSettings) (transport, error) {
	if d.openLine != nil || line != nil {
		var ln serialLine
		var err error
		if d.openLine != nil {
			ln, err = d.openLine(ctx, addr)
		} else {
			ln, err = openSerial(ctx, *line)
		}
		if err != nil {
			return nil, err
		}
		c := newRTUConn(ln, timeout, hold)
		if line != nil {
			c.gap = line.gap
		}
		return c, nil
	}
	c, err := d.dialLink(ctx, addr, timeout)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// userTimeout is how long unacknowledged data may sit on a link before the
// kernel fails it (TCP_USER_TIMEOUT): a link cut while a request is in
// flight is otherwise only noticed by the retransmits giving up (minutes).
// 10 s, or twice the largest request timeout when that is longer.
func userTimeout(largest time.Duration) time.Duration { return max(10*time.Second, 2*largest) }
