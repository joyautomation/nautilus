package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/joyautomation/nautilus/internal/iolist"
	"io"
	"path/filepath"
	"regexp"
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
	Schema      int         `json:"schema"`
	Target      string      `json:"target"`
	Files       int         `json:"files"`
	Errors      int         `json:"errors"`
	Warnings    int         `json:"warnings"`
	Infos       int         `json:"infos"`
	Render      string      `json:"render"`
	Diagnostics []checkDiag `json:"diagnostics"`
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

// checkSink is where runCheck's diagnostics go. In text mode each is
// printed as a line; in JSON mode they are collected and printed as one
// object at the end.
type checkSink struct {
	out    io.Writer
	json   bool
	diags  []checkDiag
	target string
	files  int
	render string // the JSON's "render": renderDone, renderOff, ...
}

var chk = &checkSink{}

// emit reports d. It returns d's severity so a caller can count.
func emit(d Diag) {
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
	fmt.Fprintln(chk.out, d.Text())
}

// say prints a line that is not a diagnostic (the per-file counts and the
// summary): text mode only.
func say(format string, a ...any) {
	if !chk.json {
		fmt.Fprint(chk.out, fmt.Sprintf(format, a...))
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

func dw(file, id, msg string) { emit(Diag{File: file, Sev: sevWarning, ID: id, Msg: msg}) }
func de(file, id, msg string) { emit(Diag{File: file, Sev: sevError, ID: id, Msg: msg}) }

func (s *checkSink) report(target string, files int) checkReport {
	r := checkReport{Schema: checkJSONSchema, Target: target, Files: files, Render: s.render, Diagnostics: s.diags}
	if r.Render == "" {
		r.Render = renderNoHMI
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
		emit(Diag{File: loc.file, Sev: sevError, ID: id, Msg: e.Error(), Raw: loc.say(e)})
	}
}
