package facade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip"
	"github.com/joyautomation/nautilus/eip/codegen"
	"github.com/joyautomation/nautilus/eip/logix"
	"github.com/joyautomation/nautilus/eip/logixserver"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// startPlaneOver serves a facade with a program plane over an emulator
// serving spec(), and hands back the emulator for fault injection.
func startPlaneOver(t *testing.T, plane *ProgramPlane) (string, *logixserver.TagStore, *logixserver.Server) {
	t.Helper()
	r := startRig(t, spec(), plane, nil)
	return r.url, r.store, r.srv
}

// rig is a facade over an emulator whose project a test can replace.
type rig struct {
	url     string
	f       *Facade
	srv     *logixserver.Server
	store   *logixserver.TagStore // what it held at the start
	browses atomic.Int32          // browses since New

	counters logixserver.Counters // what the emulator's change counters say
}

// surface compiles s into what the emulator serves, with spec()'s values.
func surface(t *testing.T, s *logixserver.TagSurfaceSpec) (*logixserver.TagStore, *logixserver.Schema, string) {
	t.Helper()
	schema, tags, name, err := logixserver.CompileSurface(s)
	if err != nil {
		t.Fatal(err)
	}
	store := logixserver.NewTagStore()
	for _, tc := range tags {
		store.Set(tc.Path, tc.LeafType, tc.Default)
		switch tc.Path {
		case "TRS.Count":
			store.UpdateValue(tc.Path, 3.0)
		case "TRS.Header.Displacement", "Speed", "Level":
			store.UpdateValue(tc.Path, 1.5)
		}
	}
	return store, schema, name
}

// startRig serves s. before, when not nil, gets the facade before it runs.
func startRig(t *testing.T, s *logixserver.TagSurfaceSpec, plane *ProgramPlane, before func(*rig)) *rig {
	t.Helper()
	store, schema, name := surface(t, s)
	r := &rig{store: store, srv: logixserver.NewServer(store, schema, name, "127.0.0.1:0", nil)}
	if err := r.srv.Listen(); err != nil {
		t.Fatal(err)
	}
	_, ps, _ := net.SplitHostPort(r.srv.Addr())
	port, _ := strconv.Atoi(ps)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = r.srv.Run(ctx) }()
	r.counters = logixserver.Counters{Second: 2, Download: 100, Fourth: 1, Tenth: 1}
	r.srv.SetCounters(r.counters)
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, TagWrites: allowWrites, Poll: 20 * time.Millisecond, Program: plane})
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	r.f = f
	f.settle, f.retry, f.codeEvery = 20*time.Millisecond, 50*time.Millisecond, 20*time.Millisecond
	browse := f.browse
	f.browse = func(ctx context.Context) (*logix.BrowseResult, error) { r.browses.Add(1); return browse(ctx) }
	if before != nil {
		before(r)
	}
	done := make(chan struct{})
	go func() { f.Run(ctx); close(done) }()
	api := httptest.NewServer(f.Handler())
	r.url = api.URL
	t.Cleanup(func() { api.CloseClientConnections(); api.Close(); cancel(); <-done })
	return r
}

// load gives the controller another project, as a download does.
func (r *rig) load(t *testing.T, s *logixserver.TagSurfaceSpec) {
	t.Helper()
	store, schema, _ := surface(t, s)
	r.srv.Load(store, schema)
}

func (r *rig) rebinds() int {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.f.rebinds
}

// edit is an online edit through serve that ends well.
func (r *rig) edit(t *testing.T) {
	t.Helper()
	if code, body := putProgram(t, r.url, ladderB, ""); code != http.StatusOK {
		t.Fatalf("PUT /api/program: %d %v", code, body)
	}
}

// openLive opens /api/stream; the channel closes when it ends.
func openLive(t *testing.T, base string) <-chan struct{} {
	t.Helper()
	res, err := http.Get(base + "/api/stream")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { res.Body.Close() })
	ended := make(chan struct{})
	go func() { _, _ = io.Copy(io.Discard, res.Body); close(ended) }()
	return ended
}

