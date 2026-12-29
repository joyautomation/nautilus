// Package modbus is the Modbus TCP field driver core for nautilus. It talks
// to the polled devices on a typical skid (gas analysers, ADAM I/O modules,
// Anybus gateways fronting several controllers on one socket, VFDs, safety
// controllers, IO-Link masters' DO words) through the io.Driver seam, with
// validated manifests and coalesced block reads instead of one request per
// variable.
//
// This file is the wire layer: MBAP framing and the client side of function
// codes 1, 2, 3, 4, 5, 6, 15 and 16 over an abstract conn seam, so everything
// above it (plan execution, encoding, the driver loops) is testable without a
// socket — the same idea as sparkplug/host's handleMessage seam.
package modbus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/internal/fence"
)

// Modbus function codes the driver speaks. The names are the spec's.
const (
	FCReadCoils              byte = 0x01
	FCReadDiscreteInputs     byte = 0x02
	FCReadHoldingRegisters   byte = 0x03
	FCReadInputRegisters     byte = 0x04
	FCWriteSingleCoil        byte = 0x05
	FCWriteSingleRegister    byte = 0x06
	FCWriteMultipleCoils     byte = 0x0F
	FCWriteMultipleRegisters byte = 0x10
)

// Protocol limits from the Modbus application protocol spec v1.1b3. A PDU is
// at most 253 bytes (256-byte serial ADU minus address and CRC — TCP keeps
// the limit so gateways can bridge); the read/write count caps follow from
// what fits in one PDU.
const (
	maxPDU            = 253
	maxReadRegisters  = 125  // FC 3/4: 125 × 2 bytes + count byte ≤ 253
	maxReadBits       = 2000 // FC 1/2: 2000 / 8 = 250 data bytes
	maxWriteRegisters = 123  // FC 16: header eats 5 bytes of the PDU
	maxWriteBits      = 1968 // FC 15: 246 data bytes
)

// mbapLen is the fixed MBAP header: transaction id (2), protocol id (2),
// length (2), unit id (1).
const mbapLen = 7

// ExceptionError is a Modbus exception response: the device answered the
// request and refused it. Distinct from transport errors on purpose — an
// exception means the connection is fine and THIS request is wrong (illegal
// address, unsupported function), so the driver marks the block Bad and
// keeps polling instead of reconnecting.
type ExceptionError struct {
	Code byte
}

func (e ExceptionError) Error() string {
	name := "unknown"
	switch e.Code {
	case 0x01:
		name = "illegal function"
	case 0x02:
		name = "illegal data address"
	case 0x03:
		name = "illegal data value"
	case 0x04:
		name = "server device failure"
	case 0x05:
		name = "acknowledge"
	case 0x06:
		name = "server device busy"
	case 0x08:
		name = "memory parity error"
	case 0x0A:
		name = "gateway path unavailable"
	case 0x0B:
		name = "gateway target device failed to respond"
	}
	return fmt.Sprintf("modbus: exception 0x%02X (%s)", e.Code, name)
}

// conn is the request/response seam the FC helpers and the driver loops run
// over: one Modbus transaction — request PDU out, response PDU data back.
// The returned bytes are the response PDU minus its function code; an
// exception response comes back as ExceptionError. tcpConn is the real
// implementation; tests substitute a scripted fake.
type conn interface {
	Request(ctx context.Context, unit uint8, fc byte, pdu []byte) ([]byte, error)
}

// transport is one link's connection with its framing: what the link needs
// beyond conn. tcpConn (MBAP over a socket) and rtuConn (RTU over a serial
// line) implement it.
type transport interface {
	// request is one transaction with its own timeout.
	request(ctx context.Context, unit uint8, fc byte, pdu []byte, timeout time.Duration) ([]byte, error)
	// outstandingNow reports that the link's turn must hold writes back,
	// and hold waits that out (link.turn).
	outstandingNow() bool
	hold(ctx context.Context) error
	heardAt() time.Time
	checkIdle() error
	heldFor() time.Duration
	// clocks: the last send, the open, and when the link was last known up.
	clocks() (last, born, seen time.Time)
	Close() error
}

