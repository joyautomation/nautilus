package modbus

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/modbus/slave"
)

// ── the pty rig: a serial line with an RTU device on the far end ─────────

// ptyLine is one end of a pty as a serialLine.
type ptyLine struct{ *os.File }

func (p ptyLine) ResetInputBuffer() error {
	return control(p.File, func(fd int) error { return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH) })
}

func control(f *os.File, do func(fd int) error) error {
	rc, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var derr error
	if err := rc.Control(func(fd uintptr) { derr = do(int(fd)) }); err != nil {
		return err
	}
	return derr
}

func openTTY(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
}

// bus is the device end: it parses request frames off the pty master and
// answers them from its units' stores.
type bus struct {
	t *testing.T

	mu     sync.Mutex
	master *os.File
	keep   *os.File // holds the pty's slave open between the driver's opens
	path   string
	units  map[uint8]*slave.Unit
	got    [][]byte // request frames, in order
	// reply, when set, takes over a request's answer; normal is what the
	// device would have said.
	reply func(req, normal []byte) []byte
	opens int
}

func newBus(t *testing.T) *bus {
	b := &bus{t: t, units: map[uint8]*slave.Unit{}}
	b.plug()
	t.Cleanup(b.unplug)
	return b
}

// plug makes a new pty and serves it.
func (b *bus) plug() {
	m, err := openTTY("/dev/ptmx")
	if err != nil {
		if os.Getenv("CI") != "" {
			b.t.Fatalf("no pty: %v", err) // never skipped unseen there
		}
		b.t.Skipf("no pty: %v", err)
	}
	var n int
	err = control(m, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return err
		}
		n, err = unix.IoctlGetInt(fd, unix.TIOCGPTN)
		return err
	})
	if err != nil {
		b.t.Fatal(err)
	}
	path := fmt.Sprintf("/dev/pts/%d", n)
	s, err := openTTY(path)
	if err != nil {
		b.t.Fatal(err)
	}
	// Raw, as a serial port is opened: no echo, no line editing, no CR/LF
	// translation.
	err = control(s, func(fd int) error {
		tio, err := unix.IoctlGetTermios(fd, unix.TCGETS)
		if err != nil {
			return err
		}
		tio.Iflag &^= unix.IGNBRK | unix.BRKINT | unix.PARMRK | unix.ISTRIP | unix.INLCR | unix.IGNCR | unix.ICRNL | unix.IXON
		tio.Oflag &^= unix.OPOST
		tio.Lflag &^= unix.ECHO | unix.ECHONL | unix.ICANON | unix.ISIG | unix.IEXTEN
		tio.Cflag &^= unix.CSIZE | unix.PARENB
		tio.Cflag |= unix.CS8
		tio.Cc[unix.VMIN], tio.Cc[unix.VTIME] = 1, 0
		return unix.IoctlSetTermios(fd, unix.TCSETS, tio)
	})
	if err != nil {
		b.t.Fatal(err)
	}
	b.mu.Lock()
	b.master, b.keep, b.path = m, s, path
	b.mu.Unlock()
	go b.serve(m)
}

func (b *bus) unplug() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.master != nil {
		_ = b.master.Close()
		_ = b.keep.Close()
		b.master, b.path = nil, ""
	}
}

// open is the driver's openLine.
func (b *bus) open(context.Context, string) (serialLine, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.path == "" {
		return nil, errors.New("no such port")
	}
	f, err := openTTY(b.path)
	if err != nil {
		return nil, err
	}
	b.opens++
	return ptyLine{f}, nil
}

func (b *bus) serve(m *os.File) {
	var buf []byte
	tmp := make([]byte, 512)
	for {
		n, err := m.Read(tmp)
		if err != nil {
			return
		}
		buf = append(buf, tmp[:n]...)
		for len(buf) >= 8 {
			size := 8
			if fc := buf[1]; fc == FCWriteMultipleCoils || fc == FCWriteMultipleRegisters {
				size = 9 + int(buf[6])
			}
			if len(buf) < size {
				break
			}
			req := append([]byte(nil), buf[:size]...)
			buf = buf[size:]
			b.answer(req)
		}
	}
}

