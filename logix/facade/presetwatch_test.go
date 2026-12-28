package facade

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/eip/logixserver"
	"github.com/joyautomation/nautilus/logix/deploy"
)

// presetSpec is a controller with a program timer and a controller array of
// counters, as serve polls them: whole structures, PRE among the members.
func presetSpec() *logixserver.TagSurfaceSpec {
	return &logixserver.TagSurfaceSpec{
		ControllerName: "Line1",
		Templates: []logixserver.TemplateSpec{
			{Name: "TIMER", Members: []logixserver.MemberSpec{{Name: "PRE", Datatype: "DINT"}, {Name: "ACC", Datatype: "DINT"}}},
			{Name: "COUNTER", Members: []logixserver.MemberSpec{{Name: "PRE", Datatype: "DINT"}, {Name: "ACC", Datatype: "DINT"}}},
		},
		Symbols: []logixserver.SymbolSpec{
			{Name: "Program:MainProgram", Program: true},
			{Name: "Dwell", Scope: "Program:MainProgram", Datatype: "TIMER"},
			{Name: "Boxes", Datatype: "COUNTER", Dims: []uint32{2}},
		},
		Tags: []logixserver.TagSpec{
			{Path: "Program:MainProgram.Dwell.PRE", Datatype: "DINT"},
			{Path: "Program:MainProgram.Dwell.ACC", Datatype: "DINT"},
			{Path: "Boxes[0].PRE", Datatype: "DINT"},
			{Path: "Boxes[0].ACC", Datatype: "DINT"},
			{Path: "Boxes[1].PRE", Datatype: "DINT"},
			{Path: "Boxes[1].ACC", Datatype: "DINT"},
		},
	}
}

// presetRig watches the presets want returns; the controller starts at
// dwell and boxes for Dwell.PRE and Boxes[1].PRE.
func presetRig(t *testing.T, dwell, boxes float64, want func() ([]Preset, error)) *rig {
	t.Helper()
	r := startRig(t, presetSpec(), nil, func(r *rig) {
		r.store.UpdateValue("Program:MainProgram.Dwell.PRE", dwell)
		r.store.UpdateValue("Boxes[1].PRE", boxes)
		r.f.opts.CodeWatch = &CodeWatch{Presets: want}
	})
	r.compares(3)
	return r
}

// compares waits for n more compares of the presets.
func (r *rig) compares(n int64) {
	to := r.f.presetCompares.Load() + n
	for end := time.Now().Add(20 * time.Second); r.f.presetCompares.Load() < to && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
}

// statusPresets is the presetChange on the driver status /api/drivers serves.
func statusPresets(t *testing.T, r *rig) *PresetChange {
	t.Helper()
	res, err := http.Get(r.url + "/api/drivers")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var ds []struct {
		Extra struct {
			PresetChange *PresetChange `json:"presetChange"`
		} `json:"extra"`
	}
	if err := json.NewDecoder(res.Body).Decode(&ds); err != nil || len(ds) != 1 {
		t.Fatalf("/api/drivers: %v %d", err, len(ds))
	}
	return ds[0].Extra.PresetChange
}

var (
	dwell = Preset{Name: "MainProgram.Dwell.PRE", Scope: "MainProgram", Tag: "Dwell", Project: "5000", Held: []string{"5000"}}
	boxes = Preset{Name: "Boxes[1].PRE", Tag: "Boxes", Element: "[1]", Project: "12", Held: []string{"12"}}
)

func fixed(ps ...Preset) func() ([]Preset, error) {
	return func() ([]Preset, error) { return ps, nil }
}

