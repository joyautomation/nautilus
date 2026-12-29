// line.go serves the same units on a serial line, as Modbus RTU devices on
// one bus (Modbus over Serial Line V1.02). What differs from TCP is what a
// device on a shared bus does: a unit that is not here says nothing (another
// device may be it), a frame with a bad CRC is ignored, and a write to unit 0
// is taken by every unit with no reply.
//
// Frames are found by their length, which the function code gives, and their
// CRC: USB serial adapters deliver a frame in pieces with pauses far longer
// than the spec's 3.5 character times, so silence only ends what cannot be
// framed otherwise. A 2-wire adapter with local echo hands the slave its own
// replies, and a write's reply is the request again: turn local echo off.
package slave

import (
	"errors"
	"io"
	"os"
	"time"

	"github.com/joyautomation/nautilus/modbus/internal/crc"
)

// Line is an open serial port. Read returns an error that is
// os.ErrDeadlineExceeded once the read deadline passes; the zero time is no
// deadline. Any other error means the port is gone.
type Line interface {
	io.ReadWriter
	SetReadDeadline(time.Time) error
}

const (
	// rtuMax is the largest RTU frame: address, 253 bytes of PDU, CRC.
	rtuMax = 256
	// defaultLineSilence ends a frame that its length did not: long enough
	// for an adapter's buffering, short beside a master's timeout.
	defaultLineSilence = 50 * time.Millisecond
)

// SetLineSilence sets how long a serial line must be quiet for ServeLine to
// give up on the bytes it cannot frame.
func (s *Server) SetLineSilence(d time.Duration) {
	s.mu.Lock()
	s.lineSilence = d
	s.mu.Unlock()
}

// ServeLine answers requests on line until reading or writing it fails, and
// returns that error: closing the line is how it is stopped. gap is the
// silence the line wants between frames, left before each reply.
func (s *Server) ServeLine(line Line, gap time.Duration) error {
	s.mu.Lock()
	silence := s.lineSilence
	s.mu.Unlock()
	if silence == 0 {
		silence = max(defaultLineSilence, 4*gap)
	}
	var buf []byte
	tmp := make([]byte, rtuMax)
	for {
		var deadline time.Time
		if len(buf) > 0 {
			deadline = time.Now().Add(silence)
		}
		if err := line.SetReadDeadline(deadline); err != nil {
			return err
		}
		n, err := line.Read(tmp)
		buf = append(buf, tmp[:n]...)
		quiet := errors.Is(err, os.ErrDeadlineExceeded)
		if err != nil && !quiet {
			return err
		}
		for {
			frame, rest, ok := nextRequest(buf, quiet)
			if !ok {
				break
			}
			buf = rest
			if err := s.answerLine(line, frame, gap); err != nil {
				return err
			}
		}
		if quiet {
			buf = buf[:0]
		} else if over := len(buf) - 2*rtuMax; over > 0 {
			buf = append(buf[:0], buf[over:]...)
		}
	}
}

// requestLen is the length of the request frame b starts with: 0 while b is
// too short to say, -1 for a function code that does not give one.
func requestLen(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	switch b[1] {
	case 0x01, 0x02, 0x03, 0x04, 0x05, 0x06:
		return 8
	case 0x0F, 0x10:
		if len(b) < 7 {
			return 0
		}
		if n := 9 + int(b[6]); n <= rtuMax {
			return n
		}
	}
	return -1
}

// nextRequest takes the first whole request out of buf, skipping what is in
// front of it (another device's reply, noise). While the line is not quiet it
// waits at the first place a request may still be arriving. Once it is, what
// is left is all there is, and a frame of a function code this does not know
// is taken if the whole of it checks.
func nextRequest(buf []byte, quiet bool) (frame, rest []byte, ok bool) {
	for i := range buf {
		n := requestLen(buf[i:])
		switch {
		case n > 0 && i+n <= len(buf):
			if crc.Valid(buf[i : i+n]) {
				return buf[i : i+n], buf[i+n:], true
			}
		case n >= 0 && !quiet:
			return nil, buf, false
		}
	}
	if quiet && len(buf) >= 4 && len(buf) <= rtuMax && requestLen(buf) < 0 && crc.Valid(buf) {
		return buf, nil, true
	}
	return nil, buf, false
}

// answerLine executes one frame whose CRC checked and writes the reply, if
// there is one.
func (s *Server) answerLine(line Line, f []byte, gap time.Duration) error {
	unit, fc, data := f[0], f[1], f[2:len(f)-2]
	s.mu.Lock()
	latency := s.latency
	u := s.units[unit]
	var all []*Unit
	if unit == 0 {
		for _, each := range s.units {
			all = append(all, each)
		}
	}
	s.mu.Unlock()
	if unit == 0 { // broadcast: writes only, and nobody answers
		switch fc {
		case 0x05, 0x06, 0x0F, 0x10:
			for _, each := range all {
				each.Handle(fc, data)
			}
		}
		return nil
	}
	if u == nil {
		return nil // no such device on this bus
	}
	ul, silent := u.wire()
	time.Sleep(latency + ul)
	if silent {
		return nil
	}
	reply := []byte{unit, fc}
	if out, exc := u.Handle(fc, data); exc != 0 {
		reply = []byte{unit, fc | 0x80, exc}
	} else {
		reply = append(reply, out...)
	}
	time.Sleep(gap)
	_, err := line.Write(crc.Append(reply, 0))
	return err
}
