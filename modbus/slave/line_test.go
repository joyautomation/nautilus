package slave

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/modbus/internal/crc"
)

// master is the test's end of a line a server serves; net.Pipe keeps the
// read deadlines a serial port has.
type master struct {
	t *testing.T
	c net.Conn
}

func serveLine(t *testing.T, s *Server) master {
	t.Helper()
	ours, theirs := net.Pipe()
	s.SetLineSilence(100 * time.Millisecond)
	done := make(chan error, 1)
	go func() { done <- s.ServeLine(theirs, 0) }()
	t.Cleanup(func() {
		ours.Close()
		select {
		case err := <-done:
			if err == nil {
				t.Error("ServeLine returned nil for a closed line")
			}
		case <-time.After(5 * time.Second):
			t.Error("ServeLine did not return when the line closed")
		}
	})
	return master{t, ours}
}

func request(b ...byte) []byte { return crc.Append(b, 0) }

func (m master) send(b []byte) {
	m.t.Helper()
	_ = m.c.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := m.c.Write(b); err != nil {
		m.t.Fatal(err)
	}
}

// expect reads the reply and compares it, CRC included.
func (m master) expect(want ...byte) {
	m.t.Helper()
	want = request(want...)
	_ = m.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, len(want))
	if _, err := io.ReadFull(m.c, got); err != nil || !bytes.Equal(got, want) {
		m.t.Fatalf("reply = % X, %v; want % X", got, err, want)
	}
}

// silence checks nothing comes back, for longer than the line's silence.
func (m master) silence() {
	m.t.Helper()
	_ = m.c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	var b [rtuMax]byte
	if n, err := m.c.Read(b[:]); !errors.Is(err, os.ErrDeadlineExceeded) {
		m.t.Fatalf("got % X, %v; want silence", b[:n], err)
	}
}

func twoUnits() (*Server, *Unit, *Unit) {
	s := NewServer("", nil)
	a, b := s.Unit(1), s.Unit(2)
	a.SetHolding(0, 0xFB2E)
	a.SetHolding(1, 0xD431)
	return s, a, b
}

var readTwo = request(1, 0x03, 0, 0, 0, 2)

// The CRC is a fixed vector from the spec's low-byte-first order, so our two
// ends cannot agree on a wrong one.
func TestLineAnswersWithTheWireCRC(t *testing.T) {
	s, _, _ := twoUnits()
	m := serveLine(t, s)
	m.send([]byte{0x01, 0x03, 0x00, 0x00, 0x00, 0x02, 0xC4, 0x0B})
	_ = m.c.SetReadDeadline(time.Now().Add(5 * time.Second))
	got := make([]byte, 9)
	want := []byte{0x01, 0x03, 0x04, 0xFB, 0x2E, 0xD4, 0x31, 0x35, 0xCA}
	if _, err := io.ReadFull(m.c, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("reply = % X, %v; want % X", got, err, want)
	}
}

func TestLineWritesAndExceptions(t *testing.T) {
	s, a, _ := twoUnits()
	m := serveLine(t, s)
	m.send(request(1, 0x06, 0, 5, 0x12, 0x34))
	m.expect(1, 0x06, 0, 5, 0x12, 0x34)
	m.send(request(1, 0x10, 0, 7, 0, 2, 4, 0, 9, 0, 10))
	m.expect(1, 0x10, 0, 7, 0, 2)
	m.send(request(1, 0x0F, 0, 3, 0, 3, 1, 0b101))
	m.expect(1, 0x0F, 0, 3, 0, 3)
	if a.Holding(5) != 0x1234 || a.Holding(8) != 10 || !a.Coil(3) || a.Coil(4) || !a.Coil(5) {
		t.Errorf("store = %04X %d %v %v %v", a.Holding(5), a.Holding(8), a.Coil(3), a.Coil(4), a.Coil(5))
	}
	a.InjectException(0x03, 0x06)
	m.send(readTwo)
	m.expect(1, 0x83, 0x06)
	// A function code with no length of its own is framed by the silence.
	m.send(request(1, 0x2B, 0x0E, 0x01, 0x00))
	m.expect(1, 0xAB, 0x01)
}

