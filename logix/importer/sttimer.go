package importer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// A timer in an ST routine or an Add-On Instruction's ST body. Logix has
// no timer call in ST: an FBD_TIMER is loaded member by member and run by
// TONR or TOFR, which is how the writer (logix/writer/stwriter.go call)
// spells nautilus's call. timerPass is its inverse:
//
//	t.PRE := 2000;                  t(IN := x, PT := T#2000ms);   t : TON
//	t.TimerEnable := x;
//	t.Reset := NOT (x);             (NOT (x) OR (r): a TONR, Reset := r)
//	TONR(t);
//
//	f.TimerEnable := x; TOFR(f);    f(IN := x);                   f : TOF
//
// with t.DN, t.ACC, t.PRE and t.TimerEnable read as Q, ET, PT and IN (a
// TIME is a DINT of milliseconds in Logix, hence TIME_TO_DINT). Only those
// shapes come back unchanged, so only they are folded: any other use of an
// FBD_TIMER is refused by line, and its text is left as written.

var stPresetLiteral = regexp.MustCompile(`^[0-9]+$`)

// stStmt is one simple statement, by token index: from its first token to
// its semicolon.
type stStmt struct{ from, semi int }

type stTimer struct {
	name   string // as the text spells it
	f      *found
	block  string // TON, TOF, TONR
	groups [][]stStmt
	why    string
	line   int // of the first use
}

func (tm *stTimer) refuse(line int, format string, args ...any) {
	if tm.why == "" {
		tm.why, tm.line = fmt.Sprintf(format, args...), line
	}
}

