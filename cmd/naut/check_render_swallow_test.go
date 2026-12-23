package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/hmicheck"
)

// A layout that tells the browser every error is handled hides none from the
// check (#2119), in the screens naut builds. Runs in the rig job; skips
// without a browser.
func TestCheckRenderFailsPagesALayoutHidesTheErrorsOf(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	old := hmicheck.Settle
	hmicheck.Settle = 300 * time.Millisecond
	defer func() { hmicheck.Settle = old }()
	const fine = "<h1>hello operator</h1><p>all fine here</p>"
	onMount := func(body string) string {
		return "<script>\n\timport { onMount } from 'svelte';\n\tonMount(() => { " + body + " });\n</script>\n" + fine
	}
	dir := writeFxProject(t, map[string]string{
		"+layout.svelte":       "<script>\n\tlet { children } = $props();\n\twindow.onerror = () => true;\n\twindow.onunhandledrejection = (e) => e.preventDefault();\n</script>\n\n{@render children()}\n",
		"+page.svelte":         fine,
		"mount/+page.svelte":   onMount("throw new Error('thrown in onMount')"),
		"timer/+page.svelte":   onMount("setTimeout(() => { throw new Error('thrown in a timer') })"),
		"promise/+page.svelte": onMount("Promise.reject(new Error('a rejected promise'))"),
	})
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"--json", dir}); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
	}
	if code != 1 {
		t.Errorf("code=%d render=%q", code, r.Render)
	}
	var said []string
	for _, d := range r.Diagnostics {
		if d.ID == "hmi/render-error" {
			said = append(said, d.Message)
		}
	}
	// one finding for each page that throws, and none for the page that does
	// not: the router and the kit raise nothing under the same layout
	want := map[string]string{"/mount": "thrown in onMount", "/timer": "thrown in a timer", "/promise": "a rejected promise"}
	if len(said) != len(want) {
		t.Errorf("findings: %q", said)
	}
	for page, text := range want {
		all := strings.Join(said, "\n")
		if !strings.Contains(all, "screen "+page+" ") || !strings.Contains(all, text) {
			t.Errorf("%s: %q not said in %q", page, text, said)
		}
	}
}
