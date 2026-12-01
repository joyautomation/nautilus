package modbus

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/fence"
	"github.com/joyautomation/nautilus/modbus/slave"
)

// The wire layer of #1531: a request that times out does not have to end
// the connection. These run against the slave as a gateway: requests on one
// connection are served in turn, so a unit held past the client's timeout
// keeps the line busy, as a serial gateway waiting out its own timeout does.
// Timings are wide (timeout 500 ms, a held unit 0.7 to 2 s) so a loaded CI
// box does not cross one rule's window into another's.

const tick = 500 * time.Millisecond // the connection's timeout in these tests

// gateway is a slave with a healthy unit 1 (holding 0 = 11) and unit 3,
// which the caller makes slow or silent; conn is a connection to it.
func gateway(t *testing.T) (*slave.Server, *tcpConn) {
	t.Helper()
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 11)
	srv.Unit(3).SetHolding(0, 33)
	c, err := dialTCP(context.Background(), srv.Addr(), tick)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return srv, c
}

func readHolding0(ctx context.Context, c *tcpConn, unit uint8, timeout time.Duration) (uint16, error) {
	data, err := c.request(ctx, unit, FCReadHoldingRegisters, u16pair(0, 1), timeout)
	if err != nil {
		return 0, err
	}
	if len(data) != 3 {
		return 0, errors.New("short read")
	}
	return uint16(data[1])<<8 | uint16(data[2]), nil
}

func asTimeout(t *testing.T, err error) *timeoutError {
	t.Helper()
	var te *timeoutError
	if !errors.As(err, &te) {
		t.Fatalf("want a timeoutError, got %v", err)
	}
	return te
}

// timeOutOn3 sends unit 3 a read that times out, and returns when it went.
func timeOutOn3(t *testing.T, c *tcpConn) time.Time {
	t.Helper()
	sent := time.Now()
	_, err := readHolding0(context.Background(), c, 3, tick)
	if te := asTimeout(t, err); te.Blind {
		t.Fatal("the first timeout is blind; nothing was outstanding when it was sent")
	}
	return sent
}

// A late reply to a timed-out request is discarded, never taken for the
// next request's answer, and the connection carries on.
func TestLateReplyIsDiscarded(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(3 * tick) // answers, with 33, after our timeout
	timeOutOn3(t, c)
	// Unit 1 is asked at once: the gateway answers unit 3 first, then unit 1.
	v, err := readHolding0(context.Background(), c, 1, 10*tick)
	if err != nil || v != 11 {
		t.Fatalf("unit 1 behind the late reply: %d, %v; want 11", v, err)
	}
	if len(c.outstanding) != 0 || len(c.discard) != 0 {
		t.Fatalf("outstanding %v discard %v after the late reply came, want both empty", c.outstanding, c.discard)
	}
}

// A read sent while another timed-out request is outstanding, which then
// times out too, is blind: the gateway may have been busy with the other.
func TestTimeoutBehindAnOutstandingRequestIsBlind(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(4 * tick)
	timeOutOn3(t, c)
	_, err := readHolding0(context.Background(), c, 1, tick)
	if te := asTimeout(t, err); !te.Blind {
		t.Fatal("unit 1's timeout behind unit 3's outstanding request is not blind")
	}
}