// timerPass folds each FBD_TIMER's statements into nautilus calls and
// declares it. resolve is as aoiPass's. ok is false when a timer's use was
// refused.
func (rw *stRewrite) timerPass(text string, resolve func(string) string, p *pou) (string, bool) {
	toks, offs := tokens(text)
	if len(toks) == 0 {
		return text, true
	}
	timers := map[string]*stTimer{}
	var order []*stTimer
	timerAt := func(i int) *stTimer {
		if toks[i].Type != st.TokenIdent || (i > 0 && toks[i-1].Type == st.TokenDot) {
			return nil
		}
		k := strings.ToLower(toks[i].Literal)
		if tm, ok := timers[k]; ok {
			return tm
		}
		var tm *stTimer
		if f := rw.sc.lookup(resolve(toks[i].Literal)); f != nil && f.refused == nil && strings.EqualFold(f.dtype, "FBD_TIMER") {
			tm = &stTimer{name: toks[i].Literal, f: f}
			order = append(order, tm)
		}
		timers[k] = tm
		return tm
	}

	// The simple statements, by the token that ends each.
	ends := map[int]stStmt{}
	for i := 0; i < len(toks); i++ {
		if !statementStart(toks, i-1) {
			continue
		}
		depth := 0
		for j := i; j < len(toks) && toks[j].Type != st.TokenEOF; j++ {
			switch toks[j].Type {
			case st.TokenLParen, st.TokenLBracket:
				depth++
			case st.TokenRParen, st.TokenRBracket:
				depth--
			}
			if depth == 0 && toks[j].Type == st.TokenSemicolon {
				// The latest start wins: after `THEN` or a CASE label,
				// not at the IF or the CASE.
				ends[j] = stStmt{i, j}
				break
			}
		}
	}
	// assigns reports whether s is `tm.member := …`.
	assigns := func(s stStmt, tm *stTimer, member string) bool {
		i := s.from
		return s.semi > i+4 && timerAt(i) == tm && toks[i+1].Type == st.TokenDot &&
			strings.EqualFold(toks[i+2].Literal, member) && toks[i+3].Type == st.TokenAssign
	}

	// The member reads, as edits; a group's own statements are replaced
	// whole, so an edit inside one is dropped by splice.
	var reads []textEdit
	var readOf []*stTimer // the timer of each read
	// expr is the source of tokens [a, b) with the timers' members read.
	expr := func(a, b int) string {
		from, to := offs[a], offs[b-1]+len(toks[b-1].Literal)
		var in []textEdit
		for _, e := range reads {
			if e.from >= from && e.to <= to {
				in = append(in, textEdit{e.from - from, e.to - from, e.text})
			}
		}
		// On one line: the call takes the TONR's, and the lines the
		// statements leave stay blank.
		return strings.ReplaceAll(strings.ReplaceAll(splice(text[from:to], in), "\r", ""), "\n", " ")
	}
	inGroup := map[int]bool{}   // token indexes of folded statements
	heldReset := map[int]bool{} // and of a Reset line negating the timer's own
	type fold struct {
		tm                *stTimer
		stmts             []stStmt
		pre, in, rst      stStmt // the statements present (semi 0: absent)
		enable            [2]int // IN's tokens, when the call passes it
		reset             [2]int // TONR's Reset tokens, when it passes it
		hasEnable, hasRst bool
	}
	var folds []*fold
	for i := 0; i+4 < len(toks); i++ {
		word := strings.ToUpper(toks[i].Literal)
		if (word != "TONR" && word != "TOFR") || !statementStart(toks, i-1) ||
			toks[i+1].Type != st.TokenLParen || toks[i+3].Type != st.TokenRParen || toks[i+4].Type != st.TokenSemicolon {
			continue
		}
		tm := timerAt(i + 2)
		if tm == nil {
			continue
		}
		line := toks[i].Line
		fd := &fold{tm: tm, stmts: []stStmt{{i, i + 4}}}
		at := i - 1
		block := "TOF"
		var seen [2]int // the tokens the Reset line negates
		if word == "TONR" {
			block = "TON"
			r, ok := ends[at]
			if !ok || !assigns(r, tm, "Reset") {
				tm.refuse(line, "TONR(%s) without `%s.Reset := NOT (…);` right before it, which is how nautilus's TON resets", tm.name, tm.name)
				continue
			}
			a, b := r.from+4, r.semi
			if !strings.EqualFold(toks[a].Literal, "NOT") || a+1 >= b {
				tm.refuse(line, "%s.Reset is not `NOT (the input)`", tm.name)
				continue
			}
			end := operandEnd(toks, a+1, b)
			if end < b {
				if !strings.EqualFold(toks[end].Literal, "OR") || end+1 >= b || operandEnd(toks, end+1, b) != b {
					tm.refuse(line, "%s.Reset is not `NOT (the input)` or `NOT (the input) OR (the reset)`", tm.name)
					continue
				}
				block = "TONR"
				x, y := unparen(toks, end+1, b)
				if y != x+1 || toks[x].Literal != "0" {
					fd.reset, fd.hasRst = [2]int{x, y}, true
				}
			}
			seen[0], seen[1] = unparen(toks, a+1, end)
			fd.stmts = append(fd.stmts, r)
			at = r.from - 1
		}
		// The Reset line negates the input the call passes or, with none
		// passed, the one the timer holds: then a TimerEnable ahead of it
		// is a statement of its own (`t.IN := x; t();`).
		held := word == "TONR" && seen[1] == seen[0]+3 && timerAt(seen[0]) == tm && strings.EqualFold(toks[seen[0]+2].Literal, "TimerEnable")
		if e, ok := ends[at]; ok && !held && assigns(e, tm, "TimerEnable") {
			fd.enable[0], fd.enable[1] = unparen(toks, e.from+4, e.semi)
			fd.hasEnable = true
			fd.stmts = append(fd.stmts, e)
			at = e.from - 1
		}
		if word == "TONR" {
			if fd.hasEnable && !sameTokens(toks, seen, fd.enable) || !fd.hasEnable && !held {
				tm.refuse(line, "%s.Reset does not negate the TimerEnable written right before it, or else %s.TimerEnable", tm.name, tm.name)
				continue
			}
		}
		if held {
			heldReset[seen[0]] = true
		}
		if s, ok := ends[at]; ok && assigns(s, tm, "PRE") {
			fd.pre = s
			fd.stmts = append(fd.stmts, s)
		}
		for _, s := range fd.stmts {
			// The statement is replaced whole, and its comment would go.
			if c := text[offs[s.from]:offs[s.semi]]; strings.Contains(c, "//") || strings.Contains(c, "(*") || strings.Contains(c, "/*") {
				tm.refuse(toks[s.from].Line, "a comment inside one of %s's statements would be lost; put it on a line of its own", tm.name)
			}
		}
		if tm.block != "" && tm.block != block {
			tm.refuse(line, "%s is run both as a %s and as a %s; a nautilus timer is one of them", tm.name, tm.block, block)
			continue
		}
		tm.block = block
		folds = append(folds, fd)
		for _, s := range fd.stmts {
			for j := s.from; j <= s.semi; j++ {
				inGroup[j] = true
			}
		}
	}

	// Every other use of a timer: a read of a member nautilus has.
	for i := 0; i < len(toks); i++ {
		tm := timerAt(i)
		if tm == nil {
			continue
		}
		// A group's own targets and its TONR(t) are the call; a member its
		// expressions read is read like any other.
		if inGroup[i] && (toks[i+1].Type != st.TokenDot || toks[i+3].Type == st.TokenAssign && statementStart(toks, i-1)) {
			continue
		}
		line := toks[i].Line
		if tm.f.dims != "" {
			tm.refuse(line, "%s is an array of timers", tm.name)
			continue
		}
		if i+2 >= len(toks) || toks[i+1].Type != st.TokenDot {
			tm.refuse(line, "%s is used other than through TONR, TOFR or a member", tm.name)
			continue
		}
		member := toks[i+2].Literal
		next := toks[min(i+3, len(toks)-1)].Type
		switch {
		// `t.TimerEnable := x;` on its own is nautilus's `t.IN := x;`.
		case next == st.TokenAssign && statementStart(toks, i-1) && !strings.EqualFold(member, "TimerEnable"):
			tm.refuse(line, "%s.%s is written apart from the TONR or TOFR that runs %s", tm.name, member, tm.name)
			continue
		case next == st.TokenDot || next == st.TokenLBracket:
			tm.refuse(line, "a bit of %s.%s has no nautilus form", tm.name, member)
			continue
		}
		// Held set by the controller, read before the logic writes it:
		// nautilus's IN would start off.
		if next != st.TokenAssign && strings.EqualFold(member, "TimerEnable") && !(inGroup[i] && heldReset[i]) && stored(tm.f, "TimerEnable") {
			tm.refuse(line, "%s.TimerEnable is read and its tag holds it set; a nautilus timer starts with IN off", tm.name)
			continue
		}
		var to string
		switch strings.ToUpper(member) {
		case "DN":
			to = "%s.Q"
		case "TIMERENABLE":
			to = "%s.IN"
		case "ACC":
			to = "TIME_TO_DINT(%s.ET)"
		case "PRE":
			to = "TIME_TO_DINT(%s.PT)"
		default:
			tm.refuse(line, "%s.%s has no nautilus form (a timer has DN, ACC, PRE and TimerEnable)", tm.name, member)
			continue
		}
		reads = append(reads, textEdit{offs[i], offs[i+2] + len(member), to})
		readOf = append(readOf, tm)
	}

	ok := true
	for _, tm := range order {
		first := 0
		for i := range toks {
			if timerAt(i) == tm {
				first = toks[i].Line
				break
			}
		}
		if tm.f.param != nil {
			// Ahead of any other reason: the caller's timer, whatever
			// the body does with it.
			tm.why, tm.line = fmt.Sprintf("%s is a parameter of the block; a nautilus timer is the block's own", tm.name), first
		}
		if tm.block == "" {
			tm.refuse(first, "%s is run by no TONR or TOFR here that nautilus can read", tm.name)
		}
		for _, fd := range folds {
			if fd.tm != tm {
				continue
			}
			at := toks[fd.stmts[0].from].Line
			if fd.pre.semi == 0 && stored(tm.f, "PRE") {
				tm.refuse(at, "%s is run with no PRE and its tag holds one; a nautilus timer takes PT from its call", tm.name)
			}
			if !fd.hasEnable && stored(tm.f, "TimerEnable") {
				tm.refuse(at, "%s is run with no TimerEnable and its tag holds it set; a nautilus timer starts with IN off", tm.name)
			}
		}
		if tm.why == "" && !rw.im.declareFound(rw.sc, p, tm.f, tm.block) {
			tm.refuse(first, "%s cannot be declared a %s", tm.name, tm.block)
		}
		if tm.why != "" {
			ok = false
			rw.im.proj.note(rw.sc.owner, -1, "st-timer-refused", fmt.Sprintf("line %d: %s", tm.line, tm.why))
			continue
		}
		if tm.block == "TONR" {
			rw.im.usesDialect = true
		}
	}

	for i := range reads {
		reads[i].text = fmt.Sprintf(reads[i].text, readOf[i].f.name)
	}
	var edits []textEdit
	for i, e := range reads {
		if readOf[i].why == "" {
			edits = append(edits, e)
		}
	}
	// blank keeps a removed statement's lines, so a message still names the
	// line the export has.
	blank := func(s stStmt, with string) textEdit {
		from, to := offs[s.from], offs[s.semi]+1
		return textEdit{from, to, with + strings.Repeat("\n", strings.Count(text[from:to], "\n"))}
	}
	for _, fd := range folds {
		if fd.tm.why != "" {
			continue
		}
		var args []string
		if fd.hasEnable {
			args = append(args, "IN := "+expr(fd.enable[0], fd.enable[1]))
		}
		if s := fd.pre; s.semi != 0 {
			v := expr(s.from+4, s.semi)
			if stPresetLiteral.MatchString(v) {
				args = append(args, "PT := T#"+v+"ms")
			} else {
				args = append(args, "PT := DINT_TO_TIME("+v+")")
			}
		}
		if fd.hasRst {
			args = append(args, "Reset := "+expr(fd.reset[0], fd.reset[1]))
		}
		edits = append(edits, blank(fd.stmts[0], fd.tm.f.name+"("+strings.Join(args, ", ")+");"))
		for _, s := range fd.stmts[1:] {
			edits = append(edits, blank(s, ""))
		}
	}
	return splice(text, edits), ok
}

