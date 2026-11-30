package host

import (
	"testing"
	"time"

	"github.com/joyautomation/nautilus/sparkplug/internal/linkcut"
)

// A broker connection that drops is counted and its reason kept, so a link
// that flaps (a both: host tears a stalled one down on purpose) shows in
// Status.
func TestLinkLossIsCountedWithItsReason(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	px := linkcut.New(t, addr)
	d := newReadyDriver(t, px.Addr(), "h-linkloss", time.Hour)
	startReady(t, d)
	waitConnected(t, d)
	if st := d.Status(); st.LinkLosses != 0 || st.LastLinkLoss != "" {
		t.Fatalf("losses before any cut: %d %q", st.LinkLosses, st.LastLinkLoss)
	}
	px.Cut()
	waitDisconnected(t, d)
	st := d.Status()
	if st.LinkLosses != 1 || st.LastLinkLoss == "" {
		t.Fatalf("after one cut: losses %d reason %q, want 1 and a reason", st.LinkLosses, st.LastLinkLoss)
	}
}
