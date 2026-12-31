package writer

import (
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// The routine's own text (logix-st-comments, logix-diff-st-parens).
//
// stWriter renders ST from the parse tree, which has neither the comments
// nor the parentheses the author wrote. A routine written back that way
// lost its comments, and `Shared + 1` came out as `(Shared + 1)`, so an
// untouched Studio routine read CHANGED. So the writer sends the source's
// own text wherever that says what the tree says, and the tree's text
// only where it must differ (a name, a literal, an operator or a
// conversion Logix spells another way):
//
//   - A statement is sent as the source wrote it when its tokens, comments
//     and parentheses set aside, are the tokens the tree renders to, and
//     every operator pair the source leaves unparenthesised ranks the same
//     in Logix as in nautilus (opRankSame). Anything else keeps the tree's
//     text, parenthesised, so the controller reads what nautilus reads.
//   - A routine whose every statement qualifies goes out as its whole body
//     text, blank lines and indentation included.
//   - A comment that does not sit inside a statement sent as source goes
//     out on its own line in front of the statement that follows it, or
//     after the one it follows (a same-line comment on that line). One in
//     the middle of a rewritten statement goes in front of it.
//   - Pragma comments (@allow, @logix) are ours and stay home.
//   - A nested (* (* *) *) block comment, which Logix does not nest, goes as
//     one comment with its inner delimiters broken up.
//   - Whatever the above builds is read once more before it is used, by a
//     reader that shares nothing with it and follows Logix's rules
//     (stcheck.go): its tokens must be the tree's, or the statement, then
//     the routine, goes from the tree.

// srcComment is one comment of the routine's body.
type srcComment struct {
	off, end int // byte range in the source
	line     int // 1-based line it starts on
	endLine  int // and ends on
}

// stSource is the routine's source and where its comments belong.
type stSource struct {
	src    string
	prog   *st.Program
	b0, b1 int          // the body's byte range, from the parser: after its last declaration, before END_PROGRAM
	c0     int          // where the comments of the body are looked for from
	coms   []srcComment // the body's comments, in order
	lead   map[st.Statement][]srcComment
	trail  map[st.Statement][]srcComment
	tail   []srcComment // after every statement, or in a routine of comments only
	// sameLine is a trailing comment written on the line its statement ends
	// on: it goes back on that line.
	sameLine map[st.Statement]srcComment
	gap      map[st.Statement]string // the spaces between the statement and its same-line comment
	// repl is each source token written another way: TRUE as 1, FALSE as 0.
	repl map[int]edit
	toks []st.Token
	// dropped counts the comments the writer keeps at home (pragmas), for
	// the tests.
	dropped int
	// all: every top-level statement has gone out as source, so the whole
	// body text may go.
	all bool
	// rejected counts the statements whose source text the check on the
	// finished text (stcheck.go) refused; the tree's text went in its place.
	rejected int
}

// newSTSource finds the body's comments and decides which statement each
// belongs with. nil when the source has no body it can place comments in.
func newSTSource(src string, prog *st.Program) *stSource {
	if prog == nil {
		return nil
	}
	toks := st.Lex(src)
	nameEnd := -1
	for i, t := range toks {
		if t.Type == st.TokenProgram && i+1 < len(toks) {
			nameEnd = toks[i+1].End
			break
		}
	}
	return newSTSourceIn(src, prog, toks, nameEnd)
}

// newFBSource is newSTSource for the body of a library's FUNCTION_BLOCK:
// its statements, and the byte range the parser gives its body. The spans
// are the file's.
func newFBSource(src string, prog *st.Program, fb *st.FunctionBlockDecl) *stSource {
	if prog == nil || fb == nil {
		return nil
	}
	toks := st.Lex(src)
	nameEnd := -1
	for i, t := range toks {
		if t.Type == st.TokenFunctionBlock && i+1 < len(toks) && strings.EqualFold(toks[i+1].Literal, fb.Name) {
			nameEnd = toks[i+1].End
			break
		}
	}
	view := &st.Program{Name: fb.Name, Statements: fb.Statements, Spans: prog.Spans, BodyStart: fb.BodyStart, BodyEnd: fb.BodyEnd}
	return newSTSourceIn(src, view, toks, nameEnd)
}

func newSTSourceIn(src string, prog *st.Program, toks []st.Token, nameEnd int) *stSource {
	s := &stSource{src: src, prog: prog, toks: toks,
		lead: map[st.Statement][]srcComment{}, trail: map[st.Statement][]srcComment{}, sameLine: map[st.Statement]srcComment{}, gap: map[st.Statement]string{}, repl: map[int]edit{}}
	if prog.BodyEnd <= 0 || prog.BodyEnd < prog.BodyStart {
		return nil // no PROGRAM ... END_PROGRAM: nothing to place comments in
	}
	s.b0, s.b1 = prog.BodyStart, prog.BodyEnd
	// Comments are looked for from the last END_VAR after the PROGRAM name
	// that comes before the first statement (the body proper may start
	// later, after a declaration written between statements).
	first := prog.BodyEnd
	for _, stmt := range prog.Statements {
		if sp, ok := prog.Spans[stmt]; ok && sp.Start < first {
			first = sp.Start
		}
	}
	s.c0 = prog.BodyStart
	if nameEnd < 0 || nameEnd > first {
		return nil
	}
	if s.c0 > first {
		s.c0 = nameEnd
	}
	for _, t := range toks {
		if t.Type == st.TokenEndVar && t.Off >= nameEnd && t.End <= first && t.End > s.c0 {
			s.c0 = t.End
		}
	}
	s.all = true
	s.coms = scanComments(src, s.c0, s.b1)
	s.place()
	return s
}

// skip leaves out a statement the writer does not send (a block's `ENO :=
// TRUE;` preset): its text goes, with the white space after it on its line,
// and its comments go to the statement after it (the importer put the
// preset ahead of the routine's first line, so a comment on that line
// stands beside it).
func (s *stSource) skip(stmt, next st.Statement) {
	sp, ok := s.prog.Spans[stmt]
	if !ok {
		return
	}
	end := sp.End
	for end < len(s.src) && (s.src[end] == ' ' || s.src[end] == '\t') {
		end++
	}
	s.repl[sp.Start] = edit{sp.Start, end, ""}
	move := append(append([]srcComment(nil), s.lead[stmt]...), s.trail[stmt]...)
	if c, ok := s.sameLine[stmt]; ok {
		move = append(move, c)
		delete(s.sameLine, stmt)
	}
	sort.Slice(move, func(i, j int) bool { return move[i].off < move[j].off })
	delete(s.lead, stmt)
	delete(s.trail, stmt)
	if next != nil {
		s.lead[next] = append(move, s.lead[next]...)
	} else {
		s.tail = append(move, s.tail...)
	}
}

// scanComments lists the comments of src[from:to], skipping string
// literals as the lexer does.
func scanComments(src string, from, to int) []srcComment {
	var out []srcComment
	line := 1 + strings.Count(src[:from], "\n")
	for i := from; i < to; {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case c == '\'' || c == '"':
			i++
			for i < to && src[i] != c && src[i] != '\n' {
				if src[i] == '$' && i+1 < to {
					i++
				}
				i++
			}
			if i < to && src[i] == c {
				i++
			}
		case st.BlockCommentOpens(src, i):
			end, _ := st.BlockCommentEnd(src, i)
			if end > to {
				end = to
			}
			n := strings.Count(src[i:end], "\n")
			out = append(out, srcComment{off: i, end: end, line: line, endLine: line + n})
			line += n
			i = end
		case c == '/' && i+1 < to && src[i+1] == '/':
			end := i
			for end < to && src[end] != '\n' {
				end++
			}
			out = append(out, srcComment{off: i, end: end, line: line, endLine: line})
			i = end
		default:
			i++
		}
	}
	return out
}

