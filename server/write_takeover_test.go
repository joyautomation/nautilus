package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/leader"
	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
)

// leaseFlag is a Termed coordinator a test flips: the lease and its term.
type leaseFlag struct {
	lead atomic.Bool
	term atomic.Uint64
}

func (f *leaseFlag) IsLeader() bool { return f.lead.Load() }
func (f *leaseFlag) Term() uint64   { return f.term.Load() }

// A pair's new leader answers a client write it takes between its lease and
// its runtime's takeover with 503 and Retry-After, not a 204 the takeover's
// retained load then undoes; the client's retry after the takeover lands
// and stays (#1788). A force and a parameter import in that window are
// refused the same way. QUORUM_MUT=write_before_takeover turns it red: 204,
// then the store's 11.
func TestAWriteBeforeTheTakeoverAnswers503AndTheRetrySticks(t *testing.T) {
	store := &subStore{st: retain.State{Tags: map[string]any{"SP": 11.0}}}
	coord := &leaseFlag{}
	coord.lead.Store(true)
	coord.term.Store(1)
	rt, err := runtime.New(runtime.Options{
		Program: testProgram, Driver: nio.NewMemory(), Retain: store, Coordinator: coord,
		Inputs: []string{"Level"}, Outputs: []string{"Out"},
		Seed: nio.Values{"Level": 40.0, "Out": 0.0},
		Tags: []runtime.TagDef{runtime.Setpoint("SP", 65.0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(rt, Options{OnlineEdits: true})

	// The lease is held; the takeover runs at the next scan.
	rec := postTag(t, srv, `{"name":"SP","value":22}`)
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		rt.Scan()
		t.Fatalf("a write before the takeover: %d %q (Retry-After %q), then SP read %v after the takeover; want 503 with Retry-After",
			rec.Code, rec.Body, rec.Header().Get("Retry-After"), rt.Tags().Real("SP"))
	}
	if rec := call(t, srv, "POST", "/api/forces", `{"name":"SP","value":33}`); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("a force before the takeover: %d %s, want 503 with Retry-After", rec.Code, rec.Body)
	}
	if rec := call(t, srv, "POST", "/api/parameters/import", `{"version":1,"parameters":{"SP":44}}`); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("a parameter import before the takeover: %d %s, want 503 with Retry-After", rec.Code, rec.Body)
	}
	// An online edit and a rollback: the takeover replays the store's
	// programs. A dry run changes nothing and is answered.
	edit, _ := json.Marshal(map[string]any{"source": strings.Replace(testProgram, "Out := SP - Level;", "Out := SP + Level;", 1)})
	if rec := call(t, srv, "PUT", "/api/program", string(edit)); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("an online edit before the takeover: %d %s, want 503 with Retry-After", rec.Code, rec.Body)
	}
	if rec := call(t, srv, "POST", "/api/program/rollback", ""); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("a rollback before the takeover: %d %s, want 503 with Retry-After", rec.Code, rec.Body)
	}
	dry, _ := json.Marshal(map[string]any{"source": testProgram, "dryRun": true})
	if rec := call(t, srv, "PUT", "/api/program", string(dry)); rec.Code != http.StatusOK {
		t.Errorf("a dry-run edit before the takeover: %d %s, want 200", rec.Code, rec.Body)
	}

	rt.Scan() // the takeover loads the store
	if got := rt.Tags().Real("SP"); got != 11.0 {
		t.Fatalf("SP = %v after the takeover, want the store's 11", got)
	}
	if rec := postTag(t, srv, `{"name":"SP","value":22}`); rec.Code != http.StatusNoContent {
		t.Fatalf("the retry after the takeover: %d %s", rec.Code, rec.Body)
	}
	if rec := call(t, srv, "PUT", "/api/program", string(edit)); rec.Code != http.StatusOK {
		t.Errorf("the online edit after the takeover: %d %s", rec.Code, rec.Body)
	}
	rt.Scan()
	if got := rt.Tags().Real("SP"); got != 22.0 {
		t.Fatalf("SP = %v a scan after the retry, want 22", got)
	}
}

// A single controller (no coordinator) is not gated: a write before its
// first scan is answered 204 and stands (#531's order: LoadRetained, the
// server, then the scans).
func TestASingleControllersWriteBeforeTheFirstScanIs204(t *testing.T) {
	store := &subStore{st: retain.State{Tags: map[string]any{"SP": 11.0}}}
	rt, err := runtime.New(runtime.Options{
		Program: testProgram, Driver: nio.NewMemory(), Retain: store,
		Inputs: []string{"Level"}, Outputs: []string{"Out"},
		Seed: nio.Values{"Level": 40.0, "Out": 0.0},
		Tags: []runtime.TagDef{runtime.Setpoint("SP", 65.0)},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.LoadRetained()
	srv := New(rt)
	if rec := postTag(t, srv, `{"name":"SP","value":22}`); rec.Code != http.StatusNoContent {
		t.Fatalf("a write before the first scan: %d %s", rec.Code, rec.Body)
	}
	rt.Scan()
	rt.Scan()
	if got := rt.Tags().Real("SP"); got != 22.0 {
		t.Fatalf("SP = %v after the first scans, want the write's 22", got)
	}
}

// A standby that knows no leader, and a lease holder whose gate is closed,
// refuse a write with 503 and Retry-After, so a client of a pair tries
// again as it does for a leader whose takeover has not run (#1788).
func TestAPairsOtherWriteRefusalsSayRetryAfter(t *testing.T) {
	held := leader.Status{Mode: "quorum", Pod: "a", Leader: "a", LeaderAddr: "10.0.0.7:8086"}
	for name, st := range map[string]leader.Status{"no leader known": electing, "lease held, gate closed": held} {
		srv := New(newTestRuntime(t))
		srv.cluster = fakeCluster{status: st}
		rec := postTag(t, srv, `{"name":"SP","value":22}`)
		if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
			t.Errorf("%s: %d %s (Retry-After %q), want 503 with Retry-After", name, rec.Code, rec.Body, rec.Header().Get("Retry-After"))
		}
	}
}