// tcpConn is a Modbus TCP client connection: MBAP framing with transaction-id
// matching over one net.Conn, requests strictly sequential (the mutex).
// Sequential is deliberate — Modbus TCP allows pipelining by transaction id,
// but the gateways in the field (Anybus, ADAM) do not, so one outstanding
// request is the safe default.
//
// A request that times out does not have to end the connection (#1531):
// behind a gateway, one silent unit is not a dead link. Framing survives a
// timeout (the bytes of a frame read so far stay in buf), and the timed-out
// request's transaction id is remembered twice over:
//
//   - in discard, so its reply, should it ever come, is thrown away and
//     never taken for a later request's (at most discardMax ids, for at most
//     discardFor);
//   - in outstanding, while it is not yet accounted for: the gateway may
//     still be working on it. No WRITE goes on the wire while outstanding is
//     non-empty (a write queued behind it could run seconds late), and a
//     read sent while it is non-empty times out with its blame unknown
//     (timeoutError.Blind). A request leaves outstanding when its reply
//     comes, when a reply to a LATER request comes (the gateway serves one
//     request at a time, so it is done with the earlier one, answered or
//     dropped), or one more of its own timeout after its deadline.
//
// Whether a timeout ends the connection is the caller's call; the driver
// closes it on any timeout unless its link carries several units.
type tcpConn struct {
	mu      sync.Mutex
	rw      io.ReadWriter
	nc      net.Conn // rw when it is a real socket; nil under test rigs
	timeout time.Duration
	txid    uint16
	last    time.Time // when the last request went out (or the dial)
	born    time.Time // when the connection was made
	seen    time.Time // when the link was last known up: a response, or a quiet idle check
	heard   time.Time // when the last whole frame arrived, a discarded late reply included

	buf         []byte      // bytes read that do not make a whole frame yet
	outstanding []abandoned // timed-out requests not yet accounted for, oldest first
	discard     []discardID // timed-out requests whose replies are thrown away, oldest first
}

// abandoned is one timed-out request still in outstanding.
type abandoned struct {
	txid    uint16
	expires time.Time // its deadline plus its timeout: then it is taken as gone
}

// discardID is one timed-out request whose reply is thrown away.
type discardID struct {
	txid uint16
	at   time.Time
}

// discardMax and discardFor bound discard: an id older than discardFor, or
// beyond the newest discardMax, is forgotten (a reply that late for it is
// then a transaction-id mismatch, which ends the connection).
const (
	discardMax = 64
	discardFor = 2 * time.Minute
)

// errNotSent: a write waited for a timed-out request to be accounted for
// and its context ended first. Nothing went on the wire.
var errNotSent = errors.New("modbus: write not sent: an earlier request on the connection is still unanswered")

// errNotStarted: the request's context had ended when it came to be sent,
// so nothing was sent. It wraps the context's error.
var errNotStarted = errors.New("modbus: request not started")

// hold is awaitOutstanding under the connection's lock: the link's turn
// holder waiting for the line to clear (link.turn).
func (c *tcpConn) hold(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.awaitOutstanding(ctx)
}

// timeoutError is a request that got no reply by its deadline. The request
// went out; its reply, if it ever comes, is discarded. Blind: another
// timed-out request was still outstanding when this one was sent, so the
// gateway may have been busy with that one: the blame is unknown.
type timeoutError struct {
	where string // "header" or "body": how far the reply got
	err   error
	Blind bool
}

func (e *timeoutError) Error() string { return fmt.Sprintf("modbus: read %s: %v", e.where, e.err) }
func (e *timeoutError) Unwrap() error { return e.err }
func (e *timeoutError) Timeout() bool { return true }

// isWriteFC reports the function codes that change the device.
func isWriteFC(fc byte) bool {
	switch fc {
	case FCWriteSingleCoil, FCWriteSingleRegister, FCWriteMultipleCoils, FCWriteMultipleRegisters:
		return true
	}
	return false
}

// newTCPConn wraps an established stream. timeout bounds each Request when
// the context carries no earlier deadline; 0 means no per-request timeout.
// Deadlines only apply when rw is a net.Conn — an in-memory test rig has no
// deadline to set, which is fine because it never blocks.
func newTCPConn(rw io.ReadWriter, timeout time.Duration) *tcpConn {
	now := time.Now()
	c := &tcpConn{rw: rw, timeout: timeout, last: now, born: now, seen: now}
	if nc, ok := rw.(net.Conn); ok {
		c.nc = nc
	}
	return c
}

// dialTCP opens a Modbus TCP connection. Split out so the driver's
// WithDialer option can substitute it wholesale in tests.
func dialTCP(ctx context.Context, addr string, timeout time.Duration) (*tcpConn, error) {
	d := net.Dialer{Timeout: timeout}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	return newTCPConn(nc, timeout), nil
}