// A write whose deadline ends while a timed-out request is outstanding
// comes back errNotSent and never reaches the device.
func TestWriteNotSentWhileOutstanding(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(3 * tick)
	timeOutOn3(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err := writeSingleRegister(ctx, c, 1, 5, 77)
	cancel()
	if !errors.Is(err, errNotSent) {
		t.Fatalf("a write whose budget ran out behind the outstanding request: %v, want errNotSent", err)
	}
	time.Sleep(4 * tick) // past unit 3's reply: anything sent has landed
	if got := srv.Unit(1).Holding(5); got != 0 {
		t.Fatalf("the write that was not sent reached the device: %d", got)
	}
}

// A write with time to spare goes out as soon as the late reply is read,
// before the outstanding request would have expired.
func TestWriteGoesWhenTheLateReplyComes(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(2*tick + 200*time.Millisecond) // replies at 1.2 s
	sent := time.Now()
	// Its own timeout is 1 s, so it would expire at 2 s.
	if _, err := readHolding0(context.Background(), c, 3, 2*tick); err == nil {
		t.Fatal("unit 3 answered inside its timeout")
	}
	if err := writeSingleRegister(context.Background(), c, 1, 5, 78); err != nil {
		t.Fatalf("write behind the late reply: %v", err)
	}
	if at := time.Since(sent); at > 3*tick {
		t.Fatalf("the write went %v after unit 3's request; want at its late reply (1.2 s), not its expiry (2 s)", at)
	}
	if got := srv.Unit(1).Holding(5); got != 78 {
		t.Fatalf("holding 5 = %d, want 78", got)
	}
}

// cancelWhileWaiting times out a read on unit 3 with a 1 s timeout (so it
// stays outstanding until 2 s), starts a write behind it, cancels the
// write's context at about 1.1 s, and returns the write's error and how
// long the cancel took to end it.
func cancelWhileWaiting(t *testing.T, c *tcpConn) (error, time.Duration) {
	t.Helper()
	if _, err := readHolding0(context.Background(), c, 3, 2*tick); err == nil {
		t.Fatal("unit 3 answered inside its timeout")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- writeSingleRegister(ctx, c, 1, 5, 77) }()
	time.Sleep(100 * time.Millisecond) // the write is waiting
	cancelled := time.Now()
	cancel()
	select {
	case err := <-done:
		return err, time.Since(cancelled)
	case <-time.After(10 * tick):
		t.Fatal("the cancelled write never returned")
	}
	return nil, 0
}

// A cancel while a write waits (a drain, a stop) ends the wait at once,
// errNotSent. Unit 3 replies at 4 s, past the expiry at 2 s: only the
// cancel can end the wait before 2 s.
func TestWriteCancelledWhileWaitingEndsAtOnce(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(8 * tick)
	err, took := cancelWhileWaiting(t, c)
	if !errors.Is(err, errNotSent) {
		t.Fatalf("a write cancelled while waiting: %v, want errNotSent", err)
	}
	if took > tick {
		t.Fatalf("the cancel took %v to end the wait", took)
	}
}

// The scenario the review confirmed: the write is cancelled while it
// waits, then the late reply comes (1.5 s) before the outstanding request
// would expire (2 s). The write is not sent, ever.
func TestWriteCancelledThenLateReplyIsNotSent(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(3 * tick)
	if err, _ := cancelWhileWaiting(t, c); !errors.Is(err, errNotSent) {
		t.Fatalf("a write cancelled while waiting: %v, want errNotSent", err)
	}
	// Past the late reply and the expiry: a write sent on either has landed.
	if v, err := readHolding0(context.Background(), c, 1, 10*tick); err != nil || v != 11 {
		t.Fatalf("unit 1 after the late reply: %d, %v", v, err)
	}
	time.Sleep(2 * tick)
	if got := srv.Unit(1).Holding(5); got != 0 {
		t.Fatalf("the cancelled write reached the device: %d", got)
	}
}

// A write released by the outstanding request expiring at the very moment
// its own deadline passes is not sent: its time is over.
func TestWriteReleasedAtItsDeadlineIsNotSent(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetSilent(true)
	timeOutOn3(t, c)
	ctx, cancel := context.WithDeadline(context.Background(), c.outstanding[0].expires)
	defer cancel()
	if err := writeSingleRegister(ctx, c, 1, 5, 77); !errors.Is(err, errNotSent) {
		t.Fatalf("a write released at its own deadline: %v, want errNotSent", err)
	}
	time.Sleep(tick)
	if got := srv.Unit(1).Holding(5); got != 0 {
		t.Fatalf("the write released at its deadline reached the device: %d", got)
	}
}

// A fenced write that is not sent leaves the socket as it was: no reset,
// so the other units on the connection are untouched.
func TestFencedWriteNotSentDoesNotResetTheSocket(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(3 * tick)
	timeOutOn3(t, c)
	fctx, cancel := fence.Context(context.Background(), time.Now().Add(50*time.Millisecond))
	err := writeSingleRegister(fctx, c, 1, 5, 77)
	cancel()
	if !errors.Is(err, errNotSent) {
		t.Fatalf("fenced write behind the outstanding request: %v, want errNotSent", err)
	}
	if v, err := readHolding0(context.Background(), c, 1, 10*tick); err != nil || v != 11 {
		t.Fatalf("read on the same socket after the fenced write was not sent: %d, %v (a reset would fail it)", v, err)
	}
	if got := srv.Unit(1).Holding(5); got != 0 {
		t.Fatalf("the fenced write reached the device: %d", got)
	}
}

// A request that is never answered leaves outstanding one more of its own
// timeout after its deadline, so writes go again.
func TestOutstandingExpires(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetSilent(true) // never answers
	sent := timeOutOn3(t, c)
	if err := writeSingleRegister(context.Background(), c, 1, 5, 79); err != nil {
		t.Fatalf("write after the silent request: %v", err)
	}
	if at := time.Since(sent); at < 2*tick-100*time.Millisecond || at > 6*tick {
		t.Fatalf("the write went %v after the silent request; want at its expiry (deadline + timeout = 1 s)", at)
	}
	if got := srv.Unit(1).Holding(5); got != 79 {
		t.Fatalf("holding 5 = %d, want 79", got)
	}
	if len(c.outstanding) != 0 || len(c.discard) != 1 {
		t.Fatalf("outstanding %v discard %v; want none outstanding and its id still discarded", c.outstanding, c.discard)
	}
}

// A reply to a later request accounts for every earlier one: the gateway
// serves requests in turn, so it is done with them.
func TestLaterReplyClearsOutstanding(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetSilent(true)
	timeOutOn3(t, c)
	if v, err := readHolding0(context.Background(), c, 1, 10*tick); err != nil || v != 11 {
		t.Fatalf("unit 1: %d, %v", v, err)
	}
	if len(c.outstanding) != 0 {
		t.Fatalf("outstanding %v after a later reply, want empty", c.outstanding)
	}
}

// A request with no timeout of its own (only its context's deadline) is
// outstanding for that span again past its deadline, like any other.
func TestOutstandingWithoutATimeoutOfItsOwn(t *testing.T) {
	c := newTCPConn(newScript(nil), 0)
	now := time.Now()
	c.last = now.Add(-200 * time.Millisecond)
	c.abandon(7, now, 0)
	if len(c.outstanding) != 1 || c.outstanding[0].expires.Sub(now) < 150*time.Millisecond {
		t.Fatalf("outstanding %v: want it held about the 200 ms it was given past its deadline", c.outstanding)
	}
}

// discard is bounded: the newest discardMax ids, for discardFor; a reply
// for an id it has forgotten answers nothing.
func TestDiscardBounds(t *testing.T) {
	c := newTCPConn(newScript(nil), 0)
	for id := uint16(1); id <= discardMax+6; id++ {
		c.abandon(id, time.Now(), time.Hour)
	}
	if len(c.discard) != discardMax || c.discard[0].txid != 7 {
		t.Fatalf("discard holds %d ids from %d; want the newest %d, from 7", len(c.discard), c.discard[0].txid, discardMax)
	}
	if c.retire(1) {
		t.Fatal("a reply for an id past the cap was retired, want an unknown id")
	}
	c.discard[0].at = time.Now().Add(-discardFor - time.Second)
	c.expire(time.Now())
	if c.discarding(7) {
		t.Fatalf("id 7, discarded %v ago, is still discarded", discardFor)
	}
}

// eventually polls f until it is true.
func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for end := time.Now().Add(6 * tick); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if f() {
			return
		}
	}
	t.Fatalf("never: %s", what)
}