func (b *bus) answer(req []byte) {
	if crc16(req[:len(req)-2]) != binary.LittleEndian.Uint16(req[len(req)-2:]) {
		b.t.Errorf("request with a bad CRC: % x", req)
		return
	}
	b.mu.Lock()
	b.got = append(b.got, req)
	u, hook := b.units[req[0]], b.reply
	b.mu.Unlock()
	var normal []byte
	if u != nil {
		out, exc := u.Handle(req[1], req[2:len(req)-2])
		if exc != 0 {
			normal = appendRTUFrame(nil, req[0], req[1]|0x80, []byte{exc})
		} else {
			normal = appendRTUFrame(nil, req[0], req[1], out)
		}
	}
	if hook != nil {
		normal = hook(req, normal)
	}
	if len(normal) > 0 {
		b.send(normal)
	}
}

// send puts bytes on the line from the device end.
func (b *bus) send(p []byte) {
	b.mu.Lock()
	m := b.master
	b.mu.Unlock()
	if m != nil {
		_, _ = m.Write(p)
	}
}

func (b *bus) unit(id uint8) *slave.Unit {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.units[id] == nil {
		b.units[id] = slave.NewUnit()
	}
	return b.units[id]
}

func (b *bus) hook(f func(req, normal []byte) []byte) {
	b.mu.Lock()
	b.reply = f
	b.mu.Unlock()
}

// holdNext keeps the device's next reply back and hands it out.
func (b *bus) holdNext() <-chan []byte {
	held := make(chan []byte, 1)
	var taken atomic.Bool
	b.hook(func(_, normal []byte) []byte {
		if taken.CompareAndSwap(false, true) {
			held <- normal
			return nil
		}
		return normal
	})
	return held
}

func (b *bus) requests() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.got)
}