// Close tears the socket down (no-op under a test rig without one).
func (c *tcpConn) Close() error {
	if c.nc != nil {
		return c.nc.Close()
	}
	return nil
}

// appendFrame renders one Modbus TCP ADU: MBAP header + function code + PDU
// data. Pure so the golden framing tests exercise exactly the bytes that hit
// the wire.
func appendFrame(dst []byte, txid uint16, unit uint8, fc byte, pdu []byte) []byte {
	var h [mbapLen + 1]byte
	binary.BigEndian.PutUint16(h[0:2], txid)
	binary.BigEndian.PutUint16(h[2:4], 0) // protocol id: always 0 for Modbus
	binary.BigEndian.PutUint16(h[4:6], uint16(2+len(pdu)))
	h[6] = unit
	h[7] = fc
	return append(append(dst, h[:]...), pdu...)
}

// Request performs one transaction: frame the PDU, send, read and validate
// the matching response. It returns the response data (PDU minus function
// code). Errors:
//
//   - ExceptionError: the device refused the request (per-block failure).
//   - anything else: a transport failure (short read, transaction-id
//     mismatch, timeout) — the connection can no longer be trusted and the
//     caller must reconnect, because a stray or truncated frame desyncs the
//     stream permanently on a protocol with no resync marker.
//
// A fenced request (fence.Context: a write on a redundant pair) runs to
// its send deadline, and a transport failure resets the socket
// (fence.Reset, SO_LINGER 0) instead of leaving it to a FIN: what the
// kernel still holds of the request is discarded, never delivered after
// the lease (design §3.4).
func (c *tcpConn) Request(ctx context.Context, unit uint8, fc byte, pdu []byte) ([]byte, error) {
	return c.request(ctx, unit, fc, pdu, c.timeout)
}

// request is Request with this request's own timeout (0: none), so
// sources sharing a connection each keep theirs (#1531).
//
// A write first waits until no timed-out request is outstanding (see
// tcpConn), reading the socket meanwhile so a late reply clears it; if ctx
// ends first it returns errNotSent, with nothing sent and the socket left
// as it was. A fenced write's deadline timer is armed only after that
// wait, at the send.
func (c *tcpConn) request(ctx context.Context, unit uint8, fc byte, pdu []byte, timeout time.Duration) (data []byte, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", errNotStarted, err) // nothing was sent
	}
	if len(pdu) > maxPDU-1 {
		return nil, fmt.Errorf("modbus: request PDU too large (%d bytes)", len(pdu)+1)
	}
	if isWriteFC(fc) {
		if err := c.awaitOutstanding(ctx); err != nil {
			return nil, err
		}
	}
	c.expire(time.Now())
	blind := len(c.outstanding) > 0
	if c.nc != nil && fence.Fenced(ctx) {
		// A timer resets the socket AT the send deadline (rule 3), whether
		// or not this goroutine is awake then; a failure after it resets
		// it too.
		dl, _ := ctx.Deadline()
		stop := fence.Arm(c.nc, dl)
		defer func() {
			fired := stop()
			var exc ExceptionError
			if err != nil && !errors.As(err, &exc) {
				fence.Reset(c.nc)
				// A send that began and failed with its deadline passed (or
				// reset by the timer at it) is one write cut.
				fence.CutSend(ctx, fired)
			}
		}()
	}

	txid := c.nextTxid()
	c.last = time.Now()
	deadline := time.Time{}
	if c.nc != nil {
		if timeout > 0 {
			deadline = time.Now().Add(timeout)
		}
		if d, ok := ctx.Deadline(); ok && (deadline.IsZero() || d.Before(deadline)) {
			deadline = d
		}
		if err := c.nc.SetDeadline(deadline); err != nil {
			return nil, fmt.Errorf("modbus: set deadline: %w", err)
		}
	}

	fence.BeforeSend()
	if _, err := c.rw.Write(appendFrame(nil, txid, unit, fc, pdu)); err != nil {
		return nil, fmt.Errorf("modbus: write: %w", err)
	}

	var f frame
	for {
		var where string
		f, where, err = c.readFrame()
		if err != nil {
			if errors.Is(err, os.ErrDeadlineExceeded) {
				c.abandon(txid, deadline, timeout)
				return nil, &timeoutError{where: where, err: err, Blind: blind}
			}
			return nil, readErr(where, err)
		}
		c.heard = time.Now()
		if f.txid == txid {
			break
		}
		if !c.retire(f.txid) {
			return nil, fmt.Errorf("modbus: transaction id mismatch: got %d want %d", f.txid, txid)
		}
		// A late reply to a timed-out request: discarded, and the link is
		// up. Reading goes on under this request's deadline.
		c.seen = time.Now()
	}
	c.outstanding = c.outstanding[:0] // every earlier request is done (see tcpConn)
	body := f.body
	if f.unit != unit {
		return nil, fmt.Errorf("modbus: response unit id %d (want %d)", f.unit, unit)
	}
	switch rfc := body[0]; {
	case rfc == fc|0x80:
		if len(body) < 2 {
			return nil, fmt.Errorf("modbus: truncated exception response")
		}
		c.seen = time.Now()
		return nil, ExceptionError{Code: body[1]}
	case rfc != fc:
		return nil, fmt.Errorf("modbus: response function 0x%02X (want 0x%02X)", rfc, fc)
	}
	c.seen = time.Now()
	return body[1:], nil
}

