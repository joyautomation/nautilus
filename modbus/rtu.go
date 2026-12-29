// rtu.go is the other transport: Modbus RTU framing over a serial line
// (Modbus over Serial Line V1.02): address, PDU, CRC-16, one request on the
// line at a time. Everything above it (plan, encode, driver loops, the
// link's turn and verdict) is the same as over TCP.
//
// RTU has no transaction id, so a reply that comes after its request timed
// out looks like the reply to the next one. The line is therefore held after
// a timeout, for every request, reads included, until the late reply arrives
// (discarded) or one more timeout passes; what is left in the input is
// flushed before the next send. A reply counts only if its address, function
// code, length and CRC are the ones the request asks for, so anything else
// on the line (noise, another unit's stale reply) is skipped and the request
// times out if its own reply never comes.
//
// Residual: a device later than twice the timeout can still answer a later
// request of the same shape.
package modbus

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/joyautomation/nautilus/internal/fence"
)

// serialLine is an open serial port as the RTU transport needs it.
//
// Read returns what has arrived, or an error that is os.ErrDeadlineExceeded
// once the read deadline passes; a deadline set while a Read is blocked
// takes effect on that Read (a cancel wakes it that way). Any other error
// means the port is gone. ResetInputBuffer drops what has arrived unread.
type serialLine interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	ResetInputBuffer() error
}

// rtuGap is the silence left on the line before a request (spec 2.5.1.1:
// 3.5 character times, fixed at 1.75ms above 19200 baud).
const rtuGap = 1750 * time.Microsecond

// rtuMaxADU is the largest RTU frame: address, 253 bytes of PDU, CRC.
const rtuMaxADU = 256

// crc16 is the Modbus CRC (polynomial 0xA001 reflected, initial 0xFFFF). It
// goes on the wire low byte first.
func crc16(b []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, c := range b {
		crc ^= uint16(c)
		for range 8 {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xA001
			} else {
				crc >>= 1
			}
		}
	}
	return crc
}

// appendRTUFrame renders one RTU ADU: address, function code, PDU data, CRC.
func appendRTUFrame(dst []byte, unit uint8, fc byte, pdu []byte) []byte {
	start := len(dst)
	dst = append(append(dst, unit, fc), pdu...)
	return binary.LittleEndian.AppendUint16(dst, crc16(dst[start:]))
}

// rtuReply is the reply a request asks for.
type rtuReply struct {
	unit, fc byte
	size     int // the whole frame of a normal reply
}

// exceptionSize is an exception reply: address, function, code, CRC.
const exceptionSize = 5

// replyTo is what a request's reply must look like.
func replyTo(unit uint8, fc byte, pdu []byte) (rtuReply, error) {
	r := rtuReply{unit: unit, fc: fc}
	count := 0
	if len(pdu) >= 4 {
		count = int(binary.BigEndian.Uint16(pdu[2:4]))
	}
	switch fc {
	case FCReadCoils, FCReadDiscreteInputs:
		r.size = 5 + (count+7)/8
	case FCReadHoldingRegisters, FCReadInputRegisters:
		r.size = 5 + 2*count
	case FCWriteSingleCoil, FCWriteSingleRegister, FCWriteMultipleCoils, FCWriteMultipleRegisters:
		r.size = 8 // address, function, the echoed four bytes, CRC
	default:
		return r, fmt.Errorf("modbus: function 0x%02X is not supported on a serial line", fc)
	}
	return r, nil
}

// find looks for the reply anywhere in b and returns its PDU (function code
// and data) as a copy.
func (r rtuReply) find(b []byte) ([]byte, bool) {
	for i := 0; i+exceptionSize <= len(b); i++ {
		if b[i] != r.unit {
			continue
		}
		var n int
		switch b[i+1] {
		case r.fc:
			n = r.size
			if r.fc <= FCReadInputRegisters && int(b[i+2]) != r.size-5 {
				continue // a read's byte count
			}
		case r.fc | 0x80:
			n = exceptionSize
		default:
			continue
		}
		if i+n > len(b) {
			continue
		}
		f := b[i : i+n]
		if crc16(f[:n-2]) != binary.LittleEndian.Uint16(f[n-2:]) {
			continue
		}
		return append([]byte(nil), f[1:n-2]...), true
	}
	return nil, false
}

