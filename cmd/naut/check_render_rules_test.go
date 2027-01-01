package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/lint"
)

// Every warning about how a screen looks has an ID that check: disable: takes
// and naut check knows.
func TestRenderRulesAreRegistered(t *testing.T) {
	for _, r := range hmicheck.WarningRules {
		if !project.ManifestWarnings[r] {
			t.Errorf("%s: check: disable: does not take it", r)
		}
		if checkFixes[r] == "" {
			t.Errorf("%s: no fix offered", r)
		}
	}
}

// What switches a screen's warning off: check: disable: (the rule, or
// hmi/render-warning for all), or @allow in the screen's own file, a pragma
// in a +page.svelte and "allow" in a mimic. A silenced one is not counted.
func TestRenderWarningsAreSilenceable(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	sources := map[string]string{
		"/":    write("+page.svelte", "<!-- (* @allow render/sideways: a wide table, on purpose *) -->\n<h1>x</h1>\n"),
		"/m":   write("m.mimic.json", `{"allow": ["render/contrast render/overlap: the vendor's drawing"], "equipment": []}`),
		"/bad": write("bad.mimic.json", `{"allow": ["render/sideways", "render/nosuch: why", "hmi/render-error: why"]}`),
		"/str": write("str.mimic.json", `{"allow": "render/sideways: why"}`),
		"/no":  write("no.mimic.json", `{"equipment": []}`),
	}
	old := chk
	defer func() { chk = old }()
	chk = &checkSink{out: io.Discard, json: true}
	var pages []hmicheck.Page
	for _, id := range []string{"/", "/m", "/bad", "/str", "/no", "/built-in"} {
		pages = append(pages, hmicheck.Page{ID: id})
	}
	allowed, warns := pageAllows(sources, pages)
	// bad: one entry with no reason (which still takes effect) and two IDs it
	// can't switch off. str: not a list.
	said := func() (out []string) {
		for _, d := range chk.diags {
			if d.Severity != sevWarning {
				t.Errorf("not a warning: %+v", d)
			}
			out = append(out, d.ID)
		}
		slices.Sort(out)
		return out
	}
	want := []string{lint.NoReasonRule, allowUnusedRule, allowUnusedRule, allowUnusedRule}
	if got := said(); warns != 4 || !slices.Equal(got, want) {
		t.Errorf("warns=%d said %v", warns, got)
	}
	// and check: disable: switches each of the two off
	chk = &checkSink{out: io.Discard, json: true, off: (&project.CheckConfig{Disable: []string{lint.NoReasonRule, allowUnusedRule}}).WarningsDisabled()}
	pageAllows(sources, pages)
	unreadMimicAllows(dir, map[string]string{"/": sources["/"]})
	if len(chk.diags) != 0 || chk.dropped != 7 {
		t.Errorf("disabled: %d said, %d dropped", len(chk.diags), chk.dropped)
	}
	chk = &checkSink{out: io.Discard, json: true}
	for _, c := range []struct {
		page, rule string
		quiet      bool
	}{
		{"/", hmicheck.RuleSideways, true},
		{"/", hmicheck.RuleContrast, false},
		{"/m", hmicheck.RuleContrast, true},
		{"/m", hmicheck.RuleOverlap, true},
		{"/m", hmicheck.RuleSideways, false},
		{"/bad", hmicheck.RuleSideways, true},
		{"/str", hmicheck.RuleSideways, false},
		{"/no", hmicheck.RuleSideways, false},
		{"/built-in", hmicheck.RuleSideways, false},
	} {
		n := renderWarning("nautilus.yaml", hmicheck.Finding{Page: c.page, Rule: c.rule, Text: "t"}, allowed)
		if (n == 0) != c.quiet {
			t.Errorf("%s %s: counted %d, want quiet=%v", c.page, c.rule, n, c.quiet)
		}
		if got := slices.ContainsFunc(chk.silenced, func(s checkSilenced) bool { return s.ID == c.rule && s.Page == c.page }); got != c.quiet {
			t.Errorf("%s %s: recorded as silenced=%v", c.page, c.rule, got)
		}
	}
	for _, off := range []string{hmicheck.RuleSideways, renderWarningRule} {
		chk.off = map[string]bool{off: true}
		if n := renderWarning("nautilus.yaml", hmicheck.Finding{Page: "/no", Rule: hmicheck.RuleSideways}, nil); n != 0 {
			t.Errorf("check: disable: [%s] should silence render/sideways", off)
		}
	}
	chk.off = nil

	// A mimic's "allow" is read where the mimic is a screen (the default app);
	// an app's pages are its screens, so there it is said to do nothing.
	if n := unreadMimicAllows(dir, map[string]string{"/": sources["/m"]}); n != 0 {
		t.Errorf("default app: %d warnings", n)
	}
	// m, bad and str carry an "allow"; no does not
	if n := unreadMimicAllows(dir, map[string]string{"/": sources["/"]}); n != 3 {
		t.Errorf("app project: %d warnings, want 3", n)
	}
}

