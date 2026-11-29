package leader

import (
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/k8sapi"
)

// RED-017: the default lease is 4 s, the bound on failover, and a replica
// (leader or standby) decides every 1 s.
func TestDefaultLeaseIs4sAndReplicasTickEvery1s(t *testing.T) {
	fresh := newWithClient(&k8sapi.Client{Namespace: "testns"}, "lease", "pod-a", "")
	if fresh.duration != 4*time.Second {
		t.Errorf("default lease duration = %v, want 4s", fresh.duration)
	}
	if got := fresh.tickEvery(); got != time.Second {
		t.Errorf("tick = %v, want 1s", got)
	}
	if got := newStandalone("lease", "pod-a", "").duration; got != 4*time.Second {
		t.Errorf("standalone lease duration = %v, want 4s", got)
	}
}
