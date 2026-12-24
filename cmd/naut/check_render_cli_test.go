package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/hmicheck"
)

func writeFxProject(t *testing.T, routes map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"nautilus.yaml": "name: fx\nserver:\n  hmi: hmi\ntasks:\n  - { program: main.st, scan: 100ms }\ntags:\n  - { name: Counter, role: setpoint, type: INT, init: 0 }\n  - { name: Out1, role: output, type: INT, init: 0 }\n",
		"main.st":       "PROGRAM Main\nOut1 := Counter;\nEND_PROGRAM\n",
	}
	for r, body := range routes {
		files["hmi/src/routes/"+r] = body
	}
	for name, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// naut check's JSON "render" at the command line, with a real browser: done
// only when every page was loaded, incomplete (with the page listed) when one
// was not, failed and hmi/render-failed for a page that hangs the browser.
// Runs in the rig job (naut-rig-tests.txt), which has Chrome; skips without
// one, and in -short.
func TestCheckRenderDoneIncompleteAndFailedAtTheCLI(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	oldS, oldL := hmicheck.Settle, hmicheck.LoadTimeout
	hmicheck.Settle, hmicheck.LoadTimeout = 300*time.Millisecond, 4*time.Second
	defer func() { hmicheck.Settle, hmicheck.LoadTimeout = oldS, oldL }()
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
	const spin = "<script>for(;;){}</script><h1>hello</h1>"

	if code, r := run(writeFxProject(t, map[string]string{"+page.svelte": fine})); code != 0 || r.Render != renderDone || len(r.RenderSkipped) != 0 || r.RenderPages != 1 || r.RenderReason != "" {
		t.Errorf("a page that loads: code=%d render=%q pages=%d reason=%q skipped=%v %+v", code, r.Render, r.RenderPages, r.RenderReason, r.RenderSkipped, r.Diagnostics)
	}
	code, r := run(writeFxProject(t, map[string]string{"+page.svelte": fine, "[id]/+page.svelte": spin}))
	if code != 0 || r.Render != renderIncomplete || len(r.RenderSkipped) != 1 || r.RenderSkipped[0] != (checkSkip{"/[id]", "route-parameter"}) {
		t.Errorf("a route with a parameter: code=%d render=%q skipped=%v", code, r.Render, r.RenderSkipped)
	}
	code, r = run(writeFxProject(t, map[string]string{"+page.svelte": spin}))
	failed := false
	for _, d := range r.Diagnostics {
		failed = failed || d.ID == "hmi/render-failed"
	}
	if code != 1 || r.Render != renderFailed || !failed || r.RenderPages != 0 {
		t.Errorf("a page that hangs: code=%d render=%q %+v", code, r.Render, r.Diagnostics)
	}
}

// A page is opened at its own address whatever its folder is called, so what
// it throws is seen (#2101): names the address has to encode, and pages in a
// (group). A page whose address opens another one is an error, never done.
// Runs in the rig job, like the one above.
func TestCheckRenderOpensEveryFolderName(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	oldS := hmicheck.Settle
	hmicheck.Settle = 300 * time.Millisecond
	defer func() { hmicheck.Settle = oldS }()
	run := func(routes map[string]string) (int, checkReport) {
		var code int
		dir := writeFxProject(t, routes)
		out := captureStdout(t, func() int { code = runCheck([]string{"--json", dir}); return code })
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
		}
		return code, r
	}
	const fine = "<h1>hello operator</h1><p>all fine here</p>"
	names := []string{"pump station", "ü", "a%b", "h#y", "q?x", "f:", "g(h)", "(ops)/pumps"}
	works, throws := map[string]string{"+page.svelte": fine}, map[string]string{"+page.svelte": fine}
	for i, n := range names {
		works[n+"/+page.svelte"] = fine
		throws[n+"/+page.svelte"] = fmt.Sprintf("<script>throw new Error('page%d threw')</script>", i)
	}
	// an address as a person writes it, which the browser leaves unencoded
	works["link/+page.svelte"] = "<script>import { goto } from '$app/navigation'; goto('/f:');</script>"
	if code, r := run(works); code != 0 || r.Render != renderDone {
		t.Errorf("pages that work: code=%d render=%q %+v", code, r.Render, r.Diagnostics)
	}
	code, r := run(throws)
	if code != 1 {
		t.Errorf("pages that throw: code=%d", code)
	}
	for i, n := range names {
		found := false
		for _, d := range r.Diagnostics {
			found = found || d.ID == "hmi/render-error" && strings.Contains(d.Message, "screen /"+n+" ") && strings.Contains(d.Message, fmt.Sprintf("page%d threw", i))
		}
		if !found {
			t.Errorf("/%s throws and the check doesn't say so: %+v", n, r.Diagnostics)
		}
	}
	code, r = run(map[string]string{"+page.svelte": fine, "(a)/x/+page.svelte": fine, "(b)/x/+page.svelte": fine})
	said := false
	for _, d := range r.Diagnostics {
		said = said || strings.Contains(d.Message, "screen /(b)/x ") && strings.Contains(d.Message, "opens screen /(a)/x instead")
	}
	if code != 1 || r.Render != renderFailed || !said {
		t.Errorf("two folders at one address: code=%d render=%q %+v", code, r.Render, r.Diagnostics)
	}
}