// The idle check discards a late reply instead of calling it unsolicited.
func TestIdleCheckDiscardsALateReply(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(tick + 200*time.Millisecond)
	timeOutOn3(t, c)
	eventually(t, "the idle check reads the late reply", func() bool {
		if err := c.checkIdle(); err != nil {
			t.Fatalf("idle check with a late reply arriving: %v", err)
		}
		return len(c.discard) == 0
	})
	if len(c.outstanding) != 0 {
		t.Fatalf("outstanding %v after the idle check read the late reply", c.outstanding)
	}
}

// A frame nothing asked for, or part of one, while idle is still
// unsolicited: it breaks the connection, as before #1531.
func TestIdleCheckUnsolicited(t *testing.T) {
	for name, bytes := range map[string][]byte{
		"a whole frame":   appendFrame(nil, 9, 1, FCReadHoldingRegisters, []byte{2, 0, 1}),
		"part of a frame": appendFrame(nil, 9, 1, FCReadHoldingRegisters, []byte{2, 0, 1})[:5],
	} {
		t.Run(name, func(t *testing.T) {
			client, peer := net.Pipe()
			t.Cleanup(func() { client.Close(); peer.Close() })
			c := newTCPConn(client, tick)
			go func() { _, _ = peer.Write(bytes) }()
			var err error
			eventually(t, "the idle check reports the bytes", func() bool {
				err = c.checkIdle()
				return err != nil
			})
			if !strings.Contains(err.Error(), "unsolicited") {
				t.Fatalf("idle check: %v, want unsolicited data", err)
			}
		})
	}
}

