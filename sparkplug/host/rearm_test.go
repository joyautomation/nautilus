package host

// An operator who writes a tag again at the value it holds asks for it
// again (runtime/rearm.go): the runtime names the tag through ForgetOutput
// before the push, and the host sends the value once more, as a new command
// with an age of its own.

import (
	"strings"
	"testing"
	"time"
)

// repress is what the runtime does for an operator's write of the value the
// tag holds: forget, then the push.
func (h *ageHost) repress(t *testing.T, v float64) {
	t.Helper()
	h.ForgetOutput("W6_PLC1_Pump_SpeedSP")
	writeSpeed(t, h.Driver, v)
}

// Pressing STOP again: a command that expired while the site was dark is sent
// when the operator writes it again, and that write has its own age: it is
// parked, does not expire at once, and goes out at the birth, once, however
// often it was pressed meanwhile. Nothing else counts as expired.
func TestRepressSendsAnExpiredCommandAgain(t *testing.T) {
	h := startAgeHost(t, "h-repress", nil, nil)
	h.die()
	writeSpeed(t, h.Driver, 33)
	waitQueuedOnW6(t, h.Driver, 1)
	h.clock.advance(200 * time.Second)
	h.wantExpired(t, 1)

	writeSpeed(t, h.Driver, 33) // the program's value again: no command
	h.flushWrites()
	if n := h.Status().QueuedWrites; n != 0 {
		t.Fatalf("%d commands parked for the same value handed again, want none", n)
	}

	h.repress(t, 33)
	h.repress(t, 33) // pressed twice before the site is back
	waitQueuedOnW6(t, h.Driver, 1)
	h.clock.advance(8 * time.Second)
	h.expireCommands()
	h.birth()
	h.wantCommands(t, "the re-press goes out once, at the birth, 8 s into its own age", 33)
	h.wantExpired(t, 1)
	if n := strings.Count(h.log.String(), "commands expired"); n != 1 {
		t.Fatalf("%d expiry lines, want the one for the first 33:\n%s", n, h.log.String())
	}

	h.repress(t, 33) // the site holds 33 now: the press is still a command
	h.wantCommands(t, "a re-press of what the site holds", 33, 33)
	writeSpeed(t, h.Driver, 33)
	h.wantCommands(t, "the program's same value is no command", 33, 33)
}

// Between the forget and the push that follows it, what is held for the tag
// keeps its age record: a sweep then drops nothing as an orphan, and the
// push's value replaces it.
func TestHeldValueSurvivesTheForgetUntilThePush(t *testing.T) {
	h := startAgeHost(t, "h-repress-window", nil, nil)
	h.die()
	writeSpeed(t, h.Driver, 33)
	waitQueuedOnW6(t, h.Driver, 1)
	h.ForgetOutput("W6_PLC1_Pump_SpeedSP")
	h.expireCommands()
	if st := h.Status(); st.WriteExpired != 0 || st.QueuedWrites != 1 {
		t.Fatalf("after a forget and a sweep: %d expired, %d queued; want 0 and the 33 still parked", st.WriteExpired, st.QueuedWrites)
	}
	writeSpeed(t, h.Driver, 33)
	waitQueuedOnW6(t, h.Driver, 1)
	h.birth()
	h.wantCommands(t, "the 33, once", 33)
	h.wantExpired(t, 0)
}
