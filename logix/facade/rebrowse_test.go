package facade

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/eip/logixserver"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// startPlaneOver serves a facade with a program plane over an emulator
// serving spec(), and hands back the emulator for fault injection.
func startPlaneOver(t *testing.T, plane *ProgramPlane) (string, *logixserver.TagStore, *logixserver.Server) {
	t.Helper()
	schema, tags, name, err := logixserver.CompileSurface(spec())
	if err != nil {
		t.Fatal(err)
	}
	store := logixserver.NewTagStore()
	for _, tc := range tags {
		store.Set(tc.Path, tc.LeafType, tc.Default)
	}
	store.UpdateValue("TRS.Count", 3.0)
	store.UpdateValue("TRS.Header.Displacement", 1.5)
	srv := logixserver.NewServer(store, schema, name, "127.0.0.1:0", nil)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	_, ps, _ := net.SplitHostPort(srv.Addr())
	port, _ := strconv.Atoi(ps)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = srv.Run(ctx) }()
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, TagWrites: allowWrites, Poll: 20 * time.Millisecond, Program: plane})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	api := httptest.NewServer(f.Handler())
	t.Cleanup(func() { api.Close(); cancel(); <-done })
	return api.URL, store, srv
}

// frame is GET /api/state's tags and quality.
func frame(t *testing.T, base string) (map[string]any, map[string]string) {
	t.Helper()
	res, err := http.Get(base + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var f struct {
		Tags    map[string]any    `json:"tags"`
		Quality map[string]string `json:"quality"`
	}
	if err := json.NewDecoder(res.Body).Decode(&f); err != nil {
		t.Fatal(err)
	}
	return f.Tags, f.Quality
}

func trsCount(tags map[string]any) string {
	trs, _ := tags["TRS"].(map[string]any)
	return fmt.Sprint(trs["Count"])
}

// A controller mid-download refuses what it will serve again once the
// download is done: a struct whose whole read is refused, a member read
// refused. The driver takes such a refusal as for good, so before this a
// member written off during a download through serve read Bad zero until
// serve restarted (L1 on the Echo, #1629). A deploy through serve is the
// moment the controller's program may have changed: after one, everything
// refused is asked for again, and a member it serves now reads as a value.
func TestADeployThroughServeRetriesWhatTheControllerRefused(t *testing.T) {
	var srv *logixserver.Server
	var store *logixserver.TagStore
	plane := &ProgramPlane{Source: ladderA, Deploy: func(ctx context.Context, src string, _ func(string)) (*deploy.Report, error) {
		// The download is over: the controller serves the struct again,
		// with the value its new program gave it.
		srv.RefuseReads("TRS", false)
		srv.RefuseReads("TRS.Count", false)
		store.UpdateValue("TRS.Count", 9.0)
		return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
	}}
	base, st, s := startPlaneOver(t, plane)
	srv, store = s, st

	waitFor(t, "TRS.Count 3 in the frame", func() bool { tags, _ := frame(t, base); return trsCount(tags) == "3" })

	// The download window: the controller refuses the struct and its member.
	srv.RefuseReads("TRS", true)
	srv.RefuseReads("TRS.Count", true)
	waitFor(t, "TRS.Count refused (Bad)", func() bool { _, q := frame(t, base); return q["TRS.Count"] == "bad" })

	code, body := putProgram(t, base, ladderB, sourceHash(ladderA))
	if code != http.StatusOK {
		t.Fatalf("PUT /api/program: %d %v", code, body)
	}
	waitFor(t, "TRS.Count read again after the deploy", func() bool {
		tags, q := frame(t, base)
		return trsCount(tags) == "9" && q["TRS.Count"] == ""
	})
}

// emulatorPort serves s on an emulator of its own and returns its port.
func emulatorPort(t *testing.T, s *logixserver.TagSurfaceSpec) int {
	t.Helper()
	schema, tags, name, err := logixserver.CompileSurface(s)
	if err != nil {
		t.Fatal(err)
	}
	store := logixserver.NewTagStore()
	for _, tc := range tags {
		store.Set(tc.Path, tc.LeafType, tc.Default)
	}
	srv := logixserver.NewServer(store, schema, name, "127.0.0.1:0", nil)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	_, ps, _ := net.SplitHostPort(srv.Addr())
	port, _ := strconv.Atoi(ps)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = srv.Run(ctx) }()
	return port
}