// operandEnd is the token after the operand at i: a bracketed group, or a
// name with its members. b when there is none before it.
func operandEnd(toks []st.Token, i, b int) int {
	if i >= b {
		return b
	}
	if toks[i].Type == st.TokenLParen {
		if end := closing(toks, i); end >= 0 && end < b {
			return end + 1
		}
		return b
	}
	for i++; i+1 < b && toks[i].Type == st.TokenDot; i += 2 {
	}
	return i
}

// unparen drops the brackets around the whole of tokens [a, b).
func unparen(toks []st.Token, a, b int) (int, int) {
	for b-a > 2 && toks[a].Type == st.TokenLParen && closing(toks, a) == b-1 {
		a, b = a+1, b-1
	}
	return a, b
}

func sameTokens(toks []st.Token, x, y [2]int) bool {
	if x[1]-x[0] != y[1]-y[0] {
		return false
	}
	for i := 0; i < x[1]-x[0]; i++ {
		if !strings.EqualFold(toks[x[0]+i].Literal, toks[y[0]+i].Literal) {
			return false
		}
	}
	return true
}

// stored reports whether the export holds member of the timer set.
func stored(f *found, member string) bool {
	if f.tag == nil {
		return false
	}
	m, _ := f.tag.Value.(map[string]any)
	for k, v := range m {
		if strings.EqualFold(k, member) {
			return !isZero(v)
		}
	}
	return false
}
