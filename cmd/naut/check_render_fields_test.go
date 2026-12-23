package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
)

// Why "render" is "no-browser" is in "render_reason": a machine where naut
// cannot listen must not read as one with no browser (#2124). And
// NAUT_RENDER_TIMEOUT is the time of the whole render. No real browser.
func TestCheckRenderSaysWhyItDidNotRender(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in browser is a shell script")
	}
	fx := writeFxProject(t, map[string]string{"+page.svelte": "<h1>hello</h1>"})
	// a browser that is found and exits at once
	broken := filepath.Join(t.TempDir(), "browser.sh")
	if err := os.WriteFile(broken, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(t *testing.T) checkReport {
		t.Helper()
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"--json", fx}); return code })
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil || code != 0 {
			t.Fatalf("exit %d, %v\n%s", code, err, out)
		}
		return r
	}
	want := func(t *testing.T, r checkReport, render, reason string) {
		t.Helper()
		if r.Render != render || r.RenderReason != reason || r.RenderPages != 0 {
			t.Errorf("render=%q reason=%q pages=%d, want %q %q 0: %+v", r.Render, r.RenderReason, r.RenderPages, render, reason, r.Diagnostics)
		}
	}
	t.Run("no browser", func(t *testing.T) {
		t.Setenv("NAUT_BROWSER", "none")
		want(t, run(t), renderNoBrowser, "not-found")
	})
	t.Run("listen fails", func(t *testing.T) {
		t.Setenv("NAUT_BROWSER", broken)
		old := renderListen
		renderListen = func(string, string) (net.Listener, error) { return nil, errors.New("no loopback") }
		defer func() { renderListen = old }()
		want(t, run(t), renderNoBrowser, "listen")
	})
	t.Run("browser fails", func(t *testing.T) {
		t.Setenv("NAUT_BROWSER", broken)
		want(t, run(t), renderNoBrowser, "browser-failed")
	})
	t.Run("timeout not a duration", func(t *testing.T) {
		t.Setenv("NAUT_BROWSER", broken)
		t.Setenv(hmicheck.RenderTimeoutEnv, "soon")
		r := run(t)
		want(t, r, renderNoBrowser, "browser-failed")
		said := false
		for _, d := range r.Diagnostics {
			said = said || d.ID == "hmi/not-rendered" && strings.Contains(d.Message, hmicheck.RenderTimeoutEnv)
		}
		if !said {
			t.Errorf("the bad setting isn't named: %+v", r.Diagnostics)
		}
	})
	t.Run("timeout ends the render", func(t *testing.T) {
		t.Setenv("NAUT_BROWSER", broken)
		t.Setenv(hmicheck.RenderTimeoutEnv, "1ns")
		r := run(t)
		want(t, r, renderIncomplete, "")
		if len(r.RenderSkipped) != 1 || r.RenderSkipped[0] != (checkSkip{"/", "budget"}) {
			t.Errorf("skipped=%v, want / for the budget", r.RenderSkipped)
		}
	})
}

// Over several projects the first reason is kept, and it is said only while
// "render" is still "no-browser": a worse outcome drops it.
func TestCheckReportRenderReason(t *testing.T) {
	s := &checkSink{}
	s.noBrowser(reasonListen)
	s.noBrowser(reasonNotFound)
	if r := s.report("", 0); r.RenderReason != reasonListen {
		t.Errorf("reason=%q, want the first, listen", r.RenderReason)
	}
	s.setRender(renderFailed)
	if r := s.report("", 0); r.Render != renderFailed || r.RenderReason != "" {
		t.Errorf("render=%q reason=%q, want failed and none", r.Render, r.RenderReason)
	}
}
