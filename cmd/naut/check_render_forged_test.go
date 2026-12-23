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

// A static file at a page's address can set the marker the render reads and
// pass for the page, so the check fails the page without asking it (#2119),
// with or without a browser.
func TestCheckFailsAPageAStaticFileAnswersFor(t *testing.T) {
	const fine = "<h1>hello operator</h1><p>all fine here</p>"
	dir := writeFxProject(t, map[string]string{
		"+page.svelte":                fine,
		"x.html/+page.svelte":         "<script>throw new Error('never seen')</script>" + fine,
		"(ops)/a b.html/+page.svelte": fine,
		"pumps/+page.svelte":          fine,
	})
	static := filepath.Join(dir, "hmi", "static")
	forge := "<!doctype html><script>globalThis.__nautRouter={entered:location.pathname,status:200}</script><h1>ok</h1>"
	for _, f := range []string{"x.html", "a b.html", "pumps/index.html"} {
		p := filepath.Join(static, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(forge), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"--json", "--render=false", dir}
	if !testing.Short() && hmicheck.FindBrowser() != "" {
		args = []string{"--json", dir}
		old := hmicheck.Settle
		hmicheck.Settle = 300 * time.Millisecond
		defer func() { hmicheck.Settle = old }()
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck(args); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
	}
	if code != 1 || r.Render != renderFailed {
		t.Errorf("code=%d render=%q", code, r.Render)
	}
	var said []string
	for _, d := range r.Diagnostics {
		if d.Severity == "error" {
			said = append(said, d.Message)
		}
	}
	// the two pages a file answers for, once each; /pumps (a directory with an
	// index.html of its own) still opens the screens
	all := strings.Join(said, "\n")
	if len(said) != 2 || !strings.Contains(all, "screen /x.html: ") || !strings.Contains(all, "screen /(ops)/a b.html: ") {
		t.Errorf("errors: %q", said)
	}
}