// changedSpec is spec() after a deploy: Speed gone, Level new, and TRS's
// type with one more member.
func changedSpec() *logixserver.TagSurfaceSpec {
	s := spec()
	s.Symbols[0] = logixserver.SymbolSpec{Name: "Level", Datatype: "REAL"}
	s.Tags[0] = logixserver.TagSpec{Path: "Level", Datatype: "REAL"}
	s.Templates[1].Members = append(s.Templates[1].Members, logixserver.MemberSpec{Name: "Spare", Datatype: "DINT"})
	s.Tags = append(s.Tags, logixserver.TagSpec{Path: "TRS.Spare", Datatype: "DINT"})
	return s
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

// A deploy can add a tag, take one away or change one. Serve browses the
// controller after it and binds what it finds, with no restart: the new
// tags have values, the gone ones are gone, an open live stream ends so
// its client connects again, and nothing is written to the controller.
func TestADeployThatChangesTheTagsBindsThem(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	waitFor(t, "Speed read", func() bool { return fmt.Sprint(state(t, r.url)["Speed"]) == "1.5" })
	live := openLive(t, r.url)

	r.load(t, changedSpec())
	r.edit(t)
	waitFor(t, "the new tags bound", func() bool { return r.rebinds() == 1 })
	// From the first frame on, a bound tag has its value.
	tags := state(t, r.url)
	if _, there := tags["Speed"]; there || fmt.Sprint(tags["Level"]) != "1.5" {
		t.Errorf("after the deploy: Speed %v, Level %v; want none and 1.5", tags["Speed"], tags["Level"])
	}
	if trs, _ := tags["TRS"].(map[string]any); fmt.Sprint(trs["Spare"]) != "0" || fmt.Sprint(trs["Count"]) != "3" {
		t.Errorf("TRS after the deploy: %v, want its new member", tags["TRS"])
	}
	select {
	case <-live:
	case <-time.After(5 * time.Second):
		t.Error("the open live stream did not end: its client never learns of the new tags")
	}
	if g := gateway(t, r.url); g.State != "connected" || strings.Contains(strings.ToLower(g.Message), "restart") {
		t.Errorf("gateway after the deploy: %s, %q", g.State, g.Message)
	}
	if w := r.srv.Writes(); len(w) != 0 {
		t.Errorf("binding the tags again wrote %v to the controller", w)
	}
	// A write finds the new tag.
	if code, body := post(t, r.url, `{"name":"Level","value":40}`); code/100 != 2 {
		t.Errorf("write to the new tag: %d %s", code, body)
	}
	if w := r.srv.Writes(); len(w) != 1 || w[0] != "Level" {
		t.Errorf("writes %v, want Level", w)
	}
}

// Most deploys change no tag: the one browse says so, and the live stream
// stays up.
func TestADeployThatKeepsTheTagsDisturbsNothing(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	live := openLive(t, r.url)
	r.edit(t)
	waitFor(t, "the browse after the deploy", func() bool { return r.browses.Load() > 0 })
	select {
	case <-live:
		t.Error("the live stream ended though no tag changed")
	case <-time.After(300 * time.Millisecond):
	}
	if n := r.rebinds(); n != 0 {
		t.Errorf("bound the same tags %d times", n)
	}
}

// A download's request stays open after its report, warming the next
// edit. The tags are bound meanwhile, and none of it is cut off: the
// stream runs to its end, Run is still on offer, and the audit list has
// the entries from before the change and the download's own.
func TestADownloadOutlivesTheChangeOfTags(t *testing.T) {
	var r *rig
	warm := make(chan struct{})
	warmErr := make(chan error, 1)
	plane := projectPlane()
	plane.Plan = testPlan
	plane.Download = func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
		r.load(t, changedSpec())
		return &deploy.Report{Applied: deploy.Download, Verified: true, ModeBefore: "Run", ModeAfter: "Program"}, nil
	}
	plane.Warm = func(ctx context.Context, progress func(string)) {
		select {
		case <-warm:
		case <-ctx.Done():
		}
		progress("warm")
		warmErr <- ctx.Err()
	}
	plane.RunAfter = func(context.Context, Requester) (string, error) { return "Run", nil }
	r = startRig(t, spec(), plane, nil)
	if code, body := post(t, r.url, `{"name":"Speed","value":2}`); code/100 != 2 {
		t.Fatalf("write before the download: %d %s", code, body)
	}

	st := openDeploy(t, r.url, map[string]any{"mode": "download", "source": ladderB, "confirm": "Line1", "plan": "p"})
	for ev := st.next(); ev["event"] != "done"; ev = st.next() {
		if ev["event"] == "error" {
			t.Fatalf("download: %v", ev)
		}
	}
	waitFor(t, "the new tags bound with the stream open", func() bool { return r.rebinds() == 1 })
	close(warm)
	if ev := st.next(); ev["message"] != "warm" {
		t.Errorf("the stream after the change of tags: %v, want the warm-up's line", ev)
	}
	if err := <-warmErr; err != nil {
		t.Errorf("the change of tags ended the download's request: %v", err)
	}
	res, err := http.Post(r.url+"/api/logix/run", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Errorf("Run after the change of tags: %d, want it accepted", res.StatusCode)
	}
	for _, action := range []string{"tag.write", "logix.deploy", "logix.run"} {
		if es := waitEntries(t, r.url, action, 1); len(es) != 1 {
			t.Errorf("%d %s entries in the audit list after the change of tags, want 1", len(es), action)
		}
	}
}