// A reply to nothing outstanding while a write waits breaks the connection.
func TestUnsolicitedReplyWhileAWriteWaits(t *testing.T) {
	client, peer := net.Pipe()
	t.Cleanup(func() { client.Close(); peer.Close() })
	c := newTCPConn(client, tick)
	c.abandon(1, time.Now(), 10*tick) // a request outstanding, its reply never coming
	go func() { _, _ = peer.Write(appendFrame(nil, 9, 1, FCReadHoldingRegisters, []byte{2, 0, 1})) }()
	err := writeSingleRegister(context.Background(), c, 1, 5, 1)
	if err == nil || !strings.Contains(err.Error(), "unsolicited reply") {
		t.Fatalf("write waiting, an unasked-for frame arrives: %v", err)
	}
}

// A timeout partway through a reply keeps the bytes read so far: the rest
// completes the frame later, the late reply is discarded, and the next
// request reads its own answer. Without the buffer the stream desyncs.
func TestTimeoutMidFrameKeepsFraming(t *testing.T) {
	client, peer := net.Pipe()
	t.Cleanup(func() { client.Close(); peer.Close() })
	c := newTCPConn(client, tick)

	reply1 := appendFrame(nil, 1, 1, FCReadHoldingRegisters, []byte{2, 0, 11})
	reply2 := appendFrame(nil, 2, 1, FCReadHoldingRegisters, []byte{2, 0, 12})
	go func() {
		req := make([]byte, 12)
		if _, err := io.ReadFull(peer, req); err != nil {
			return
		}
		_, _ = peer.Write(reply1[:5]) // half a header, then silence past the timeout
		if _, err := io.ReadFull(peer, req); err != nil {
			return
		}
		_, _ = peer.Write(reply1[5:])
		_, _ = peer.Write(reply2)
	}()

	_, err := readHolding0(context.Background(), c, 1, tick)
	asTimeout(t, err)
	v, err := readHolding0(context.Background(), c, 1, 10*tick)
	if err != nil || v != 12 {
		t.Fatalf("the request after a mid-frame timeout: %d, %v; want 12", v, err)
	}
}

// The transaction id skips ids still discarded, across the wrap.
func TestTxidSkipsDiscardedIDs(t *testing.T) {
	c := newTCPConn(newScript(nil), 0)
	c.txid = 0xFFFE
	now := time.Now()
	c.discard = []discardID{{txid: 0xFFFF, at: now}, {txid: 0, at: now}}
	if got := c.nextTxid(); got != 1 {
		t.Fatalf("next txid %d, want 1 (0xFFFF and 0 are discarded)", got)
	}
}