// place attaches every comment to a statement (see the file comment).
func (s *stSource) place() {
	type spanned struct {
		stmt st.Statement
		st.Span
	}
	var all []spanned
	starts := map[int]st.Statement{}
	for stmt, span := range s.prog.Spans {
		all = append(all, spanned{stmt, span})
		starts[span.Start] = stmt
	}
	// Two orders over the spans, so that a long routine is not a quadratic
	// walk: by start (outer first) for the innermost span around a comment,
	// and by end for the statements that end where a comment begins.
	byStart := append([]spanned(nil), all...)
	sort.SliceStable(byStart, func(i, j int) bool {
		if byStart[i].Start != byStart[j].Start {
			return byStart[i].Start < byStart[j].Start
		}
		return byStart[i].End > byStart[j].End
	})
	byEnd := append([]spanned(nil), all...)
	sort.SliceStable(byEnd, func(i, j int) bool { return byEnd[i].End < byEnd[j].End })
	tokAfter := func(off int) *st.Token {
		i := sort.Search(len(s.toks), func(i int) bool { return s.toks[i].Off >= off })
		if i < len(s.toks) {
			return &s.toks[i]
		}
		return nil
	}
	lineOf := func(off int) int { return 1 + strings.Count(s.src[:off], "\n") }
	var open []spanned // the spans around the comment, outer first
	nextSpan := 0
	for _, c := range s.coms {
		// The statement the comment follows with no code in between, the
		// last one to end there, and the innermost one around it.
		var prev, enc st.Statement
		var prevEnd, prevLen int
		var encStart int
		for nextSpan < len(byStart) && byStart[nextSpan].Start <= c.off {
			open = append(open, byStart[nextSpan])
			nextSpan++
		}
		for len(open) > 0 && open[len(open)-1].End < c.end {
			open = open[:len(open)-1]
		}
		if len(open) > 0 {
			a := open[len(open)-1]
			enc, encStart = a.stmt, a.Start
		}
		// Code between a statement's end and the comment means it is not
		// adjacent: only a statement ending after the last token before the
		// comment can be.
		lastTok := -1
		if i := sort.Search(len(s.toks), func(i int) bool { return s.toks[i].Off >= c.off }); i > 0 {
			lastTok = s.toks[i-1].Off
		}
		lo := sort.Search(len(byEnd), func(i int) bool { return byEnd[i].End > lastTok })
		for _, a := range byEnd[lo:] {
			if a.End > c.off {
				break
			}
			if enc != nil && a.Start < encStart {
				continue
			}
			if prev == nil || a.End > prevEnd || a.End == prevEnd && a.End-a.Start < prevLen {
				prev, prevEnd, prevLen = a.stmt, a.End, a.End-a.Start
			}
		}
		next := tokAfter(c.end)
		// REGION and END_REGION lines are not statements: a comment in
		// front of them is in front of what comes after them.
		for next != nil && starts[next.Off] == nil && s.regionLine(next) {
			i := sort.Search(len(s.toks), func(i int) bool { return s.toks[i].Line > next.Line })
			if i >= len(s.toks) {
				next = nil
				break
			}
			next = &s.toks[i]
		}
		switch {
		case prev != nil && c.line == c.endLine && lineOf(prevEnd-1) == c.line && !hasSameLine(s.sameLine, prev):
			s.sameLine[prev] = c
			if g := s.src[prevEnd:c.off]; strings.Trim(g, " \t") == "" && g != "" {
				s.gap[prev] = g
			}
		case next != nil && starts[next.Off] != nil:
			s.lead[starts[next.Off]] = append(s.lead[starts[next.Off]], c)
		case prev != nil:
			s.trail[prev] = append(s.trail[prev], c)
		case enc != nil:
			s.lead[enc] = append(s.lead[enc], c)
		default:
			s.tail = append(s.tail, c)
		}
	}
}

