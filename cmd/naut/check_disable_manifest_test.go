package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/project"
)

// check: disable: silences a warning about the project, out of the count
// too, and leaves the others.
func TestCheckDisableSilencesAManifestWarning(t *testing.T) {
	check := func(disable string) string {
		dir := t.TempDir()
		for name, text := range map[string]string{
			"nautilus.yaml": "tasks:\n  - program: program.st\n" + disable + "tags:\n  - { name: Out, role: output, type: REAL }\n  - { name: Spare, role: state, init: 0.0 }\ntag-meta:\n  Ghost: { desc: nobody }\n",
			"program.st":    "PROGRAM Main\nOut := 1.0;\nEND_PROGRAM\n",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"-render=false", dir}); return code })
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		return out
	}
	if out := check(""); !strings.Contains(out, "which no program binds") || !strings.Contains(out, "2 warning(s)") {
		t.Fatalf("with nothing disabled:\n%s", out)
	}
	out := check("check:\n  disable: [tags/declared-unbound]\n")
	if strings.Contains(out, "which no program binds") || !strings.Contains(out, "Ghost") || !strings.Contains(out, "1 warning(s)") {
		t.Errorf("disabled:\n%s", out)
	}
}

// Every ID check.disable takes for a project warning is one naut check has,
// and check.disable still refuses one it does not.
func TestManifestWarningsAreCheckIDs(t *testing.T) {
	for id := range project.ManifestWarnings {
		if !slices.ContainsFunc(checkIDs, func(c struct{ ID, Fix string }) bool { return c.ID == id }) {
			t.Errorf("%s is not a check ID", id)
		}
	}
	bad := project.CheckConfig{Disable: []string{"tags/no-such-rule"}}
	if _, err := bad.Structure(); err == nil {
		t.Error("check.disable took an ID that is no rule")
	}
}

// A silenced warning comes off the count once, the checkout's and one said
// before the manifest is checked among them (#2203).
func TestCheckDisableCountsWhatItSilences(t *testing.T) {
	check := func(disable string) string {
		dir := t.TempDir()
		for name, text := range map[string]string{
			"nautilus.yaml": "tasks:\n  - program: program.st\n" + disable + "tags:\n  - { name: Out, role: output, type: REAL }\n  - { name: Spare, role: state, init: 0.0 }\ncheckout:\n  signoff: single\n",
			"program.st":    "PROGRAM Main\nOut := 1.0;\nEND_PROGRAM\n",
			"blank.sfc":     "",
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		var ob, eb bytes.Buffer
		if code := checkoutMain([]string{"init", "--project", dir}, &ob, &eb); code != 0 {
			t.Fatalf("checkout init %d: %s", code, eb.String())
		}
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{"-render=false", dir}); return code })
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out)
		}
		return out
	}
	if out := check(""); !strings.Contains(out, "3 warning(s)") {
		t.Fatalf("with nothing disabled:\n%s", out)
	}
	out := check("check:\n  disable: [checkout/warning, diagram/empty-chart]\n")
	if strings.Contains(out, "signoff") || strings.Contains(out, "empty chart") || !strings.Contains(out, "1 warning(s)") {
		t.Errorf("disabled:\n%s", out)
	}
}

// Every warning naut check says by a literal ID can be switched off: by
// check: disable:, by @allow (st/), or by its deploy target's rules. A new
// one that is none of these goes in project.ManifestWarnings (#2203).
func TestEveryCheckWarningCanBeSilenced(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// dw and dwf; dposf; a Diag literal; hmiDiag, the ID before the severity.
	const id = `"([a-z]+/[a-z0-9-]+)"`
	said := regexp.MustCompile(`(?:\bdwf?\([^\n]*?, |sevWarning, |Sev: +sevWarning, +ID: +)` + id + `|` + id + `, sevWarning`)
	seen := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range said.FindAllStringSubmatch(string(src), -1) {
			id := m[1] + m[2]
			seen++
			area, _, _ := strings.Cut(id, "/")
			switch {
			case project.ManifestWarnings[id], id == project.DocsIntroRule, id == project.RenderBlockedRule:
			case area == "st", area == "logix", area == "siemens", area == "io", area == "req":
			default:
				t.Errorf("%s: nothing switches off the warning %s", f, id)
			}
		}
	}
	// The render/ rules are said by the finding's own rule, not by a literal
	// (TestRenderRulesAreRegistered), hmi/render-warning names them all, and
	// lint/allow-no-reason and render/allow-unused are said by constant
	// (TestRenderWarningsAreSilenceable).
	if listed := len(project.ManifestWarnings) - len(hmicheck.WarningRules) - 3; seen < listed {
		t.Errorf("found %d warnings said, fewer than the %d listed: the pattern misses some", seen, listed)
	}
}