func gateway(t *testing.T, base string) gatewayInfo {
	t.Helper()
	res, err := http.Get(base + "/api/logix/gateway")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var g gatewayInfo
	if err := json.NewDecoder(res.Body).Decode(&g); err != nil {
		t.Fatal(err)
	}
	return g
}

// A deploy can add a tag (an online edit creates the tags its rungs use),
// take one away or change one. Serve bound its tags at start and cannot
// rebind them in place, so after a deploy it browses the controller again
// and, when the tags no longer match, says so where the gateway's status
// is shown: degraded, what changed, and to restart serve. A later deploy
// that leaves the tags as bound clears it.
func TestADeployThatChangesTheTagsSaysToRestartServe(t *testing.T) {
	same := emulatorPort(t, spec())
	changedSpec := spec()
	changedSpec.Symbols[0] = logixserver.SymbolSpec{Name: "Level", Datatype: "REAL"} // Speed gone, Level new
	changedSpec.Tags[0] = logixserver.TagSpec{Path: "Level", Datatype: "REAL"}
	changedSpec.Templates[1].Members = append(changedSpec.Templates[1].Members, logixserver.MemberSpec{Name: "Spare", Datatype: "DINT"})
	changedSpec.Tags = append(changedSpec.Tags, logixserver.TagSpec{Path: "TRS.Spare", Datatype: "DINT"})
	changed := emulatorPort(t, changedSpec)

	port, _ := startController(t)
	ctx, cancel := context.WithCancel(context.Background())
	plane := &ProgramPlane{Source: ladderA, Deploy: func(context.Context, string, func(string)) (*deploy.Report, error) {
		return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
	}}
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, TagWrites: allowWrites, Poll: 20 * time.Millisecond, Program: plane})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	// What the controller looks like after each deploy.
	after := make(chan int, 2)
	after <- changed
	after <- same
	f.browse = func(ctx context.Context) (*logix.BrowseResult, error) {
		o := f.opts
		o.Port = <-after
		return browseController(ctx, o)
	}
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	api := httptest.NewServer(f.Handler())
	t.Cleanup(func() { api.Close(); cancel(); <-done })

	waitFor(t, "connected", func() bool { return gateway(t, api.URL).State == "connected" })
	if code, body := putProgram(t, api.URL, ladderB, sourceHash(ladderA)); code != http.StatusOK {
		t.Fatalf("PUT /api/program: %d %v", code, body)
	}
	waitFor(t, "degraded after the deploy", func() bool { return gateway(t, api.URL).State == "degraded" })
	msg := gateway(t, api.URL).Message
	for _, want := range []string{"1 new (Level)", "1 gone (Speed)", "1 changed (TRS)", "Restart `naut logix serve`"} {
		if !strings.Contains(msg, want) {
			t.Errorf("gateway message %q lacks %q", msg, want)
		}
	}

	if code, body := putProgram(t, api.URL, ladderA, sourceHash(ladderB)); code != http.StatusOK {
		t.Fatalf("second PUT /api/program: %d %v", code, body)
	}
	waitFor(t, "connected again once the tags match", func() bool { return gateway(t, api.URL).State == "connected" })
}

func TestTagDrift(t *testing.T) {
	bound := eip.Manifest{
		Types: []eip.TypeDef{{Name: "Outer", Fields: []eip.FieldDef{{Name: "In", Type: "Inner"}}}, {Name: "Inner", Fields: []eip.FieldDef{{Name: "X", Type: "DINT"}}}},
		Tags:  []eip.TagBinding{{Name: "A", Device: "A", Type: "DINT"}, {Name: "S", Device: "S", Type: "Outer"}},
	}
	if got := tagDrift(bound, bound); got != "" {
		t.Errorf("same manifest: %q, want no drift", got)
	}
	// A member type nested two deep changes: the tag using it changed.
	now := eip.Manifest{
		Types: []eip.TypeDef{bound.Types[0], {Name: "Inner", Fields: []eip.FieldDef{{Name: "X", Type: "REAL"}}}},
		Tags:  bound.Tags,
	}
	if got := tagDrift(bound, now); !strings.Contains(got, "1 changed (S)") {
		t.Errorf("nested type change: %q, want S changed", got)
	}
	// An array grows.
	now = eip.Manifest{Types: bound.Types, Tags: []eip.TagBinding{{Name: "A", Device: "A", Type: "DINT", ArrayLen: 4}, bound.Tags[1]}}
	if got := tagDrift(bound, now); !strings.Contains(got, "1 changed (A)") {
		t.Errorf("array change: %q, want A changed", got)
	}
}
