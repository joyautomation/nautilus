package runtime

import (
	"fmt"
	"reflect"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// The push window: the main program has committed and the output push has not
// read its values yet. An outside write that lands there leaves the store,
// and gives the driver, what the same write would have just after the scan:
// the push carries what the scan committed, and the next one the write, if
// the program leaves the output alone then (outside.go).

// windowHook fires once inside the push window, at one of its two ends: when
// the scan asks the coordinator again (before the push looks at what moved)
// or when it asks the driver (after that).
type windowHook struct {
	lead  atomic.Bool
	early bool
	hook  func()
}

func (h *windowHook) fire() {
	if f := h.hook; f != nil {
		h.hook = nil
		f()
	}
}

func (h *windowHook) IsLeader() bool {
	if h.early && h.hook != nil {
		pc := make([]uintptr, 1)
		goruntime.Callers(2, pc)
		if f, _ := goruntime.CallersFrames(pc).Next(); strings.HasSuffix(f.Function, ").scanAt") {
			h.fire()
		}
	}
	return h.lead.Load()
}

type windowDriver struct {
	nio.Driver
	h *windowHook
}

func (d windowDriver) OutputsWanted() bool {
	if !d.h.early {
		d.h.fire()
	}
	return false
}

// windowPoint is where in the window the write lands, and whether the scan
// pushes whatever moved.
type windowPoint struct{ early, always bool }

func (p windowPoint) String() string { return fmt.Sprintf("early=%v,always=%v", p.early, p.always) }

var windowPoints = []windowPoint{{true, false}, {true, true}, {false, false}, {false, true}}

func (p windowPoint) opt(h *windowHook) func(*Options) {
	h.early = p.early
	h.lead.Store(true)
	return func(o *Options) {
		o.Coordinator, o.Driver, o.AlwaysWriteOutputs = h, windowDriver{o.Driver, h}, p.always
	}
}

// in scans once and calls f inside the window.
func (h *windowHook) in(t testing.TB, scan, f func()) {
	t.Helper()
	h.hook = f
	scan()
	if h.hook != nil {
		t.Fatal("setup: the scan never came to the push window")
	}
}

func TestOutsideWriteInThePushWindowEqualsWriteAfterTheScan(t *testing.T) {
	type rig = outsideRig
	put := func(path string, v any) func(testing.TB, *rig) {
		return func(t testing.TB, r *rig) { t.Helper(); r.put(t, path, v) }
	}
	for _, c := range []struct {
		name, body string
		mid        func(testing.TB, *rig) // an outside write during the logic, before
		write      func(testing.TB, *rig)
		out        string
		want       []any // what the driver got for out, from the first scan on
	}{
		{name: "assigned every scan", body: "Q := 5;", write: put("Q", 100), out: "Q", want: []any{int64(5)}},
		{name: "assigned once", body: "IF Cnt = 1 THEN Q := 5; END_IF;", write: put("Q", 100), out: "Q", want: []any{nil, int64(5), int64(100)}},
		{name: "left alone", body: "IF Cnt = 0 THEN Q := 4; END_IF;", write: put("Q", 100), out: "Q", want: []any{int64(4), int64(100)}},
		{name: "never written before", body: "", write: put("Q", 100), out: "Q", want: []any{nil, int64(100)}},
		{name: "never written before, at its zero", body: "", write: put("Q", 0), out: "Q", want: []any{nil, int64(0)}},
		{name: "never written before, a member", body: "", write: put("Qs.X", 100), out: "Qs", want: []any{nil, map[string]any{"X": int64(100), "Y": int64(0)}}},
		{name: "two writes of one output", body: "Q := 5;", write: func(t testing.TB, r *rig) { r.put(t, "Q", 100); r.put(t, "Q", 200) }, out: "Q", want: []any{int64(5)}},
		{name: "two writes, assigned once", body: "IF Cnt = 1 THEN Q := 5; END_IF;", write: func(t testing.TB, r *rig) { r.put(t, "Q", 100); r.put(t, "Q", 200) },
			out: "Q", want: []any{nil, int64(5), int64(200)}},
		{name: "written back", body: "IF Cnt = 1 THEN Q := 5; END_IF;", write: func(t testing.TB, r *rig) { r.put(t, "Q", 100); r.put(t, "Q", 5) }, out: "Q", want: []any{nil, int64(5)}},
		{name: "the value it has", body: "Q := 5;", write: put("Q", 5), out: "Q", want: []any{int64(5)}},
		{name: "a member", body: "Qs.X := 5; Qs.Y := 6;", write: put("Qs.X", 100), out: "Qs", want: []any{map[string]any{"X": int64(5), "Y": int64(6)}}},
		{name: "a member the program leaves alone", body: "Qs.X := 5;", write: put("Qs.Y", 100), out: "Qs",
			want: []any{map[string]any{"X": int64(5), "Y": int64(0)}, map[string]any{"X": int64(5), "Y": int64(100)}}},
		{name: "an object", body: "Qs.X := 5; Qs.Y := 6;", write: put("Qs", map[string]any{"X": 100, "Y": 101}), out: "Qs", want: []any{map[string]any{"X": int64(5), "Y": int64(6)}}},
		{name: "two members, one after the other", body: "Qs.X := 5; Qs.Y := 6;", write: func(t testing.TB, r *rig) { r.put(t, "Qs.X", 100); r.put(t, "Qs.Y", 101) },
			out: "Qs", want: []any{map[string]any{"X": int64(5), "Y": int64(6)}}},
		{name: "after one during the logic", body: "Q := 5;", mid: put("Q", 100), write: put("Q", 200), out: "Q", want: []any{int64(5)}},
		{name: "after one of the same member during the logic", body: "Qs.X := 5; Qs.Y := 6;", mid: put("Qs.X", 100), write: put("Qs.X", 200),
			out: "Qs", want: []any{map[string]any{"X": int64(5), "Y": int64(6)}}},
		{name: "after one of another member during the logic", body: "Qs.X := 5; Qs.Y := 6;", mid: put("Qs.X", 100), write: put("Qs.Y", 200),
			out: "Qs", want: []any{map[string]any{"X": int64(5), "Y": int64(6)}}},
		{name: "an import", body: "Q := 5;", write: func(t testing.TB, r *rig) {
			if o := r.Tags().WriteSet([]WriteOp{{Path: "Q", Value: 100}}, "", false); o[0].Err != nil {
				t.Fatal(o[0].Err)
			}
		}, out: "Q", want: []any{int64(5)}},
		{name: "a Go host's Set", body: "Qb := FALSE;", write: func(_ testing.TB, r *rig) { r.Tags().Set("Qb", true) }, out: "Qb", want: []any{false}},
		{name: "a Go host's SetBool", body: "Qb := FALSE;", write: func(_ testing.TB, r *rig) { r.Tags().SetBool("Qb", true) }, out: "Qb", want: []any{false}},
		{name: "a Go host's SetPath", body: "Qs.X := 5; Qs.Y := 6;", write: func(_ testing.TB, r *rig) { _ = r.Tags().SetPath("Qs.X", 100) },
			out: "Qs", want: []any{map[string]any{"X": int64(5), "Y": int64(6)}}},
		{name: "a tag that is no output", body: "Q := 5;", write: put("SP", 3.0), out: "Q", want: []any{int64(5)}},
	} {
		for _, p := range windowPoints {
			t.Run(c.name+"/"+p.String(), func(t *testing.T) {
				// The store over the next scans, what the driver got, and how
				// much of that it had when the scan in question ended.
				run := func(inWindow bool) (r *rig, got []any, then int, stores string) {
					h := &windowHook{}
					r = newOutsideRig(t, c.body, p.opt(h))
					r.Scan()
					scan := r.Scan
					if c.mid != nil {
						scan = func() { r.clk.during(t, r.Scan, func() { c.mid(t, r) }) }
					}
					if inWindow {
						h.in(t, scan, func() { c.write(t, r) })
					} else {
						scan()
						c.write(t, r)
					}
					then = len(r.drv.values(c.out))
					for range 3 {
						stores += fmt.Sprintln(r.Tags().All())
						r.Scan()
					}
					return r, r.drv.values(c.out), then, stores
				}
				_, after, afterThen, afterStore := run(false)
				r, got, gotThen, gotStore := run(true)
				if gotThen != afterThen {
					t.Errorf("the scan's own push moved the driver through %v, and through %v when written after the scan", got[:gotThen], after[:afterThen])
				}
				if gotStore != afterStore {
					t.Errorf("the store went\n%sand after the scan it goes\n%s", gotStore, afterStore)
				}
				if !reflect.DeepEqual(got, c.want) {
					t.Errorf("the driver got %v, want %v", got, c.want)
				}
				if !reflect.DeepEqual(after, c.want) {
					t.Errorf("setup: written after the scan the driver got %v, want %v", after, c.want)
				}
				if r.tags.hasHeldBack.Load() || r.tags.pushing.Load() || len(r.tags.heldBack) > 0 {
					t.Error("the window is still open after the scan")
				}
			})
		}
	}
}

// A force is for now: set or released in the window it reaches the driver in
// that push, over whatever is held back.
func TestForceInThePushWindowGoesOutAtOnce(t *testing.T) {
	for _, p := range windowPoints {
		if !p.early && !p.always {
			continue // nothing moved before the scan looked, so it makes no push
		}
		for _, client := range []bool{false, true} {
			t.Run(fmt.Sprintf("%v,client=%v", p, client), func(t *testing.T) {
				h := &windowHook{}
				r := newOutsideRig(t, "Q := 5; Qs.X := 6; Qs.Y := 7;", p.opt(h))
				r.Scan()
				r.drv.forget()
				h.in(t, r.Scan, func() {
					if client {
						r.put(t, "Q", 100)
						r.put(t, "Qs.Y", 101)
					}
					for path, v := range map[string]any{"Q": 77, "Qs.X": 78} {
						if err := r.Tags().Force(path, v); err != nil {
							t.Fatal(err)
						}
					}
				})
				if got, want := r.drv.trace(), []nio.Values{{"Q": int64(77), "Qs": map[string]any{"X": int64(78), "Y": int64(7)}}}; len(got) != 1 ||
					got[0]["Q"] != want[0]["Q"] || !reflect.DeepEqual(got[0]["Qs"], want[0]["Qs"]) {
					t.Errorf("forced: the driver got %v, want %v", got, want)
				}
				r.drv.forget()
				h.in(t, r.Scan, func() {
					r.Tags().UnforceAll()
					if client {
						r.put(t, "Q", 100)
					}
				})
				if got := r.drv.values("Q"); !reflect.DeepEqual(got, []any{int64(5)}) {
					t.Errorf("released: the driver got %v, want the program's 5", got)
				}
			})
		}
	}
	t.Run("an output never written", func(t *testing.T) {
		h := &windowHook{}
		r := newOutsideRig(t, "", windowPoint{true, true}.opt(h))
		r.Scan()
		r.drv.forget()
		h.in(t, r.Scan, func() {
			r.put(t, "Q", 100)
			if err := r.Tags().Force("Q", 77); err != nil {
				t.Fatal(err)
			}
		})
		if got := r.drv.values("Q"); !reflect.DeepEqual(got, []any{int64(77)}) {
			t.Errorf("the driver got %v, want the force's 77", got)
		}
	})
}

// What another task lands in the window goes out in that push, as it always
// has, whether a client wrote the output before it, after it, while it
// scanned or not at all; a part it leaves alone stays held back. The store
// keeps the client's value where its write came last.
func TestAnotherTasksCommitInThePushWindowGoesOut(t *testing.T) {
	const main = "Q := 5; Qs.X := 6; Qs.Y := 7;"
	xy := func(x, y int64) map[string]any { return map[string]any{"X": x, "Y": y} }
	for _, c := range []struct {
		name, side string
		seq        string // c: the client writes, s: the task scans
		mid        bool   // the client writes while the task scans
		q          int64
		qs         map[string]any
	}{
		{"the task alone", "Q := 9; Qs := Qs; Qs.X := 8;", "s", false, 9, xy(8, 7)},
		{"the client, then the task", "Q := 9; Qs.X := 8; Qs.Y := 10;", "cs", false, 9, xy(8, 10)},
		{"the task, then the client", "Q := 9; Qs.X := 8; Qs.Y := 10;", "sc", false, 9, xy(8, 10)},
		{"the client, the task, the client", "Q := 9; Qs.X := 8; Qs.Y := 10;", "csc", false, 9, xy(8, 10)},
		{"the task assigns one member", "Qs.X := 8;", "cs", false, 5, xy(8, 7)},
		{"the task assigns the other member", "Qs.Y := 8;", "cs", false, 5, xy(6, 8)},
		{"the client during the task's scan", "Q := 9; Qs.X := 8; Qs.Y := 10;", "", true, 9, xy(8, 10)},
		{"the client during the task's scan, one member", "Q := 9; Qs.Y := 10;", "", true, 9, xy(6, 10)},
		{"the client during the task's second scan", "IF Q = 5 THEN Q := 0; ELSE Q := 9; END_IF; Qs.X := Qs.X + 1;", "s", true, 9, xy(8, 7)},
	} {
		for _, p := range windowPoints {
			if !p.early && !p.always {
				continue
			}
			t.Run(c.name+"/"+p.String(), func(t *testing.T) {
				h := &windowHook{}
				r := newOutsideRig(t, main, withTask("Side", c.side), p.opt(h))
				r.Scan()
				r.drv.forget()
				client := func() {
					r.put(t, "Q", 100)
					r.put(t, "Qs", map[string]any{"X": 101, "Y": 102})
				}
				side := func() {
					if err := r.ScanTask("Side"); err != nil {
						t.Error(err)
					}
				}
				h.in(t, r.Scan, func() {
					for _, s := range c.seq {
						if s == 'c' {
							client()
						} else {
							side()
						}
					}
					if c.mid {
						r.clk.during(t, side, client)
						r.want(t, "Q", int64(100))
						r.want(t, "Qs.X", int64(101))
						r.want(t, "Qs.Y", int64(102))
					}
				})
				if got := r.drv.trace(); len(got) != 1 || got[0]["Q"] != c.q || !reflect.DeepEqual(got[0]["Qs"], c.qs) {
					t.Errorf("the push carried %v, want Q %v and Qs %v", got, c.q, c.qs)
				}
				r.Scan() // the program decides again, and nothing is left over
				if got := r.drv.values("Q"); got[len(got)-1] != int64(5) {
					t.Errorf("the next push carried Q %v, want 5", got)
				}
			})
		}
	}
	t.Run("outputs never written", func(t *testing.T) {
		h := &windowHook{}
		r := newOutsideRig(t, "", withTask("Side", "Q := 9; Qs.Y := 8;"), windowPoint{true, true}.opt(h))
		r.Scan()
		r.drv.forget()
		h.in(t, r.Scan, func() {
			r.put(t, "Q", 100)
			r.put(t, "Qs.X", 101)
			if err := r.ScanTask("Side"); err != nil {
				t.Error(err)
			}
		})
		if got := r.drv.trace(); len(got) != 1 || got[0]["Q"] != int64(9) || !reflect.DeepEqual(got[0]["Qs"], xy(0, 8)) {
			t.Errorf("the driver got %v, want the task's 9 and 8, and not the client's 101", got)
		}
	})
	t.Run("outputs never written, the client during the task's scan", func(t *testing.T) {
		h := &windowHook{}
		r := newOutsideRig(t, "", withTask("Side", "Q := 9; Qs.Y := 8;"), windowPoint{true, true}.opt(h))
		r.Scan()
		r.drv.forget()
		h.in(t, r.Scan, func() {
			r.clk.during(t, func() {
				if err := r.ScanTask("Side"); err != nil {
					t.Error(err)
				}
			}, func() {
				r.put(t, "Q", 100)
				r.put(t, "Qs.X", 101)
			})
		})
		if got := r.drv.trace(); len(got) != 1 || got[0]["Q"] != int64(9) || !reflect.DeepEqual(got[0]["Qs"], xy(0, 8)) {
			t.Errorf("the driver got %v, want the task's 9 and 8, and not the client's 101", got)
		}
		r.Scan()
		if got := r.drv.trace(); len(got) != 2 || got[1]["Q"] != int64(100) || !reflect.DeepEqual(got[1]["Qs"], xy(101, 8)) {
			t.Errorf("the driver got %v, want the client's 100 and 101 next", got)
		}
	})
}

// A program that assigned nothing opens the window under the store's lock: a
// writer holding it is wholly before the window (marked in the scan) or
// wholly inside it, never between the two looks.
func TestThePushWindowOpensBetweenWrites(t *testing.T) {
	tags := NewTags()
	v := newScanView(tags)
	v.pushed = true
	v.scanning.Store(true)
	tags.mu.Lock() // an outside write in progress
	done := make(chan struct{})
	go func() { defer close(done); v.commit() }()
	time.Sleep(20 * time.Millisecond)
	if tags.pushing.Load() || !v.scanning.Load() {
		t.Error("the window opened in the middle of a write")
	}
	tags.mu.Unlock()
	<-done
	if !tags.pushing.Load() || v.scanning.Load() {
		t.Error("the commit left the window shut or the view open")
	}
}

// A program that assigns nothing commits nothing, and its push window is the
// same: the write goes out with the next push.
func TestOutsideWriteInThePushWindowOfAScanThatAssignsNothing(t *testing.T) {
	h, drv := &windowHook{}, &traceDriver{}
	o := Options{Program: "PROGRAM Main\nVAR_EXTERNAL Q : DINT; END_VAR\nVAR x : DINT; END_VAR\nx := Q;\nEND_PROGRAM",
		Driver: drv, Tags: []TagDef{{Name: "Q", Role: RoleOutput, Type: "DINT", Init: 4}}}
	windowPoint{true, true}.opt(h)(&o)
	r, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	r.Scan()
	h.in(t, r.Scan, func() { r.Tags().Set("Q", ir.IntVal(100)) })
	if got := drv.values("Q"); !reflect.DeepEqual(got, []any{int64(4)}) {
		t.Errorf("that scan's push moved the driver to %v, want it at 4", got)
	}
	r.Scan()
	if got := drv.values("Q"); !reflect.DeepEqual(got, []any{int64(4), int64(100)}) {
		t.Errorf("the driver got %v, want 4, then 100", got)
	}
}

// An output no tag existed for until a Go host's write created it there.
func TestSetOfANewOutputInThePushWindow(t *testing.T) {
	h := &windowHook{}
	r := newOutsideRig(t, "Q := 5;", windowPoint{true, true}.opt(h), func(o *Options) { o.Outputs = append(o.Outputs, "Extra") })
	r.Scan()
	h.in(t, r.Scan, func() { r.Tags().SetReal("Extra", 3) })
	for _, p := range r.drv.trace() {
		if v, ok := p["Extra"]; ok {
			t.Errorf("that scan's push carried %v, want the output left out", v)
		}
	}
	r.Scan()
	if got := r.drv.values("Extra"); !reflect.DeepEqual(got, []any{nil, 3.0}) {
		t.Errorf("the driver got %v, want 3 after that", got)
	}
}

// What the window held back goes out in that push or never, and the client's
// write goes out next even where nothing moves any more.
func TestOutsideWriteInThePushWindowWithoutAPush(t *testing.T) {
	const once = "IF Cnt = 1 THEN Q := 5; END_IF;"
	for name, stop := range map[string]func(r *outsideRig, h *windowHook) (resume func()){
		"the push fails": func(r *outsideRig, _ *windowHook) func() { r.drv.fail = true; return func() {} },
		"not the leader any more": func(_ *outsideRig, h *windowHook) func() {
			h.lead.Store(false)
			return func() { h.lead.Store(true) }
		},
		"the takeover hold": func(r *outsideRig, _ *windowHook) func() {
			r.hold.cfg = &TakeoverHold{Release: "B", Max: time.Hour}
			r.hold.holding, r.hold.since = true, time.Now()
			return func() { r.put(t, "B", true) }
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := &windowHook{}
			r := newOutsideRig(t, once, windowPoint{early: true}.opt(h))
			r.Scan()
			r.drv.forget()
			var resume func()
			h.in(t, r.Scan, func() { r.put(t, "Q", 100); resume = stop(r, h) })
			if got := r.drv.trace(); got != nil {
				t.Fatalf("setup: pushed %v", got)
			}
			r.want(t, "Q", int64(100))
			resume()
			r.Scan()
			if got := r.drv.values("Q"); !reflect.DeepEqual(got, []any{int64(100)}) {
				t.Errorf("the driver got %v, want the client's 100", got)
			}
		})
	}
	t.Run("a scan that panicked", func(t *testing.T) {
		h := &windowHook{}
		r := newOutsideRig(t, once, windowPoint{early: true}.opt(h))
		r.Scan()
		r.drv.forget()
		_ = r.prog.Run(r.tags) // a commit its push never follows
		r.put(t, "Q", 100)
		r.Scan()
		if got := r.drv.values("Q"); !reflect.DeepEqual(got, []any{int64(100)}) {
			t.Errorf("the driver got %v, want the client's 100", got)
		}
	})
}