// lineHold is a serial line held after a request timed out. The link keeps
// it, so it outlasts the port being closed and opened again.
type lineHold struct {
	mu    sync.Mutex
	until time.Time // zero: not held
	late  rtuReply  // the reply that may still come
}

func (h *lineHold) set(late rtuReply, until time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.late, h.until = late, until
}

// held is the reply awaited and until when; ok is false once that passed.
func (h *lineHold) held() (late rtuReply, until time.Time, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.late, h.until, time.Now().Before(h.until)
}

func (h *lineHold) clear() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.until = time.Time{}
}

// rtuConn is a Modbus RTU client on one serial line: requests strictly
// sequential (the mutex), for any number of units on the bus.
type rtuConn struct {
	mu      sync.Mutex
	line    serialLine
	timeout time.Duration
	held    *lineHold
	gap     time.Duration // silence before a request
	buf     []byte        // bytes read and not yet used

	lastByte time.Time // when the line last carried a byte, either way
	last     time.Time // when the last request went out (or the open)
	born     time.Time
	seen     time.Time // a reply, or a quiet idle check
	heard    time.Time // the last whole reply, a discarded late one included
}

func newRTUConn(line serialLine, timeout time.Duration, held *lineHold) *rtuConn {
	now := time.Now()
	return &rtuConn{line: line, timeout: timeout, held: held, gap: rtuGap, last: now, born: now, seen: now}
}

func (c *rtuConn) Close() error { return c.line.Close() }

// Request performs one transaction, like tcpConn.Request.
func (c *rtuConn) Request(ctx context.Context, unit uint8, fc byte, pdu []byte) ([]byte, error) {
	return c.request(ctx, unit, fc, pdu, c.timeout)
}

// outstandingNow and hold are the link turn's: nothing for it to reorder on
// a serial line, where every request waits out the hold itself (request).
func (c *rtuConn) outstandingNow() bool       { return false }
func (c *rtuConn) hold(context.Context) error { return nil }

func (c *rtuConn) request(ctx context.Context, unit uint8, fc byte, pdu []byte, timeout time.Duration) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", errNotStarted, err)
	}
	if len(pdu) > maxPDU-1 {
		return nil, fmt.Errorf("modbus: request PDU too large (%d bytes)", len(pdu)+1)
	}
	want, err := replyTo(unit, fc, pdu)
	if err != nil {
		return nil, err
	}
	waited, err := c.awaitLine(ctx)
	if err != nil {
		if errors.Is(err, errNotSent) && !isWriteFC(fc) {
			cause := ctx.Err()
			if cause == nil {
				cause = context.DeadlineExceeded
			}
			err = fmt.Errorf("%w: %w", errNotStarted, cause)
		}
		return nil, err
	}
	// A write that waited looks at the gate again, as after a wait for the
	// link's turn.
	if waited && isWriteFC(fc) {
		if check, ok := ctx.Value(sendCheckKey{}).(func() bool); ok && !check() {
			return nil, errGateWhileQueued
		}
	}

	if wait := time.Until(c.lastByte.Add(c.gap)); wait > 0 {
		time.Sleep(wait)
	}
	c.buf = c.buf[:0]
	if err := c.line.ResetInputBuffer(); err != nil {
		return nil, fmt.Errorf("modbus: flush the serial input: %w", err)
	}
	var deadline time.Time
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	if d, ok := ctx.Deadline(); ok && (deadline.IsZero() || d.Before(deadline)) {
		deadline = d
	}
	if err := c.line.SetReadDeadline(deadline); err != nil {
		return nil, fmt.Errorf("modbus: set deadline: %w", err)
	}
	// Looked at here, after the gap and the flush: a send's budget is for
	// the send, not for when the port became ready.
	fence.BeforeSend()
	if ctx.Err() != nil || ctxDeadlinePassed(ctx) {
		if isWriteFC(fc) {
			return nil, errNotSent
		}
		cause := ctx.Err()
		if cause == nil {
			cause = context.DeadlineExceeded
		}
		return nil, fmt.Errorf("%w: %w", errNotStarted, cause)
	}
	c.last = time.Now()
	c.lastByte = c.last
	if _, err := c.line.Write(appendRTUFrame(nil, unit, fc, pdu)); err != nil {
		return nil, fmt.Errorf("modbus: write: %w", err)
	}
	for {
		if err := c.read(); err != nil {
			if timeout <= 0 {
				timeout = deadline.Sub(c.last)
			}
			// The request went out, so its reply may still come: held,
			// whether it timed out or the port failed.
			c.held.set(want, time.Now().Add(timeout))
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				return nil, fmt.Errorf("modbus: read reply: %w", shortRead(err))
			}
			return nil, &timeoutError{where: "reply", err: err}
		}
		body, ok := want.find(c.buf)
		if !ok {
			continue
		}
		c.buf = c.buf[:0]
		c.heard = time.Now()
		c.seen = c.heard
		if body[0] != fc {
			return nil, ExceptionError{Code: body[1]}
		}
		return body[1:], nil
	}
}