// regionLine says whether t is on a line that starts with REGION or
// END_REGION.
func (s *stSource) regionLine(t *st.Token) bool {
	i := sort.Search(len(s.toks), func(i int) bool { return s.toks[i].Line >= t.Line })
	if i >= len(s.toks) || s.toks[i].Line != t.Line || s.toks[i].Type != st.TokenIdent {
		return false
	}
	w := s.toks[i].Literal
	return strings.EqualFold(w, "REGION") || strings.EqualFold(w, "END_REGION")
}

func hasSameLine(m map[st.Statement]srcComment, k st.Statement) bool { _, ok := m[k]; return ok }

// isPragma reports whether a comment is one of ours (@allow, @logix): it
// stays out of the controller.
func isPragma(text string) bool {
	body := text
	switch {
	case strings.HasPrefix(body, "//"):
		body = body[2:]
	case strings.HasPrefix(body, "(*") || strings.HasPrefix(body, "/*"):
		body = body[2:]
		body = strings.TrimSuffix(strings.TrimSuffix(body, "*)"), "*/")
	}
	body = strings.ToLower(strings.TrimSpace(body))
	return strings.HasPrefix(body, "@allow") || strings.HasPrefix(body, "@logix") || isImportNote(body)
}

// isImportNote is one of the notes `naut logix import` writes at the top of
// the file it makes: about the file, not the routine.
func isImportNote(body string) bool {
	for _, p := range []string{"imported from the logix st routine", "not carried:", "it names a tag the import could not carry"} {
		if strings.HasPrefix(body, p) {
			return true
		}
	}
	return false
}