func (b *bus) conn(t *testing.T, timeout time.Duration) *rtuConn {
	t.Helper()
	line, err := b.open(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	c := newRTUConn(line, timeout, &lineHold{})
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func read0(ctx context.Context, c conn, unit uint8, addr uint16) (uint16, error) {
	r, err := readRegisters(ctx, c, unit, FCReadHoldingRegisters, addr, 1)
	if err != nil {
		return 0, err
	}
	return r[0], nil
}

const rtuTO = 200 * time.Millisecond

// timeOut makes a read of addr 0 time out and returns the reply the device
// kept back.
func timeOut(t *testing.T, b *bus, c *rtuConn) []byte {
	t.Helper()
	held := b.holdNext()
	_, err := read0(context.Background(), c, 1, 0)
	var te *timeoutError
	if !errors.As(err, &te) {
		t.Fatalf("got %v, want a timeout", err)
	}
	return <-held
}

// ── frames ───────────────────────────────────────────────────────────────

// Frames with their CRCs as published: the serial line spec's example
// (02 07 → CRC 0x1241, low byte first) and two widely printed requests.
func TestRTUFrameCRC(t *testing.T) {
	for _, want := range []string{"02 07 41 12", "01 03 00 00 00 0a c5 cd", "11 03 00 6b 00 03 76 87"} {
		b, err := hex.DecodeString(strings.ReplaceAll(want, " ", ""))
		if err != nil {
			t.Fatal(err)
		}
		if got := appendRTUFrame(nil, b[0], b[1], b[2:len(b)-2]); !bytes.Equal(got, b) {
			t.Errorf("frame % x, want % x", got, b)
		}
	}
}

// ── one connection ───────────────────────────────────────────────────────

func TestRTUEveryFunctionCode(t *testing.T) {
	b := newBus(t)
	u := b.unit(7)
	u.SetInput(3, 33)
	u.SetDiscrete(2, true)
	c := b.conn(t, time.Second)
	ctx := context.Background()

	if err := writeSingleRegister(ctx, c, 7, 10, 0x0A0D); err != nil { // bytes a cooked tty would mangle
		t.Fatal(err)
	}
	if err := writeMultipleRegisters(ctx, c, 7, 11, []uint16{0x1113, 3}); err != nil {
		t.Fatal(err)
	}
	if err := writeSingleCoil(ctx, c, 7, 1, true); err != nil {
		t.Fatal(err)
	}
	if err := writeMultipleCoils(ctx, c, 7, 4, []bool{true, false, true}); err != nil {
		t.Fatal(err)
	}
	regs, err := readRegisters(ctx, c, 7, FCReadHoldingRegisters, 10, 3)
	if err != nil || fmt.Sprint(regs) != "[2573 4371 3]" {
		t.Errorf("holding %v %v", regs, err)
	}
	if regs, err = readRegisters(ctx, c, 7, FCReadInputRegisters, 3, 1); err != nil || regs[0] != 33 {
		t.Errorf("input %v %v", regs, err)
	}
	bits, err := readBits(ctx, c, 7, FCReadCoils, 0, 7)
	if err != nil || fmt.Sprint(bits) != "[false true false false true false true]" {
		t.Errorf("coils %v %v", bits, err)
	}
	if bits, err = readBits(ctx, c, 7, FCReadDiscreteInputs, 2, 1); err != nil || !bits[0] {
		t.Errorf("discrete %v %v", bits, err)
	}

	u.InjectException(FCReadHoldingRegisters, 0x02)
	var exc ExceptionError
	if _, err := read0(ctx, c, 7, 0); !errors.As(err, &exc) || exc.Code != 0x02 {
		t.Errorf("got %v, want exception 2", err)
	}
}

// Only the reply the request asks for counts; noise, another unit's frame, a
// frame for another function or of another length and a corrupted one are
// skipped.
func TestRTUSkipsWhatIsNotTheReply(t *testing.T) {
	b := newBus(t)
	b.unit(1).SetHolding(0, 42)
	c := b.conn(t, rtuTO)
	other := appendRTUFrame(nil, 2, FCReadHoldingRegisters, []byte{2, 0, 9})
	input := appendRTUFrame(nil, 1, FCReadInputRegisters, []byte{2, 0, 9})
	long := appendRTUFrame(nil, 1, FCReadHoldingRegisters, []byte{4, 0, 9, 0, 9})
	count := appendRTUFrame(nil, 1, FCReadHoldingRegisters, []byte{4, 0, 9})
	bad := appendRTUFrame(nil, 1, FCReadHoldingRegisters, []byte{2, 0, 9})
	bad[len(bad)-1] ^= 1
	for name, junk := range map[string][]byte{"noise": {0x00, 0x01, 0x03}, "another unit": other,
		"another function": input, "another length": long, "another byte count": count, "bad CRC": bad} {
		b.hook(func(_, normal []byte) []byte { return append(append([]byte(nil), junk...), normal...) })
		if v, err := read0(context.Background(), c, 1, 0); err != nil || v != 42 {
			t.Errorf("%s ahead of the reply: got %d %v, want 42", name, v, err)
		}
		b.hook(func(_, _ []byte) []byte { return junk })
		var te *timeoutError
		if v, err := read0(context.Background(), c, 1, 0); !errors.As(err, &te) {
			t.Errorf("%s alone: got %d %v, want a timeout", name, v, err)
		}
		time.Sleep(rtuTO + 50*time.Millisecond) // past the hold
	}
}

// A reply split across reads is one reply.
func TestRTUReplyInPieces(t *testing.T) {
	b := newBus(t)
	b.unit(1).SetHolding(0, 42)
	c := b.conn(t, time.Second)
	b.hook(func(_, normal []byte) []byte {
		for _, x := range normal {
			b.send([]byte{x})
			time.Sleep(3 * time.Millisecond)
		}
		return nil
	})
	if v, err := read0(context.Background(), c, 1, 0); err != nil || v != 42 {
		t.Fatalf("got %d %v", v, err)
	}
}

// ── the hold after a timeout ─────────────────────────────────────────────

// The late reply has the same shape as the next read's: nothing goes out
// until it has come, and it is thrown away.
func TestRTULateReplyHoldsTheLine(t *testing.T) {
	b := newBus(t)
	u := b.unit(1)
	u.SetHolding(0, 111)
	u.SetHolding(1, 222)
	const to = time.Second // long enough that the hold cannot run out under load
	c := b.conn(t, to)
	late := timeOut(t, b, c)

	type res struct {
		v   uint16
		err error
	}
	done := make(chan res, 1)
	go func() {
		v, err := read0(context.Background(), c, 1, 1)
		done <- res{v, err}
	}()
	time.Sleep(rtuTO / 4)
	if n := b.requests(); n != 1 {
		t.Fatalf("%d requests while the line is held, want the timed-out one only", n)
	}
	t0 := time.Now()
	b.send(late)
	r := <-done
	if r.err != nil || r.v != 222 {
		t.Fatalf("got %d %v, want 222", r.v, r.err)
	}
	if d := time.Since(t0); d > to/2 {
		t.Errorf("the late reply did not end the hold: %v", d)
	}
}

// With no late reply the hold ends after one more timeout, and what arrived
// meanwhile unread is flushed.
func TestRTUHoldExpiresAndInputIsFlushed(t *testing.T) {
	b := newBus(t)
	u := b.unit(1)
	u.SetHolding(0, 111)
	u.SetHolding(1, 222)
	c := b.conn(t, rtuTO)
	t0 := time.Now()
	timeOut(t, b, c)
	if v, err := read0(context.Background(), c, 1, 1); err != nil || v != 222 {
		t.Fatalf("got %d %v", v, err)
	}
	if d := time.Since(t0); d < 2*rtuTO {
		t.Errorf("sent %v after the timed-out request, want at least %v", d, 2*rtuTO)
	}

	late := timeOut(t, b, c)
	time.Sleep(rtuTO + 50*time.Millisecond)
	b.send(late) // after the hold: it sits in the port
	time.Sleep(20 * time.Millisecond)
	if v, err := read0(context.Background(), c, 1, 1); err != nil || v != 222 {
		t.Fatalf("after a very late reply: got %d %v, want 222", v, err)
	}
}

// A request that gives up while the line is held sends nothing.
func TestRTUHeldRequestsGiveUp(t *testing.T) {
	b := newBus(t)
	b.unit(1)
	const to = time.Second
	c := b.conn(t, to)
	timeOut(t, b, c)

	short := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.Background(), 50*time.Millisecond)
	}
	cancelled := func() (context.Context, context.CancelFunc) {
		ctx, cancel := context.WithCancel(context.Background())
		time.AfterFunc(50*time.Millisecond, cancel)
		return ctx, cancel
	}
	press := func() (context.Context, context.CancelFunc) {
		return withQueueBy(context.Background(), time.Now().Add(50*time.Millisecond)), func() {}
	}
	for name, mk := range map[string]func() (context.Context, context.CancelFunc){"deadline": short, "cancel": cancelled, "press": press} {
		ctx, cancel := mk()
		t0 := time.Now()
		if err := writeSingleRegister(ctx, c, 1, 0, 1); !errors.Is(err, errNotSent) {
			t.Errorf("%s: write got %v, want errNotSent", name, err)
		}
		cancel()
		if d := time.Since(t0); d > to/2 {
			t.Errorf("%s: write gave up after %v", name, d)
		}
		ctx, cancel = mk()
		if _, err := read0(ctx, c, 1, 0); !errors.Is(err, errNotStarted) {
			t.Errorf("%s: read got %v, want errNotStarted", name, err)
		}
		cancel()
		c.held.mu.Lock()
		c.held.until = time.Now().Add(to) // keep it held for the next case
		c.held.mu.Unlock()
	}
	if n := b.requests(); n != 1 {
		t.Errorf("%d requests, want only the timed-out one", n)
	}
}

