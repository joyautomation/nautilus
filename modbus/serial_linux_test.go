package modbus

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	nio "github.com/joyautomation/nautilus/io"
)

// These run a driver through the real port opener (serial.go) on a pty.

// portName is a name for the bus's port that stays when the pty behind it
// changes, as a serial port's name does over a replug.
func portName(t *testing.T, b *bus) (name string, point func()) {
	name = filepath.Join(t.TempDir(), "ttyRTU")
	point = func() {
		_ = os.Remove(name)
		b.mu.Lock()
		defer b.mu.Unlock()
		if err := os.Symlink(b.path, name); err != nil {
			t.Fatal(err)
		}
	}
	point()
	return name, point
}

func serialSource(id, port string, unit uint8, to time.Duration) Source {
	s := unitSource(id, "", unit, to)
	s.Host, s.Port, s.Serial = "", 0, port
	return s
}

// termios is the line settings the port was opened with.
func termios(t *testing.T, b *bus) *unix.Termios {
	t.Helper()
	b.mu.Lock()
	defer b.mu.Unlock()
	var tio *unix.Termios
	if err := control(b.keep, func(fd int) (err error) {
		tio, err = unix.IoctlGetTermios(fd, unix.TCGETS)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return tio
}

func TestSerialDriverReadsWritesAndReplugs(t *testing.T) {
	b := newBus(t)
	b.unit(1).SetHolding(0, 5)
	port, point := portName(t, b)
	s := serialSource("A", port, 1, 200*time.Millisecond)
	s.Baud, s.Parity = 9600, ParityNone
	d, err := New(Manifest{Sources: []Source{s}, Tags: []TagBinding{polled("A"),
		{Name: "CMD", Source: "A", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}}},
		WithScanRate(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "read", func() bool { v, _ := d.ReadInputs(); return v["VA"] == int64(5) && online(d, "A") })
	d.WriteOutputs(nio.Values{"CMD": uint16(0)}) // the baseline
	d.WriteOutputs(nio.Values{"CMD": uint16(7)})
	waitFor(t, "written", func() bool { return b.unit(1).Holding(5) == 7 })
	if tio := termios(t, b); tio.Cflag&unix.CBAUD != unix.B9600 || tio.Cflag&unix.CSTOPB == 0 {
		t.Errorf("port opened with cflag %#o, want 9600 baud and 2 stop bits", tio.Cflag)
	}

	b.unplug()
	waitFor(t, "offline", func() bool { return offline(d, "A") })
	b.unit(1).SetHolding(0, 6)
	b.plug()
	point()
	waitFor(t, "back", func() bool { v, _ := d.ReadInputs(); return v["VA"] == int64(6) && online(d, "A") })
}

// A replaced source with other line settings reopens the port with them.
func TestSerialReplaceSourceReopensOnNewSettings(t *testing.T) {
	b := newBus(t)
	b.unit(1).SetHolding(0, 5)
	port, _ := portName(t, b)
	s := serialSource("A", port, 1, 200*time.Millisecond)
	tags := []TagBinding{polled("A")}
	d, err := New(Manifest{Sources: []Source{s}, Tags: tags}, WithScanRate(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	startDriver(t, d)
	waitFor(t, "read", func() bool { return online(d, "A") })
	if got := termios(t, b).Cflag & unix.CBAUD; got != unix.B19200 {
		t.Fatalf("default baud: cflag %#o, want 19200", got)
	}
	s.Baud = 9600
	if err := d.ReplaceSource(s, tags, ReplaceOptions{}); err != nil {
		t.Fatal(err)
	}
	b.unit(1).SetHolding(0, 8)
	waitFor(t, "read at the new speed", func() bool {
		v, _ := d.ReadInputs()
		return v["VA"] == int64(8) && termios(t, b).Cflag&unix.CBAUD == unix.B9600
	})
}

// A deadline moved while a Read is blocked takes effect on that Read, which
// is how a cancel wakes a held request.
func TestSerialReadDeadlineMovedWhileBlocked(t *testing.T) {
	b := newBus(t)
	l := s9600(t, b)
	if err := l.SetReadDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := l.Read(make([]byte, 16))
		done <- err
	}()
	time.Sleep(50 * time.Millisecond)
	_ = l.SetReadDeadline(time.Now())
	select {
	case err := <-done:
		if !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Errorf("got %v, want os.ErrDeadlineExceeded", err)
		}
	case <-time.After(2 * time.Second):
		t.Error("the blocked read did not see the new deadline")
	}
}

func s9600(t *testing.T, b *bus) serialLine {
	t.Helper()
	port, _ := portName(t, b)
	s := Source{Serial: port, Baud: 9600}
	l, err := openSerial(context.Background(), s.line())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

// DialSerial opens the port with the manifest's defaults and the source's
// settings, and reads through it.
func TestDialSerialReadsWithTheLineSettings(t *testing.T) {
	b := newBus(t)
	b.unit(3).SetHolding(0, 42)
	port, _ := portName(t, b)
	cl, err := DialSerial(context.Background(), Source{ID: "x", Serial: port, Baud: 9600, UnitID: 3}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.Close()
	r, err := cl.ReadRegisters(context.Background(), 3, TableHolding, 0, 1)
	if err != nil || r[0] != 42 {
		t.Fatalf("read %v, %v; want 42", r, err)
	}
	if got := termios(t, b).Cflag & unix.CBAUD; got != unix.B9600 {
		t.Errorf("cflag %#o, want 9600 baud", got)
	}
	if got, want := cl.c.(*rtuConn).gap, frameGap(9600); got != want {
		t.Errorf("frame gap %s, want %s", got, want)
	}
	if _, err := DialSerial(context.Background(), Source{ID: "x", Serial: port, Parity: "mark", UnitID: 3}, time.Second); err == nil {
		t.Error("parity mark was accepted")
	}
}
