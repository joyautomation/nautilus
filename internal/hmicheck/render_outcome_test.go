package hmicheck

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// fakeBrowsers hands out lookers whose look fails on the URLs failOn says,
// for as many times as that URL has failures left; "about:blank" fails when
// blankFails is set (a machine that fails on everything).
type fakeBrowsers struct {
	failures   map[string]int // url suffix → failures left
	blankFails bool
	opened     int
	launchErr  error
	noLoad     map[string]bool // page suffix → the look answers "never finished loading"
}

type fakeLooker struct{ f *fakeBrowsers }

func (f *fakeBrowsers) open() (looker, error) {
	if f.launchErr != nil {
		return nil, f.launchErr
	}
	f.opened++
	return &fakeLooker{f}, nil
}

func (l *fakeLooker) close() {}
func (l *fakeLooker) look(_ context.Context, url, page string, v view) ([]Finding, error) {
	if url == "about:blank" {
		if l.f.blankFails {
			return nil, errors.New("blank failed")
		}
		return nil, nil
	}
	for suffix := range l.f.noLoad {
		if strings.HasSuffix(url, suffix) {
			return []Finding{{Page: page, View: v.name, Error: true, NoLoad: true, Text: "the page didn't finish loading"}}, nil
		}
	}
	for suffix, n := range l.f.failures {
		if strings.HasSuffix(url, suffix) && n != 0 {
			if n > 0 {
				l.f.failures[suffix]--
			}
			return nil, errors.New("context deadline exceeded")
		}
	}
	return nil, nil
}

func TestRenderOutcomes(t *testing.T) {
	ctx := context.Background()
	pages := []string{"/ok", "/hang"}

	t.Run("done", func(t *testing.T) {
		f := &fakeBrowsers{}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		fs, out := r.Findings, r.Outcome
		if out != Done || err != nil || len(fs) != 0 {
			t.Errorf("out=%v err=%v %+v", out, err, fs)
		}
	})
	t.Run("machine: browser fails on everything, blank page too", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1, "/ok": -1}, blankFails: true}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		out := r.Outcome
		if out != MachineFailed || err == nil {
			t.Errorf("out=%v err=%v, want MachineFailed with an error", out, err)
		}
	})
	t.Run("machine: browser will not start", func(t *testing.T) {
		f := &fakeBrowsers{launchErr: errors.New("no chrome")}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		out := r.Outcome
		if out != MachineFailed || err == nil {
			t.Errorf("out=%v err=%v", out, err)
		}
	})
	t.Run("a slow first load that works on the second try is clean", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": 1}}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		fs, out := r.Findings, r.Outcome
		if out != Done || err != nil || len(fs) != 0 || f.opened != 2 {
			t.Errorf("out=%v err=%v opened=%d %+v", out, err, f.opened, fs)
		}
	})
	t.Run("page: the blank page works, the page fails twice", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1}}
		r, err := renderWith(ctx, f.open, "http://x", pages)
		fs, out := r.Findings, r.Outcome
		if out != PageFailed || err != nil || len(fs) != 1 || !fs[0].Failed || !fs[0].Error || fs[0].Page != "/hang" {
			t.Errorf("out=%v err=%v %+v", out, err, fs)
		}
	})
	t.Run("the whole budget ran out: incomplete, pages listed, no second browser", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		f := &fakeBrowsers{failures: map[string]int{"/ok": -1}}
		r, err := renderWith(cctx, f.open, "http://x", pages)
		out := r.Outcome
		if out != Incomplete || err != nil || f.opened != 1 || len(r.Skipped) != 2 || r.Skipped[0] != (Skip{"/ok", SkipBudget}) {
			t.Errorf("out=%v err=%v opened=%d skipped=%+v", out, err, f.opened, r.Skipped)
		}
	})
	t.Run("a route with a parameter is listed, not done", func(t *testing.T) {
		f := &fakeBrowsers{}
		r, err := renderWith(ctx, f.open, "http://x", []string{"/ok", "/a/[id]"})
		if r.Outcome != Incomplete || err != nil || len(r.Skipped) != 1 || r.Skipped[0] != (Skip{"/a/[id]", SkipRouteParameter}) {
			t.Errorf("%+v %v", r, err)
		}
	})
	t.Run("a page failure beats a skipped page", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1}}
		r, _ := renderWith(ctx, f.open, "http://x", []string{"/hang", "/a/[id]"})
		if r.Outcome != PageFailed || len(r.Skipped) != 1 {
			t.Errorf("%+v", r)
		}
	})
	t.Run("a budget cut still lists the routes with a parameter", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		f := &fakeBrowsers{failures: map[string]int{"/1": -1}}
		r, err := renderWith(cctx, f.open, "http://x", []string{"/", "/1", "/2", "/[id]"})
		want := []Skip{{"/", SkipBudget}, {"/1", SkipBudget}, {"/2", SkipBudget}, {"/[id]", SkipRouteParameter}}
		if err != nil || r.Outcome != Incomplete || len(r.Skipped) != len(want) {
			t.Fatalf("%+v %v", r, err)
		}
		for i := range want {
			if r.Skipped[i] != want[i] {
				t.Errorf("skipped[%d] = %v, want %v", i, r.Skipped[i], want[i])
			}
		}
	})
	t.Run("a first launch at the deadline: every page has a parameter, all are listed", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		f := &fakeBrowsers{launchErr: context.Canceled}
		r, err := renderWith(cctx, f.open, "http://x", []string{"/[a]", "/b/[c]"})
		if err != nil || r.Outcome != Incomplete || len(r.Skipped) != 2 || r.Skipped[0].Reason != SkipRouteParameter {
			t.Errorf("%+v %v", r, err)
		}
	})
	t.Run("a page that never finishes loading is failed, not done", func(t *testing.T) {
		f := &fakeBrowsers{noLoad: map[string]bool{"/slow": true}}
		r, err := renderWith(ctx, f.open, "http://x", []string{"/ok", "/slow"})
		if err != nil || r.Outcome != PageFailed || len(r.Findings) == 0 || !r.Findings[0].Error {
			t.Errorf("%+v %v", r, err)
		}
	})
}