// read appends what has arrived to buf, keeping the newest two frames'
// worth: a chattering line cannot grow it.
func (c *rtuConn) read() error {
	var tmp [rtuMaxADU]byte
	n, err := c.line.Read(tmp[:])
	if n > 0 {
		c.lastByte = time.Now()
		c.buf = append(c.buf, tmp[:n]...)
		if over := len(c.buf) - 2*rtuMaxADU; over > 0 {
			c.buf = append(c.buf[:0], c.buf[over:]...)
		}
		return nil // an error with data comes back on the next read
	}
	return err
}

// takeLate discards the late reply if buf holds it, which ends the hold.
func (c *rtuConn) takeLate(late rtuReply) bool {
	if _, ok := late.find(c.buf); !ok {
		return false
	}
	c.buf = c.buf[:0]
	c.held.clear()
	c.heard = time.Now()
	c.seen = c.heard
	return true
}

// awaitLine holds a request while the line is held. waited says it was. It
// returns errNotSent if ctx ends (or the press's wait for the line runs out,
// see withQueueBy) before the request may go.
func (c *rtuConn) awaitLine(ctx context.Context) (waited bool, err error) {
	if _, _, ok := c.held.held(); !ok {
		return false, nil
	}
	if by, ok := ctx.Value(queueByKey{}).(time.Time); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, by)
		defer cancel()
	}
	// A cancel has no deadline to wake the read: wake it. The hook no longer
	// touches the line once this returns.
	var hookMu sync.Mutex
	done := false
	stop := context.AfterFunc(ctx, func() {
		hookMu.Lock()
		defer hookMu.Unlock()
		if !done {
			_ = c.line.SetReadDeadline(time.Now())
		}
	})
	defer func() {
		stop()
		hookMu.Lock()
		done = true
		hookMu.Unlock()
	}()
	for {
		late, until, held := c.held.held()
		if ctx.Err() != nil || ctxDeadlinePassed(ctx) {
			return true, errNotSent
		}
		if !held {
			return true, nil
		}
		if d, ok := ctx.Deadline(); ok && d.Before(until) {
			until = d
		}
		if err := c.line.SetReadDeadline(until); err != nil {
			return true, fmt.Errorf("modbus: set deadline: %w", err)
		}
		if ctx.Err() != nil {
			return true, errNotSent // cancelled between the hook and the deadline just set
		}
		if err := c.read(); err != nil {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				return true, fmt.Errorf("modbus: read while the line is held: %w", shortRead(err))
			}
			continue
		}
		c.takeLate(late)
	}
}

// checkIdle looks, between requests, whether the port is still there. A
// serial line says nothing about the devices on it: bytes nobody asked for
// are noise (or the late reply) and are dropped; only a read error fails.
func (c *rtuConn) checkIdle() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.line.SetReadDeadline(time.Now().Add(idlePeek)); err != nil {
		return fmt.Errorf("modbus: idle check: %w", err)
	}
	// Bounded: a line that never falls quiet must not keep the turn.
	for end := time.Now().Add(idlePeek); ; {
		if err := c.read(); err != nil {
			if !errors.Is(err, os.ErrDeadlineExceeded) {
				return fmt.Errorf("modbus: idle check: %w", shortRead(err))
			}
			break
		}
		if late, _, ok := c.held.held(); ok {
			c.takeLate(late)
		}
		if time.Now().After(end) {
			break
		}
	}
	c.seen = time.Now()
	return nil
}

func (c *rtuConn) clocks() (last, born, seen time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last, c.born, c.seen
}

func (c *rtuConn) heardAt() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.heard
}

func (c *rtuConn) heldFor() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen.Sub(c.born)
}
