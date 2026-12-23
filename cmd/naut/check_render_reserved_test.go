package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/hmicheck"
)

// A page at an address naut's server answers itself, or beside a static file,
// never starts the screens, so an operator can't open it: the render says so
// instead of done (#2107). Runs in the rig job; skips without a browser.
func TestCheckRenderFailsPagesTheServerAnswers(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	oldS := hmicheck.Settle
	hmicheck.Settle = 300 * time.Millisecond
	defer func() { hmicheck.Settle = oldS }()
	run := func(dir string) (int, checkReport) {
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"--json", dir}); return code })
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
		}
		return code, r
	}
	const fine = "<h1>hello operator</h1><p>all fine here</p>"
	project := func(names ...string) string {
		routes := map[string]string{"+page.svelte": fine}
		for _, n := range names {
			routes[n+"/+page.svelte"] = fine
		}
		dir := writeFxProject(t, routes)
		if err := os.MkdirAll(filepath.Join(dir, "hmi", "static"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "hmi", "static", "s"), []byte("a file"), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}

	if code, r := run(project("pumps", "api-notes", "signin-help")); code != 0 || r.Render != renderDone {
		t.Errorf("ordinary pages: code=%d render=%q %+v", code, r.Render, r.Diagnostics)
	}

	names := []string{"api/x", "api/state", "signin", "alarm-ack/x", "auth/oidc/start", "_nautilus", "_nautilus/x", "s"}
	code, r := run(project(names...))
	if code != 1 || r.Render != renderFailed {
		t.Errorf("code=%d render=%q", code, r.Render)
	}
	for _, n := range names {
		var said []string
		for _, d := range r.Diagnostics {
			if strings.Contains(d.Message, "screen /"+n+" ") || strings.Contains(d.Message, "screen /"+n+": ") {
				said = append(said, d.Message)
			}
		}
		// that one finding only: nothing about what naut's own page looks like
		want := "its address /" + n + " does not open the screens"
		if n == "s" {
			want = "its address is also a file of the build (s:"
		}
		if len(said) != 1 || !strings.Contains(said[0], want) {
			t.Errorf("/%s: %q", n, said)
		}
	}
}
