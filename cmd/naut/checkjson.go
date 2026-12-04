package main

import (
	"encoding/json"
	"fmt"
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
	Diagnostics []checkDiag `json:"diagnostics"`
}

// checkSink is where runCheck's output lines go. In text mode a line is
// printed as it is; in JSON mode it is also (for chkf/chkln lines, not
// chkinfof's summary lines) read back into a checkDiag, and nothing is
// printed.
type checkSink struct {
	out    io.Writer
	json   bool
	diags  []checkDiag
	target string
	files  int
}

var chk = &checkSink{}

func (s *checkSink) line(text string, diag bool) {
	if !s.json {
		fmt.Fprint(s.out, text)
		return
	}
	if diag {
		s.diags = append(s.diags, parseCheckLine(strings.TrimRight(text, "\n")))
	}
}

func chkf(format string, a ...any) { chk.line(fmt.Sprintf(format, a...), true) }
func chkln(a ...any)               { chk.line(fmt.Sprintln(a...), true) }

// chkinfof is for lines that are not diagnostics (the per-file counts and
// the summary): printed in text mode, absent from the JSON.
func chkinfof(format string, a ...any) { chk.line(fmt.Sprintf(format, a...), false) }

var (
	reDiagPos  = regexp.MustCompile(`^(.+?):(\d+):(\d+): (.*)$`)
	reDiagFile = regexp.MustCompile(`^([^\s:][^:]*): (.*)$`)
	reDiagSev  = regexp.MustCompile(`^(?:(?:logix|siemens) target: )?(?:(error|warning|info): )?(.*)$`)
	reDiagRule = regexp.MustCompile(`^(.*) \[([A-Za-z][A-Za-z0-9/._-]*)\]$`)
)

// parseCheckLine reads one printed diagnostic line (gcc style, in a few
// shapes) into its fields. A line with no severity word is an error, as
// the exit code treats it.
func parseCheckLine(l string) checkDiag {
	d := checkDiag{Severity: "error"}
	rest := l
	if m := reDiagPos.FindStringSubmatch(l); m != nil {
		d.File = m[1]
		d.Line, _ = strconv.Atoi(m[2])
		d.Col, _ = strconv.Atoi(m[3])
		rest = m[4]
	} else if m := reDiagFile.FindStringSubmatch(l); m != nil && looksLikeFile(m[1]) {
		d.File = m[1]
		rest = m[2]
	}
	d.File = filepath.ToSlash(d.File)
	sm := reDiagSev.FindStringSubmatch(rest)
	if sm[1] != "" {
		d.Severity = sm[1]
	}
	rest = sm[2]
	if rm := reDiagRule.FindStringSubmatch(rest); rm != nil {
		rest, d.ID = rm[1], rm[2]
	}
	d.Message = rest
	return d
}

// looksLikeFile says whether the text before the first ": " is a path
// (no spaces, or a known extension) and not the start of a sentence.
func looksLikeFile(s string) bool {
	if !strings.ContainsAny(s, "/.") {
		return false
	}
	return !strings.ContainsAny(s, " ") || strings.Contains(s, ".yaml") || strings.Contains(s, ".st")
}

func (s *checkSink) report(target string, files int) checkReport {
	r := checkReport{Schema: checkJSONSchema, Target: target, Files: files, Diagnostics: s.diags}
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
