package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// leaseHeldNoScan is a lease held in term 1, before any scan: the takeover is
// still to run.
func leaseHeldNoScan() *leaseFlag {
	c := &leaseFlag{}
	c.lead.Store(true)
	c.term.Store(1)
	return c
}

func want503(t *testing.T, what string, rec *httptest.ResponseRecorder) {
	t.Helper()
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("%s before the takeover: %d %s (Retry-After %q), want 503 with Retry-After", what, rec.Code, rec.Body, rec.Header().Get("Retry-After"))
	}
}

// An activation and an SFC command on a pair's new leader before its
// takeover answer 503 with Retry-After (#1788): the takeover replays the
// store's programs and resets the frames, so either, answered done now,
// would be undone. A dry-run activation changes nothing and is answered.
// After the takeover each lands.
func TestAnActivationAndAnSFCCommandBeforeTheTakeoverAnswer503(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program: testProgram, Driver: nio.NewMemory(), Coordinator: leaseHeldNoScan(),
		Inputs: []string{"Level"}, Outputs: []string{"Out"},
		Seed: nio.Values{"Level": 40.0, "SP": 65.0, "Out": 0.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := testHistory()
	srv := New(rt, Options{OnlineEdits: true, History: func() *ProgramHistory { return h }, SourcesAt: sourcesFromHistory(h)})
	want503(t, "an activation", call(t, srv, "POST", "/api/program/activate", `{"sha":"bbbb111"}`))
	if rt.Program().Source() != testProgram {
		t.Fatal("a refused activation swapped the program")
	}
	if rec := call(t, srv, "POST", "/api/program/activate", `{"sha":"bbbb111","dryRun":true}`); rec.Code != http.StatusOK {
		t.Errorf("a dry-run activation before the takeover: %d %s, want 200", rec.Code, rec.Body)
	}
	rt.Scan()
	if rec := call(t, srv, "POST", "/api/program/activate", `{"sha":"bbbb111"}`); rec.Code != http.StatusOK || rt.Program().Source() != oldTestProgram {
		t.Errorf("the activation after the takeover: %d %s", rec.Code, rec.Body)
	}

	chart, err := runtime.New(runtime.Options{Program: chartProgram, Coordinator: leaseHeldNoScan(), Tags: []runtime.TagDef{runtime.Setpoint("Go", false)}})
	if err != nil {
		t.Fatal(err)
	}
	cs := New(chart)
	want503(t, "an SFC transition", call(t, cs, "POST", "/api/sfc/transition", `{"transition":"Start"}`))
	want503(t, "an SFC step", call(t, cs, "POST", "/api/sfc/step", `{"step":"Fill","pou":"Batch"}`))
	chart.Scan()
	if rec := call(t, cs, "POST", "/api/sfc/transition", `{"transition":"Start"}`); rec.Code != http.StatusOK {
		t.Errorf("the SFC transition after the takeover: %d %s", rec.Code, rec.Body)
	}
}

// Substitute start, stop and acknowledgement on a pair's leader in a new
// term before its takeover (the lease lost and regained between two scans:
// Leading still says yes) answer 503 with Retry-After, not a 404 "it
// ended" for a substitute still active (#1788, Fable N2). Before the first
// takeover a start is refused as not leading, now with Retry-After too.
// After the takeover the stop lands.
func TestSubstitutesBeforeTheTakeoverAnswer503(t *testing.T) {
	coord := leaseHeldNoScan()
	rt, err := runtime.New(runtime.Options{
		Program: testProgram, Driver: nio.NewMemory(), Clock: &subClock{t: time.Date(2026, 11, 19, 12, 0, 0, 0, time.UTC)},
		Coordinator: coord,
		Inputs:      []string{"Level", "Flow"}, Outputs: []string{"Out"},
		Seed:          nio.Values{"Level": 40.0, "Flow": 3.0, "SP": 65.0, "Out": 0.0},
		Substitutable: []string{"Level", "Flow"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s := New(rt, Options{Substitutes: subRules})
	want503(t, "a substitute start", call(t, s, "POST", "/api/substitutes", `{"name":"Level"}`))
	rt.Scan()
	rt.Scan()
	rec := call(t, s, "POST", "/api/substitutes", `{"name":"Level"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("a start after the takeover: %d %s", rec.Code, rec.Body)
	}
	id := subID(decodeSubs(t, rec.Body.Bytes()).Started.ID)

	coord.term.Store(2) // lost and regained between two scans
	want503(t, "a substitute start in a new term", call(t, s, "POST", "/api/substitutes", `{"name":"Flow"}`))
	want503(t, "a substitute stop in a new term", call(t, s, "DELETE", "/api/substitutes/"+id, ""))
	want503(t, "a substitute acknowledgement in a new term", call(t, s, "POST", "/api/substitutes/ack", `{"ids":[`+id+`]}`))
	if n := rt.Tags().SubstituteCount(); n != 1 {
		t.Fatalf("%d substitutes active after the refused requests, want the 1 started in term 1", n)
	}
	rt.Scan() // the takeover for term 2
	if rec := call(t, s, "DELETE", "/api/substitutes/"+id, ""); rec.Code != http.StatusOK {
		t.Errorf("the stop after the takeover: %d %s", rec.Code, rec.Body)
	}
}