// The same for a struct instance's to:, both: and event: members: the write
// becomes a command once that scan's push has gone.
func TestOutsideWriteOfAnInstanceInThePushWindow(t *testing.T) {
	put := func(path string, v any) func(testing.TB, *outInstRig) {
		return func(t testing.TB, r *outInstRig) { t.Helper(); r.put(t, path, v) }
	}
	for _, c := range []struct {
		name, body string
		refuses    bool
		setup      func(testing.TB, *outInstRig)
		mid        func(testing.TB, *outInstRig) // an outside write during the logic, before
		write      func(testing.TB, *outInstRig)
		path       string
		want       []any // how the pushes from that scan on moved the member
	}{
		{name: "to:, assigned every scan", body: "D.Ref := 5.0;", write: put("D.Ref", 100.0), path: "D.Ref"},
		{name: "to:, assigned once", body: "IF Cnt = 2 THEN D.Ref := 5.0; END_IF;", write: put("D.Ref", 100.0), path: "D.Ref", want: []any{5.0, 100.0}},
		{name: "to:, never written before", write: put("D.Ref", 100.0), path: "D.Ref", want: []any{100.0}},
		{name: "to:, two writes", body: "D.Ref := 5.0;", write: func(t testing.TB, r *outInstRig) { r.put(t, "D.Ref", 100.0); r.put(t, "D.Ref", 200.0) }, path: "D.Ref"},
		{name: "both:, assigned every scan", body: "D.SP := 5.0;", write: put("D.SP", 100.0), path: "D.SP"},
		{name: "both:, assigned once", body: "IF Cnt = 2 THEN D.SP := 5.0; END_IF;", write: put("D.SP", 100.0), path: "D.SP", want: []any{5.0, 100.0}},
		{name: "both:, never written before", write: put("D.SP", 100.0), path: "D.SP", want: []any{100.0}},
		{name: "both:, assigned once, refused", body: "IF Cnt = 2 THEN D.SP := 5.0; END_IF;", refuses: true, write: put("D.SP", 100.0), path: "D.SP", want: []any{5.0, 100.0}},
		{name: "both:, an object", body: "D.SP := 5.0; D.Ref := 6.0;", write: put("D", map[string]any{"SP": 100.0, "Ref": 101.0}), path: "D.SP"},
		{name: "event:, held FALSE by the program", body: "D.Reset := FALSE;", write: put("D.Reset", true), path: "D.Reset"},
		{name: "event:, left alone", write: put("D.Reset", true), path: "D.Reset", want: []any{true}},
		{name: "both:, refused, a client's retry", refuses: true, setup: refuse, write: put("D.SP", 50.0), path: "D.SP", want: []any{50.0, 50.0}},
		{name: "both:, refused, a Go host's write", refuses: true, setup: refuse,
			write: func(_ testing.TB, r *outInstRig) { _ = r.Tags().SetPath("D.SP", 50.0) }, path: "D.SP"},
		{name: "both:, refused, a Go host's write after a client's of another member", body: "D.Ref := 5.0;", refuses: true, setup: refuse, mid: put("D.Ref", 100.0),
			write: func(_ testing.TB, r *outInstRig) { _ = r.Tags().SetPath("D.SP", 50.0) }, path: "D.SP"},
		{name: "a Go host's write", write: func(_ testing.TB, r *outInstRig) { _ = r.Tags().SetPath("D.SP", 100.0) }, path: "D.SP", want: []any{100.0}},
	} {
		for _, p := range windowPoints {
			t.Run(c.name+"/"+p.String(), func(t *testing.T) {
				run := func(inWindow bool) (got []any, then int, stores string) {
					h := &windowHook{}
					r := newOutInstRigWith(t, p.opt(h), !c.refuses, c.body)
					if c.setup != nil {
						c.setup(t, r)
					}
					n, scan := r.drv.count(), r.Scan
					if c.mid != nil {
						scan = func() { r.clk.during(t, r.Scan, func() { c.mid(t, r) }) }
					}
					if inWindow {
						h.in(t, scan, func() { c.write(t, r) })
					} else {
						scan()
						c.write(t, r)
					}
					then = len(r.handed(n, c.path))
					for range 4 {
						stores += fmt.Sprintln(r.Tags().All())
						r.Scan()
					}
					return r.handed(n, c.path), then, stores
				}
				after, afterThen, afterStore := run(false)
				got, gotThen, gotStore := run(true)
				if gotThen != afterThen {
					t.Errorf("the scan's own push moved the driver %d times, and %d when written after the scan", gotThen, afterThen)
				}
				if c.setup == nil && c.want != nil && !reflect.DeepEqual(got, c.want) {
					t.Errorf("the driver got %v, want %v", got, c.want)
				}
				if c.want == nil && c.setup == nil && len(got) > 1 {
					t.Errorf("the driver got %v, want only the program's", got)
				}
				if !reflect.DeepEqual(got, after) {
					t.Errorf("the driver got %v, and %v when written after the scan", got, after)
				}
				if gotStore != afterStore {
					t.Errorf("the store went\n%sand after the scan it goes\n%s", gotStore, afterStore)
				}
			})
		}
	}
}

