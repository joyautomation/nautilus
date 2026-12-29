package importer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/siemens/scl"
)

// The forms that mean the same. A pull writes the project's new ST to SCL
// again and compares it with the CPU's block. Where the two are not the same
// computation, the difference must be one of the forms below, or the pull
// stops. Each is matched whole, on one statement:
//
//   - formArith: n := n + 1 as TIA computes it, where we compute at 64 bits
//     and wrap the result. Only +, - and * whose every operand has the type
//     of the target: there the low bits are the same whichever way it is
//     computed. Not /, MOD, a comparison or mixed types, where an overflow
//     on the way changes the result;
//   - formTimer: a timer's Q or ET read from the timer, where we read what
//     its call left. Only below a call of that timer that runs every scan;
//   - formAssign: x += y;
//   - formComment: comments, which the writer does not send.
//
// Not differences at all: parentheses that change no grouping, the
// spelling of a constant's value, capitals in a name, an empty statement or
// ELSE, and the ST line number a block's own fault record holds.
const (
	formArith   = "integer arithmetic without nautilus's 64-bit wrap: the next deploy writes it with one, and a result beyond the type may then differ"
	formTimer   = "a timer's output read from the timer itself: the next deploy reads what the timer's last call left"
	formAssign  = "a combined assignment (+=): the next deploy writes it out"
	formComment = "comments: a pull brings them into the ST, and the next deploy does not send them to the CPU"
)

// Note is a form that was taken for the same, and the line of the CPU's
// block it is on.
type Note struct {
	Line int    `json:"line"`
	Form string `json:"form"`
}

func (n Note) String() string { return fmt.Sprintf("line %d: %s", n.Line, n.Form) }

// comparer compares the CPU's code with what the writer writes. faults are
// the variables (lower case) that hold a block's own fault record: the
// writer's naut_fault, whatever the block prefix.
type comparer struct{ faults map[string]bool }

func newComparer(w *scl.Block, prefix string) *comparer {
	x := &comparer{faults: map[string]bool{}}
	for _, s := range w.Sections {
		for _, m := range s.Members {
			if strings.EqualFold(m.Type, `"`+prefix+`Fault"`) && m.Name == "naut_fault" {
				x.faults[strings.ToLower(m.Name)] = true
			}
		}
	}
	return x
}

// splitAssign takes an assignment apart; value is without its semicolon.
func splitAssign(s scl.Stmt) (target []scl.Token, op string, value []scl.Token) {
	toks := code(s.Tokens)
	depth := 0
	for i, t := range toks {
		if t.Kind != scl.Op {
			continue
		}
		switch t.Text {
		case "(", "[":
			depth++
		case ")", "]":
			depth--
		case ":=", "+=", "-=", "*=", "/=":
			if depth == 0 {
				return toks[:i], t.Text, toks[i+1 : len(toks)-1]
			}
		}
	}
	return nil, "", nil
}

// assignment reads an assignment, x += e as x := x + e.
func assignment(s scl.Stmt) (target, value *expr, combined bool, err error) {
	t, op, v := splitAssign(s)
	if target, err = parseExpr(t); err != nil {
		return nil, nil, false, err
	}
	if value, err = parseExpr(v); err != nil {
		return nil, nil, false, err
	}
	if op != ":=" {
		value = &expr{op: op[:1], args: []*expr{target, value}, line: s.Line}
		return target, value, true, nil
	}
	return target, value, false, nil
}

// raw is a code's spelling, for what is not read as an expression.
func raw(toks []scl.Token) string {
	var b strings.Builder
	for _, t := range code(toks) {
		fmt.Fprintf(&b, "%d%q ", t.Kind, t.Text)
	}
	return b.String()
}

// exprKey is the key of a code that is one expression, else its spelling.
func exprKey(toks []scl.Token) string {
	if e, err := parseExpr(toks); err == nil {
		return e.key()
	}
	return raw(toks)
}

// headKey is exprKey of an arm's head. A CASE's labels go by their spelling,
// in any order: they choose one arm, whichever of them it is. So do a FOR's
// bounds, in theirs.
func headKey(k scl.StmtKind, toks []scl.Token) string {
	switch k {
	case scl.If, scl.While, scl.Repeat:
		return exprKey(toks)
	case scl.Case:
		var labels []string
		from, all := 0, code(toks)
		for i, t := range all {
			if t.Kind == scl.Op && t.Text == "," {
				labels, from = append(labels, raw(all[from:i])), i+1
			}
		}
		labels = append(labels, raw(all[from:]))
		slices.Sort(labels)
		return strings.Join(labels, ", ")
	}
	return raw(toks)
}

// isFaultLine reports a statement that stores an ST line number in the
// block's own fault record: a line added above moves it.
func (x *comparer) isFaultLine(target, value *expr) bool {
	return target.op == "member" && target.text == "line" && target.args[0].op == "local" &&
		x.faults[strings.ToLower(target.args[0].text)] && value.op == "const"
}

