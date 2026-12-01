package modbus

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/fence"
	"github.com/joyautomation/nautilus/modbus/slave"
)

// The wire layer of #1531: a request that times out does not have to end
// the connection. These run against the slave as a gateway: requests on one
// connection are served in turn, so a unit held past the client's timeout
// keeps the line busy, as a serial gateway waiting out its own timeout does.

// gateway is a slave with a healthy unit 1 (holding 0 = 11) and unit 3,
// which the caller makes slow or silent; conn is a connection to it with a
// short default timeout.
func gateway(t *testing.T) (*slave.Server, *tcpConn) {
	t.Helper()
	srv := newSlave(t)
	srv.Unit(1).SetHolding(0, 11)
	srv.Unit(3).SetHolding(0, 33)
	c, err := dialTCP(context.Background(), srv.Addr(), 100*time.Millisecond)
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

// A late reply to a timed-out request is discarded, never taken for the
// next request's answer, and the connection carries on.
func TestLateReplyIsDiscarded(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(300 * time.Millisecond) // answers, but after our 100 ms

	_, err := readHolding0(context.Background(), c, 3, 100*time.Millisecond)
	if te := asTimeout(t, err); te.Blind {
		t.Fatal("the first timeout is blind; nothing was outstanding when it was sent")
	}
	// Unit 1 is asked at once: the gateway is still on unit 3 and answers it
	// first (late, with 33), then unit 1.
	v, err := readHolding0(context.Background(), c, 1, 2*time.Second)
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
	srv.Unit(3).SetLatency(400 * time.Millisecond)
	_, err := readHolding0(context.Background(), c, 3, 100*time.Millisecond)
	asTimeout(t, err)
	_, err = readHolding0(context.Background(), c, 1, 100*time.Millisecond)
	if te := asTimeout(t, err); !te.Blind {
		t.Fatal("unit 1's timeout behind unit 3's outstanding request is not blind")
	}
}

// No write goes on the wire while a timed-out request is outstanding. One
// whose context ends first comes back errNotSent and never reaches the
// device; one without a deadline waits for the late reply and lands.
func TestWriteWaitsForTheOutstandingRequest(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(300 * time.Millisecond)
	_, err := readHolding0(context.Background(), c, 3, 100*time.Millisecond)
	asTimeout(t, err)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	err = writeSingleRegister(ctx, c, 1, 5, 77)
	cancel()
	if !errors.Is(err, errNotSent) {
		t.Fatalf("a write whose budget ran out behind the outstanding request: %v, want errNotSent", err)
	}
	time.Sleep(500 * time.Millisecond) // past unit 3's reply: anything sent has landed
	if got := srv.Unit(1).Holding(5); got != 0 {
		t.Fatalf("the write that was not sent reached the device: %d", got)
	}

	// The connection is still good, and a write with no deadline goes out
	// once the late reply (already in the socket now) has been read.
	if err := writeSingleRegister(context.Background(), c, 1, 5, 78); err != nil {
		t.Fatalf("write after the late reply: %v", err)
	}
	if got := srv.Unit(1).Holding(5); got != 78 {
		t.Fatalf("holding 5 = %d, want 78", got)
	}
}

// A fenced write that is not sent leaves the socket as it was: no reset,
// so the other units on the connection are untouched.
func TestFencedWriteNotSentDoesNotResetTheSocket(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(300 * time.Millisecond)
	_, err := readHolding0(context.Background(), c, 3, 100*time.Millisecond)
	asTimeout(t, err)

	fctx, cancel := fence.Context(context.Background(), time.Now().Add(50*time.Millisecond))
	err = writeSingleRegister(fctx, c, 1, 5, 77)
	cancel()
	if !errors.Is(err, errNotSent) {
		t.Fatalf("fenced write behind the outstanding request: %v, want errNotSent", err)
	}
	if v, err := readHolding0(context.Background(), c, 1, 2*time.Second); err != nil || v != 11 {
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
	_, err := readHolding0(context.Background(), c, 3, 100*time.Millisecond)
	asTimeout(t, err)

	start := time.Now()
	if err := writeSingleRegister(context.Background(), c, 1, 5, 79); err != nil {
		t.Fatalf("write after the silent request: %v", err)
	}
	if waited := time.Since(start); waited < 60*time.Millisecond || waited > time.Second {
		t.Fatalf("the write waited %v; want about one timeout (100 ms) for the silent request to expire", waited)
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
	_, err := readHolding0(context.Background(), c, 3, 100*time.Millisecond)
	asTimeout(t, err)
	if v, err := readHolding0(context.Background(), c, 1, 2*time.Second); err != nil || v != 11 {
		t.Fatalf("unit 1: %d, %v", v, err)
	}
	if len(c.outstanding) != 0 {
		t.Fatalf("outstanding %v after a later reply, want empty", c.outstanding)
	}
	start := time.Now()
	if err := writeSingleRegister(context.Background(), c, 1, 5, 80); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited > 50*time.Millisecond {
		t.Fatalf("the write waited %v with nothing outstanding", waited)
	}
}

// The idle check discards a late reply instead of calling it unsolicited.
func TestIdleCheckDiscardsALateReply(t *testing.T) {
	srv, c := gateway(t)
	srv.Unit(3).SetLatency(200 * time.Millisecond)
	_, err := readHolding0(context.Background(), c, 3, 100*time.Millisecond)
	asTimeout(t, err)
	time.Sleep(250 * time.Millisecond) // the late reply is in the socket
	if err := c.checkIdle(); err != nil {
		t.Fatalf("idle check with a late reply waiting: %v", err)
	}
	if len(c.discard) != 0 || len(c.outstanding) != 0 {
		t.Fatalf("discard %v outstanding %v after the idle check read the late reply", c.discard, c.outstanding)
	}
}

// A frame nothing asked for, while idle, is still unsolicited: it breaks
// the connection, as before #1531.
func TestIdleCheckUnsolicitedFrame(t *testing.T) {
	client, peer := net.Pipe()
	t.Cleanup(func() { client.Close(); peer.Close() })
	c := newTCPConn(client, 100*time.Millisecond)
	go func() { _, _ = peer.Write(appendFrame(nil, 9, 1, FCReadHoldingRegisters, []byte{2, 0, 1})) }()
	time.Sleep(20 * time.Millisecond)
	if err := c.checkIdle(); err == nil {
		t.Fatal("an unasked-for frame while idle passed the idle check")
	}
}

// A timeout partway through a reply keeps the bytes read so far: the rest
// completes the frame later, the late reply is discarded, and the next
// request reads its own answer. Without the buffer the stream desyncs.
func TestTimeoutMidFrameKeepsFraming(t *testing.T) {
	client, peer := net.Pipe()
	t.Cleanup(func() { client.Close(); peer.Close() })
	c := newTCPConn(client, 100*time.Millisecond)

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

	_, err := readHolding0(context.Background(), c, 1, 100*time.Millisecond)
	asTimeout(t, err)
	v, err := readHolding0(context.Background(), c, 1, time.Second)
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