// The person puts the controller back in Run right after the download,
// which can take minutes. No tag changes in that, so the new ones do not
// wait for it.
func TestTagsAreBoundWhileTheControllerGoesBackToRun(t *testing.T) {
	var r *rig
	running, finish := make(chan struct{}), make(chan struct{})
	plane := projectPlane()
	plane.Plan = testPlan
	plane.Download = func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
		r.load(t, changedSpec())
		return &deploy.Report{Applied: deploy.Download, Verified: true, ModeBefore: "Run", ModeAfter: "Program"}, nil
	}
	plane.RunAfter = func(ctx context.Context, _ Requester) (string, error) {
		close(running)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return "Run", nil
	}
	r = startRig(t, spec(), plane, func(r *rig) {
		browse := r.f.browse
		r.f.browse = func(ctx context.Context) (*logix.BrowseResult, error) {
			<-running // Run is asked for before the first browse
			return browse(ctx)
		}
	})
	if _, evs := postDeploy(t, r.url, map[string]any{"mode": "download", "source": ladderB, "confirm": "Line1", "plan": "p"}); len(events(evs, "done")) != 1 {
		t.Fatalf("download: %v", evs)
	}
	ran := make(chan int, 1)
	go func() {
		res, err := http.Post(r.url+"/api/logix/run", "application/json", strings.NewReader("{}"))
		if err != nil {
			ran <- 0
			return
		}
		res.Body.Close()
		ran <- res.StatusCode
	}()
	waitFor(t, "the new tags bound before Run is done", func() bool { return r.rebinds() == 1 })
	close(finish)
	if code := <-ran; code != http.StatusOK {
		t.Errorf("Run across the change of tags: %d", code)
	}
}

// What a controller holds half way through a change is never bound: two
// browses in a row must agree.
func TestTagsAreBoundOnlyOnceTwoBrowsesAgree(t *testing.T) {
	half := changedSpec()
	half.Symbols, half.Tags = half.Symbols[:1], half.Tags[:1]
	r := startRig(t, spec(), projectPlane(), func(r *rig) {
		browse := r.f.browse
		r.f.browse = func(ctx context.Context) (*logix.BrowseResult, error) {
			br, err := browse(ctx)
			if r.browses.Load() == 1 {
				r.load(t, changedSpec()) // the rest arrives after the first browse
			}
			return br, err
		}
	})
	r.load(t, half)
	r.edit(t)
	waitFor(t, "the whole project bound", func() bool { _, ok := state(t, r.url)["TRS"]; return ok && r.rebinds() > 0 })
	if n := r.rebinds(); n != 1 || r.browses.Load() < 3 {
		t.Errorf("bound %d times in %d browses, want once, after three", n, r.browses.Load())
	}
}

// Nothing is bound while another deploy runs: it may be changing the tags.
// It may begin during the first browse or the one that confirms it.
func TestNoTagsAreBoundDuringADeploy(t *testing.T) {
	for during := int32(1); during <= 2; during++ {
		t.Run(fmt.Sprintf("begun in browse %d", during), func(t *testing.T) { noTagsBoundDuringADeploy(t, during) })
	}
}

