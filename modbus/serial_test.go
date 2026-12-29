package modbus

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// slicePort is a library port: a Read that times out says (0, nil).
type slicePort struct {
	io.ReadWriteCloser
	reads   int
	data    []byte
	after   int // reads that time out before data
	wrote   []byte
	perCall int // bytes a Write takes
	waits   []time.Duration
}

func (p *slicePort) SetReadTimeout(d time.Duration) error {
	p.waits = append(p.waits, d)
	return nil
}
func (p *slicePort) ResetInputBuffer() error { return nil }
func (p *slicePort) Read(b []byte) (int, error) {
	p.reads++
	if p.reads <= p.after || len(p.data) == 0 {
		return 0, nil
	}
	n := copy(b, p.data)
	p.data = p.data[n:]
	return n, nil
}
func (p *slicePort) Write(b []byte) (int, error) {
	n := min(len(b), p.perCall)
	p.wrote = append(p.wrote, b[:n]...)
	return n, nil
}

// The RTU transport loops on a read that says (0, nil): the port never
// hands one up, and a write it takes in pieces goes out whole.
func TestPortLine(t *testing.T) {
	p := &slicePort{after: 3, data: []byte{1, 2}, perCall: 3}
	l := &portLine{port: p}
	n, err := l.Read(make([]byte, 8))
	if n != 2 || err != nil {
		t.Errorf("read %d, %v after timeouts, want the 2 bytes", n, err)
	}
	_ = l.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	if n, err := l.Read(make([]byte, 8)); n != 0 || !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("quiet line: %d, %v, want os.ErrDeadlineExceeded", n, err)
	}
	if _, err := l.Write([]byte("0123456789")); err != nil || string(p.wrote) != "0123456789" {
		t.Errorf("wrote %q, %v", p.wrote, err)
	}
	p.perCall = 0
	if _, err := l.Write([]byte("x")); !errors.Is(err, io.ErrShortWrite) {
		t.Errorf("a port taking nothing: %v", err)
	}
}

// The library truncates to milliseconds, and 0 on Windows is not a poll:
// a deadline less than 1ms away still asks for 1ms.
func TestPortLineShortWaitIsNotZero(t *testing.T) {
	p := &slicePort{}
	l := &portLine{port: p}
	// The deadline can pass before the first read on a loaded machine.
	for i := 0; i < 100 && len(p.waits) == 0; i++ {
		_ = l.SetReadDeadline(time.Now().Add(900 * time.Microsecond))
		_, _ = l.Read(make([]byte, 8))
	}
	if len(p.waits) == 0 {
		t.Fatal("never read")
	}
	for _, w := range p.waits {
		if w < time.Millisecond {
			t.Fatalf("asked the library for %v", w)
		}
	}
}

func TestSerialName(t *testing.T) {
	for _, c := range []struct{ path, goos, want string }{
		{"com3", "windows", "COM3"},
		{"COM3", "windows", "COM3"},
		{"/dev/./ttyUSB0", "linux", "/dev/ttyUSB0"},
	} {
		if got := serialName(c.path, c.goos); got != c.want {
			t.Errorf("%s on %s: %q, want %q", c.path, c.goos, got, c.want)
		}
	}
}

func TestSerialLineDefaults(t *testing.T) {
	for _, c := range []struct {
		in   Source
		want lineSettings
	}{
		{Source{Serial: "/dev/x"}, lineSettings{"/dev/x", 19200, ParityEven, 1, 2005208 * time.Nanosecond}},
		{Source{Serial: "/dev/./x", Baud: 9600, Parity: ParityNone}, lineSettings{"/dev/x", 9600, ParityNone, 2, 4010416 * time.Nanosecond}},
		{Source{Serial: "/dev/x", Baud: 115200, Parity: ParityOdd, StopBits: 2}, lineSettings{"/dev/x", 115200, ParityOdd, 2, 1750 * time.Microsecond}},
		{Source{Serial: "/dev/x", FrameGap: 10 * time.Millisecond}, lineSettings{"/dev/x", 19200, ParityEven, 1, 10 * time.Millisecond}},
	} {
		if got := c.in.line(); got != c.want {
			t.Errorf("%+v: got %+v, want %+v", c.in, got, c.want)
		}
	}
}

func TestSerialManifestRefused(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"{id: A, serial: /dev/x, unitid: 1, host: h}", "instead of host: and port:"},
		{"{id: A, serial: /dev/x, unitid: 1, port: 502}", "instead of host: and port:"},
		{"{id: A, serial: /dev/x}", "unitid 0 on a serial line: set unitid:"},
		{"{id: A, serial: /dev/x, unitid: 248}", "unitid 248 on a serial line"},
		{"{id: A, serial: /dev/x, unitid: 1, baud: -1}", "negative baud"},
		{"{id: A, serial: /dev/x, unitid: 1, parity: mark}", `parity "mark"`},
		{"{id: A, serial: /dev/x, unitid: 1, stopbits: 3}", "stopbits 3"},
		{"{id: A, serial: /dev/x, unitid: 1, framegap: -1ms}", "negative duration"},
		{"{id: A, host: h, baud: 9600}", "are a serial line's"},
		{"{id: A}", "missing host (or serial:"},
		{"{id: A, serial: /dev/x, unitid: 1}\n  - {id: B, serial: /dev/x, unitid: 2, baud: 9600}", "sources A and B share serial port /dev/x and disagree"},
	} {
		m, err := ParseManifest([]byte("sources:\n  - " + c.src + "\ntags: []\n"))
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", c.src, err, c.want)
		}
	}
	// The same settings written and left to default agree.
	m, err := ParseManifest([]byte("sources:\n  - {id: A, serial: /dev/x, unitid: 1}\n  - {id: B, serial: /dev/x, unitid: 2, baud: 19200, parity: even, stopbits: 1}\ntags: []\n"))
	if err != nil || m.Validate() != nil {
		t.Errorf("two units on one port: %v, %v", err, m.Validate())
	}
}

// A serial source round-trips, and a TCP one renders no serial key.
func TestSerialManifestRender(t *testing.T) {
	in := Source{ID: "A", Serial: "/dev/x", Baud: 9600, Parity: ParityNone, StopBits: 2, FrameGap: 5 * time.Millisecond, UnitID: 3}
	out, err := yaml.Marshal(Manifest{Sources: []Source{in}})
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseManifest(out)
	if err != nil || len(m.Sources) != 1 || m.Sources[0] != in {
		t.Errorf("round trip: %v, %+v from\n%s", err, m.Sources, out)
	}
	out, err = yaml.Marshal(Source{ID: "A", Host: "h"})
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"serial", "baud", "parity", "stopbits", "framegap"} {
		if strings.Contains(string(out), key) {
			t.Errorf("a TCP source renders %s:\n%s", key, out)
		}
	}
}

// A serial link leaves its own frame gap before a request.
func TestSerialLinkTakesTheFrameGap(t *testing.T) {
	d := &Driver{openLine: func(context.Context, string) (serialLine, error) {
		return &portLine{port: &slicePort{}}, nil
	}}
	line := Source{Serial: "/dev/x", Baud: 9600}.line()
	c, err := d.dialTransport(context.Background(), "/dev/x", time.Second, &lineHold{}, &line)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.(*rtuConn).gap; got != line.gap {
		t.Errorf("gap %v, want %v", got, line.gap)
	}
}