// A write that waited out the hold looks at the gate again before it goes.
func TestRTUWriteLooksAtTheGateAfterTheHold(t *testing.T) {
	b := newBus(t)
	b.unit(1)
	c := b.conn(t, rtuTO)
	ctx := withSendCheck(context.Background(), func() bool { return false })
	if err := writeSingleRegister(ctx, c, 1, 0, 1); err != nil {
		t.Fatalf("a write that did not wait: %v", err)
	}
	timeOut(t, b, c)
	if err := writeSingleRegister(ctx, c, 1, 0, 2); !errors.Is(err, errGateWhileQueued) {
		t.Fatalf("got %v, want errGateWhileQueued", err)
	}
	if v := b.unit(1).Holding(0); v != 1 {
		t.Errorf("register %d, want 1", v)
	}
}

// The idle check takes a late reply, so the next request does not wait.
func TestRTUIdleCheck(t *testing.T) {
	b := newBus(t)
	b.unit(1).SetHolding(0, 5)
	c := b.conn(t, time.Second)
	late := timeOut(t, b, c)
	b.send(late)
	b.send([]byte{0xFF, 0x00}) // noise is not a failure
	time.Sleep(20 * time.Millisecond)
	if err := c.checkIdle(); err != nil {
		t.Fatal(err)
	}
	if _, _, held := c.held.held(); held {
		t.Error("still held after the idle check read the late reply")
	}
	b.unplug()
	// Asked again: under load the check's short deadline can pass before
	// its read is made.
	waitFor(t, "the idle check to fail on an unplugged port", func() bool { return c.checkIdle() != nil })
}