func noTagsBoundDuringADeploy(t *testing.T, during int32) {
	started, finish := make(chan struct{}), make(chan struct{})
	var deploys atomic.Int32
	plane := projectPlane()
	plane.Deploy = func(ctx context.Context, _ string, _ func(string)) (*deploy.Report, error) {
		if deploys.Add(1) == 2 {
			close(started)
			select {
			case <-finish:
			case <-ctx.Done():
			}
		}
		return &deploy.Report{Applied: deploy.Online, Verified: true, ModeBefore: "Run", ModeAfter: "Run"}, nil
	}
	second := make(chan int, 1)
	r := startRig(t, spec(), plane, func(r *rig) {
		browse := r.f.browse
		r.f.browse = func(ctx context.Context) (*logix.BrowseResult, error) {
			br, err := browse(ctx)
			if r.browses.Load() == during { // the second deploy begins
				go func() {
					res, err := http.Post(r.url+"/api/logix/deploy", "application/json", strings.NewReader(`{"mode":"online","source":"x"}`))
					if err != nil {
						second <- 0
						return
					}
					_, _ = io.Copy(io.Discard, res.Body)
					res.Body.Close()
					second <- res.StatusCode
				}()
				<-started
			}
			return br, err
		}
	})
	r.load(t, changedSpec())
	r.edit(t)
	<-started
	time.Sleep(300 * time.Millisecond)
	if n, b := r.rebinds(), r.browses.Load(); n != 0 || b != during {
		t.Errorf("during the deploy: bound %d times, browsed %d; want 0 and %d", n, b, during)
	}
	close(finish)
	if code := <-second; code != http.StatusOK {
		t.Fatalf("second deploy: %d", code)
	}
	waitFor(t, "the tags bound after the deploy", func() bool { return r.rebinds() == 1 })
}

// A deploy that begins once the new set is ready, while the change waits
// for a write in flight, still stops it; the tags are read anew after it,
// even when it ends as fast as it began.
func TestADeployThatBeginsAtTheChangeOfTagsStopsIt(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	r.f.wmu.RLock() // a write in flight
	r.load(t, changedSpec())
	r.edit(t)
	waitFor(t, "the change of tags waiting for the write", func() bool {
		if r.f.wmu.TryRLock() {
			r.f.wmu.RUnlock()
			return false
		}
		return true
	})
	if !r.f.prog.begin(httptest.NewRecorder(), "", true) {
		t.Fatal("the deploy could not begin")
	}
	r.f.wmu.RUnlock()
	time.Sleep(200 * time.Millisecond)
	if n, b := r.rebinds(), r.browses.Load(); n != 0 || b != 2 {
		t.Errorf("during the deploy: bound %d times, browsed %d; want 0 and 2", n, b)
	}
	if note := r.f.tagsNote(); note != "" {
		t.Errorf("a deploy under way is no fault, but the gateway says %q", note)
	}
	r.f.prog.end()
	waitFor(t, "the tags bound after the deploy", func() bool { return r.rebinds() == 1 })
	if b := r.browses.Load(); b != 4 {
		t.Errorf("browsed %d times, want 4: what was read before the deploy does not count", b)
	}
}

// A type the controller does not answer for (the link dropped, or it is
// still being changed) hides tags or members it still has. Such a browse
// takes nothing away: the old set stays, the gateway says why, and the tags
// are bound once every type reads.
func TestTagsStayBoundWhileATypeCannotBeRead(t *testing.T) {
	for _, unread := range []string{"Plt_Type", "Header_Type"} { // TRS's own, and one inside it
		t.Run(unread, func(t *testing.T) {
			var broken atomic.Bool
			r := startRig(t, spec(), projectPlane(), func(r *rig) {
				// Should the test fall behind and serve miss the type
				// maxMisses times, it must still look again.
				r.f.slow = 100 * time.Millisecond
				browse := r.f.browse
				r.f.browse = func(ctx context.Context) (*logix.BrowseResult, error) {
					// Asked before the read: a browse of the old project
					// that ends after the type reads again would pass for
					// whole, find no change and end the watch of it.
					miss := broken.Load()
					br, err := browse(ctx)
					if err == nil && miss {
						tmpl, ok := br.TemplateByName(unread)
						if !ok {
							t.Errorf("no template %s", unread)
							return br, err
						}
						delete(br.Templates, tmpl.ID) // as Browse skips it
					}
					return br, err
				}
			})
			broken.Store(true)
			r.edit(t)
			waitFor(t, "four browses", func() bool { return r.browses.Load() >= 4 })
			if n := r.rebinds(); n != 0 {
				t.Errorf("bound %d times from browses that missed a type", n)
			}
			if trs, _ := state(t, r.url)["TRS"].(map[string]any); trs["Header"] == nil {
				t.Errorf("TRS while its type cannot be read: %v, want it whole", trs)
			}
			if g := gateway(t, r.url); g.State != "degraded" || !strings.Contains(g.Message, "the type of TRS could not be read") {
				t.Errorf("gateway: %s, %q; want degraded, with the reason", g.State, g.Message)
			}
			r.load(t, changedSpec())
			broken.Store(false)
			waitFor(t, "the tags bound once every type reads", func() bool { return r.rebinds() == 1 })
			if g := gateway(t, r.url); g.State != "connected" {
				t.Errorf("gateway afterwards: %s, %q", g.State, g.Message)
			}
		})
	}
}