// An operator sets a preset from an HMI: it is told, by the controller's
// value and the project's, and goes once the controller is back at the
// project's.
func TestPresetChangedOnTheController(t *testing.T) {
	r := presetRig(t, 5000, 12, fixed(dwell, boxes))
	if c := statusPresets(t, r); c != nil {
		t.Fatalf("both sides agree, yet told %+v", c)
	}
	r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 7000.0)
	r.store.UpdateValue("Boxes[1].PRE", 20.0)
	waitFor(t, "the presets told", func() bool { return r.f.presetChange() != nil })
	c := statusPresets(t, r)
	want := []PresetDiff{{Name: "Boxes[1].PRE", Controller: "20", Project: "12"}, {Name: "MainProgram.Dwell.PRE", Controller: "7000", Project: "5000"}}
	if c == nil || c.ID == "" || len(c.Presets) != 2 || c.Presets[0] != want[0] || c.Presets[1] != want[1] {
		t.Fatalf("told %+v, want %+v", c, want)
	}
	if g := r.f.gatewayInfo(); g.PresetChange == nil || g.PresetChange.ID != c.ID {
		t.Errorf("the gateway says %+v", g.PresetChange)
	}
	// The same values keep their ID; other values have another.
	r.compares(3)
	if again := r.f.presetChange(); again == nil || again.ID != c.ID || again.AtMs != c.AtMs {
		t.Fatalf("told again as %+v, was %+v", again, c)
	}
	r.store.UpdateValue("Boxes[1].PRE", 21.0)
	waitFor(t, "the new value told", func() bool { c2 := r.f.presetChange(); return c2 != nil && c2.ID != c.ID })
	r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 5000.0)
	r.store.UpdateValue("Boxes[1].PRE", 12.0)
	waitFor(t, "the change gone", func() bool { return r.f.presetChange() == nil })
	if c := statusPresets(t, r); c != nil {
		t.Errorf("still told %+v", c)
	}
}

// The project's source says another value, and the controller still holds
// what logix-base.json recorded: the source was edited and not deployed yet.
// That is no change on the controller.
func TestPresetEditedInTheProjectOnly(t *testing.T) {
	edited := dwell
	edited.Project = "9000"
	r := presetRig(t, 5000, 12, fixed(edited, boxes))
	r.compares(5)
	if c := r.f.presetChange(); c != nil {
		t.Fatalf("an edit not deployed is told as the controller's: %+v", c)
	}
	// What the last write sent counts as held too.
	sent := edited
	sent.Held = []string{"4000", "5000"}
	r2 := presetRig(t, 5000, 12, fixed(sent))
	r2.compares(5)
	if c := r2.f.presetChange(); c != nil {
		t.Fatalf("told %+v", c)
	}
}

// Nothing records what the controller held: a difference is told, and the
// pull decides who changed it.
func TestPresetWithNoRecord(t *testing.T) {
	bare := dwell
	bare.Held = nil
	r := presetRig(t, 7000, 12, fixed(bare))
	waitFor(t, "the difference told", func() bool { return r.f.presetChange() != nil })
	if c := r.f.presetChange(); len(c.Presets) != 1 || c.Presets[0].Controller != "7000" {
		t.Errorf("told %+v", c)
	}
}

// A project whose presets do not read (a source being edited) leaves the
// last word standing, and a preset of a tag serve does not poll is skipped.
func TestPresetsThatDoNotRead(t *testing.T) {
	var mu sync.Mutex
	var fail error
	r := presetRig(t, 7000, 12, func() ([]Preset, error) {
		mu.Lock()
		defer mu.Unlock()
		return []Preset{dwell, {Name: "Gone.PRE", Tag: "Gone", Project: "1"}}, fail
	})
	waitFor(t, "the difference told", func() bool { return r.f.presetChange() != nil })
	if c := r.f.presetChange(); len(c.Presets) != 1 {
		t.Fatalf("told %+v", c)
	}
	mu.Lock()
	fail = errDeployBegan
	mu.Unlock()
	r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 5000.0)
	time.Sleep(200 * time.Millisecond)
	if r.f.presetChange() == nil {
		t.Fatal("a project that does not read cleared the change")
	}
}

// A terminal's deploy of the project clears logix-base.json's presets
// before it sends: nothing is judged while it runs, nor right after it.
func TestPresetsWaitForATerminalsDeploy(t *testing.T) {
	var mu sync.Mutex
	running := true
	ended := time.Time{}
	bare := dwell
	bare.Held = nil // cleared by the deploy
	r := startRig(t, presetSpec(), nil, func(r *rig) {
		r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 7000.0)
		r.f.opts.CodeWatch = &CodeWatch{Presets: fixed(bare), Sent: func() []SentDeploy {
			mu.Lock()
			defer mu.Unlock()
			if running {
				return []SentDeploy{{ID: "d1", Download: true, At: time.Now().Add(-time.Second)}}
			}
			return []SentDeploy{{ID: "d1", Download: true, At: time.Now().Add(-time.Second), Ended: ended, Verified: true}}
		}}
	})
	time.Sleep(400 * time.Millisecond) // twenty compares' time
	if c := r.f.presetChange(); c != nil || r.f.presetCompares.Load() != 0 {
		t.Fatalf("judged while a terminal's deploy runs: %+v, %d compares", c, r.f.presetCompares.Load())
	}
	mu.Lock()
	running, ended = false, time.Now()
	mu.Unlock()
	waitFor(t, "the difference told once the deploy ended", func() bool { return r.f.presetChange() != nil })
	if since := time.Since(ended); since < 2*r.f.codeEvery {
		t.Errorf("told %v after the deploy ended, before two compares' time", since)
	}
}

