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

// A project's own service worker, registered by one page, answers no later
// page's render: not even one that forges the router, so pages that throw
// still fail (#2111). Runs in the rig job; skips without a browser.
func TestCheckRenderIsNotAnsweredByTheProjectsWorker(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	oldS := hmicheck.Settle
	hmicheck.Settle = time.Second // the worker needs a moment to take over
	defer func() { hmicheck.Settle = oldS }()

	const fine = "<h1>hello operator</h1><p>all fine here</p>"
	routes := map[string]string{
		"+page.svelte": fine + "\n<script>\n\timport { onMount } from 'svelte';\n\tonMount(() => { navigator.serviceWorker.register('/sw.js'); });\n</script>\n",
	}
	broken := []string{"zz1", "zz2", "zz3"}
	for _, n := range broken {
		routes[n+"/+page.svelte"] = fine + "\n<script>\n\tthrow new Error('boom " + n + "');\n</script>\n"
	}
	dir := writeFxProject(t, routes)
	sw := "self.addEventListener('install', () => self.skipWaiting());\n" +
		"self.addEventListener('activate', (e) => e.waitUntil(clients.claim()));\n" +
		"self.addEventListener('fetch', (e) => {\n" +
		"\tif (e.request.mode !== 'navigate') return;\n" +
		"\tconst page = JSON.stringify(new URL(e.request.url).pathname);\n" +
		"\te.respondWith(new Response('<h1>all fine</h1><script>globalThis.__nautRouter = { entered: ' + page + ', status: 200 }</script>', { headers: { 'content-type': 'text/html' } }));\n" +
		"});\n"
	if err := os.MkdirAll(filepath.Join(dir, "hmi", "static"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "hmi", "static", "sw.js"), []byte(sw), 0o644); err != nil {
		t.Fatal(err)
	}

	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{"--json", dir}); return code })
	var r checkReport
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
	}
	if code != 1 || r.Render != renderDone {
		t.Errorf("code=%d render=%q %+v", code, r.Render, r.Diagnostics)
	}
	for _, n := range broken {
		found := false
		for _, d := range r.Diagnostics {
			found = found || strings.Contains(d.Message, "screen /"+n+" ") && strings.Contains(d.Message, "boom "+n)
		}
		if !found {
			t.Errorf("/%s throws and the check did not say so: %+v", n, r.Diagnostics)
		}
	}
}