// A set that cannot be built leaves the old one serving, writes included,
// and the next deploy binds as ever.
func TestTagsThatCannotBeBoundLeaveTheOldOnesServed(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	waitFor(t, "Speed read", func() bool { return fmt.Sprint(state(t, r.url)["Speed"]) == "1.5" })
	old := r.f.current()
	twice := eip.TagBinding{Name: "A", Device: "A", Type: "DINT"}
	deploys, _ := r.f.noDeploy(context.Background())
	if err := r.f.swap(context.Background(), codegen.Output{Manifest: eip.Manifest{Tags: []eip.TagBinding{twice, twice}}}, deploys); err == nil {
		t.Fatal("bound two tags of one name")
	}
	if r.f.current() != old || r.rebinds() != 0 {
		t.Error("the old set was replaced by one that could not be built")
	}
	if code, body := post(t, r.url, `{"name":"Speed","value":2}`); code/100 != 2 {
		t.Errorf("write to the old set: %d %s", code, body)
	}
	waitFor(t, "the old set still polling", func() bool { return fmt.Sprint(state(t, r.url)["Speed"]) == "2" })
	if g := gateway(t, r.url); g.State != "connected" {
		t.Errorf("gateway: %s, %q", g.State, g.Message)
	}
	r.load(t, changedSpec())
	r.edit(t)
	waitFor(t, "the next deploy's tags bound", func() bool { return r.rebinds() == 1 })
}

// A deploy refused with nothing sent leaves the tags alone; one whose
// outcome is not known may have changed them, so what the controller
// holds is bound.
func TestTheTagsAreReadAgainAfterAnyDeployThatMayHaveChangedThem(t *testing.T) {
	var fail error
	plane := projectPlane()
	plane.Deploy = func(context.Context, string, func(string)) (*deploy.Report, error) { return &deploy.Report{}, fail }
	r := startRig(t, spec(), plane, nil)
	r.load(t, changedSpec())
	fail = &deploy.StartStateError{}
	if code, _ := putProgram(t, r.url, ladderB, ""); code != http.StatusConflict {
		t.Fatalf("refused deploy: %d", code)
	}
	time.Sleep(200 * time.Millisecond)
	if n := r.browses.Load(); n != 0 {
		t.Errorf("a deploy that sent nothing made serve browse %d times", n)
	}
	fail = &deploy.OutcomeUnknownError{Err: errors.New("the link dropped")}
	if code, _ := putProgram(t, r.url, ladderB, ""); code != http.StatusBadGateway {
		t.Fatalf("deploy in doubt: %d", code)
	}
	waitFor(t, "the tags bound after a deploy in doubt", func() bool { return r.rebinds() == 1 })
}

// A write that reaches the set just replaced is refused: the tag may be of
// another type now.
func TestAWriteToTheReplacedTagsIsNotSent(t *testing.T) {
	r := startRig(t, spec(), projectPlane(), nil)
	old := r.f.current()
	r.load(t, changedSpec())
	r.edit(t)
	waitFor(t, "the new tags bound", func() bool { return r.rebinds() == 1 })
	err := r.f.writeTo(context.Background(), old, "TRS.Count", 9)
	var hs interface{ HTTPStatus() int }
	if !errors.As(err, &hs) || hs.HTTPStatus() != http.StatusServiceUnavailable {
		t.Errorf("late write: %v, want a 503", err)
	}
	if w := r.srv.Writes(); len(w) != 0 {
		t.Errorf("late write sent %v", w)
	}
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