// A download through serve sends the project's presets. While it runs the
// record is cleared and the controller still holds the old value: nothing is
// judged until it ended, and then the two sides agree.
func TestPresetsQuietOverServesOwnDownload(t *testing.T) {
	var mu sync.Mutex
	edited := dwell
	edited.Project = "9000" // the source, edited and now downloaded
	want := []Preset{edited}
	var r *rig
	plane := projectPlane()
	plane.Plan = testPlan
	plane.Download = func(context.Context, string, DownloadOptions, func(string)) (*deploy.Report, error) {
		mu.Lock()
		want[0].Held = nil // presetGuard clears the record before it sends
		mu.Unlock()
		time.Sleep(10 * r.f.codeEvery)
		r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 9000.0)
		time.Sleep(3 * r.f.codeEvery) // a poll or two
		mu.Lock()
		want[0].Held = []string{"9000"} // and records it once verified
		mu.Unlock()
		return &deploy.Report{Applied: deploy.Download, Verified: true, ModeBefore: "Run", ModeAfter: "Program"}, nil
	}
	r = startRig(t, presetSpec(), plane, func(r *rig) {
		r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 5000.0)
		r.f.opts.CodeWatch = &CodeWatch{Presets: func() ([]Preset, error) {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(want), nil
		}}
	})
	r.compares(3)
	seen := make(chan *PresetChange, 1)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if c := r.f.presetChange(); c != nil {
				seen <- c
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	if _, evs := postDeploy(t, r.url, map[string]any{"mode": "download", "source": ladderB, "confirm": "Line1", "plan": "p"}); len(events(evs, "done")) != 1 {
		t.Fatalf("download: %v", evs)
	}
	r.compares(5)
	close(stop)
	select {
	case c := <-seen:
		t.Fatalf("serve's own download was told as a change: %+v", c)
	default:
	}
}

// A difference counts once two compares in a row agree on it.
func TestPresetSettles(t *testing.T) {
	f := &Facade{log: slog.Default()}
	w := &presetWatcher{f: f}
	d := []PresetDiff{{Name: "T.PRE", Controller: "7", Project: "5"}}
	w.judge(d)
	if f.presetChange() != nil {
		t.Fatal("told after one compare")
	}
	w.judge([]PresetDiff{{Name: "T.PRE", Controller: "8", Project: "5"}})
	if f.presetChange() != nil {
		t.Fatal("told after two compares that disagree")
	}
	w.judge([]PresetDiff{{Name: "T.PRE", Controller: "8", Project: "5"}})
	if c := f.presetChange(); c == nil || c.Presets[0].Controller != "8" {
		t.Fatalf("not told after two that agree: %+v", c)
	}
	w.judge(nil)
	if f.presetChange() != nil {
		t.Fatal("not cleared")
	}
}

// A preset the controller refuses reads as a zero the driver marks Bad: no
// reading, so it is no difference, and nothing is told of it.
func TestPresetARefusedMemberIsNoReading(t *testing.T) {
	r := presetRig(t, 5000, 12, fixed(dwell, boxes))
	r.srv.RefuseReads("Program:MainProgram.Dwell", true)
	r.srv.RefuseReads("Program:MainProgram.Dwell.PRE", true)
	r.store.UpdateValue("Boxes[1].PRE", 20.0)
	waitFor(t, "the preset refused (Bad)", func() bool {
		_, bad := r.f.current().drv.Quality()["MainProgram_Dwell.PRE"]
		return bad
	})
	w := &presetWatcher{f: r.f, unwatched: map[string]bool{}}
	waitFor(t, "the counter's new value read", func() bool {
		d, read := w.diffs([]Preset{dwell, boxes})
		return read && len(d) == 1 && d[0].Name == "Boxes[1].PRE"
	})
	if v, _ := r.f.current().rt.Tags().ReadPath("MainProgram_Dwell.PRE"); v != int64(0) {
		t.Fatalf("the refused preset reads %v, not the zero this test is about", v)
	}
	if d, _ := w.diffs([]Preset{dwell}); len(d) != 0 {
		t.Fatalf("a refused preset is a difference: %+v", d)
	}
}