// refuse has a client command D.SP := 50 and the peer not take it, until the
// bound has passed.
func refuse(t testing.TB, r *outInstRig) {
	t.Helper()
	r.put(t, "D.SP", 50.0)
	r.Scan()
	r.tags.mu.Lock()
	for _, in := range r.tags.instList {
		for i := range in.push {
			if l := &in.push[i]; l.hold {
				l.handedAt = l.handedAt.Add(-time.Hour)
			}
		}
	}
	r.tags.mu.Unlock()
	r.Scan()
	if v, _ := r.Tags().ReadPath("D.Bad"); v != true {
		t.Fatal("setup: the command was not refused")
	}
}

// Another task commands a both: member the peer had refused at that value,
// just after a client commanded another one: the order client, task makes it
// a new command, and it goes out in that push.
func TestAnotherTasksCommandInThePushWindow(t *testing.T) {
	for _, c := range []struct {
		name string
		path string
		side string
		v    float64
	}{
		{"to:", "D.Ref", "D.Ref := 9.0;", 9},
		{"both:", "D.SP", "D.SP := 9.0;", 9},
		{"both:, at the refused value", "D.SP", "D.SP := 50.0;", 50},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := &windowHook{}
			r := newOutInstRigWith(t, windowPoint{early: true}.opt(h), false, "", c.side)
			refuse(t, r)
			n := r.drv.count()
			h.in(t, r.Scan, func() {
				r.put(t, c.path, 100.0)
				if err := r.ScanTask("side"); err != nil {
					t.Error(err)
				}
			})
			if got := r.drv.since(n, c.path); len(got) != 1 || got[0] != c.v {
				t.Errorf("the push carried %v, want the task's %v", got, c.v)
			}
			r.Scan()
			r.Scan()
			if got := r.drv.since(n, c.path); got[len(got)-1] != c.v {
				t.Errorf("the pushes carried %v, want them to end at %v", got, c.v)
			}
		})
	}
}

