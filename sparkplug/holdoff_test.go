// holdoff_test.go: a second client on the node's MQTT client id takes the
// session each time it connects. The node must not answer at once every
// time (two nodes on one id would storm the broker), says so once, and goes
// back to reconnecting at once after a session that lasts.

package sparkplug

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	mqttsrv "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
)

// kickHook hands the test each session the edge node establishes, to end it
// as a broker does when another client connects with the same id.
type kickHook struct {
	mqttsrv.HookBase
	sessions chan *mqttsrv.Client
}

func (h *kickHook) ID() string           { return "kick" }
func (h *kickHook) Provides(b byte) bool { return b == mqttsrv.OnSessionEstablished }

func (h *kickHook) OnSessionEstablished(cl *mqttsrv.Client, _ packets.Packet) {
	if cl.ID == "Plant-Edge1" {
		h.sessions <- cl
	}
}

// next waits for the node's next session.
func (h *kickHook) next(t *testing.T) *mqttsrv.Client {
	t.Helper()
	select {
	case cl := <-h.sessions:
		return cl
	case <-time.After(5 * time.Second):
		t.Fatal("the node did not connect")
		return nil
	}
}

// kick ends cl once the node has birthed on it, and returns the node's next
// session and how long it stayed away.
func (h *kickHook) kick(t *testing.T, n *Node, cl *mqttsrv.Client) (*mqttsrv.Client, time.Duration) {
	t.Helper()
	waitFor(t, "the node to birth", func() bool { return n.Status().Born })
	start := time.Now()
	cl.Stop(errors.New("taken over"))
	next := h.next(t)
	return next, time.Since(start)
}

// shortHolds makes the hold-off fast enough to test: 400 ms doubling to
// 1.6 s, forgotten after a 4 s session.
func shortHolds(n *Node) {
	n.hold.base, n.hold.max, n.hold.stable = 400*time.Millisecond, 1600*time.Millisecond, 4*time.Second
}

func TestSessionsThatDoNotLastAreHeldOff(t *testing.T) {
	hook := &kickHook{sessions: make(chan *mqttsrv.Client, 64)}
	addr := testBroker(t, hook)
	buf, log := newLogBuf()
	n, _ := startProxiedNode(t, addr, Config{Log: log}, shortHolds)
	const said = "another client is probably using this MQTT client id"

	// atOnce is under the first hold (300 ms with its jitter).
	const atOnce = 250 * time.Millisecond
	cl, away := hook.kick(t, n, hook.next(t))
	if away > atOnce {
		t.Errorf("first loss: away %v, want a reconnect at once", away)
	}
	// Each floor is the hold less its jitter.
	for i, floor := range []time.Duration{300, 600, 1200, 1200} {
		floor *= time.Millisecond
		cl, away = hook.kick(t, n, cl)
		if away < floor {
			t.Errorf("loss %d: away %v, want at least %v", i+2, away, floor)
		}
		if away > 3*time.Second {
			t.Errorf("loss %d: away %v, want the hold capped at 1.6s", i+2, away)
		}
	}
	if got := strings.Count(buf.String(), said); got != 1 {
		t.Errorf("reported %d times, want once", got)
	}
	for line := range strings.Lines(buf.String()) {
		if strings.Contains(line, said) && !strings.Contains(line, "clientID=Plant-Edge1") {
			t.Errorf("the report does not name the client id: %s", line)
		}
	}

	// A session longer than any hold but shorter than stable is still short:
	// with two nodes on one id, that is how long the other one stays away.
	time.Sleep(2200 * time.Millisecond)
	if cl, away = hook.kick(t, n, cl); away < 1200*time.Millisecond {
		t.Errorf("after a 2.2s session: away %v, want it still held off", away)
	}

	// A session that lasts clears it, and a new run of short ones is
	// reported again.
	time.Sleep(4200 * time.Millisecond)
	if cl, away = hook.kick(t, n, cl); away > atOnce {
		t.Errorf("after a lasting session: away %v, want a reconnect at once", away)
	}
	for range 3 {
		cl, _ = hook.kick(t, n, cl)
	}
	if got := strings.Count(buf.String(), said); got != 2 {
		t.Errorf("reported %d times after a second run, want 2", got)
	}

	// A lasting session the node ends itself (a primary host gone offline)
	// clears the count too: the loss after it is a first one.
	waitFor(t, "the node to birth", func() bool { return n.Status().Born })
	time.Sleep(4200 * time.Millisecond)
	n.mu.Lock()
	cur := n.cli
	n.mu.Unlock()
	n.newSession(cur, true, 0)
	cl = hook.next(t)
	cl, away = hook.kick(t, n, cl)
	if away > atOnce {
		t.Errorf("after a lasting session the node ended: away %v, want a reconnect at once", away)
	}
	if _, away = hook.kick(t, n, cl); away < 300*time.Millisecond {
		t.Errorf("the second loss after it: away %v, want it held off", away)
	}
	waitFor(t, "the node to stay born", func() bool { return n.Status().Born })
}

// Stop during a hold returns at once, and the held connect never happens.
func TestStopDuringAHoldOff(t *testing.T) {
	hook := &kickHook{sessions: make(chan *mqttsrv.Client, 64)}
	addr := testBroker(t, hook)
	n, _ := startProxiedNode(t, addr, Config{Log: slog.New(slog.DiscardHandler)}, func(n *Node) {
		n.hold.base, n.hold.max = time.Second, time.Second
	})
	cl, _ := hook.kick(t, n, hook.next(t))
	waitFor(t, "the node to birth", func() bool { return n.Status().Born })
	held := n.client()
	cl.Stop(errors.New("taken over"))
	waitFor(t, "the held session", func() bool { return n.client() != held })

	start := time.Now()
	n.Stop()
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Errorf("Stop took %v during a hold", d)
	}
	select {
	case <-hook.sessions:
		t.Error("the node connected after Stop")
	case <-time.After(1500 * time.Millisecond):
	}
}

// With two nodes on one id, a session lasts as long as the other node holds
// off: if the longest hold (with its jitter) reached stableAfter, each would
// count that as a lasting session and the storm would start again.
func TestALastingSessionOutlastsTheLongestHoldOff(t *testing.T) {
	if longest := holdMax * 5 / 4; stableAfter <= longest {
		t.Errorf("stableAfter %v must exceed the longest hold-off %v", stableAfter, longest)
	}
}