// A screen naut did not build (a finished build, or one planted in .naut/hmi)
// and a project below the one given are named, never "no-hmi".
func TestCheckRenderSaysWhichScreensItDidNotOpen(t *testing.T) {
	run := func(dir string, args ...string) checkReport {
		var code int
		out := captureStdout(t, func() int {
			code = runCheck(append(append([]string{"--json", "-render=false"}, args...), dir))
			return code
		})
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
		}
		return r
	}
	pre := writeFxProject(t, nil)
	if err := os.MkdirAll(filepath.Join(pre, "hmi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pre, "hmi", "index.html"), []byte("<h1>x</h1>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := run(pre); r.Render != renderIncomplete || len(r.RenderSkipped) != 1 || r.RenderSkipped[0] != (checkSkip{"hmi", "prebuilt"}) {
		t.Errorf("prebuilt: render=%q skipped=%v", r.Render, r.RenderSkipped)
	}
	outer := t.TempDir()
	inner := writeFxProject(t, map[string]string{"+page.svelte": "<h1>x</h1>"})
	if err := os.Rename(inner, filepath.Join(outer, "plant")); err != nil {
		t.Fatal(err)
	}
	if r := run(outer); r.Render != renderIncomplete || len(r.RenderSkipped) != 1 || r.RenderSkipped[0].Reason != "nested-project" {
		t.Errorf("nested: render=%q skipped=%v", r.Render, r.RenderSkipped)
	}
	// no screen anywhere: no-hmi
	bare := writeFxProject(t, nil)
	if err := os.WriteFile(filepath.Join(bare, "nautilus.yaml"), []byte("name: fx\ntasks:\n  - { program: main.st, scan: 100ms }\ntags:\n  - { name: Counter, role: setpoint, type: INT, init: 0 }\n  - { name: Out1, role: output, type: INT, init: 0 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if r := run(bare); r.Render != renderNoHMI || len(r.RenderSkipped) != 0 {
		t.Errorf("no screen: render=%q skipped=%v", r.Render, r.RenderSkipped)
	}
}

// The plain output names a prebuilt screen that was not opened and how to have
// it checked (#2151), and following that remedy makes the line go away. It is
// said only when a render was asked for, never in --json, and does not change
// the exit code. No browser is needed: nothing of a prebuilt screen is opened.
func TestCheckRenderPlainOutputNamesAPrebuiltScreen(t *testing.T) {
	t.Setenv("NAUT_BROWSER", "none")
	run := func(args ...string) string {
		t.Helper()
		var code int
		out := captureStdout(t, func() int { code = runCheck(args); return code })
		if code != 0 {
			t.Errorf("naut check %v: exit %d, want 0\n%s", args, code, out)
		}
		return out
	}
	write := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const said = "not looked at (prebuilt"
	page := map[string]string{"+page.svelte": "<h1>hello</h1>"}

	named := writeFxProject(t, nil)
	write(filepath.Join(named, "hmi", "index.html"), "<h1>x</h1>")
	left := writeFxProject(t, page) // its source is there, and the leftover build wins
	write(filepath.Join(left, ".naut", "hmi", "index.html"), "<h1>x</h1>")

	for _, c := range []struct{ name, dir, screen, how string }{
		{"server.hmi names a build", named, "screen hmi ", "name the app's source in server.hmi"},
		{"a build in .naut/hmi", left, "screen .naut/hmi ", "with no .naut/hmi in it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			out := run("--render", c.dir)
			if n := strings.Count(out, said); n != 1 {
				t.Fatalf("said %d times, want once:\n%s", n, out)
			}
			for _, line := range strings.Split(out, "\n") {
				if strings.Contains(line, said) && (!strings.Contains(line, c.screen) || !strings.Contains(line, c.how)) {
					t.Errorf("line %q lacks %q or %q", line, c.screen, c.how)
				}
			}
			if out := run("-render=false", c.dir); strings.Contains(out, said) {
				t.Errorf("said with no render asked for:\n%s", out)
			}
			out = run("--json", "--render", c.dir)
			if !json.Valid([]byte(out)) || strings.Contains(out, said) {
				t.Errorf("--json changed:\n%s", out)
			}
		})
	}

	// what the line says to do works
	if err := os.RemoveAll(filepath.Join(left, ".naut")); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(named, "hmi", "src", "routes", "+page.svelte"), page["+page.svelte"])
	for _, dir := range []string{named, left} {
		if out := run("--render", dir); strings.Contains(out, said) || !strings.Contains(out, "builds: 1 page") {
			t.Errorf("after the remedy:\n%s", out)
		}
	}
}