// frame is one whole MBAP response off the wire.
type frame struct {
	txid uint16
	unit uint8
	body []byte // function code + data
}

// readFrame returns the next whole frame, reading the socket as needed.
// Bytes of a frame not yet whole stay buffered across calls, so a timeout
// partway through a reply never desyncs the stream. where says how far the
// current frame got ("header" or "body") when the read failed, and is ""
// for a frame that cannot be Modbus (a protocol id or length out of range),
// which is an error of its own: there is no resync.
func (c *tcpConn) readFrame() (frame, string, error) {
	var tmp [2 * (mbapLen + maxPDU)]byte
	for {
		if f, ok, err := c.takeFrame(); ok || err != nil {
			return f, "", err
		}
		n, err := c.rw.Read(tmp[:])
		c.buf = append(c.buf, tmp[:n]...)
		if err != nil {
			if f, ok, ferr := c.takeFrame(); ok || ferr != nil {
				return f, "", ferr
			}
			where := "header"
			if len(c.buf) >= mbapLen {
				where = "body"
			}
			return frame{}, where, err
		}
	}
}

// takeFrame cuts one whole frame off buf, if buf holds one.
func (c *tcpConn) takeFrame() (frame, bool, error) {
	if len(c.buf) < mbapLen {
		return frame{}, false, nil
	}
	if proto := binary.BigEndian.Uint16(c.buf[2:4]); proto != 0 {
		return frame{}, false, fmt.Errorf("modbus: response protocol id %d (want 0)", proto)
	}
	length := int(binary.BigEndian.Uint16(c.buf[4:6]))
	if length < 2 || length > maxPDU+1 {
		return frame{}, false, fmt.Errorf("modbus: response length %d out of range", length)
	}
	end := 6 + length // the unit id byte counts in length
	if len(c.buf) < end {
		return frame{}, false, nil
	}
	f := frame{
		txid: binary.BigEndian.Uint16(c.buf[0:2]),
		unit: c.buf[6],
		body: append([]byte(nil), c.buf[mbapLen:end]...),
	}
	c.buf = append(c.buf[:0], c.buf[end:]...)
	return f, true, nil
}

// nextTxid is the next transaction id, skipping any still in discard so a
// late reply to it can never pass for this request's.
func (c *tcpConn) nextTxid() uint16 {
	for {
		c.txid++
		if !c.discarding(c.txid) {
			return c.txid
		}
	}
}

func (c *tcpConn) discarding(txid uint16) bool {
	for _, d := range c.discard {
		if d.txid == txid {
			return true
		}
	}
	return false
}

// abandon records a request that timed out (see tcpConn).
func (c *tcpConn) abandon(txid uint16, deadline time.Time, timeout time.Duration) {
	now := time.Now()
	if deadline.IsZero() {
		deadline = now
	}
	if timeout <= 0 {
		// No timeout of its own (only the context's deadline): the time it
		// was given stands in, measured from when it went out.
		timeout = deadline.Sub(c.last)
	}
	c.outstanding = append(c.outstanding, abandoned{txid: txid, expires: deadline.Add(timeout)})
	c.discard = append(c.discard, discardID{txid: txid, at: now})
	if len(c.discard) > discardMax {
		c.discard = append(c.discard[:0], c.discard[len(c.discard)-discardMax:]...)
	}
}

