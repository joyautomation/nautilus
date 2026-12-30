package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/lint"
)

// renderWarningRule is every render/ warning at once.
const renderWarningRule = "hmi/render-warning"

// unreadMimicAllows warns of an "allow" in a mimic no screen reads it from: a
// project with its own app draws a mimic inside its +page.svelte, and that
// file is the screen's.
func unreadMimicAllows(dir string, sources map[string]string) (warns int) {
	for _, file := range sources {
		if strings.HasSuffix(file, ".mimic.json") {
			return 0 // the default app: each mimic is a screen
		}
	}
	for _, m := range hmibuild.Mimics(dir) {
		file := filepath.Join(dir, filepath.FromSlash(m))
		raw, err := os.ReadFile(file)
		var doc struct {
			Allow json.RawMessage `json:"allow"`
		}
		if err != nil || json.Unmarshal(raw, &doc) != nil || doc.Allow == nil {
			continue
		}
		warns++
		emit(Diag{File: file, Sev: sevWarning, ID: lint.PragmaRule, ShowID: true,
			Msg: `"allow" is not read in a project with its own hmi/ app, so it switches nothing off: put <!-- (* @allow render/...: why *) --> in the +page.svelte that draws this mimic`})
	}
	return warns
}

// pageAllowable is whether @allow in a screen's file can name id. Errors
// are in neither list: nothing silences them.
func pageAllowable(id string) bool {
	return id == renderWarningRule || id == project.RenderBlockedRule || slices.Contains(hmicheck.WarningRules, id)
}

// pageAllows reads the @allow pragmas in each screen's own file (sources, by
// route id): what each switches off, by route, and warns of a pragma with no
// reason (which still takes effect) or an ID it can't switch off. It returns
// how many warnings it gave.
func pageAllows(sources map[string]string, pages []hmicheck.Page) (allowed map[string]map[string]bool, errs, warns int) {
	allowed = map[string]map[string]bool{}
	for _, p := range pages {
		file := sources[p.ID]
		if file == "" {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		allowed[p.ID] = map[string]bool{}
		var given []pageAllow
		if strings.HasSuffix(file, ".mimic.json") {
			var bad int
			given, bad = mimicAllows(file, raw)
			errs += bad
		} else {
			for _, a := range lint.TargetAllows(string(raw)) {
				for _, t := range a.IDs {
					given = append(given, pageAllow{t.ID, t.Line, t.Col})
				}
			}
			for _, f := range lint.ReasonFindings(string(raw)) {
				warns++
				emit(Diag{File: file, Line: f.Line, Col: f.Col, Sev: sevWarning, ID: f.Rule, Msg: f.Message, ShowID: true})
			}
		}
		for _, g := range given {
			if pageAllowable(g.id) {
				allowed[p.ID][g.id] = true
				continue
			}
			warns++
			emit(Diag{File: file, Line: g.line, Col: g.col, Sev: sevWarning, ID: lint.PragmaRule, ShowID: true,
				Msg: "@allow " + g.id + ": in a screen's file only its render/ warnings (and hmi/render-blocked) can be switched off, so this switches nothing off"})
		}
	}
	return allowed, errs, warns
}

// pageAllow is one ID a screen's file switches off, and where it says so.
type pageAllow struct {
	id        string
	line, col int
}

// mimicAllows reads a mimic's "allow": ["render/sideways: why"], JSON having
// no comment for a pragma to sit in. Each entry is read as the text of an
// @allow pragma, and one with no reason is an error that switches nothing off.
func mimicAllows(file string, raw []byte) (out []pageAllow, errs int) {
	var doc struct {
		Allow json.RawMessage `json:"allow"`
	}
	if json.Unmarshal(raw, &doc) != nil || doc.Allow == nil {
		return nil, 0 // a mimic that isn't JSON fails the build, which says so
	}
	at := func(s string) (line, col int) {
		i := max(bytes.Index(raw, []byte(s)), 0)
		return 1 + bytes.Count(raw[:i], []byte("\n")), i - bytes.LastIndexByte(raw[:i], '\n')
	}
	bad := func(where, msg string) {
		line, col := at(where)
		errs++
		emit(Diag{File: file, Line: line, Col: col, Sev: sevError, ID: lint.NoReasonRule, Msg: msg, ShowID: true})
	}
	var entries []string
	if json.Unmarshal(doc.Allow, &entries) != nil {
		bad(`"allow"`, `"allow" is a list of "rule: why" strings, as ["render/sideways: a wide table, scrolled on purpose"]`)
		return nil, errs
	}
	for _, e := range entries {
		var ids []string
		reason := false
		for _, a := range lint.TargetAllows("(* @allow " + e + " *)") {
			reason = a.Reason
			for _, t := range a.IDs {
				ids = append(ids, t.ID)
			}
		}
		if !reason || len(ids) == 0 {
			bad(e, fmt.Sprintf(`"allow" entry %q needs a rule and a reason, as "render/sideways: why"`, e))
			continue
		}
		line, col := at(e)
		for _, id := range ids {
			out = append(out, pageAllow{id, line, col})
		}
	}
	return out, errs
}

// renderWarning says one finding about a screen's look, unless check:
// disable: or the screen's @allow switches its rule off. It returns how many
// warnings it gave.
func renderWarning(file string, f hmicheck.Finding, allowed map[string]map[string]bool) int {
	a := allowed[f.Page]
	if chk.off[f.Rule] || chk.off[renderWarningRule] || a[f.Rule] || a[renderWarningRule] {
		chk.silence(f.Rule, f.Page)
		return 0
	}
	d := hmiDiag(file, f.Rule, sevWarning, f.String())
	d.ShowID = true
	emit(d)
	return 1
}
