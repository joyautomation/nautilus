package server

import (
	"bufio"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
)

// #2190: /api/state lists what a load did not restore, with the values;
// the stream carries the count only; a reader without rights gets neither.
func TestStateListsRetainRefusedAndTheStreamCountsIt(t *testing.T) {
	store := retain.New("", filepath.Join(t.TempDir(), "retain.json"))
	if err := store.Save(retain.State{Tags: map[string]any{"SP": "kept-secret-value"}}); err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(runtime.Options{
		Program: "PROGRAM P\nVAR_EXTERNAL SP : REAL; END_VAR\nEND_PROGRAM\n",
		Tags:    []runtime.TagDef{runtime.Setpoint("SP", 1.0)},
		Retain:  store,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.LoadRetained()
	rt.Scan()

	srv := New(rt)
	state := call(t, srv, "GET", "/api/state", "")
	for _, w := range []string{`"retainRefused":[{"kind":"type","tag":"SP","type":"REAL","saved":"kept-secret-value","keeps":1}]`, `"retainRefusedCount":1`} {
		if !strings.Contains(state.Body.String(), w) {
			t.Errorf("/api/state has no %s: %s", w, state.Body)
		}
	}

	f := openStream(t, rt, "")
	frames := []string{firstData(t, f.sc)}
	f.tick()
	frames = append(frames, firstData(t, f.sc))
	for i, fr := range frames {
		if !strings.Contains(fr, `"retainRefusedCount":1`) || strings.Contains(fr, `"retainRefused":`) {
			t.Errorf("stream frame %d: want the count and no list: %s", i, fr)
		}
	}

	readPolicy(t, srv, "")
	for _, tok := range []string{"", "b-secret"} {
		rec := call(t, srv, "GET", "/api/state", "", func(r *http.Request) { r.Header.Set("X-Nautilus-Token", tok) })
		if !gated(rec) || strings.Contains(rec.Body.String(), "kept-secret") || strings.Contains(rec.Body.String(), "retainRefused") {
			t.Errorf("token %q: %d %s", tok, rec.Code, rec.Body)
		}
	}
}

func firstData(t *testing.T, sc *bufio.Scanner) string {
	t.Helper()
	for sc.Scan() {
		if line := sc.Text(); strings.HasPrefix(line, "data: ") {
			return line
		}
	}
	t.Fatalf("stream ended (%v)", sc.Err())
	return ""
}