// retire accounts for a reply to a timed-out request: false when txid is
// not one, i.e. the reply answers nothing this connection asked. It leaves
// discard, and it and every request before it leave outstanding.
func (c *tcpConn) retire(txid uint16) bool {
	c.expire(time.Now())
	i := slices.IndexFunc(c.discard, func(d discardID) bool { return d.txid == txid })
	if i < 0 {
		return false
	}
	c.discard = slices.Delete(c.discard, i, i+1)
	if j := slices.IndexFunc(c.outstanding, func(a abandoned) bool { return a.txid == txid }); j >= 0 {
		c.outstanding = append(c.outstanding[:0], c.outstanding[j+1:]...)
	}
	return true
}

// expire forgets outstanding requests past their expiry (taken as gone)
// and discard ids older than discardFor.
func (c *tcpConn) expire(now time.Time) {
	c.outstanding = slices.DeleteFunc(c.outstanding, func(a abandoned) bool { return !now.Before(a.expires) })
	c.discard = slices.DeleteFunc(c.discard, func(d discardID) bool { return now.Sub(d.at) >= discardFor })
}

// awaitOutstanding holds a write until no timed-out request is outstanding,
// reading the socket meanwhile: a late reply, or a request expiring, clears
// it. It returns errNotSent if ctx ends (cancelled, or its deadline passed)
// before the write may go, even when the hold ends in the same moment:
// nothing sent, the socket as it was. A cancel wakes the read at once. It
// returns a transport error if the socket fails while it waits.
func (c *tcpConn) awaitOutstanding(ctx context.Context) error {
	ended := func() bool { return ctx.Err() != nil || ctxDeadlinePassed(ctx) }
	waited := false
	for {
		c.expire(time.Now())
		if len(c.outstanding) == 0 {
			if waited && ended() {
				return errNotSent // released too late: the write's time is over
			}
			return nil
		}
		if ended() || c.nc == nil {
			return errNotSent // a rig without a socket has nothing to wait on
		}
		if !waited {
			waited = true
			// A cancel (a drain, a stop) has no deadline to wake the read:
			// wake it. The hook can no longer touch the socket once this
			// returns, and request sets its own deadline after.
			var hookMu sync.Mutex
			done := false
			stop := context.AfterFunc(ctx, func() {
				hookMu.Lock()
				defer hookMu.Unlock()
				if !done {
					_ = c.nc.SetReadDeadline(time.Now())
				}
			})
			defer func() {
				stop()
				hookMu.Lock()
				done = true
				hookMu.Unlock()
			}()
		}
		until := c.outstanding[0].expires
		for _, a := range c.outstanding[1:] {
			if a.expires.Before(until) {
				until = a.expires
			}
		}
		if d, ok := ctx.Deadline(); ok && d.Before(until) {
			until = d
		}
		if err := c.nc.SetReadDeadline(until); err != nil {
			return fmt.Errorf("modbus: set deadline: %w", err)
		}
		if ctx.Err() != nil {
			return errNotSent // cancelled between the hook and the deadline just set
		}
		f, where, err := c.readFrame()
		switch {
		case err == nil:
			c.heard = time.Now()
			if !c.retire(f.txid) {
				return fmt.Errorf("modbus: unsolicited reply (transaction id %d) while a write waited", f.txid)
			}
			c.seen = time.Now()
		case errors.Is(err, os.ErrDeadlineExceeded):
			// The write's time ended (the top of the loop says so), or an
			// outstanding request expired and the loop forgets it.
		default:
			return readErr(where, err)
		}
	}
}

// readErr is a failed frame read as a transport error.
func readErr(where string, err error) error {
	if where == "" {
		return err // a frame that cannot be Modbus, already worded
	}
	return fmt.Errorf("modbus: read %s: %w", where, shortRead(err))
}

// ctxDeadlinePassed reports whether ctx carries a deadline that has passed
// (its Err may lag the deadline by a scheduler tick).
func ctxDeadlinePassed(ctx context.Context) bool {
	d, ok := ctx.Deadline()
	return ok && !time.Now().Before(d)
}

// idlePeek is how long checkIdle waits for the socket to say something.
// Any pending EOF or socket error comes back from the read syscall at
// once; the wait only bounds the quiet case, so it can be tiny.
const idlePeek = time.Millisecond