// ── the driver over a serial line ────────────────────────────────────────

func rtuDriver(t *testing.T, b *bus, m Manifest) *Driver {
	t.Helper()
	d, err := New(m, WithScanRate(20*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	d.openLine = b.open
	startDriver(t, d)
	return d
}

// Two units on one port share it; one falling silent costs only itself, and
// the port is not reopened.
func TestRTUDriverTwoUnits(t *testing.T) {
	b := newBus(t)
	b.unit(1).SetHolding(0, 10)
	b.unit(2).SetHolding(0, 20)
	const addr, to = "192.0.2.1:502", 400 * time.Millisecond
	d := rtuDriver(t, b, Manifest{
		Sources: []Source{unitSource("A", addr, 1, to), unitSource("B", addr, 2, to)},
		Tags: []TagBinding{polled("A"), polled("B"),
			{Name: "CMD", Source: "A", Table: TableHolding, Address: 5, Format: "uint16", Writable: true, WriteOnly: true}},
	})
	waitFor(t, "both read", func() bool {
		v, _ := d.ReadInputs()
		return v["VA"] == int64(10) && v["VB"] == int64(20) && online(d, "A", "B")
	})
	d.WriteOutputs(nio.Values{"CMD": uint16(0)}) // the baseline

	b.hook(func(req, normal []byte) []byte {
		if req[0] == 2 {
			return nil
		}
		return normal
	})
	waitFor(t, "B offline", func() bool { return offline(d, "B") })
	b.unit(1).SetHolding(0, 11)
	d.WriteOutputs(nio.Values{"CMD": uint16(7)})
	waitFor(t, "A goes on reading and writing", func() bool {
		v, _ := d.ReadInputs()
		return v["VA"] == int64(11) && b.unit(1).Holding(5) == 7 && online(d, "A")
	})
	b.hook(nil)
	waitFor(t, "B back", func() bool { return online(d, "B") })
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.opens != 1 {
		t.Errorf("port opened %d times, want 1", b.opens)
	}
}

// A port with one unit is closed and opened again after a timeout. The hold
// outlasts that: the late reply is not taken as the answer to the first
// request on the reopened port.
func TestRTUDriverHoldOutlastsReopen(t *testing.T) {
	b := newBus(t)
	u := b.unit(1)
	u.SetHolding(0, 5)
	const to = time.Second
	d := rtuDriver(t, b, Manifest{
		Sources: []Source{unitSource("A", "192.0.2.1:502", 1, to)},
		Tags:    []TagBinding{polled("A")},
	})
	waitFor(t, "read", func() bool { v, _ := d.ReadInputs(); return v["VA"] == int64(5) && online(d, "A") })

	// The device is busy with one request until release: like a real one, it
	// takes up nothing else before it has answered.
	busy, release := make(chan struct{}), make(chan struct{})
	var taken atomic.Bool
	u.SetHolding(0, 111)
	b.hook(func(_, normal []byte) []byte {
		if taken.CompareAndSwap(false, true) {
			close(busy)
			<-release
		}
		return normal
	})
	<-busy
	u.SetHolding(0, 222) // the delayed reply already carries 111
	waitFor(t, "the port reopened", func() bool {
		b.mu.Lock()
		defer b.mu.Unlock()
		return b.opens >= 2
	})
	time.Sleep(50 * time.Millisecond) // past RetryMin: a request not held would be out
	close(release)
	waitFor(t, "the new value", func() bool {
		v, _ := d.ReadInputs()
		if v["VA"] == int64(111) {
			t.Fatal("the late reply was taken for a later read's")
		}
		return v["VA"] == int64(222) && online(d, "A")
	})
}

func TestRTUDriverUnplugAndReplug(t *testing.T) {
	b := newBus(t)
	b.unit(1).SetHolding(0, 5)
	d := rtuDriver(t, b, Manifest{
		Sources: []Source{unitSource("A", "192.0.2.1:502", 1, 200*time.Millisecond)},
		Tags:    []TagBinding{polled("A")},
	})
	waitFor(t, "read", func() bool { v, _ := d.ReadInputs(); return v["VA"] == int64(5) && online(d, "A") })
	b.unplug()
	waitFor(t, "offline", func() bool { return offline(d, "A") })
	b.unit(1).SetHolding(0, 6)
	b.plug()
	waitFor(t, "back", func() bool { v, _ := d.ReadInputs(); return v["VA"] == int64(6) && online(d, "A") })
}

// A bit:N press reads and writes inside one write turn. The bound on a
// press's wait for the line reaches the requests inside it: on a serial line
// they are what waits out the hold.
func TestRTUPressBoundInsideAWriteTurn(t *testing.T) {
	b := newBus(t)
	b.unit(1)
	const to = time.Second
	c := b.conn(t, to)
	timeOut(t, b, c)

	s := &source{cfg: Source{ID: "A", UnitID: 1, Timeout: to}}
	l := &hostLink{members: map[*source]bool{s: true}, conn: c}
	h := &linkConn{l: l, s: s, ctx: context.Background(), lost: make(chan struct{})}
	t0 := time.Now()
	err := l.exclusive(withQueueBy(context.Background(), t0.Add(50*time.Millisecond)), h, func(in conn) error {
		_, err := read0(context.Background(), in, 1, 0)
		return err
	})
	if !errors.Is(err, errNotSent) {
		t.Errorf("got %v, want errNotSent", err)
	}
	if d := time.Since(t0); d > to/2 {
		t.Errorf("gave up after %v", d)
	}
	if n := b.requests(); n != 1 {
		t.Errorf("%d requests, want only the timed-out one", n)
	}
}

// faultLine is a port that stalls its flush or fails one read.
type faultLine struct {
	serialLine
	flush time.Duration
	fail  bool
}

func (f *faultLine) ResetInputBuffer() error {
	time.Sleep(f.flush)
	return f.serialLine.ResetInputBuffer()
}

func (f *faultLine) Read(p []byte) (int, error) {
	if f.fail {
		f.fail = false
		return 0, errors.New("port fault")
	}
	return f.serialLine.Read(p)
}

// Nothing goes out after its deadline, however long the port took to be
// ready for it.
func TestRTUNothingSentAfterItsDeadline(t *testing.T) {
	b := newBus(t)
	b.unit(1)
	c := b.conn(t, time.Second)
	c.line = &faultLine{serialLine: c.line, flush: 100 * time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := writeSingleRegister(ctx, c, 1, 0, 1); !errors.Is(err, errNotSent) {
		t.Errorf("write got %v, want errNotSent", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := read0(ctx, c, 1, 0); !errors.Is(err, errNotStarted) {
		t.Errorf("read got %v, want errNotStarted", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := b.requests(); n != 0 {
		t.Errorf("%d requests went out", n)
	}
}

// A port error after a request went out holds the line too: the reply may
// still come, to the port opened next.
func TestRTUReadErrorHoldsTheLine(t *testing.T) {
	b := newBus(t)
	b.unit(1)
	c := b.conn(t, time.Second)
	c.line = &faultLine{serialLine: c.line, fail: true}
	if _, err := read0(context.Background(), c, 1, 0); err == nil {
		t.Fatal("no error")
	}
	if _, _, held := c.held.held(); !held {
		t.Error("line not held")
	}
}
