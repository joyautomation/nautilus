package main

import (
	"testing"

	"github.com/joyautomation/nautilus/internal/project"
)

// RED-025: the identity /api/cluster reports is POD_NAME, and the address a
// standby proxies to is POD_IP joined with the API's port.
func TestClusterIdentityComesFromPodNameAndPodIP(t *testing.T) {
	t.Setenv("POD_NAME", "plc-2")
	t.Setenv("POD_IP", "10.1.2.3")
	proj := &project.Project{Redundancy: &project.RedundancyConfig{}}
	el, _, err := electorFor(proj, "0.0.0.0:8080", "")
	if err != nil {
		t.Fatal(err)
	}
	st := el.Status()
	if st.Pod != "plc-2" {
		t.Errorf("Status.Pod = %q, want POD_NAME plc-2", st.Pod)
	}
	if st.LeaderAddr != "10.1.2.3:8080" {
		t.Errorf("proxy target = %q, want POD_IP:port 10.1.2.3:8080", st.LeaderAddr)
	}
}

// Without POD_IP there is no proxy target (standalone has nobody to proxy to).
func TestNoPodIPMeansNoProxyTarget(t *testing.T) {
	t.Setenv("POD_NAME", "plc-2")
	t.Setenv("POD_IP", "")
	if got := selfAddr("0.0.0.0:8080"); got != "" {
		t.Errorf("selfAddr without POD_IP = %q, want empty", got)
	}
}