// real leaves comments and empty statements out.
func real(ss []scl.Stmt) []scl.Stmt {
	var out []scl.Stmt
	for _, s := range ss {
		if s.Kind != scl.CommentStmt && s.Kind != scl.Empty {
			out = append(out, s)
		}
	}
	return out
}

// arms leaves an ELSE that does nothing out.
func arms(s scl.Stmt) []scl.Arm {
	n := len(s.Arms)
	if (s.Kind == scl.If || s.Kind == scl.Case) && n > 0 && s.Arms[n-1].Head == nil && len(real(s.Arms[n-1].Body)) == 0 {
		return s.Arms[:n-1]
	}
	return s.Arms
}

// stmt says whether the CPU's statement c is ours, w, and which forms were
// taken for the same.
func (x *comparer) stmt(c, w scl.Stmt) ([]Note, bool) {
	if c.Kind != w.Kind {
		return nil, false
	}
	switch c.Kind {
	case scl.Assign:
		return x.assign(c, w)
	case scl.If, scl.Case, scl.For, scl.While, scl.Repeat:
		if exprKeyOrNone(c.Head) != exprKeyOrNone(w.Head) {
			return nil, false
		}
		ca, wa := arms(c), arms(w)
		if len(ca) != len(wa) {
			return nil, false
		}
		var notes []Note
		for i := range ca {
			if (ca[i].Head == nil) != (wa[i].Head == nil) || headKey(c.Kind, ca[i].Head) != headKey(c.Kind, wa[i].Head) {
				return nil, false
			}
			n, _, _, ok := x.list(ca[i].Body, wa[i].Body)
			if !ok {
				return nil, false
			}
			notes = append(notes, n...)
		}
		return notes, true
	}
	return nil, raw(c.Tokens) == raw(w.Tokens) || c.Kind == scl.Call && callKey(c) == callKey(w)
}

func callKey(s scl.Stmt) string {
	toks := code(s.Tokens)
	return exprKey(toks[:len(toks)-1])
}

func exprKeyOrNone(toks []scl.Token) string {
	if len(toks) == 0 {
		return ""
	}
	return exprKey(toks)
}

func (x *comparer) assign(c, w scl.Stmt) ([]Note, bool) {
	if raw(c.Tokens) == raw(w.Tokens) {
		return nil, true
	}
	ct, cv, combined, err := assignment(c)
	if err != nil {
		return nil, false
	}
	wt, wv, _, err := assignment(w)
	if err != nil || ct.key() != wt.key() {
		return nil, false
	}
	var notes []Note
	if combined {
		notes = append(notes, Note{c.Line, formAssign})
	}
	switch {
	case cv.key() == wv.key(), x.isFaultLine(ct, cv) && x.isFaultLine(wt, wv):
		return notes, true
	case plainArith(cv, wv):
		return append(notes, Note{c.Line, formArith}), true
	}
	return nil, false
}

// plainArith says whether c is the arithmetic w wraps, computed in the
// target's own type. w names each operand's type, by the conversion that
// widens it.
func plainArith(c, w *expr) bool {
	v, t, ok := unwrap(w)
	if !ok || v.op != "neg" && !v.isBinary("+") && !v.isBinary("-") && !v.isBinary("*") {
		return false
	}
	var same func(c, w *expr) bool
	same = func(c, w *expr) bool {
		switch {
		case w.isBinary("+"), w.isBinary("-"), w.isBinary("*"):
			return c.isBinary(w.op) && same(c.args[0], w.args[0]) && same(c.args[1], w.args[1])
		case w.op == "neg":
			return intTypes[t].signed && c.op == "neg" && same(c.args[0], w.args[0])
		case w.op == "const":
			return c.op == "const" && constKey(c.text) == constKey(w.text) && inRange(c.text, t)
		}
		x, ok := w.callOf(t + "_TO_LINT")
		return ok && c.key() == x.key()
	}
	return same(c, v)
}

// inRange reports a plain decimal constant that t holds: TIA gives a larger
// one a wider type, and the whole computation with it.
func inRange(s, t string) bool {
	n, ok := new(big.Int).SetString(strings.ReplaceAll(s, "_", ""), 10)
	if !ok || strings.ContainsAny(s, "#") {
		return false
	}
	bits := intTypes[t].bits
	if intTypes[t].signed {
		bits--
	}
	return n.BitLen() <= int(bits)
}