// errIdleClosed is checkIdle's report of a clean close by the device (a
// FIN, read as EOF) while no request was outstanding: what a device with
// a server-side idle timeout does. The driver reconnects quietly.
var errIdleClosed = errors.New("modbus: the device closed the idle connection")

// checkIdle asks the socket, between requests, whether the link is still
// there, without sending anything: a short read that times out on a
// healthy, quiet link and fails on one the peer closed (EOF), reset, or
// the kernel gave up on (a TCP keepalive that went unanswered). No request
// is waiting for a reply, so the read cannot take bytes of one. A late
// reply to a timed-out request is discarded (and the link is up); any other
// bytes are unsolicited and would desync the next transaction's framing, so
// they break the connection too. Under a test rig with no socket it reports
// nothing.
func (c *tcpConn) checkIdle() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.nc == nil {
		return nil
	}
	if err := c.nc.SetReadDeadline(time.Now().Add(idlePeek)); err != nil {
		return fmt.Errorf("modbus: idle check: %w", err)
	}
	for {
		f, _, err := c.readFrame()
		switch {
		case err == nil:
			c.heard = time.Now()
			if !c.retire(f.txid) {
				return fmt.Errorf("modbus: unsolicited data from the device while idle")
			}
			c.seen = time.Now() // a late reply, discarded: the link is up
			continue
		case errors.Is(err, os.ErrDeadlineExceeded):
			if len(c.buf) > 0 && len(c.discard) == 0 {
				// Part of a frame nothing was asked for.
				return fmt.Errorf("modbus: unsolicited data from the device while idle")
			}
			c.seen = time.Now()
			return nil // quiet and healthy (or a late reply still arriving)
		case err == io.EOF && len(c.buf) == 0:
			return errIdleClosed
		case err == io.EOF:
			return fmt.Errorf("modbus: idle check: %w", io.ErrUnexpectedEOF)
		}
		return fmt.Errorf("modbus: idle check: %w", err)
	}
}

// outstandingNow reports whether a timed-out request is still
// outstanding (see tcpConn), forgetting the ones past their expiry.
func (c *tcpConn) outstandingNow() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire(time.Now())
	return len(c.outstanding) > 0
}

func (c *tcpConn) clocks() (last, born, seen time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.born, c.seen
}

// heardAt is when the last whole frame arrived (zero: none yet).
func (c *tcpConn) heardAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.heard
}

// heldFor is how long the device is known to have kept the connection:
// from the dial to the last response or quiet idle check.
func (c *tcpConn) heldFor() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen.Sub(c.born)
}

// age is how long ago the connection was made.
func (c *tcpConn) age() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Since(c.born)
}

// quietFor is how long it has been since the last request went out on c.
// The idle check is not traffic, so it does not count.
func (c *tcpConn) quietFor() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Since(c.last)
}

// shortRead normalizes io.EOF mid-frame to io.ErrUnexpectedEOF, so a peer
// that hangs up halfway through a response reads as the short read it is
// rather than a clean end of stream.
func shortRead(err error) error {
	if err == io.EOF {
		return io.ErrUnexpectedEOF
	}
	return err
}

// ── FC helpers ───────────────────────────────────────────────────────────
//
// One function per function code, all over the conn seam. Each builds the
// request PDU, validates the response shape, and returns decoded raw wire
// values ([]uint16 registers, []bool bits) — encode.go turns those into
// engineering values.

// readRegisters is FC 3 (holding) / FC 4 (input): count registers from addr.
func readRegisters(ctx context.Context, c conn, unit uint8, fc byte, addr, count uint16) ([]uint16, error) {
	if count == 0 || count > maxReadRegisters {
		return nil, fmt.Errorf("modbus: read count %d out of range 1..%d", count, maxReadRegisters)
	}
	data, err := c.Request(ctx, unit, fc, u16pair(addr, count))
	if err != nil {
		return nil, err
	}
	if len(data) != 1+2*int(count) || int(data[0]) != 2*int(count) {
		return nil, fmt.Errorf("modbus: FC%d response: got %d bytes for %d registers", fc, len(data), count)
	}
	regs := make([]uint16, count)
	for i := range regs {
		regs[i] = binary.BigEndian.Uint16(data[1+2*i:])
	}
	return regs, nil
}

