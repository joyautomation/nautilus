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
		fs, out, err := renderWith(ctx, f.open, "http://x", pages)
		if out != Done || err != nil || len(fs) != 0 {
			t.Errorf("out=%v err=%v %+v", out, err, fs)
		}
	})
	t.Run("machine: browser fails on everything, blank page too", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1, "/ok": -1}, blankFails: true}
		_, out, err := renderWith(ctx, f.open, "http://x", pages)
		if out != MachineFailed || err == nil {
			t.Errorf("out=%v err=%v, want MachineFailed with an error", out, err)
		}
	})
	t.Run("machine: browser will not start", func(t *testing.T) {
		f := &fakeBrowsers{launchErr: errors.New("no chrome")}
		_, out, err := renderWith(ctx, f.open, "http://x", pages)
		if out != MachineFailed || err == nil {
			t.Errorf("out=%v err=%v", out, err)
		}
	})
	t.Run("a slow first load that works on the second try is clean", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": 1}}
		fs, out, err := renderWith(ctx, f.open, "http://x", pages)
		if out != Done || err != nil || len(fs) != 0 || f.opened != 2 {
			t.Errorf("out=%v err=%v opened=%d %+v", out, err, f.opened, fs)
		}
	})
	t.Run("page: the blank page works, the page fails twice", func(t *testing.T) {
		f := &fakeBrowsers{failures: map[string]int{"/hang": -1}}
		fs, out, err := renderWith(ctx, f.open, "http://x", pages)
		if out != PageFailed || err != nil || len(fs) != 1 || !fs[0].Failed || !fs[0].Error || fs[0].Page != "/hang" {
			t.Errorf("out=%v err=%v %+v", out, err, fs)
		}
	})
	t.Run("the whole budget ran out: machine, no second browser", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		f := &fakeBrowsers{failures: map[string]int{"/ok": -1}}
		_, out, err := renderWith(cctx, f.open, "http://x", pages)
		if out != MachineFailed || err == nil || f.opened != 1 {
			t.Errorf("out=%v err=%v opened=%d", out, err, f.opened)
		}
	})
}
