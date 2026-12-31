package sparkplug

import (
	"math/rand/v2"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// A broker gives an MQTT client id to one connection: the next CONNECT with
// it closes the one before. So two nodes with one id (a project copied to a
// second box, say) each lose the session the moment the other connects, and
// reconnecting at once would trade it back and forth as fast as the broker
// answers. The node cannot tell this from any other loss (MQTT 3.1.1 gives
// no reason), but it can see that its sessions do not last: after a second
// short one in a row, each next connect is held off, twice as long every
// time up to holdMax, until a session lasts stableAfter again.

const (
	// holdBase is the first hold-off; holdMax the longest.
	holdBase = time.Second
	holdMax  = 30 * time.Second
	// stableAfter is how long a session must last for the next loss to be a
	// fresh one. It must exceed holdMax and its jitter: with two nodes on
	// one id, a session lasts as long as the other holds off.
	stableAfter = time.Minute
	// sharedIDAfter is how many short sessions in a row are reported.
	sharedIDAfter = 3
)

type holdoff struct {
	base, max, stable time.Duration

	// All under Node.mu.
	up    time.Time // when the current session connected; zero until then
	short int       // short sessions in a row
	timer *time.Timer
}

// lost records that the current session ended on its own. It returns how
// long to hold off the next connect, and how many sessions in a row have
// been short. Callers hold Node.mu.
func (h *holdoff) lost() (wait time.Duration, short int) {
	if h.lasted() {
		h.short = 0
	} else {
		h.short++
	}
	if h.short < 2 {
		return 0, h.short
	}
	wait = h.base
	for i := 2; i < h.short && wait < h.max; i++ {
		wait *= 2
	}
	wait = min(wait, h.max)
	// ±25%: two nodes on one id run the same code and must not stay in step.
	return wait*3/4 + rand.N(wait/2+1), h.short
}

func (h *holdoff) lasted() bool {
	return !h.up.IsZero() && time.Since(h.up) >= h.stable
}

// ended forgets the current session. One that lasted clears the count,
// however it ended: the node also ends sessions itself (a primary host gone
// offline), and those never reach lost. Callers hold Node.mu.
func (h *holdoff) ended() {
	if h.lasted() {
		h.short = 0
	}
	h.up = time.Time{}
}

// connectAfter connects cli, the client of the session newSession just made,
// once wait has passed. It does nothing if Stop has begun or that session has
// been replaced by then; Stop does not wait out the hold.
func (n *Node) connectAfter(cli mqtt.Client, wait time.Duration) {
	// Not waited on: with connect retry the token completes only once the
	// broker accepts, and Stop must not wait that long. onConnect births.
	if wait <= 0 {
		cli.Connect()
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.hold.timer = time.AfterFunc(wait, func() {
		if !n.beginInflight() {
			return
		}
		defer n.inflight.Done()
		n.mu.Lock()
		current := n.cli == cli
		n.mu.Unlock()
		if current {
			cli.Connect()
		}
	})
}
