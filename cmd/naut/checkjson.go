package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/project"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// checkJSONSchema is the version of `naut check --json`'s object. A change
// that is not additive bumps it.
const checkJSONSchema = 1

// checkDiag is one diagnostic in `naut check --json`.
type checkDiag struct {
	File     string `json:"file"`          // project-relative, forward slashes; "" when none
	Line     int    `json:"line"`          // 1-based; 0 unknown
	Col      int    `json:"col"`           // 1-based; 0 unknown
	Severity string `json:"severity"`      // error | warning | info
	ID       string `json:"id"`            // the rule's code; "" while the site has none yet
	Message  string `json:"message"`       //
	Fix      string `json:"fix,omitempty"` // an obvious fix, when there is one
}

// checkReport is the whole `naut check --json` output.
type checkReport struct {
	Schema   int    `json:"schema"`
	Target   string `json:"target"`
	Files    int    `json:"files"`
	Errors   int    `json:"errors"`
	Warnings int    `json:"warnings"`
	Infos    int    `json:"infos"`
	// Complete is false whenever some of what was asked for was not looked
	// at, so the findings may not be all of them (checkSink.complete).
	Complete bool   `json:"complete"`
	Render   string `json:"render"`
	// RenderReason says why, only while render is "no-browser".
	RenderReason string `json:"render_reason,omitempty"`
	// RenderPages counts the screens' pages the browser opened.
	RenderPages int `json:"render_pages"`
	// RenderSkipped lists the screens that were not looked at while render is
	// "incomplete" (or "failed"): page and a stable reason word.
	RenderSkipped []checkSkip `json:"render_skipped"`
	// Silenced is every warning check: disable: or an @allow (or a row's
	// allow:) switched off that would otherwise have been a diagnostic.
	Silenced []checkSilenced `json:"silenced"`
	// SimOnly is there only with --sim-only.
	SimOnly     *checkSimOnly `json:"sim_only,omitempty"`
	Diagnostics []checkDiag   `json:"diagnostics"`
}

// checkSimOnly is what --sim-only did to the project in the directory given.
type checkSimOnly struct {
	// Replaced is everything that does something else than the project says.
	Replaced []project.SimReplaced `json:"replaced"`
}

// checkSkip is a screen naut check did not look at, and why: the reason is one
// of "budget", "route-parameter", "prebuilt" and "nested-project".
type checkSkip struct {
	Page   string `json:"page"`
	Reason string `json:"reason"`
}

// Diag is one thing naut check says. Every site that reports builds one
// and hands it to emit; the text printer and --json both read its fields.
type Diag struct {
	File     string
	Line     int // 0: no position
	Col      int
	Sev      string // sevError, sevWarning or sevInfo
	ID       string // the rule's code; see check_ids.go
	Msg      string
	Fix      string // an obvious fix, when there is one
	Raw      string // the text line, when the message already carries its own place (a manifest error, a helper's line)
	Implicit bool   // text omits the "error: " word (a bare line is an error)
	Prefix   string // "logix target: " / "siemens target: "
	SevFirst bool   // text puts the severity before Prefix (the Siemens lines)
	ShowID   bool   // text ends "[ID]": the sites that always did
	// JSON-only position, for a message that carries its own (a build
	// tool's "path:3:13: ..."): the text keeps the message as it is.
	JFile       string
	JLine, JCol int
	// Off marks a warning an @allow or a row's allow: switched off, with
	// Why as written: emit lists it under "silenced" and says nothing.
	Off bool
	Why string
	// Page is a screen warning's route, for "silenced"; else File serves.
	Page string
}

const (
	sevError   = "error"
	sevWarning = "warning"
	sevInfo    = "info"
)

// Text is the line naut check prints for d (without the newline).
func (d Diag) Text() string {
	if d.Raw != "" {
		return d.Raw
	}
	var b strings.Builder
	if d.File != "" {
		b.WriteString(d.File)
		if d.Line > 0 {
			fmt.Fprintf(&b, ":%d:%d", d.Line, d.Col)
		}
		b.WriteString(": ")
	}
	sev := ""
	if !d.Implicit {
		sev = d.Sev + ": "
	}
	if d.SevFirst {
		b.WriteString(sev)
		b.WriteString(d.Prefix)
	} else {
		b.WriteString(d.Prefix)
		b.WriteString(sev)
	}
	b.WriteString(d.Msg)
	if d.ShowID && d.ID != "" {
		b.WriteString(" [" + d.ID + "]")
	}
	return b.String()
}