// The same, through naut check and a browser: the ID is said, and check:
// disable: and a screen's own file each silence it. Runs in the rig job;
// skips without a browser.
func TestCheckRenderRuleIDsAndAllow(t *testing.T) {
	if testing.Short() {
		t.Skip("renders in a browser")
	}
	if hmicheck.FindBrowser() == "" {
		t.Skip("no Chrome, Chromium or Edge on this machine")
	}
	oldS := hmicheck.Settle
	hmicheck.Settle = 300 * time.Millisecond
	defer func() { hmicheck.Settle = oldS }()
	run := func(dir, rule string) (said int, silenced bool) {
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"--json", dir}); return code })
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil || code != 0 || r.Render != renderDone {
			t.Fatalf("exit %d render=%q: %v\n%s", code, r.Render, err, out)
		}
		for _, d := range r.Diagnostics {
			if d.ID == rule {
				said++
			}
			if d.ID == renderWarningRule {
				t.Errorf("a finding with no rule of its own: %+v", d)
			}
		}
		return said, slices.ContainsFunc(r.Silenced, func(s checkSilenced) bool { return s.ID == rule })
	}
	add := func(file, text string) {
		b, _ := os.ReadFile(file)
		if err := os.WriteFile(file, append(b, text...), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const wide = `<div style="width:900px">a wide table</div>`
	app := func() string { return writeFxProject(t, map[string]string{"+page.svelte": wide}) }
	mimic := func(allow string) string {
		dir := writeFxProject(t, nil)
		mf := filepath.Join(dir, "nautilus.yaml")
		b, _ := os.ReadFile(mf)
		if err := os.WriteFile(mf, []byte(strings.Replace(string(b), "server:\n  hmi: hmi\n", "", 1)), 0o644); err != nil {
			t.Fatal(err)
		}
		add(filepath.Join(dir, "big.mimic.json"), `{`+allow+`"canvas": {"width": 4000, "height": 2500}, "equipment": [{"id": "T", "component": "Tank", "x": 100, "y": 100}]}`)
		return dir
	}

	if said, _ := run(app(), hmicheck.RuleSideways); said != 1 {
		t.Errorf("want one render/sideways, got %d", said)
	}
	dir := app()
	add(filepath.Join(dir, "nautilus.yaml"), "check:\n  disable: [render/sideways]\n")
	if said, silenced := run(dir, hmicheck.RuleSideways); said != 0 || !silenced {
		t.Errorf("check: disable: said=%d silenced=%v", said, silenced)
	}
	dir = app()
	add(filepath.Join(dir, "hmi", "src", "routes", "+page.svelte"), "\n<!-- (* @allow render/sideways: scrolled on purpose *) -->\n")
	if said, silenced := run(dir, hmicheck.RuleSideways); said != 0 || !silenced {
		t.Errorf("@allow in +page.svelte: said=%d silenced=%v", said, silenced)
	}
	// in an app project a mimic's "allow" is read by nothing, and said so
	dir = app()
	add(filepath.Join(dir, "big.mimic.json"), `{"allow": ["render/sideways: x"], "canvas": {"width": 800, "height": 600}, "equipment": []}`)
	if said, _ := run(dir, allowUnusedRule); said != 1 {
		t.Errorf("app project: want one warning that the mimic's allow is not read, got %d", said)
	}
	if said, _ := run(mimic(""), hmicheck.RuleSmallDrawing); said != 1 {
		t.Errorf("mimic: want one render/small-drawing, got %d", said)
	}
	if said, silenced := run(mimic(`"allow": ["render/small-drawing: a wall display"], `), hmicheck.RuleSmallDrawing); said != 0 || !silenced {
		t.Errorf("mimic allow: said=%d silenced=%v", said, silenced)
	}
}

// A reasonless @allow in a program warns, and check: disable: switches that
// off too, as it does for a screen's file, from folders below the manifest.
func TestCheckDisableSilencesAllowNoReason(t *testing.T) {
	for _, c := range []struct {
		file, disable string
		want          int
	}{
		{"program.st", "", 1},
		{"program.st", "check:\n  disable: [lint/allow-no-reason]\n", 0},
		{"programs/sub/program.st", "", 1},
		{"programs/sub/program.st", "check:\n  disable: [lint/allow-no-reason]\n", 0},
	} {
		dir := t.TempDir()
		for name, body := range map[string]string{
			"nautilus.yaml": "tasks:\n  - program: " + c.file + "\n" + c.disable + "tags:\n  - { name: Out, role: output, type: REAL }\n",
			c.file:          "PROGRAM Main (* @allow LD001 *)\nOut := 1.0;\nEND_PROGRAM\n",
		} {
			p := filepath.Join(dir, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		out := captureStdout(t, func() int { return runCheck([]string{"--json", "-render=false", dir}) })
		var r checkReport
		if err := json.Unmarshal([]byte(out), &r); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		n := 0
		for _, d := range r.Diagnostics {
			if d.ID == lint.NoReasonRule {
				n++
			}
		}
		if n != c.want || r.Warnings != c.want {
			t.Errorf("%s %q: %d said, %d counted, want %d: %+v", c.file, c.disable, n, r.Warnings, c.want, r.Diagnostics)
		}
	}
}
