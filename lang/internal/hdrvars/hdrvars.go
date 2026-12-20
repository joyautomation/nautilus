// Package hdrvars scans the ST declaration header that precedes a
// graphical body (.fbd, .sfc) for the diagram's variables panel, and
// locates one declaration's text so the panel can delete it.
//
// Line-based and deliberately forgiving: it reads the header's raw text
// (so Init is the verbatim initializer an editor can round-trip) rather
// than a parsed AST. It understands the compact forms people actually
// write — several declarations on one line, and a whole section on one
// line (`VAR A : BOOL; B : BOOL; END_VAR`) — which a one-match-per-line
// scan silently truncated to the first declaration.
package hdrvars

import (
	"github.com/joyautomation/nautilus/lang/st"
	"regexp"
	"strings"
)

// Decl is one `name : TYPE [:= init];` declaration.
type Decl struct {
	Name    string
	Type    string
	Init    string
	Section string // VAR, VAR_EXTERNAL, VAR_INPUT, …
	// Constant marks a declaration in a `VAR CONSTANT` (or
	// `VAR_EXTERNAL CONSTANT`) section — the section keyword's qualifier.
	Constant bool
	Line     int // 1-based line of the declaration
}

// sectionRe matches a section opener at the start of a line — the keyword
// plus optional qualifiers — capturing the keyword; the rest of the line
// may carry declarations (a compact section).
var sectionRe = regexp.MustCompile(`(?i)^\s*(VAR(?:_[A-Z_]+)?)\b((?:\s+(?:RETAIN|NON_RETAIN|CONSTANT|PERSISTENT)\b)*)`)
var endVarRe = regexp.MustCompile(`(?i)\bEND_VAR\b`)
var identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Scan returns every declaration in header, in source order. Comments are
// blanked first (positions preserved), so a commented-out declaration or
// section keyword is never read as real. A declaration is read whole, up
// to its `;`, as lang/st does: its names, its `:` and its type may each
// stand on another line. Line is the line of the declared name.
func Scan(header string) []Decl {
	var out []Decl
	section := ""
	constant := false
	// acc is the text of the open section since its keyword, the lines
	// joined by "\n"; marks maps an offset in acc to the line it came from.
	var acc strings.Builder
	type mark struct{ off, line int }
	var marks []mark
	lineOf := func(off int) int {
		l := 0
		for _, m := range marks {
			if m.off > off {
				break
			}
			l = m.line
		}
		return l
	}
	// flush reads the declarations of the section so far. A fragment after
	// the last `;` is a declaration only when END_VAR closed the section
	// (closed), as lang/st reads a last declaration without its `;`.
	flush := func(closed bool) {
		text := acc.String()
		for _, d := range splitSection(text, closed) {
			for _, p := range parseDecls(d.text) {
				dec := p.Decl
				dec.Section = section
				dec.Constant = constant
				dec.Line = lineOf(d.start + p.at)
				dec.Type, dec.Init = oneLine(dec.Type), oneLine(dec.Init)
				out = append(out, dec)
			}
		}
		acc.Reset()
		marks = nil
	}
	add := func(s string, line int) {
		if acc.Len() > 0 {
			acc.WriteByte('\n')
		}
		marks = append(marks, mark{acc.Len(), line})
		acc.WriteString(s)
	}
	for i, line := range strings.Split(StripComments(header), "\n") {
		rest := line
		for {
			if section == "" {
				m := sectionRe.FindStringSubmatchIndex(rest)
				if m == nil {
					break
				}
				section = strings.ToUpper(rest[m[2]:m[3]])
				constant = strings.Contains(strings.ToUpper(rest[m[4]:m[5]]), "CONSTANT")
				rest = rest[m[1]:]
			}
			// Declarations up to END_VAR (if it closes on this line).
			body := rest
			closed := false
			if loc := endVarIndex(rest); loc != nil {
				body = rest[:loc[0]]
				rest = rest[loc[1]:]
				closed = true
			}
			add(body, i+1)
			if !closed {
				break
			}
			flush(true)
			section = ""
		}
	}
	if section != "" {
		flush(false)
	}
	return out
}

// oneLine joins the lines of a type or an initializer that runs over
// several: one space where a line ended. One on a single line is as written.
func oneLine(s string) string {
	if !strings.Contains(s, "\n") {
		return s
	}
	return strings.Join(strings.Fields(s), " ")
}