// The client's write lands while the other task scans: the order is the task,
// then the client. The task's command goes out in that push, also of a member
// nothing had commanded or that the peer refused at that value, and the
// client's in the next.
func TestAnotherTasksCommandInThePushWindowWithAClientsWriteDuringItsScan(t *testing.T) {
	for _, c := range []struct {
		name, path, side string
		setup            func(testing.TB, *outInstRig)
		client           any
		want             []any
	}{
		{"to:, never written", "D.Ref", "D.Ref := 9.0;", nil, 100.0, []any{9.0, 100.0}},
		{"both:", "D.SP", "D.SP := 9.0;", nil, 100.0, []any{9.0, 100.0}},
		{"both:, refused before", "D.SP", "D.SP := 9.0;", refuse, 100.0, []any{9.0, 100.0}},
		{"both:, at the refused value", "D.SP", "D.SP := 50.0;", refuse, 100.0, []any{100.0}},
		{"event:", "D.Reset", "D.Reset := FALSE;", nil, true, []any{true}},
		{"a member the task leaves alone", "D.Ref", "D.SP := 9.0;", nil, 100.0, []any{100.0}},
	} {
		for _, p := range windowPoints {
			if !p.early && !p.always {
				continue
			}
			t.Run(c.name+"/"+p.String(), func(t *testing.T) {
				run := func(during bool) (got, all []any, then int) {
					h := &windowHook{}
					r := newOutInstRigWith(t, p.opt(h), c.setup == nil, "", c.side)
					if c.setup != nil {
						c.setup(t, r)
					}
					n := r.drv.count()
					side := func() {
						if err := r.ScanTask("side"); err != nil {
							t.Error(err)
						}
					}
					client := func() { r.put(t, c.path, c.client) }
					h.in(t, r.Scan, func() {
						if during {
							r.clk.during(t, side, client)
						} else {
							side()
							client()
						}
						if got, _ := r.Tags().ReadPath(c.path); got != c.client {
							t.Errorf("%s = %v, want the client's %v", c.path, got, c.client)
						}
					})
					then = len(r.handed(n, c.path))
					r.Scan()
					r.Scan()
					return r.handed(n, c.path), r.drv.since(n, c.path), then
				}
				got, all, then := run(true)
				after, afterAll, afterThen := run(false)
				if !reflect.DeepEqual(got, c.want) {
					t.Errorf("the driver got %v, want %v", got, c.want)
				}
				if !reflect.DeepEqual(got, after) || then != afterThen {
					t.Errorf("the driver got %v (%d in that push), and %v (%d) when the client wrote just after the task", got, then, after, afterThen)
				}
				// Also a push that repeats the refused value is a command too many.
				if !reflect.DeepEqual(all, afterAll) {
					t.Errorf("the pushes carried %v, and %v when the client wrote just after the task", all, afterAll)
				}
			})
		}
	}
}

