package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/hmicheck"
)

// naut check's render lets a page reach only its own origin: a request to
// another host is the warning hmi/render-blocked (naming the host, not the
// URL), check: disable: [hmi/render-blocked] silences it, and
// --render-external lifts the block.
func TestCheckRenderBlockedWarningAndHowToQuietIt(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	oldS := hmicheck.Settle
	hmicheck.Settle = 300 * time.Millisecond
	defer func() { hmicheck.Settle = oldS }()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	host := ln.Addr().String()
	page := fmt.Sprintf(`<h1>hello operator</h1><script>fetch("http://%s/secret/path?q=1").catch(()=>{})</script>`, host)
	run := func(disable bool, args ...string) ([]checkDiag, []checkSilenced) {
		dir := writeFxProject(t, map[string]string{"+page.svelte": page})
		if disable {
			mf := filepath.Join(dir, "nautilus.yaml")
			b, _ := os.ReadFile(mf)
			if err := os.WriteFile(mf, append(b, []byte("check:\n  disable: [hmi/render-blocked]\n")...), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var code int
		out := captureStdout(t, func() int { code = runCheck(append([]string{"--json"}, append(args, dir)...)); return code })
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("not JSON (exit %d): %v\n%s", code, err, out)
		}
		if code != 0 {
			t.Errorf("a blocked request is a warning, exit %d: %+v", code, r.Diagnostics)
		}
		var got []checkDiag
		for _, d := range r.Diagnostics {
			if d.ID == "hmi/render-blocked" {
				got = append(got, d)
			}
		}
		return got, r.Silenced
	}
	got, silenced := run(false)
	if len(silenced) != 0 {
		t.Errorf("nothing is disabled, yet silenced: %+v", silenced)
	}
	if len(got) != 1 || got[0].Severity != sevWarning || !strings.Contains(got[0].Message, host) || strings.Contains(got[0].Message, "secret") {
		t.Errorf("want one warning naming %s and not the URL's path, got %+v", host, got)
	}
	got, silenced = run(true)
	if len(silenced) != 1 || silenced[0].ID != "hmi/render-blocked" || silenced[0].Page != "/" || silenced[0].Reason != "" {
		t.Errorf("silenced = %+v, want hmi/render-blocked on /", silenced)
	}
	if len(got) != 0 {
		t.Errorf("check: disable: [hmi/render-blocked] should silence it: %+v", got)
	}
	if got, _ := run(false, "--render-external"); len(got) != 0 {
		t.Errorf("--render-external should lift the block: %+v", got)
	}
}