// list compares two lists of statements; c and w are the first two that
// differ, nil where a side has ended.
func (x *comparer) list(cs, ws []scl.Stmt) (notes []Note, c, w *scl.Stmt, ok bool) {
	cs, ws = real(cs), real(ws)
	for i := 0; i < len(cs) || i < len(ws); i++ {
		switch {
		case i >= len(cs):
			return nil, nil, &ws[i], false
		case i >= len(ws):
			return nil, &cs[i], nil, false
		}
		n, ok := x.stmt(cs[i], ws[i])
		if !ok {
			return nil, &cs[i], &ws[i], false
		}
		notes = append(notes, n...)
	}
	return notes, nil, nil, true
}

// Same compares the CPU's block with the one the writer writes: the forms
// that were taken for the same, or why the two are not. prefix is the
// project's block prefix.
func Same(cpu, written *scl.Block, prefix string) ([]Note, *Stop) {
	if d := declarations(cpu, written); len(d) > 0 {
		return nil, &Stop{Block: cpu.Name, Why: d[0]}
	}
	cpu, notes := latched(cpu)
	n, c, w, ok := newComparer(written, prefix).list(cpu.Stmts, written.Stmts)
	if !ok {
		s := &Stop{Block: cpu.Name, Why: "the CPU has nothing where nautilus writes " + show(w)}
		if c != nil {
			s.Line, s.Code = c.Line, show(c)
			s.Why = "nautilus would write " + show(w)
		}
		return nil, s
	}
	notes = append(notes, n...)
	for _, t := range cpu.Body {
		if t.Kind == scl.Comment && !slices.ContainsFunc(written.Body, func(u scl.Token) bool { return u.Kind == scl.Comment && u.Text == t.Text }) {
			notes = append(notes, Note{t.Line, formComment})
			break
		}
	}
	slices.SortStableFunc(notes, func(a, b Note) int { return a.Line - b.Line })
	return slices.Compact(notes), nil
}

// declarations says how two blocks differ outside their code.
func declarations(cpu, written *scl.Block) []string {
	a, b := *cpu, *written
	a.Body, a.Stmts, b.Body, b.Stmts = nil, nil, nil, nil
	var out []string
	for _, d := range scl.Diff(&a, &b) {
		out = append(out, d.String())
	}
	return out
}

func show(s *scl.Stmt) string {
	if s == nil {
		return "nothing"
	}
	return text(s.Tokens)
}

// text spells tokens on one line, cut where it is long.
func text(toks []scl.Token) string {
	var b strings.Builder
	prev := ""
	for i, t := range code(toks) {
		s := t.String()
		if i > 0 && !slices.Contains([]string{".", "[", "]", "(", ")", ",", ";"}, s) && !slices.Contains([]string{".", "[", "("}, prev) {
			b.WriteByte(' ')
		}
		b.WriteString(s)
		prev = s
	}
	if r := []rune(b.String()); len(r) > 120 {
		return string(r[:117]) + "..."
	}
	return b.String()
}

// Sum is a hash of a written block's meaning: it holds when only comments,
// layout or the ST's line numbers moved.
func Sum(written *scl.Block, prefix string) string {
	h := sha256.New()
	b := written
	fmt.Fprintf(h, "%q %q %q %q %q %#v %#v %#v\n", b.Kind, b.Name, b.Version, b.Title, b.InstanceOf, b.Sections, b.Starts, b.Attrs)
	x := newComparer(written, prefix)
	var walk func(ss []scl.Stmt)
	walk = func(ss []scl.Stmt) {
		for _, s := range ss {
			if s.Kind == scl.Assign {
				if t, v, _, err := assignment(s); err == nil && x.isFaultLine(t, v) {
					fmt.Fprintln(h, "line", t.key())
					continue
				}
			}
			if len(s.Arms) == 0 {
				fmt.Fprintln(h, s.Kind, raw(s.Tokens))
				continue
			}
			fmt.Fprintln(h, s.Kind, raw(s.Head), len(s.Arms))
			for _, a := range s.Arms {
				fmt.Fprintln(h, "arm", raw(a.Head), len(real(a.Body)))
				walk(real(a.Body))
			}
		}
	}
	walk(real(written.Stmts))
	return hex.EncodeToString(h.Sum(nil))
}

// timerTypes are the instances whose outputs move when they are read.
var timerTypes = map[string]bool{"TON_TIME": true, "TOF_TIME": true, "TP_TIME": true}

// latches finds the variable each timer's call leaves its outputs in:
// #t(..., Q => #l.Q, ET => #l.ET). Both by lower-case name.
func latches(ss []scl.Stmt, into map[string]string) {
	for _, s := range ss {
		if t, l, _ := timerCall(s); l != "" {
			into[t] = l
		}
		for _, a := range s.Arms {
			latches(a.Body, into)
		}
	}
}