// readBits is FC 1 (coils) / FC 2 (discrete inputs): count bits from addr.
func readBits(ctx context.Context, c conn, unit uint8, fc byte, addr, count uint16) ([]bool, error) {
	if count == 0 || count > maxReadBits {
		return nil, fmt.Errorf("modbus: read count %d out of range 1..%d", count, maxReadBits)
	}
	data, err := c.Request(ctx, unit, fc, u16pair(addr, count))
	if err != nil {
		return nil, err
	}
	want := (int(count) + 7) / 8
	if len(data) != 1+want || int(data[0]) != want {
		return nil, fmt.Errorf("modbus: FC%d response: got %d bytes for %d bits", fc, len(data), count)
	}
	return unpackBits(data[1:], int(count)), nil
}

// writeSingleCoil is FC 5. The wire value for "on" is the spec's 0xFF00.
func writeSingleCoil(ctx context.Context, c conn, unit uint8, addr uint16, on bool) error {
	var v uint16
	if on {
		v = 0xFF00
	}
	pdu := u16pair(addr, v)
	data, err := c.Request(ctx, unit, FCWriteSingleCoil, pdu)
	if err != nil {
		return err
	}
	return checkEcho(FCWriteSingleCoil, data, pdu)
}

// writeSingleRegister is FC 6.
func writeSingleRegister(ctx context.Context, c conn, unit uint8, addr, value uint16) error {
	pdu := u16pair(addr, value)
	data, err := c.Request(ctx, unit, FCWriteSingleRegister, pdu)
	if err != nil {
		return err
	}
	return checkEcho(FCWriteSingleRegister, data, pdu)
}

// writeMultipleRegisters is FC 16: values to consecutive registers from addr.
func writeMultipleRegisters(ctx context.Context, c conn, unit uint8, addr uint16, values []uint16) error {
	if len(values) == 0 || len(values) > maxWriteRegisters {
		return fmt.Errorf("modbus: write count %d out of range 1..%d", len(values), maxWriteRegisters)
	}
	pdu := u16pair(addr, uint16(len(values)))
	pdu = append(pdu, byte(2*len(values)))
	for _, v := range values {
		pdu = binary.BigEndian.AppendUint16(pdu, v)
	}
	data, err := c.Request(ctx, unit, FCWriteMultipleRegisters, pdu)
	if err != nil {
		return err
	}
	return checkEcho(FCWriteMultipleRegisters, data, u16pair(addr, uint16(len(values))))
}

// writeMultipleCoils is FC 15: values to consecutive coils from addr.
func writeMultipleCoils(ctx context.Context, c conn, unit uint8, addr uint16, values []bool) error {
	if len(values) == 0 || len(values) > maxWriteBits {
		return fmt.Errorf("modbus: write count %d out of range 1..%d", len(values), maxWriteBits)
	}
	packed := packBits(values)
	pdu := u16pair(addr, uint16(len(values)))
	pdu = append(pdu, byte(len(packed)))
	pdu = append(pdu, packed...)
	data, err := c.Request(ctx, unit, FCWriteMultipleCoils, pdu)
	if err != nil {
		return err
	}
	return checkEcho(FCWriteMultipleCoils, data, u16pair(addr, uint16(len(values))))
}

// checkEcho validates a write response: every write FC echoes address and
// count/value. A device that answers something else is mis-speaking the
// protocol and its write cannot be trusted as delivered.
func checkEcho(fc byte, got, want []byte) error {
	if len(got) != len(want) {
		return fmt.Errorf("modbus: FC%d response: %d bytes (want %d)", fc, len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			return fmt.Errorf("modbus: FC%d response echo mismatch", fc)
		}
	}
	return nil
}

// u16pair renders two big-endian uint16s — the (address, count) or
// (address, value) prefix every PDU here starts with.
func u16pair(a, b uint16) []byte {
	return []byte{byte(a >> 8), byte(a), byte(b >> 8), byte(b)}
}

// packBits packs coil values LSB-first per byte, the Modbus bit order:
// values[0] is bit 0 of byte 0.
func packBits(values []bool) []byte {
	out := make([]byte, (len(values)+7)/8)
	for i, v := range values {
		if v {
			out[i/8] |= 1 << (i % 8)
		}
	}
	return out
}

// unpackBits is the inverse: count bits, LSB-first per byte.
func unpackBits(data []byte, count int) []bool {
	out := make([]bool, count)
	for i := range out {
		out[i] = data[i/8]&(1<<(i%8)) != 0
	}
	return out
}