// A both: member the peer refused at 50 is written again in the window, at 50
// for a retry, while another task's commit of another member of the instance or
// a Go host's write comes before or after it. Both put a refused member back
// to what the peer shows, and neither may take a retry that still waits for
// the push: the same as the same writes just after the scan.
func TestRetryOfARefusedCommandInThePushWindow(t *testing.T) {
	for _, c := range []struct {
		seq string // c: a client writes 50, g: a Go host writes 50, G: it writes 70, s: the task commits another member,
		// o: a client writes that other member, S: the task assigns the refused 50
		want []any // what the pushes after that scan hand the driver
	}{
		{"c", []any{50.0, 50.0}},
		{"cs", []any{50.0, 50.0}},
		{"sc", []any{50.0, 50.0}},
		{"g", nil}, // no retry: a Go host's write of the refused value is none
		{"gs", nil},
		{"gc", []any{50.0, 50.0}},
		{"cg", []any{50.0, 50.0}},
		{"gsc", []any{50.0, 50.0}},
		{"gcs", []any{50.0, 50.0}},
		{"csg", []any{50.0, 50.0}},
		{"Gc", []any{50.0, 50.0}},
		{"cG", []any{70.0, 70.0}},
		{"oS", nil}, // only the member the client wrote waits
	} {
		for _, p := range windowPoints {
			t.Run(c.seq+"/"+p.String(), func(t *testing.T) {
				run := func(inWindow bool) (got []any, store string) {
					h := &windowHook{}
					r := newOutInstRigWith(t, p.opt(h), false, "", "IF D.Start THEN D.SP := 50.0; ELSE D.Ref := 9.0; END_IF;")
					refuse(t, r)
					writes := func() {
						for _, s := range c.seq {
							switch s {
							case 'c':
								r.put(t, "D.SP", 50.0)
							case 'g':
								_ = r.Tags().SetPath("D.SP", 50.0)
							case 'G':
								_ = r.Tags().SetPath("D.SP", 70.0)
							case 'o':
								r.put(t, "D.Ref", 100.0)
							case 's', 'S':
								if s == 'S' {
									r.put(t, "D.Start", true)
								}
								if err := r.ScanTask("side"); err != nil {
									t.Error(err)
								}
							}
						}
					}
					if inWindow {
						h.in(t, r.Scan, writes)
					} else {
						r.Scan()
						writes()
					}
					store = fmt.Sprint(r.Tags().All())
					n := r.drv.count()
					r.Scan()
					r.Scan()
					return r.drv.since(n, "D.SP"), store + fmt.Sprint(r.Tags().All())
				}
				got, store := run(true)
				after, afterStore := run(false)
				if len(c.want) == 0 && len(got) != 0 || len(c.want) > 0 && (len(got) == 0 || got[0] != c.want[0] || got[len(got)-1] != c.want[0]) {
					t.Errorf("the driver got %v, want %v", got, c.want)
				}
				if !reflect.DeepEqual(got, after) {
					t.Errorf("the driver got %v, and %v when written after the scan", got, after)
				}
				if store != afterStore {
					t.Errorf("the store went %s, and after the scan it goes %s", store, afterStore)
				}
			})
		}
	}
}