func timerCall(s scl.Stmt) (timer, latch string, always bool) {
	if s.Kind != scl.Call {
		return "", "", false
	}
	toks := code(s.Tokens)
	e, err := parseExpr(toks[:len(toks)-1])
	if err != nil || e.op != "call" || e.args[0].op != "local" {
		return "", "", false
	}
	always = true
	out := map[string]string{}
	for i, n := range e.names {
		a := e.args[i+1]
		switch n = strings.ToUpper(n); n {
		case "EN:=":
			always = false
		case "Q=>", "ET=>":
			if a.op == "member" && a.args[0].op == "local" && strings.EqualFold(a.text+"=>", n) {
				out[n] = strings.ToLower(a.args[0].text)
			}
		}
	}
	if out["Q=>"] == "" || out["Q=>"] != out["ET=>"] {
		return "", "", false
	}
	return strings.ToLower(e.args[0].text), out["Q=>"], always
}

// latched is the CPU's block with every direct read of a timer's Q or ET
// that is formTimer turned into the read of its latch.
//
// A read of the timer updates it, a read of the latch does not. So the two
// are the same, but for the moments within one scan, only below a call that
// ran in this scan: at the top of the block, not in an IF or a loop, without
// EN. And only when nothing else in the block touches the timer or writes
// the latch.
func latched(b *scl.Block) (*scl.Block, []Note) {
	if b.Kind != scl.FunctionBlock {
		return b, nil
	}
	timers := map[string]bool{}
	for _, s := range b.Sections {
		for _, m := range s.Members {
			if s.Name == "Static" && timerTypes[m.Type] {
				timers[strings.ToLower(m.Name)] = true
			}
		}
	}
	all := map[string]string{}
	latches(b.Stmts, all)
	for t, l := range all {
		if !timers[t] || !onlyCallsAndReads(b.Body, t, l) {
			delete(all, t)
		}
	}
	type swap struct {
		at    int
		latch string
	}
	var swaps []swap
	var notes []Note
	ran := map[string]string{}
	at := 0 // in b.Body: Stmts hold every token once, in order
	for _, s := range b.Stmts {
		for i, t := range s.Tokens {
			if l := ran[strings.ToLower(t.Text)]; t.Kind == scl.Local && l != "" && readsOutput(s.Tokens[i:]) {
				swaps = append(swaps, swap{at + i, l})
				notes = append(notes, Note{t.Line, formTimer})
			}
		}
		if t, l, always := timerCall(s); always && l != "" && all[t] == l {
			ran[t] = l
		}
		at += len(s.Tokens)
	}
	if len(swaps) == 0 {
		return b, nil
	}
	body := slices.Clone(b.Body)
	for _, s := range swaps {
		body[s.at].Text = s.latch
	}
	c := *b
	c.Body, c.Stmts = body, rebase(b.Stmts, b.Body, body)
	return &c, notes
}

// readsOutput reports #t.Q or #t.ET at the start of toks.
func readsOutput(toks []scl.Token) bool {
	return len(toks) > 2 && toks[1].Kind == scl.Op && toks[1].Text == "." &&
		(strings.EqualFold(toks[2].Text, "Q") || strings.EqualFold(toks[2].Text, "ET"))
}

// onlyCallsAndReads reports that the timer t appears in body only as called
// or with Q or ET read, and its latch l only read or bound in t's calls.
func onlyCallsAndReads(body []scl.Token, t, l string) bool {
	op := func(i int, texts ...string) bool {
		return i >= 0 && i < len(body) && body[i].Kind == scl.Op && slices.Contains(texts, body[i].Text)
	}
	for i, tok := range body {
		if tok.Kind != scl.Local {
			continue
		}
		written := op(i-1, "=>") || op(i+3, ":=", "+=", "-=", "*=", "/=")
		switch strings.ToLower(tok.Text) {
		case t:
			if !op(i+1, "(") && (!readsOutput(body[i:]) || written) {
				return false
			}
		case l:
			if !readsOutput(body[i:]) || op(i+3, ":=", "+=", "-=", "*=", "/=") {
				return false
			}
		}
	}
	return true
}

// rebase gives statements that are slices of from the same slices of to.
func rebase(ss []scl.Stmt, from, to []scl.Token) []scl.Stmt {
	move := func(t []scl.Token) []scl.Token {
		if len(t) == 0 {
			return t
		}
		for i := range from {
			if &from[i] == &t[0] {
				return to[i : i+len(t)]
			}
		}
		return t
	}
	var walk func(ss []scl.Stmt) []scl.Stmt
	walk = func(ss []scl.Stmt) []scl.Stmt {
		out := slices.Clone(ss)
		for i := range out {
			s := &out[i]
			s.Tokens, s.Head, s.Pre = move(s.Tokens), move(s.Head), walk(s.Pre)
			s.Arms = slices.Clone(s.Arms)
			for j := range s.Arms {
				s.Arms[j].Head, s.Arms[j].Body = move(s.Arms[j].Head), walk(s.Arms[j].Body)
			}
		}
		return out
	}
	return walk(ss)
}