// endVarIndex is endVarRe's first match in s outside a string literal
// ('x END_VAR' is text, not the end of the section), or nil.
func endVarIndex(s string) []int {
	for _, loc := range endVarRe.FindAllStringIndex(s, -1) {
		if !inString(s, loc[0]) {
			return loc
		}
	}
	return nil
}

// inString reports whether offset off of s lies inside a string literal.
func inString(s string, off int) bool {
	q := byte(0)
	for i := 0; i < off && i < len(s); i++ {
		switch {
		case q != 0:
			if s[i] == '$' {
				i++
			} else if s[i] == q {
				q = 0
			}
		case s[i] == '\'' || s[i] == '"':
			q = s[i]
		}
	}
	return q != 0
}

// nextDeclRe is the start of a declaration on a line: a name followed by a
// comma or by a `:` that is not `:=`.
var nextDeclRe = regexp.MustCompile(`^[ \t]*[A-Za-z_][A-Za-z0-9_]*[ \t]*(?:,|:[^=]|:$)`)

// splitSection splits the text of a section into declarations. Besides the
// `;` it ends a declaration, as lang/st does, where one has no `;`: at a
// line that starts the next declaration (`name :` or `name,`) once the one
// before it has its type, and, when closed (END_VAR followed), at the end.
func splitSection(text string, closed bool) []declText {
	out := splitDecls(text)
	start := 0
	if n := len(out); n > 0 {
		start = out[n-1].end
	}
	var res []declText
	// Split each `;`-ended declaration at an unterminated one run into it.
	for _, d := range out {
		res = append(res, splitMissing(text, d.start, d.end-1, d.end)...)
	}
	// (A literal left open swallows the rest: that is no declaration.)
	if closed && strings.TrimSpace(text[start:]) != "" && !inString(text, len(text)) {
		res = append(res, splitMissing(text, start, len(text), len(text))...)
	}
	return res
}

// splitMissing cuts text[from:to] where a declaration ends without its `;`:
// at a newline, outside a string and any brackets, when what came so far
// holds a type after its colon and the next line starts a declaration. The
// last piece ends at end (past the `;`, when there is one).
func splitMissing(text string, from, to, end int) []declText {
	var out []declText
	start := from
	q := byte(0)
	depth := 0
	for i := from; i < to; i++ {
		c := text[i]
		switch {
		case q != 0:
			if c == '$' {
				i++
			} else if c == q {
				q = 0
			}
		case c == '\'' || c == '"':
			q = c
		case c == '(' || c == '[':
			depth++
		case c == ')' || c == ']':
			depth--
		case c == '\n' && depth <= 0:
			if hasTypeAfterColon(text[start:i]) && nextDeclRe.MatchString(text[i+1:to]) {
				out = append(out, declText{text: text[start:i], start: start, end: i})
				start = i + 1
			}
		}
	}
	return append(out, declText{text: text[start:to], start: start, end: end})
}

// hasTypeAfterColon: s holds a `:` (not `:=`) with something after it.
func hasTypeAfterColon(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == ':' && (i+1 >= len(s) || s[i+1] != '=') {
			return strings.TrimSpace(s[i+1:]) != ""
		}
		if s[i] == ':' {
			i++
		}
	}
	return false
}

type declText struct {
	text       string
	start, end int // byte offsets within the scanned text; end is past the ';'
}

// splitDecls splits text on `;` outside string literals. A trailing
// fragment with no `;` is dropped (it isn't a complete declaration).
func splitDecls(text string) []declText {
	var out []declText
	start := 0
	inStr := byte(0)
	for i := 0; i < len(text); i++ {
		c := text[i]
		switch {
		case inStr != 0:
			if c == '$' {
				i++ // an IEC escape: $' and $" do not end the literal
			} else if c == inStr {
				inStr = 0
			}
		case c == '\'' || c == '"':
			inStr = c
		case c == ';':
			out = append(out, declText{text: text[start:i], start: start, end: i + 1})
			start = i + 1
		}
	}
	return out
}

// located is a declaration and the offset of its name in the text read.
type located struct {
	Decl
	at int
}

// parseDecls reads `A, B : TYPE [:= init]` as one declaration per name, each
// with the type and the initial value the list gives (IEC 61131-3's variable
// list). A single name is the one declaration parseDecl reads.
func parseDecls(s string) []located {
	colon := strings.Index(s, ":")
	if colon < 0 || strings.HasPrefix(s[colon:], ":=") || !strings.Contains(s[:colon], ",") {
		if d, ok := parseDecl(s); ok {
			return []located{{d, strings.Index(s, d.Name)}}
		}
		return nil
	}
	var out []located
	pos := 0
	for _, name := range strings.Split(s[:colon], ",") {
		d, ok := parseDecl(name + s[colon:])
		if !ok {
			return nil // a name that is no identifier: not a declaration
		}
		out = append(out, located{d, pos + strings.Index(name, d.Name)})
		pos += len(name) + 1
	}
	return out
}