// defang is a block comment as Logix reads it: Logix ends a (* *) comment at
// the first closing delimiter and does not nest, so a (* or *) inside one
// is broken up and the comment stays one comment, `(* n ( * m * ) k *)`.
// Nothing else is touched: /* and */ inside a (* *) comment, or the other
// way round, mean nothing to either reader.
func defang(text string) string {
	if !(strings.HasPrefix(text, "(*") && strings.HasSuffix(text, "*)") && len(text) >= 4) {
		return text
	}
	inner := text[2 : len(text)-2]
	inner = strings.ReplaceAll(inner, "(*", "( *")
	inner = strings.ReplaceAll(inner, "*)", "* )")
	return "(*" + inner + "*)"
}

// sendable is the comment as the controller gets it, "" when it stays home.
func sendable(text string) string {
	text = strings.ReplaceAll(text, "\r", "")
	if isPragma(text) {
		return ""
	}
	return defang(text)
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

func stIndent(depth int) string { return strings.Repeat("  ", depth) }

// commentLines is a comment on lines of its own at depth; nil if it stays home.
func (s *stSource) commentLines(c srcComment, depth int) []string {
	text := sendable(s.src[c.off:c.end])
	if text == "" {
		s.dropped++
		return nil
	}
	lines := strings.Split(text, "\n")
	lines[0] = stIndent(depth) + lines[0]
	return lines
}

// edit is source text written another way.
type edit struct {
	off, end int
	text     string
}

// rewriteRange is src[from:to] as the controller gets it: a pragma comment
// removed (with its line if it was alone there; one space when it sat
// between two words), a nested one defanged, and the tokens in repl written
// their Logix way.
func (s *stSource) rewriteRange(from, to int) string {
	var edits []edit
	for _, c := range s.coms {
		if c.off >= from && c.end <= to {
			edits = append(edits, edit{c.off, c.end, sendable(s.src[c.off:c.end])})
		}
	}
	for _, e := range s.repl {
		if e.off >= from && e.end <= to {
			edits = append(edits, e)
		}
	}
	sort.Slice(edits, func(i, j int) bool { return edits[i].off < edits[j].off })
	var b strings.Builder
	at := from
	for _, e := range edits {
		if e.off < at {
			continue // inside what an earlier edit took out (a comment in a dropped preset)
		}
		b.WriteString(s.src[at:e.off])
		at = e.end
		if e.text != "" {
			b.WriteString(e.text)
			continue
		}
		// Dropped. When nothing else is on its line, the line goes too.
		cur := b.String()
		if cur != "" && at < to && !isSpaceByte(cur[len(cur)-1]) && !isSpaceByte(s.src[at]) {
			b.WriteByte(' ') // the words either side must not join
			cur = b.String()
		}
		ls := strings.LastIndexByte(cur, '\n') + 1
		if strings.TrimSpace(cur[ls:]) == "" {
			rest := s.src[at:to]
			if nl := strings.IndexByte(rest, '\n'); nl >= 0 && strings.TrimSpace(rest[:nl]) == "" {
				b.Reset()
				b.WriteString(cur[:ls])
				at += nl + 1
			} else if nl < 0 && strings.TrimSpace(rest) == "" {
				b.Reset()
				b.WriteString(cur[:ls])
				at = to
			}
		}
	}
	b.WriteString(s.src[at:to])
	return b.String()
}

// wholeBody is the routine's body text, layout and comments as written:
// white space at the end of a line stays. Blank lines at the start and the
// end do not: a project file puts a blank line between the declarations and
// the statements, which cannot be told from one the routine began with.
func (s *stSource) wholeBody() []string {
	text := strings.ReplaceAll(s.rewriteRange(s.b0, s.b1), "\r", "")
	lines := strings.Split(text, "\n")
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// verbatim is the statement's source text as lines at depth.
func (s *stSource) verbatim(stmt st.Statement, depth int) []string {
	sp := s.prog.Spans[stmt]
	text := strings.ReplaceAll(s.rewriteRange(sp.Start, sp.End), "\r", "")
	lineStart := strings.LastIndexByte(s.src[:sp.Start], '\n') + 1
	srcIndent := s.src[lineStart:sp.Start]
	if strings.TrimSpace(srcIndent) != "" {
		srcIndent = "" // code before it on the line
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		if i == 0 {
			lines[i] = stIndent(depth) + lines[i]
		} else if srcIndent != "" && strings.HasPrefix(lines[i], srcIndent) {
			lines[i] = stIndent(depth) + lines[i][len(srcIndent):]
		}
	}
	return lines
}

// qualifies says whether stmt may go out as its source: the tokens it
// renders to are the source's (parentheses and comments aside), and the
// source's own parentheses say what Logix reads as nautilus does.
func (s *stSource) qualifies(stmt st.Statement, rendered []string) bool {
	sp, ok := s.prog.Spans[stmt]
	if !ok {
		return false
	}
	var a []st.Token
	for i := sort.Search(len(s.toks), func(i int) bool { return s.toks[i].Off >= sp.Start }); i < len(s.toks) && s.toks[i].Off < sp.End; i++ {
		t := s.toks[i]
		if t.End <= sp.End && t.Type != st.TokenLParen && t.Type != st.TokenRParen {
			a = append(a, t)
		}
	}
	var b []st.Token
	for _, t := range st.Lex(strings.Join(rendered, "\n")) {
		if t.Type != st.TokenEOF && t.Type != st.TokenLParen && t.Type != st.TokenRParen {
			b = append(b, t)
		}
	}
	found := map[int]edit{}
	j := 0 // into b
	for i := range a {
		if j >= len(b) {
			return false
		}
		// FIRST_SCAN() is S:FS there, so the source's own text, sign and
		// parentheses included, goes out with that one call spelled so.
		// Not in nautilus's PID, which every PID user's controller already
		// has as the tree writes that IF.
		if end, ok := s.firstScanCall(a[i]); ok && s.src != pidST && isFlag(b[j:]) {
			found[a[i].Off] = edit{a[i].Off, end, firstScanFlag}
			j += 3
			continue
		}
		if a[i].Type != b[j].Type {
			// Logix has no TRUE or FALSE: the tree writes 1 and 0, and
			// the source's own text gets the same.
			switch {
			case a[i].Type == st.TokenTrue && b[j].Type == st.TokenNumber && b[j].Literal == "1",
				a[i].Type == st.TokenFalse && b[j].Type == st.TokenNumber && b[j].Literal == "0":
				found[a[i].Off] = edit{a[i].Off, a[i].End, b[j].Literal}
				j++
				continue
			}
			return false
		}
		switch a[i].Type {
		case st.TokenIdent, st.TokenNumber, st.TokenBasedNumber, st.TokenString, st.TokenTimeLiteral, st.TokenTypedLiteral:
			if a[i].Literal != b[j].Literal {
				return false
			}
		}
		j++
	}
	if j != len(b) || !parenSafe(stmt) {
		return false
	}
	for k, e := range found {
		s.repl[k] = e
	}
	return true
}

// firstScanCall reports whether t starts a `FIRST_SCAN()` in the source,
// and where its closing parenthesis ends.
func (s *stSource) firstScanCall(t st.Token) (end int, ok bool) {
	if t.Type != st.TokenIdent || !strings.EqualFold(t.Literal, "FIRST_SCAN") {
		return 0, false
	}
	i := sort.Search(len(s.toks), func(i int) bool { return s.toks[i].Off >= t.Off })
	if i+2 >= len(s.toks) || s.toks[i+1].Type != st.TokenLParen || s.toks[i+2].Type != st.TokenRParen ||
		strings.TrimSpace(s.src[t.End:s.toks[i+1].Off]) != "" || strings.TrimSpace(s.src[s.toks[i+1].End:s.toks[i+2].Off]) != "" {
		return 0, false
	}
	return s.toks[i+2].End, true
}

// isFlag reports whether the rendered tokens start with the S:FS flag.
func isFlag(t []st.Token) bool {
	return len(t) >= 3 && t[0].Literal == "S" && t[1].Type == st.TokenColon && t[2].Literal == "FS"
}

// ─── operator order ──────────────────────────────────────────────────────────

// Where the source leaves out parentheses, Logix reads the operators in its
// own order. The order below is the Logix 5000 Controllers Structured Text
// Programming manual's "Operators" table (publication 1756-PM007, order of
// execution, first to last) as remembered, and as a search summary of a
// third-party copy of it gives it; Rockwell's own page was not read, and
// the order has not been measured on a controller:
//
//	( )   function( )   **   - (negate)   NOT   * / MOD   + -
//	< <= > >=   = <>   & AND   XOR   OR      operators of one rank left to right
//
// Nautilus ranks comparisons as one level, =, <> and < <= > >= together,
// and the manual ranks the two apart; so a comparison next to a comparison
// is never left bare. The manual's row for MOD, and its order for the
// unary operators, are not relied on: a bare MOD or unary operand beside
// another operator keeps the parentheses the tree writes.

// opClass is an operator's rank in nautilus and in Logix; 0 means the pair
// is not left to the order of operators.
type opClass struct{ ours, logix int }

var opClasses = map[string]opClass{
	"OR": {1, 1}, "XOR": {2, 2}, "AND": {3, 3},
	"=": {4, 4}, "<>": {4, 4}, "<": {4, 5}, "<=": {4, 5}, ">": {4, 5}, ">=": {4, 5},
	"+": {5, 6}, "-": {5, 6}, "*": {6, 7}, "/": {6, 7},
}

// opRankSame says whether `a <child> b` as the right or left operand of
// parent, with no parentheses written, is read the same way by nautilus
// and by Logix.
func opRankSame(parent, child string, left bool) bool {
	p, pok := opClasses[parent]
	c, cok := opClasses[child]
	if !pok || !cok {
		return false // MOD, and anything not in the table
	}
	if c.ours > p.ours && c.logix > p.logix {
		return true // binds tighter in both
	}
	// The same rank, read left to right in both: a chain of one operator
	// class. Comparisons are not a chain (nautilus reads them as one rank,
	// the manual as two).
	if left && c.ours == p.ours && c.logix == p.logix && p.ours != 4 {
		return true
	}
	return false
}

// parenSafe says whether every binary operator and unary operator the
// statement's source leaves without parentheses is read the same by Logix.
func parenSafe(stmt st.Statement) bool {
	ok := true
	var expr func(e st.Expression)
	var stmts func(list []st.Statement)
	expr = func(e st.Expression) {
		switch v := e.(type) {
		case *st.BinaryExpr:
			for i, ch := range []st.Expression{v.Left, v.Right} {
				switch c := ch.(type) {
				case *st.BinaryExpr:
					if !c.Paren && !opRankSame(v.Op, c.Op, i == 0) {
						ok = false
					}
				case *st.UnaryExpr:
					if !c.Paren {
						ok = false
					}
				}
			}
			expr(v.Left)
			expr(v.Right)
		case *st.UnaryExpr:
			expr(v.Operand)
		case *st.CallExpr:
			expr(v.Callee)
			for _, a := range v.Args {
				expr(a)
			}
			for _, a := range v.NamedArgs {
				expr(a.Value)
			}
			for _, a := range v.OutputBindings {
				expr(a.Target)
			}
		case *st.IndexExpr:
			expr(v.Array)
			for _, i := range v.Indices {
				expr(i)
			}
		case *st.MemberExpr:
			expr(v.Object)
		case *st.TypedLit:
			expr(v.Inner)
		}
	}
	stmts = func(list []st.Statement) {
		for _, s := range list {
			switch v := s.(type) {
			case *st.AssignStmt:
				expr(v.TargetExpr)
				expr(v.Value)
			case *st.IfStmt:
				expr(v.Condition)
				stmts(v.Then)
				for _, e := range v.ElsIfs {
					expr(e.Condition)
					stmts(e.Body)
				}
				stmts(v.Else)
			case *st.ForStmt:
				expr(v.Start)
				expr(v.End)
				expr(v.Step)
				stmts(v.Body)
			case *st.WhileStmt:
				expr(v.Condition)
				stmts(v.Body)
			case *st.RepeatStmt:
				stmts(v.Body)
				expr(v.Condition)
			case *st.CaseStmt:
				expr(v.Expression)
				for _, c := range v.Cases {
					for _, x := range c.Values {
						expr(x)
					}
					for _, r := range c.Ranges {
						expr(r.Lo)
						expr(r.Hi)
					}
					stmts(c.Body)
				}
				stmts(v.Else)
			case *st.CallStmt:
				expr(v.Call)
			}
		}
	}
	stmts([]st.Statement{stmt})
	return ok
}

// ownLineComments is every comment of the statement (the ones in front of
// it, after it, on its line and inside it) on lines of their own at depth,
// in source order: where they go in front of a statement written from the
// tree, which has no place inside it for them.
func (s *stSource) ownLineComments(stmt st.Statement, depth int) []string {
	seen := map[int]srcComment{}
	for _, c := range s.lead[stmt] {
		seen[c.off] = c
	}
	for _, c := range s.trail[stmt] {
		seen[c.off] = c
	}
	if c, ok := s.sameLine[stmt]; ok {
		seen[c.off] = c
	}
	if sp, ok := s.prog.Spans[stmt]; ok {
		for _, c := range s.coms {
			if c.off >= sp.Start && c.end <= sp.End {
				seen[c.off] = c
			}
		}
	}
	list := make([]srcComment, 0, len(seen))
	for _, c := range seen {
		list = append(list, c)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].off < list[j].off })
	var out []string
	for _, c := range list {
		out = append(out, s.commentLines(c, depth)...)
	}
	return out
}

// inside says whether comment c lies within stmt's own text.
func (s *stSource) inside(stmt st.Statement, c srcComment) bool {
	sp, ok := s.prog.Spans[stmt]
	return ok && c.off >= sp.Start && c.end <= sp.End
}
