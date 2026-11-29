package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/joyautomation/nautilus/leader"
)

// HST-013: /api/history* goes to the historian on any replica. A standby
// answers it itself (the archive is not the leader's tag store) instead of
// forwarding it to the leader, and the leader does the same.
func TestHistoryProxiedOnLeaderAndStandby(t *testing.T) {
	var histPath string
	hist := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		histPath = r.URL.Path + "?" + r.URL.RawQuery
		w.Write([]byte(`{}`))
	}))
	defer hist.Close()
	leaderHit := false
	lead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaderHit = true
		w.WriteHeader(200)
	}))
	defer lead.Close()

	for name, st := range map[string]leader.Status{
		"leader":  {Mode: "cluster", Pod: "plc-0", Leader: "plc-0", IsLeader: true},
		"standby": {Mode: "cluster", Pod: "plc-1", Leader: "plc-0", LeaderAddr: standbyAddr(lead)},
	} {
		histPath, leaderHit = "", false
		srv := New(newTestRuntime(t), Options{HistorianURL: hist.URL, Cluster: fakeCluster{status: st}})
		for _, p := range []string{"/api/history/span?tag=A", "/api/history?tag=A"} {
			histPath = ""
			rec := call(t, srv, "GET", p, "")
			if rec.Code != http.StatusOK || histPath == "" {
				t.Fatalf("%s %s: %d, historian saw %q; want 200 via the historian", name, p, rec.Code, histPath)
			}
		}
		if leaderHit {
			t.Errorf("%s: /api/history was forwarded to the leader", name)
		}
	}
}