func parseDecl(s string) (Decl, bool) {
	s = strings.TrimSpace(s)
	colon := strings.Index(s, ":")
	if colon < 0 || strings.HasPrefix(s[colon:], ":=") {
		return Decl{}, false
	}
	name := strings.TrimSpace(s[:colon])
	rest := strings.TrimSpace(s[colon+1:])
	init := ""
	if idx := strings.Index(rest, ":="); idx >= 0 {
		init = strings.TrimSpace(rest[idx+2:])
		rest = strings.TrimSpace(rest[:idx])
	}
	if !identRe.MatchString(name) || rest == "" {
		return Decl{}, false
	}
	return Decl{Name: name, Type: rest, Init: init}, true
}

// DeleteSpan locates the declaration of name on line (the raw text of the
// declaration's line) and returns the 1-based, end-exclusive column range
// to remove: the whole line's content when the declaration is alone on it
// (whole is then true — the caller should drop the line), else just
// `name : TYPE;` plus the whitespace after it, so its neighbours and any
// section keywords sharing the line survive.
func DeleteSpan(line, name string) (col, endCol int, whole, ok bool) {
	stripped := StripComments(line)
	// Mask section keywords so their text isn't read as part of a decl.
	scan := stripped
	if m := sectionRe.FindStringIndex(scan); m != nil {
		scan = strings.Repeat(" ", m[1]) + scan[m[1]:]
	}
	if loc := endVarIndex(scan); loc != nil {
		scan = scan[:loc[0]] + strings.Repeat(" ", len(scan)-loc[0])
	}
	for _, d := range splitDecls(scan) {
		dec, good := parseDecl(d.text)
		if !good || !strings.EqualFold(dec.Name, name) {
			continue
		}
		// Start at the name itself, not the leading whitespace.
		start := d.start + (len(d.text) - len(strings.TrimLeft(d.text, " \t")))
		end := d.end
		// Alone on the line? (Nothing but whitespace/comments elsewhere.)
		if strings.TrimSpace(stripped[:start]) == "" && strings.TrimSpace(stripped[end:]) == "" {
			return 1, len(line) + 1, true, true
		}
		for end < len(line) && (line[end] == ' ' || line[end] == '\t') {
			end++
		}
		if end == len(line) { // last on the line: take the gap before it instead
			for start > 0 && (line[start-1] == ' ' || line[start-1] == '\t') {
				start--
			}
		}
		return start + 1, end + 1, false, true
	}
	return 0, 0, false, false
}

