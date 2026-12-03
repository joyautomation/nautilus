package main

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/server"
)

// Opt-in failback end to end on the pair rig (#710 d2, pairfailback.go).

// A switchover is refused to a standby that does not reach a field driver
// the leader has connected, naming it; a driver the standby cannot see
// ("waiting") is skipped. switch_ignores_io_reach turns it red.
func TestPairSwitchoverRefusedForAStandbyThatDoesNotReach(t *testing.T) {
	r := newSwitchRig(t)
	lead := r.leader()
	stand := other(lead)
	r.switchReady(t, lead)
	r.nodes[lead].m.setIOStatus(func() []server.DriverStatus {
		return []server.DriverStatus{
			{Kind: "modbus", Name: "pump1", State: "connected"},
			{Kind: "ethernet-ip", Name: "rack", State: "connected"},
		}
	})
	r.nodes[stand].m.setIOStatus(func() []server.DriverStatus {
		return []server.DriverStatus{{Kind: "ethernet-ip", Name: "rack", State: "waiting"}}
	})
	code, ans := r.switchover(t, lead)
	if code != http.StatusConflict || ans.Outcome != "refused" || !strings.Contains(ans.Error, "does not reach modbus pump1") || strings.Contains(ans.Error, "rack") {
		t.Fatalf("switchover: %d %q %q, want 409 refused naming modbus pump1 only", code, ans.Outcome, ans.Error)
	}
	if got := r.leader(); got != lead {
		t.Fatalf("a refused switchover moved the lead to %s", got)
	}
}

// newFailbackRig is the switchover rig with redundancy.failback preferring
// a, after 5 s (ten 500 ms leases).
func newFailbackRig(t *testing.T) *pairRig {
	t.Helper()
	testPairAPIToken = "api-secret"
	t.Cleanup(func() { testPairAPIToken = "" })
	after := project.Duration(5 * time.Second)
	return newHotPairRig(t, func(_ string, p *project.Project) {
		p.Redundancy.Failback = &project.FailbackConfig{Prefer: "a", After: &after}
	})
}

// failback suspends or resumes on n.
func (r *pairRig) failback(t *testing.T, n string, suspend bool) {
	t.Helper()
	body := `{"suspend":false}`
	if suspend {
		body = `{"suspend":true,"why":"test"}`
	}
	if code, b := r.authed(n, http.MethodPost, "/api/cluster/failback", body); code != http.StatusOK {
		t.Fatalf("failback suspend=%v on %s: %d %s", suspend, n, code, b)
	}
}