func TestLineSaysNothingForAUnitNotHere(t *testing.T) {
	s, _, _ := twoUnits()
	m := serveLine(t, s)
	m.send(request(9, 0x03, 0, 0, 0, 2))
	m.silence()
	m.send(readTwo)
	m.expect(1, 0x03, 4, 0xFB, 0x2E, 0xD4, 0x31)
}

func TestLineIgnoresABadCRC(t *testing.T) {
	s, a, _ := twoUnits()
	m := serveLine(t, s)
	bad := request(1, 0x06, 0, 0, 0, 1)
	bad[len(bad)-1] ^= 1
	m.send(bad)
	m.silence()
	if a.Holding(0) != 0xFB2E {
		t.Errorf("a write with a bad CRC landed: %04X", a.Holding(0))
	}
	m.send(readTwo)
	m.expect(1, 0x03, 4, 0xFB, 0x2E, 0xD4, 0x31)
}

func TestLineBroadcastWritesEveryUnitAndIsNotAnswered(t *testing.T) {
	s, a, b := twoUnits()
	m := serveLine(t, s)
	m.send(request(0, 0x06, 0, 4, 0, 7))
	m.silence()
	if a.Holding(4) != 7 || b.Holding(4) != 7 {
		t.Errorf("holding 4 = %d, %d; want 7 on both units", a.Holding(4), b.Holding(4))
	}
	m.send(request(0, 0x03, 0, 0, 0, 2))
	m.silence()
}

func TestLineFramesByLengthAndResyncs(t *testing.T) {
	reply := []byte{1, 0x03, 4, 0xFB, 0x2E, 0xD4, 0x31}
	t.Run("in pieces", func(t *testing.T) {
		s, _, _ := twoUnits()
		m := serveLine(t, s)
		for _, b := range readTwo {
			m.send([]byte{b})
			time.Sleep(5 * time.Millisecond)
		}
		m.expect(reply...)
	})
	t.Run("another device's reply in front", func(t *testing.T) {
		s, _, _ := twoUnits()
		m := serveLine(t, s)
		m.send(append(request(9, 0x03, 4, 1, 2, 3, 4), readTwo...))
		m.expect(reply...)
	})
	t.Run("two requests at once", func(t *testing.T) {
		s, _, _ := twoUnits()
		m := serveLine(t, s)
		m.send(append(request(1, 0x06, 0, 0, 0, 3), request(1, 0x03, 0, 0, 0, 1)...))
		m.expect(1, 0x06, 0, 0, 0, 3)
		m.expect(1, 0x03, 2, 0, 3)
	})
	// FC15's length is in the frame: it must not wait for the quiet, or what
	// follows it goes first and it is lost.
	t.Run("coils with a request behind", func(t *testing.T) {
		s, _, _ := twoUnits()
		m := serveLine(t, s)
		m.send(append(request(1, 0x0F, 0, 0, 0, 2, 1, 0b11), request(1, 0x01, 0, 0, 0, 2)...))
		m.expect(1, 0x0F, 0, 0, 0, 2)
		m.expect(1, 0x01, 1, 0b11)
	})
	t.Run("half a long frame, then quiet", func(t *testing.T) {
		s, _, _ := twoUnits()
		m := serveLine(t, s)
		m.send([]byte{1, 0x10, 0, 0, 0, 100, 200, 1, 2})
		m.silence()
		m.send(readTwo)
		m.expect(reply...)
	})
	// Noise that looks like the start of a long frame holds the request
	// behind it only until the line is quiet.
	t.Run("noise in front", func(t *testing.T) {
		s, _, _ := twoUnits()
		m := serveLine(t, s)
		m.send(append([]byte{1, 0x10, 0, 0, 0, 100, 200}, readTwo...))
		m.expect(reply...)
	})
}

func TestLineKeepsAUnitsLatencyAndSilence(t *testing.T) {
	s, a, _ := twoUnits()
	m := serveLine(t, s)
	a.SetSilent(true)
	m.send(request(1, 0x06, 0, 0, 0, 1))
	m.silence()
	if a.Holding(0) != 0xFB2E {
		t.Errorf("a silent unit took a write")
	}
	a.SetSilent(false)
	a.SetLatency(200 * time.Millisecond)
	start := time.Now()
	m.send(readTwo)
	m.expect(1, 0x03, 4, 0xFB, 0x2E, 0xD4, 0x31)
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Errorf("replied after %v, want the unit's 200ms", d)
	}
}