// checkSilenced is a warning switched off: the rule's id, the screen or
// file it would have been said of, its place, and why.
type checkSilenced struct {
	ID     string `json:"id"`
	Page   string `json:"page"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
	Reason string `json:"reason,omitempty"` // "" for check: disable:
}

// checkSink is where runCheck's diagnostics go. In text mode each is
// printed as a line; in JSON mode they are collected and printed as one
// object at the end.
type checkSink struct {
	// off is the warnings the manifest switches off (check: disable:);
	// dropped counts those that would have been said.
	off     map[string]bool
	dropped int
	out     io.Writer
	json    bool
	diags   []checkDiag
	target  string
	files   int
	render  string // the JSON's "render": renderDone, renderOff, ...
	skipped []checkSkip
	reason  string        // the first reason given for renderNoBrowser
	pages   int           // pages opened, over all projects
	sim     *checkSimOnly // nil without --sim-only

	silenced []checkSilenced

	// What "complete" is worked out from (complete). Each mark says something
	// was looked at, so a return that sets none leaves it false.
	swept     bool     // every file was checked and none has an error
	manifests []string // directories with a manifest in scope
	crossed   []string // directories whose manifest was cross-checked to the end
	partial   bool     // a rule set did not run (stopped)
}

// complete reports whether the check looked at everything it was asked to.
// It is the only reading of the marks above.
func (s *checkSink) complete() bool {
	if !s.swept || s.partial {
		return false
	}
	for _, m := range s.manifests {
		if !slices.ContainsFunc(s.crossed, func(c string) bool { return filepath.Clean(c) == filepath.Clean(m) }) {
			return false
		}
	}
	return true
}

// stopped records that a set of rules could not run, where the check carries
// on to its end all the same.
func (s *checkSink) stopped() { s.partial = true }

var chk = &checkSink{}

// renderRank orders what "render" can say when a check covers several
// projects: the worst one is the one reported.
var renderRank = map[string]int{"": 0, renderNoHMI: 1, renderDone: 2, renderOff: 3, renderIncomplete: 4, renderNoBrowser: 5, renderFailed: 6}

// setRender records one project's render value; the worst across projects stays.
func (s *checkSink) setRender(v string) {
	if renderRank[v] > renderRank[s.render] {
		s.render = v
	}
}

// noBrowser records that a project's screens were not looked at, and why.
func (s *checkSink) noBrowser(reason string) {
	if s.reason == "" {
		s.reason = reason
	}
	s.setRender(renderNoBrowser)
}

// skip records a screen that was not looked at, and makes render "incomplete"
// unless something worse is already said.
func (s *checkSink) skip(page, reason string) {
	s.skipped = append(s.skipped, checkSkip{page, reason})
	s.setRender(renderIncomplete)
}

// silence records, once, a warning that was switched off. Only emit calls it.
func (s *checkSink) silence(d Diag) {
	file, line := d.File, d.Line
	if d.JFile != "" {
		file, line = d.JFile, d.JLine
	} else if m := reFileAt.FindStringSubmatch(file); m != nil && line == 0 {
		// a tag's place is written into File (manifestLoc.tag)
		file, d.File = m[1], m[1]
		line, _ = strconv.Atoi(m[2])
	}
	v := checkSilenced{ID: d.ID, Page: filepath.ToSlash(d.Page), File: filepath.ToSlash(file), Line: line, Reason: d.Why}
	if v.Page == "" {
		v.Page = filepath.ToSlash(d.File)
	}
	if !slices.Contains(s.silenced, v) {
		s.silenced = append(s.silenced, v)
	}
}

// emit reports d. Every warning naut check gives or switches off comes
// through here: check: disable: (chk.off, for warnings about the project;
// elsewhere the site marks d.Off) and @allow alike, so each is listed.
func emit(d Diag) {
	if d.Sev == sevWarning && (d.Off || chk.off[d.ID]) {
		chk.silence(d)
		if !d.Off {
			chk.dropped++ // the caller counted it
		}
		return
	}
	if d.Fix == "" {
		d.Fix = checkFixes[d.ID]
	}
	if chk.json {
		cd := checkDiag{File: filepath.ToSlash(d.File), Line: d.Line, Col: d.Col, Severity: d.Sev, ID: d.ID, Message: d.Msg, Fix: d.Fix}
		if d.JFile != "" {
			cd.File, cd.Line, cd.Col = filepath.ToSlash(d.JFile), d.JLine, d.JCol
		}
		chk.diags = append(chk.diags, cd)
		return
	}
	fprintln(chk.out, d.Text())
}

// say prints a line that is not a diagnostic (the per-file counts and the
// summary): text mode only.
func say(format string, a ...any) {
	if !chk.json {
		fprintf(chk.out, format, a...)
	}
}

// dw and de are a warning and an error with the usual "file: sev: msg" text.
func dwf(file, id, format string, a ...any) { dw(file, id, fmt.Sprintf(format, a...)) }
func def(file, id, format string, a ...any) { de(file, id, fmt.Sprintf(format, a...)) }

// dbare is an error whose text has no "error:" word; dposf a diagnostic
// at line:col; dbarepos both.
func dbare(file, id, format string, a ...any) {
	emit(Diag{File: file, Sev: sevError, Implicit: true, ID: id, Msg: fmt.Sprintf(format, a...)})
}
func dposf(file string, line, col int, sev, id, format string, a ...any) {
	emit(Diag{File: file, Line: line, Col: col, Sev: sev, ID: id, Msg: fmt.Sprintf(format, a...)})
}
func dbarepos(file string, line, col int, id, format string, a ...any) {
	emit(Diag{File: file, Line: line, Col: col, Sev: sevError, Implicit: true, ID: id, Msg: fmt.Sprintf(format, a...)})
}

var reFileAt = regexp.MustCompile(`^(.+):(\d+):\d+$`)

// hmiPos reads the position a build tool's message starts with
// ("hmi/src/app.css:3:13: Unexpected ..."): the one place a message's text
// is read for a position, because the message is another tool's.
var reHMIPos = regexp.MustCompile(`^([^\s:][^:]*):(\d+):(\d+): `)

func hmiDiag(file, id, sev, msg string) Diag {
	d := Diag{File: file, Sev: sev, ID: id, Msg: "hmi: " + msg}
	if m := reHMIPos.FindStringSubmatch(msg); m != nil {
		d.JFile = m[1]
		d.JLine, _ = strconv.Atoi(m[2])
		d.JCol, _ = strconv.Atoi(m[3])
	}
	return d
}

// off is a warning an @allow, a row's allow: or a check: disable: the site
// read itself switched off. The caller does not count it.
func off(d Diag, reason string) {
	d.Sev, d.Off, d.Why = sevWarning, true, reason
	emit(d)
}

func dw(file, id, msg string) { emit(Diag{File: file, Sev: sevWarning, ID: id, Msg: msg}) }
func de(file, id, msg string) { emit(Diag{File: file, Sev: sevError, ID: id, Msg: msg}) }

func (s *checkSink) report(target string, files int) checkReport {
	r := checkReport{Schema: checkJSONSchema, Target: target, Files: files, Complete: s.complete(), Render: s.render, RenderPages: s.pages, RenderSkipped: s.skipped, Silenced: s.silenced, SimOnly: s.sim, Diagnostics: s.diags}
	if r.Render == "" {
		r.Render = renderNoHMI
	}
	if r.Render == renderNoBrowser {
		r.RenderReason = s.reason
	}
	if r.RenderSkipped == nil {
		r.RenderSkipped = []checkSkip{}
	}
	if r.Silenced == nil {
		r.Silenced = []checkSilenced{}
	}
	if r.Diagnostics == nil {
		r.Diagnostics = []checkDiag{}
	}
	for _, d := range s.diags {
		switch d.Severity {
		case "error":
			r.Errors++
		case "warning":
			r.Warnings++
		default:
			r.Infos++
		}
	}
	return r
}

func (s *checkSink) writeJSON(w io.Writer, target string, files int) {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(s.report(target, files))
}

// emitManifestErr reports an error from loading the manifest. The decoder's
// errors begin with the manifest's name already (manifestLoc.say); an error
// that joins several (the I/O list's rule problems) is one diagnostic each,
// carrying the rule's own ID.
func emitManifestErr(loc manifestLoc, err error) {
	leaves := []error{err}
	if j, ok := err.(interface{ Unwrap() []error }); ok {
		leaves = j.Unwrap()
	}
	for _, e := range leaves {
		id := "manifest/load"
		var p iolist.Problem
		if errors.As(e, &p) {
			id = "io-list/problem"
			if p.ID != "" {
				id = p.ID
			}
		}
		id = simID(e, id)
		emit(Diag{File: loc.file, Sev: sevError, ID: id, Msg: e.Error(), Raw: loc.say(e)})
	}
}