// A leadership that begins inside the window (another task's scan finds it)
// commands nothing with what a client wrote in the last one. The write was
// answered "done", so the value stands in the store.
func TestNewLeadershipInThePushWindowDropsOnlyTheCommand(t *testing.T) {
	h := &windowHook{}
	r := newOutInstRigWith(t, windowPoint{early: true, always: true}.opt(h), true, "")
	n := r.drv.count()
	h.in(t, r.Scan, func() {
		r.put(t, "D.Ref", 100.0)
		r.tags.newPushLeadership() // what the takeover does to the store's commands
	})
	for range 2 {
		if got, _ := r.Tags().ReadPath("D.Ref"); got != 100.0 {
			t.Errorf("D.Ref = %v, want the client's 100", got)
		}
		r.Scan()
	}
	if got := r.drv.since(n, "D.Ref"); got != nil {
		t.Errorf("the driver was handed %v, want nothing: nobody wrote it in this leadership", got)
	}
	r.put(t, "D.Ref", 101.0)
	r.Scan()
	if got := r.drv.since(n, "D.Ref"); !reflect.DeepEqual(got, []any{101.0}) {
		t.Errorf("the driver was handed %v, want the new leadership's 101", got)
	}
}

// Clients hammer interlocked outputs, plain and by member, while the main
// task scans freely: the driver is never handed anything but the program's.
func TestInterlockedOutputsNeverShowAnOutsideWrite(t *testing.T) {
	r := newOutsideRig(t, "Q := 5; Qb := FALSE; Qs.X := 6; Qs.Y := 7;", func(o *Options) { o.AlwaysWriteOutputs = true })
	r.Scan()
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for _, f := range []func(i int){
		func(i int) { r.put(t, "Q", 100+i%9) },
		func(i int) { r.Tags().SetBool("Qb", true) },
		func(i int) { r.put(t, "Qs.X", 100+i%9) },
		func(i int) { r.put(t, "Qs", map[string]any{"Y": 100 + i%9}) },
	} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
					f(i)
				}
			}
		}()
	}
	for range 3000 {
		r.Scan()
	}
	close(stop)
	wg.Wait()
	want := nio.Values{"Q": int64(5), "Qb": false, "Qs": map[string]any{"X": int64(6), "Y": int64(7)}}
	for _, got := range r.drv.trace() {
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("the driver was handed %v, want only %v", got, want)
		}
	}
}