// DeleteSpanIn is DeleteSpan for a declaration that may name several
// variables in a list: it removes the one name and its comma and leaves the
// others, the type, the initial value and the comment. lines are the whole
// header (a list may run over several lines); line is the 1-based line of
// the name, as Scan gives it. A name it cannot remove without touching the
// text of a sibling (the last of a list that began on an earlier line) is
// not removed: ok is false and why says what to do.
func DeleteSpanIn(lines []string, line int, name string) (col, endCol int, whole, ok bool, why string) {
	raw := lines[line-1]
	stripped := StripComments(raw)
	scan := stripped
	if m := sectionRe.FindStringIndex(scan); m != nil {
		scan = strings.Repeat(" ", m[1]) + scan[m[1]:]
	}
	if loc := endVarIndex(scan); loc != nil {
		scan = scan[:loc[0]] + strings.Repeat(" ", len(scan)-loc[0])
	}
	cont := false
	for j := line - 2; j >= 0; j-- {
		if t := strings.TrimSpace(StripComments(lines[j])); t != "" {
			cont = strings.HasSuffix(t, ",")
			break
		}
	}
	frags := splitDecls(scan)
	end := 0
	if n := len(frags); n > 0 {
		end = frags[n-1].end
	}
	frags = append(frags, declText{text: scan[end:], start: end, end: len(scan)})
	for fi, f := range frags {
		colon := -1
		for i := 0; i < len(f.text); i++ {
			if f.text[i] == ':' && (i+1 >= len(f.text) || f.text[i+1] != '=') {
				colon = i
				break
			}
		}
		names := f.text
		if colon >= 0 {
			names = f.text[:colon]
		}
		type tok struct{ s, e int } // offsets in scan, end exclusive
		var toks []tok
		valid, hit := true, -1
		pos := 0
		for _, part := range strings.SplitAfter(names, ",") {
			t := strings.TrimSpace(strings.TrimSuffix(part, ","))
			if t != "" {
				if !identRe.MatchString(t) {
					valid = false
					break
				}
				s := f.start + pos + strings.Index(part, t)
				toks = append(toks, tok{s, s + len(t)})
				if strings.EqualFold(t, name) {
					hit = len(toks) - 1
				}
			}
			pos += len(part)
		}
		first := fi == 0 && cont
		if !valid || hit < 0 || len(toks) == 0 {
			continue
		}
		if colon >= 0 && len(toks) == 1 {
			if first {
				return 0, 0, false, false, name + " is the last name of a list that starts on an earlier line: delete it in the text, or the names before it"
			}
			break // one name: the declaration is deleted as it always was
		}
		if colon < 0 && !strings.HasSuffix(strings.TrimSpace(names), ",") && hit == len(toks)-1 {
			return 0, 0, false, false, name + " ends a list of names: delete it in the text"
		}
		var a, b int
		switch {
		case hit < len(toks)-1 || colon < 0:
			// the name, its comma and the space after it
			a, b = toks[hit].s, toks[hit].e
			for b < len(scan) && (scan[b] == ' ' || scan[b] == '\t') {
				b++
			}
			if b < len(scan) && scan[b] == ',' {
				b++
				for b < len(scan) && (scan[b] == ' ' || scan[b] == '\t') {
					b++
				}
			}
		default:
			// the last name before the type: the comma ahead of it
			a, b = toks[hit-1].e, toks[hit].e
		}
		if strings.TrimSpace(stripped[b:]) == "" && colon < 0 {
			for a > 0 && (raw[a-1] == ' ' || raw[a-1] == '\t') {
				a-- // last on its line: take the gap before it
			}
		}
		if strings.TrimSpace(stripped[:a]) == "" && strings.TrimSpace(stripped[b:]) == "" {
			return 1, len(raw) + 1, true, true, ""
		}
		return a + 1, b + 1, false, true, ""
	}
	col, endCol, whole, ok = DeleteSpan(raw, name)
	if !ok {
		why = "the declaration of " + name + " runs over more than one line, and a panel cuts only one that stands on one: delete it in the text"
	}
	return col, endCol, whole, ok, why
}

// StripComments blanks every comment body to spaces — nested `(* … *)`
// and `/* … */`, and `//` — preserving line and column positions; string literals are
// skipped whole. (Same algorithm as lang/fbd's and lang/ld's local copies.)
func StripComments(src string) string {
	out := []byte(src)
	inString := false
	for i := 0; i < len(out); {
		switch {
		case inString:
			if out[i] == '$' {
				i++ // an IEC escape: $' does not end the literal
			} else if out[i] == '\'' {
				inString = false
			}
			i++
		case out[i] == '\'':
			inString = true
			i++
		case out[i] == '/' && i+1 < len(out) && out[i+1] == '/':
			for i < len(out) && out[i] != '\n' {
				out[i] = ' '
				i++
			}
		case st.BlockCommentOpens(src, i):
			// A block comment, (* … *) or /* … */, nested per IEC
			// (st.BlockCommentEnd); newlines stay so lines stay aligned.
			end, _ := st.BlockCommentEnd(src, i)
			for ; i < end; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
		default:
			i++
		}
	}
	return string(out)
}

// CommentEndLine is the last line (1-based) of the block comment that
// opens on line after its declaration (a multi-line description:
// `Tm : TON; (* one` / `two *)`), or line when there is none or code
// follows the comment's end. Deleting a declaration that stands alone
// removes the lines up to it, so the comment's tail is not left behind.
func CommentEndLine(lines []string, line int) int {
	if line < 1 || line > len(lines) {
		return line
	}
	text := strings.Join(lines[line-1:], "\n")
	stripped := StripComments(text)
	first := strings.IndexByte(text, '\n')
	if first < 0 {
		first = len(text)
	}
	for i := 0; i < first; i++ {
		if text[i] == stripped[i] || text[i] == ' ' || text[i] == '\t' {
			continue
		}
		if !st.BlockCommentOpens(text, i) {
			return line
		}
		end, _ := st.BlockCommentEnd(text, i)
		last := strings.IndexByte(text[end:], '\n')
		if last < 0 {
			last = len(text) - end
		}
		if strings.TrimSpace(stripped[end:end+last]) != "" {
			return line
		}
		return line + strings.Count(text[i:end], "\n")
	}
	return line
}
