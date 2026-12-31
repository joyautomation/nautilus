package main

import (
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// A standby is in sync only when a takeover would go hot: with another body
// (same layout) or another VAR it says layout-differs, does not acknowledge
// (PEER_READY stays FALSE) and, back on the leader's program, is in sync
// again. An online edit the stream carries is no difference.
func TestPairStatusSaysTheStandbysSourceDiffers(t *testing.T) {
	r := newStreamRig(t, nil)
	lead := r.leader()
	stand := other(lead)
	ready := func(what string) {
		t.Helper()
		r.inSync(t, stand)
		pairWait(t, "PEER_READY "+what, 10*time.Second, func() bool { return r.nodes[lead].rt.PeerReady() })
	}
	ready("at the start")

	// reboot restarts the standby on main.
	reboot := func(main string) {
		t.Helper()
		r.nodes[stand].crash()
		old := r.files["main.st"]
		r.files["main.st"] = &fstest.MapFile{Data: []byte(main)}
		defer func() { r.files["main.st"] = old }()
		r.restart(stand)
	}
	differs := func(detail string, tasks int) {
		t.Helper()
		pairWait(t, "layout-differs: "+detail, 10*time.Second, func() bool {
			s := r.streamStatus(stand)
			return s != nil && s.State == "layout-differs" && strings.Contains(s.Detail, detail)
		})
		if s := r.streamStatus(stand); len(s.LayoutDiffers) != tasks {
			t.Errorf("layoutDiffers %v, want %d", s.LayoutDiffers, tasks)
		}
		pairWait(t, "PEER_READY FALSE", 10*time.Second, func() bool { return !r.nodes[lead].rt.PeerReady() })
		for end := time.Now().Add(3 * pairLease); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if r.nodes[lead].rt.PeerReady() {
				t.Fatal("PEER_READY TRUE with a standby a takeover would go cold on")
			}
		}
	}

	reboot(strings.Replace(streamMain, "Runs := Runs + 1;", "Runs := Runs + 2;", 1))
	differs("another source for tasks [main]", 0)
	if c := r.nodes[stand].m.stream.condition(); !strings.Contains(c, "another source") {
		t.Errorf("the cluster warning reads %q", c)
	}

	reboot(strings.Replace(streamMain, "VAR RETAIN Runs : DINT; END_VAR", "VAR RETAIN Runs : DINT; END_VAR\nVAR Extra : REAL; END_VAR", 1))
	differs("another program", 1)

	reboot(streamMain)
	ready("after the redeploy")

	r.writeStream(t, lead, 1, 2, 3, "edited")
	r.shadowed(t, lead)
	for end := time.Now().Add(3 * pairLease); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if s := r.streamStatus(stand); s.State != "in-sync" {
			t.Fatalf("after an online edit on the leader: %s (%s)", s.State, s.Detail)
		}
	}
	ready("after an online edit")

	// The documented upgrade: update the standby, then stop the leader. A
	// standby that has stopped acknowledging still takes over, cold.
	reboot(strings.Replace(streamMain, "Runs := Runs + 1;", "Runs := Runs + 2;", 1))
	differs("another source for tasks [main]", 0)
	r.nodes[lead].crash()
	if got := r.leader(); got != stand {
		t.Fatalf("after stopping the leader: leader %q, want %s", got, stand)
	}
	pairWait(t, "the new leader's takeover report", 5*time.Second, func() bool {
		s := r.streamStatus(stand)
		return s != nil && s.Takeover != ""
	})
	// It had acknowledged nothing, so the voters say behind: the report
	// names the cause.
	if s := r.streamStatus(stand); s.Takeover != "cold" || !strings.Contains(s.TakeoverCold, "tasks [main] run another source here than the old leader ran") {
		t.Errorf("takeover %q (%s), want cold for another source", s.Takeover, s.TakeoverCold)
	}
}