// Serve says when a compare found nothing that differs, by the project's
// name for the controller: the editor forgets a Not now on it, so the same
// values set on the controller again, later, are shown again (review of
// #2182). It says nothing while they differ, nor without a project.
func TestPresetsAgreeIsSaid(t *testing.T) {
	r := startRig(t, presetSpec(), nil, func(r *rig) {
		r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 5000.0)
		r.store.UpdateValue("Boxes[1].PRE", 12.0)
		r.f.opts.CodeWatch = &CodeWatch{Presets: fixed(dwell, boxes)}
		r.f.opts.Program = &ProgramPlane{Controller: "Line1"}
	})
	r.compares(3)
	if got := statusAgree(t, r); got != "Line1" {
		t.Fatalf("presetsAgree %q after compares that agree, want Line1", got)
	}
	r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 7000.0)
	waitFor(t, "the preset told", func() bool { return r.f.presetChange() != nil })
	if got := statusAgree(t, r); got != "" {
		t.Fatalf("presetsAgree %q while a preset differs", got)
	}
	r.store.UpdateValue("Program:MainProgram.Dwell.PRE", 5000.0)
	waitFor(t, "the change gone", func() bool { return r.f.presetChange() == nil })
	r.compares(1)
	if got := statusAgree(t, r); got != "Line1" {
		t.Fatalf("presetsAgree %q once they agree again", got)
	}
	// Without a project there is no controller to name.
	bare := presetRig(t, 5000, 12, fixed(dwell, boxes))
	if got := statusAgree(t, bare); got != "" {
		t.Fatalf("presetsAgree %q with no project", got)
	}
}

// statusAgree is the presetsAgree on the driver status /api/drivers serves.
func statusAgree(t *testing.T, r *rig) string {
	t.Helper()
	res, err := http.Get(r.url + "/api/drivers")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var ds []struct {
		Extra struct {
			PresetsAgree string `json:"presetsAgree"`
		} `json:"extra"`
	}
	if err := json.NewDecoder(res.Body).Decode(&ds); err != nil || len(ds) != 1 {
		t.Fatalf("/api/drivers: %v %d", err, len(ds))
	}
	return ds[0].Extra.PresetsAgree
}

// A primed driver is not yet a read: until the runtime has scanned the
// values into the tags, a compare would find no preset and say the two
// agree (CI's race run failed on exactly that).
func TestPresetsNotJudgedBeforeTheRuntimeScans(t *testing.T) {
	store, schema, name := surface(t, presetSpec())
	store.UpdateValue("Program:MainProgram.Dwell.PRE", 7000.0)
	srv := logixserver.NewServer(store, schema, name, "127.0.0.1:0", nil)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	_, ps, _ := net.SplitHostPort(srv.Addr())
	port, _ := strconv.Atoi(ps)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Run(ctx) }()
	f, err := New(ctx, Options{Host: "127.0.0.1", Port: port, Poll: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	// The driver polls; the runtime, which Run would start, does not scan.
	drv := f.current().drv
	drv.Start(ctx)
	defer drv.Stop()
	waitFor(t, "the driver primed", func() bool { return drv.Health().Primed })
	w := &presetWatcher{f: f, unwatched: map[string]bool{}}
	if diffs, read := w.diffs([]Preset{dwell}); read {
		t.Fatalf("judged before the first scan: %+v", diffs)
	}
}

// After a deploy only a reading polled after it is judged: a poll cycle
// under way at its end may hold the old program's preset (CI's race run of
// #2182 told a download's old preset as a change).
func TestPresetsJudgeOnlyPollsAfterADeploy(t *testing.T) {
	r := presetRig(t, 7000, 12, fixed(dwell, boxes))
	w := &presetWatcher{f: r.f, unwatched: map[string]bool{}}
	drv := r.f.current().drv
	before := drv.Health().Polls
	w.pollsFrom()
	if w.drv != drv || w.polls < before || w.polls > drv.Health().Polls {
		t.Fatalf("noted polls %d of %p, the driver %p was at %d", w.polls, w.drv, drv, before)
	}
	w.polls = drv.Health().Polls + 1000 // no cycle since
	if _, read := w.diffs([]Preset{dwell}); read {
		t.Fatal("judged a reading polled before the deploy ended")
	}
	w.polls = drv.Health().Polls - 2
	if diffs, read := w.diffs([]Preset{dwell}); !read || len(diffs) != 1 {
		t.Fatalf("a reading polled after it is not judged: %v %v", diffs, read)
	}
	// Another driver (the tags bound again) is judged once primed.
	w.drv, w.polls = nil, 1<<62
	if _, read := w.diffs([]Preset{dwell}); !read {
		t.Fatal("another driver's primed reading is not judged")
	}
}
