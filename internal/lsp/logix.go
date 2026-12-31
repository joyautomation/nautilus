//go:build !js

package lsp

// The Logix deploy target's rules, on the keystroke.
//
// A project whose nautilus.yaml declares `target: logix` is deployed to an
// Allen-Bradley controller through the L5X writer (logix/writer), and a
// construct the writer cannot express must be a squiggle where it is typed,
// not a download failure (docs/design/logix-authoring.md §5.1). `naut check`
// runs the same rules over the same sources; the two must agree.
//
// Native only: the browser playground (GOOS=js) does not link the writer,
// 533 KB of wasm code, so its editor shows no Logix-target diagnostics
// (logix_js.go).

import (
	"path/filepath"
	"strconv"

	"github.com/joyautomation/nautilus/internal/stproject"
	"github.com/joyautomation/nautilus/lang/st"
	logix "github.com/joyautomation/nautilus/logix/writer"
)

const logixSource = "nautilus (logix target)"

// logixDiagnostics checks one program buffer against the Logix target.
// libs are the project's library sources in their original languages (the
// dialect's first), as stproject.PreludeSources returns them. The caller
// runs this only on a buffer that compiles: target rules on a broken file
// are noise.
//
// Libraries are not checked on their own. A library's types and blocks are
// checked where a program uses them, which is also where the writer meets
// them; so a file with no PROGRAM, in any language, has no target
// diagnostics.
func logixDiagnostics(path, text string, libs []string) []Diagnostic {
	if !stproject.DeclaresProgram(text) {
		return nil
	}
	if logix.Language(path) == "" {
		return []Diagnostic{logixDiag(text, programLine(text), "",
			"only ladder (.ld), structured text (.st) and FBD (.fbd) programs are in the Logix subset; SFC comes later")}
	}
	diags, warnings, err := logix.CheckProgramWarnings(path, text, logixProgramTags(path), libs...)
	if err != nil {
		return []Diagnostic{logixDiag(text, programLine(text), "", err.Error())}
	}
	out := make([]Diagnostic, 0, len(diags)+len(warnings))
	for _, d := range diags {
		if d.Lib != "" && d.Lib != text {
			// A line of a library's block is not a line of this document:
			// said at the program, naming the library's own.
			at := "a library's block, line " + strconv.Itoa(d.Line)
			if lib, ok := stproject.LibraryFile(path, d.Lib, nil); ok {
				at = filepath.Base(lib) + ":" + strconv.Itoa(d.Line)
			}
			out = append(out, logixDiag(text, programLine(text), d.Rule, at+": "+d.Message))
			continue
		}
		out = append(out, logixDiag(text, d.Line, d.Rule, d.Message))
	}
	quiet := logixQuiet(path)
	for _, d := range warnings {
		if quiet[d.Rule] {
			continue // check: disable: in nautilus.yaml
		}
		w := logixDiag(text, d.Line, d.Rule, d.Message)
		w.Severity = SeverityWarning
		out = append(out, w)
	}
	return out
}

// logixProgramTags are the tags of path's project that are a Logix
// program's own, whose name there is what the rules judge.
func logixProgramTags(path string) map[string]logix.ProgramTag {
	e := manifestFor(path)
	if e == nil || len(e.logixTags) == 0 {
		return nil
	}
	out := make(map[string]logix.ProgramTag, len(e.logixTags))
	for k, t := range e.logixTags {
		out[k] = logix.ProgramTag(t)
	}
	return out
}

// logixDiag squiggles a whole line: the writer's diagnostics carry a line
// and no column.
func logixDiag(text string, line int, rule, msg string) Diagnostic {
	if line < 1 {
		line = 1
	}
	return Diagnostic{
		Range:    lineRange(text, line),
		Severity: SeverityError,
		Code:     rule,
		Source:   logixSource,
		Message:  msg,
	}
}

// programLine is the line of the PROGRAM keyword, where a diagnostic about
// the program as a whole belongs.
func programLine(text string) int {
	for _, t := range st.Lex(text) {
		if t.Type == st.TokenProgram {
			return t.Line
		}
	}
	return 1
}
