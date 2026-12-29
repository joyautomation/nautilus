// serial.go is a serial source's line: its settings, the name it is known
// by, and the port the RTU transport (rtu.go) talks through.
package modbus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.bug.st/serial"
)

// Parity names of Source.Parity. Even is the spec's default.
const (
	ParityEven = "even"
	ParityOdd  = "odd"
	ParityNone = "none"
)

const defaultBaud = 19200

// lineSettings are a serial source's settings with the defaults applied.
// Sources on one port must agree on them.
type lineSettings struct {
	path     string
	baud     int
	parity   string
	stopBits int
	gap      time.Duration
}

func (s Source) line() lineSettings {
	l := lineSettings{path: serialName(s.Serial), baud: s.Baud, parity: s.Parity, stopBits: s.StopBits, gap: s.FrameGap}
	if l.baud == 0 {
		l.baud = defaultBaud
	}
	if l.parity == "" {
		l.parity = ParityEven
	}
	if l.stopBits == 0 {
		// An RTU character is 11 bits: without a parity bit, a second stop
		// bit takes its place (spec 2.5.1).
		l.stopBits = 1
		if l.parity == ParityNone {
			l.stopBits = 2
		}
	}
	if l.gap == 0 {
		l.gap = frameGap(l.baud)
	}
	return l
}

// frameGap is 3.5 character times of 11 bits, fixed at 1.75ms above 19200
// baud (spec 2.5.1.1).
func frameGap(baud int) time.Duration {
	if baud > 19200 {
		return rtuGap
	}
	return time.Duration(int64(time.Second) * 77 / 2 / int64(baud))
}

func (l lineSettings) String() string {
	return fmt.Sprintf("%d baud, parity %s, %d stop bits, frame gap %s", l.baud, l.parity, l.stopBits, l.gap)
}

// hostOS is runtime.GOOS; a test sets it.
var hostOS = runtime.GOOS

// serialName is a serial port's path as it is known and opened: cleaned, and
// on Windows upper-cased, where COM3 and com3 are one port.
func serialName(path string) string {
	path = filepath.Clean(path)
	if hostOS == "windows" {
		return strings.ToUpper(path)
	}
	return path
}

// LinkName is what the source connects to: the serial port's name
// (serialName), else host:port with the host lower-cased. Sources of
// one driver with one LinkName share one connection. Two names for one port
// (a /dev/serial/by-id link and the ttyUSB0 behind it) are not seen as one.
func (s Source) LinkName() string {
	if s.Serial != "" {
		return serialName(s.Serial)
	}
	return strings.ToLower(s.Addr())
}

// serialPort is what portLine needs of an open port (serial.Port).
type serialPort interface {
	io.ReadWriteCloser
	SetReadTimeout(time.Duration) error
	ResetInputBuffer() error
}

// openSerial opens the port a serial source names.
func openSerial(_ context.Context, l lineSettings) (serialLine, error) {
	mode := &serial.Mode{BaudRate: l.baud, DataBits: 8, Parity: serial.EvenParity, StopBits: serial.OneStopBit}
	switch l.parity {
	case ParityOdd:
		mode.Parity = serial.OddParity
	case ParityNone:
		mode.Parity = serial.NoParity
	}
	if l.stopBits == 2 {
		mode.StopBits = serial.TwoStopBits
	}
	p, err := serial.Open(l.path, mode)
	if err != nil {
		return nil, fmt.Errorf("modbus: open serial port %s: %w", l.path, err)
	}
	return &portLine{port: p}, nil
}

// Port is an open serial line: what OpenPort returns.
type Port interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
}

// OpenPort opens the serial port a source names, with the manifest's defaults
// for the line settings left zero, for the device's end of the bus (`naut
// modbus serve --serial`). gap is the silence the line wants between frames.
func OpenPort(ctx context.Context, s Source) (port Port, gap time.Duration, err error) {
	if errs := s.serialErrors(); len(errs) > 0 {
		return nil, 0, errors.Join(errs...)
	}
	l := s.line()
	ln, err := openSerial(ctx, l)
	if err != nil {
		return nil, 0, err
	}
	return ln, l.gap, nil
}

// portPoll is the longest one library read blocks, so a read deadline moved
// while a Read is blocked (a cancel) is seen.
const portPoll = 10 * time.Millisecond

// portLine is a serialPort with the deadline rule of serialLine. The library
// reads with a timeout fixed when the read starts, and reports it as
// (0, nil): Read asks in short slices until data, an error or the deadline.
type portLine struct {
	port serialPort

	mu       sync.Mutex
	deadline time.Time // zero: none
}

func (p *portLine) SetReadDeadline(t time.Time) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deadline = t
	return nil
}

func (p *portLine) Read(b []byte) (int, error) {
	for {
		p.mu.Lock()
		deadline := p.deadline
		p.mu.Unlock()
		wait := portPoll
		if !deadline.IsZero() {
			left := time.Until(deadline)
			if left <= 0 {
				return 0, os.ErrDeadlineExceeded
			}
			// The library counts in whole milliseconds, and on Windows a
			// timeout of 0 is not a poll: the read may block for good.
			wait = max(min(wait, left), time.Millisecond)
		}
		// Only the reading goroutine touches the library's timeout.
		if err := p.port.SetReadTimeout(wait); err != nil {
			return 0, err
		}
		if n, err := p.port.Read(b); n > 0 || err != nil {
			return n, err
		}
	}
}

func (p *portLine) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		n, err := p.port.Write(b[done:])
		done += n
		if err != nil {
			return done, err
		}
		if n == 0 {
			return done, errors.Join(io.ErrShortWrite, errors.New("modbus: the serial port took no bytes"))
		}
	}
	return done, nil
}

func (p *portLine) ResetInputBuffer() error { return p.port.ResetInputBuffer() }
func (p *portLine) Close() error            { return p.port.Close() }