// The pair fails back to a, hot, once a has been ready for after; a
// manual switchover away from a suspends it, carried to b in the final
// image, and b does not fail back until an operator resumes.
func TestPairFailbackIsHotAndAManualSwitchoverSuspends(t *testing.T) {
	r := newFailbackRig(t)
	if r.leader() == "b" {
		r.switchReady(t, "b")
		r.waitNewLeader(t, "a", 20*time.Second)
	}
	// a leads. A manual switchover away from it that aborts (no final
	// acknowledgement) leaves failback on (failback_abort_keeps_suspend).
	r.set(t, "a", "Mode", 5)
	r.switchReady(t, "a")
	r.nodes["a"].m.stream.finalAckHold.Store(true)
	code, ans := r.switchover(t, "a")
	r.nodes["a"].m.stream.finalAckHold.Store(false)
	if ans.Outcome != "aborted" {
		t.Fatalf("held switchover: %d %+v, want aborted", code, ans)
	}
	if f := r.streamStatus("a").Failback; f == nil || f.Suspended {
		t.Fatalf("a's failback after an aborted switchover: %+v, want on", f)
	}
	// One that hands over suspends it.
	r.switchReady(t, "a")
	if code, ans := r.readySwitchover(t, "a"); code != http.StatusOK || ans.Outcome != "done" {
		t.Fatalf("switchover: %d %+v", code, ans)
	}
	r.waitNewLeader(t, "b", 5*time.Second)
	pairWait(t, "b's takeover cause", 5*time.Second, func() bool { return r.streamStatus("b").TakeoverCause != "" })
	if c := r.streamStatus("b").TakeoverCause; c != causeSwitchover {
		t.Errorf("b's takeover cause after the manual switchover %q, want %q", c, causeSwitchover)
	}
	pairWait(t, "b's failback status", 5*time.Second, func() bool {
		s := r.streamStatus("b")
		return s != nil && s.Failback != nil
	})
	if f := r.streamStatus("b").Failback; !f.Suspended || !strings.Contains(f.Why, "manual switchover") {
		t.Fatalf("b's failback after the manual switchover: %+v, want suspended (carried from a)", f)
	}
	r.switchReady(t, "b")
	time.Sleep(6 * time.Second) // past after: no failback while suspended
	if got := r.leader(); got != "b" {
		t.Fatalf("failed back to %s while suspended", got)
	}

	// Resumed (asked on the standby: forwarded to b), it fails back hot.
	// The clock starts before the ask: b starts its after (5 s) when the
	// forwarded resume reaches it, before the answer is back here (#1120).
	// a's takeover hook is held back: the runtime's report is out before
	// it runs (on its own goroutine), and a's last cause is still its
	// first lead's, "start". What a reader sees meanwhile is the failback's
	// cause, with the failback's time (#1120): takeover_cause_from_hook
	// turns it red, and so does switch_ask_kept_late (the ask's label must
	// be here before the report is out: the first reader settles the cause).
	a := r.nodes["a"]
	jr := &recJournal{}
	a.m.SetJournal(jr)
	prior := a.rt.LastTakeover().At
	parked, release := make(chan struct{}), make(chan struct{})
	var first, once sync.Once
	unpark := func() { once.Do(func() { close(release) }) }
	t.Cleanup(unpark)
	hold := func() { first.Do(func() { close(parked); <-release }) }
	a.m.stream.beforeTookOver.Store(&hold)
	t0 := time.Now()
	r.failback(t, "a", false)
	stopped := 0
	pairWait(t, "the failback to a", 20*time.Second, func() bool {
		if c := r.count("b"); c > stopped {
			stopped = c
		}
		return a.m.q.IsLeader() && a.rt.Leading()
	})
	t.Logf("failback %s after the resume (after 5 s)", time.Since(t0).Round(100*time.Millisecond))
	if time.Since(t0) < 5*time.Second {
		t.Fatalf("failed back %s after the resume, before after (5 s)", time.Since(t0))
	}
	select {
	case <-parked:
	case <-time.After(5 * time.Second):
		t.Fatal("a's takeover hook never ran")
	}
	rep := a.rt.LastTakeover()
	if !rep.At.After(prior) {
		t.Fatalf("a's takeover report %v, not newer than its first lead's %v", rep.At, prior)
	}
	if c := r.streamStatus("a").TakeoverCause; c != causeFailback {
		t.Errorf("a's takeover cause before its hook ran %q, want %q (takeover_cause_from_hook, switch_ask_kept_late)", c, causeFailback)
	}
	folder := (&redundancyMetrics{
		role: func() string { return "leader" }, peer: func() string { return "sending" },
		takeover: a.m.stream.lastTakeover,
		hold:     func() (bool, time.Duration, time.Duration) { return false, 0, 0 },
		now:      time.Now,
	}).metrics()
	for _, m := range folder {
		switch m.Name {
		case "Redundancy/LastSwitchoverAt":
			if m.Value != rep.At.UnixMilli() {
				t.Errorf("Redundancy/LastSwitchoverAt %v, want the failback's %v", m.Value, rep.At.UnixMilli())
			}
		case "Redundancy/LastSwitchoverReason":
			if m.Value != causeFailback {
				t.Errorf("Redundancy/LastSwitchoverReason %v with the failback's time, want %q (takeover_cause_from_hook, switch_ask_kept_late)", m.Value, causeFailback)
			}
		}
	}
	// The hook, run after a reader settled the cause, journals the
	// failback with it.
	unpark()
	var entry map[string]any
	pairWait(t, "the failback's takeover in a's journal", 5*time.Second, func() bool {
		for _, e := range jr.entries() {
			if e.Action == "redundancy.takeover" && fmt.Sprint(e.Detail["term"]) == fmt.Sprint(rep.Term) {
				entry = e.Detail
				return true
			}
		}
		return false
	})
	if entry["cause"] != causeFailback {
		t.Errorf("a's journalled takeover %v, want cause %q", entry, causeFailback)
	}
	if s := r.streamStatus("a"); s.Takeover != "hot" {
		t.Fatalf("failback takeover %q (%s), want hot", s.Takeover, s.TakeoverCold)
	}
	if c := r.streamStatus("a").TakeoverCause; c != causeFailback {
		t.Errorf("a's takeover cause after the failback %q, want %q (switch_by_dropped)", c, causeFailback)
	}
	if got := r.get("a", "Mode"); got != "5" {
		t.Errorf("Mode after the failback = %s, want the operator's 5", got)
	}
	if got := r.count("a"); got < stopped {
		t.Errorf("Count after the failback = %d, below b's last %d: scans repeated", got, stopped)
	}
	if f := r.streamStatus("a").Failback; f == nil || f.Suspended {
		t.Fatalf("a's failback after the failback: %+v, want on", f)
	}
}

// A suspend is in the leader's retain file when the command answers, not
// only at the next periodic save (Fable on d2); a bare POST is refused,
// not read as a resume. failback_suspend_not_saved turns it red.
func TestPairFailbackSuspendIsSavedBeforeTheAnswer(t *testing.T) {
	r := newFailbackRig(t)
	lead := r.leader()
	if code, b := r.authed(lead, http.MethodPost, "/api/cluster/failback", `{}`); code != http.StatusBadRequest {
		t.Fatalf("a POST without suspend: %d %s, want 400", code, b)
	}
	r.failback(t, lead, true)
	st := readRetain(t, r.retainFile(lead))
	if st.Failback == nil || !st.Failback.Suspended {
		t.Fatalf("the leader's retain file after the answer holds %+v, want the suspend", st.Failback)
	}
}

// A failback's leader refuses a standby whose manifest prefers another
// controller (or sets no failback): one manifest rolled out to one
// controller only. failback_ignores_prefer_mismatch turns it red.
func TestPairFailbackRefusesAStandbyThatPrefersOtherwise(t *testing.T) {
	testPairAPIToken = "api-secret"
	t.Cleanup(func() { testPairAPIToken = "" })
	after := project.Duration(5 * time.Second)
	r := newHotPairRig(t, func(n string, p *project.Project) {
		if n == "b" { // only b has failback
			p.Redundancy.Failback = &project.FailbackConfig{Prefer: "a", After: &after}
		}
	})
	if r.leader() == "a" {
		r.switchReady(t, "a")
		if code, ans := r.readySwitchover(t, "a"); code != http.StatusOK || ans.Outcome != "done" {
			t.Fatalf("switchover: %d %+v", code, ans)
		}
		r.waitNewLeader(t, "b", 5*time.Second)
	}
	r.switchReady(t, "b")
	pairWait(t, "b's failback to wait on the prefer mismatch", 10*time.Second, func() bool {
		f := r.streamStatus("b").Failback
		return f != nil && strings.Contains(f.NotReady, "failback.prefer")
	})
	time.Sleep(6 * time.Second) // past after
	if got := r.leader(); got != "b" {
		t.Fatalf("failed back to %s, whose manifest sets no failback", got)
	}
}
