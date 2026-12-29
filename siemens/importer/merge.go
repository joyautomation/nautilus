package importer

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/siemens/scl"
)

// edit replaces a piece of the ST file; an empty span inserts.
type edit struct {
	span
	text string
}

// merger puts what the CPU's block has otherwise than the written one into
// the ST. Positions are the file's own.
type merger struct {
	f     *stFile
	same  *comparer
	owner map[int]*node // by line of the file spread out (stFile.spread)
	body  []int         // that line, by line of the written block
	t     *translator
	gone  map[*node]bool

	here, sent map[string]int // comments of the ST body, and of the written block
	edits      []edit
	did        []string
	lost       []string // comments of the CPU's that are not brought in
}

func mergeBlock(f *stFile, stmts []*node, start int, owner map[int]*node, body []int, written, cpu *scl.Block, prefix, tags string) (*merger, error) {
	m := &merger{f: f, same: newComparer(written, prefix), owner: owner, body: body, gone: map[*node]bool{}, here: map[string]int{}, sent: map[string]int{}}
	m.t = &translator{prefix: prefix, tags: prefix + tags, timers: map[string]string{}, names: map[string]string{}, unit: "    "}
	byTimer := map[string]string{}
	latches(written.Stmts, byTimer)
	for t, l := range byTimer {
		m.t.timers[l] = t
	}
	for _, s := range written.Sections {
		for _, v := range s.Members {
			m.t.names[strings.ToLower(v.Name)] = v.Name
		}
	}
	end := len(f.src)
	if n := len(stmts); n > 0 {
		end = stmts[n-1].to
		if u := f.unit(stmts); u != "" {
			m.t.unit = u
		}
	}
	if f.pos < len(f.toks) {
		end = f.toks[f.pos].Off
	}
	for _, c := range f.comments {
		if c.from >= start && c.to <= end {
			m.here[c.text]++
		}
	}
	for _, t := range written.Body {
		if t.Kind == scl.Comment {
			m.sent[plainComment(t.Text)]++
		}
	}
	read, _ := latched(cpu)
	err := m.list(stmts, start, end, written.Stmts, read.Stmts)
	return m, err
}

// unit is the file's own indentation of one level, "" when nothing shows it.
func (f *stFile) unit(ss []*node) string {
	for _, n := range ss {
		for _, a := range n.arms {
			for _, b := range a.body {
				if n.kind != scl.Case && f.first(b.from) && f.first(n.from) {
					if u, ok := strings.CutPrefix(f.indent(b.from), f.indent(n.from)); ok && u != "" {
						return u
					}
				}
			}
			if u := f.unit(a.body); u != "" {
				return u
			}
		}
	}
	return ""
}

func (f *stFile) lineStart(at int) int { return strings.LastIndexByte(f.src[:at], '\n') + 1 }

// indent is the indentation of the line at is on.
func (f *stFile) indent(at int) string {
	l := f.src[f.lineStart(at):]
	return l[:len(l)-len(strings.TrimLeft(l, " \t"))]
}

// first reports whether at begins its line.
func (f *stFile) first(at int) bool {
	return strings.TrimSpace(f.src[f.lineStart(at):at]) == ""
}

// after is where a new line can go below what ends at from: past the
// comments on its line. more reports that something else follows there.
func (f *stFile) after(from int) (at int, more bool) {
	at = from
	for i := from; i < len(f.src); {
		switch c := f.src[i]; {
		case c == '\n' || c == '\r':
			return at, false
		case c == ' ' || c == '\t':
			i++
			continue
		}
		cs := commentsIn(f.src, i, i+1)
		if len(cs) == 0 {
			return at, true
		}
		at, i = cs[0].to, cs[0].to
	}
	return at, false
}

// below puts lines under what ends at from, indented already.
func (m *merger) below(from int, lines []string, in string) {
	at, more := m.f.after(from)
	s := "\n" + strings.Join(lines, "\n")
	if more {
		s += "\n" + in
	}
	m.edits = append(m.edits, edit{span{at, at}, s})
}

// above puts lines over the statement n and the comments that stand right
// above it.
func (m *merger) above(n *node, least int, lines []string, in string) {
	at := n.from
	for m.f.first(at) {
		up := -1
		for _, c := range m.f.comments {
			if c.from >= least && c.to <= at && strings.TrimSpace(m.f.src[c.to:at]) == "" && strings.Count(m.f.src[c.to:at], "\n") == 1 && m.f.first(c.from) {
				up = c.from
			}
		}
		if up < 0 {
			break
		}
		at = up
	}
	m.edits = append(m.edits, edit{span{at, at}, strings.TrimLeft(strings.Join(lines, "\n"), " \t") + "\n" + in})
}

// align pairs, in order, as many of a and b as same holds for.
func align(n, k int, same func(i, j int) bool) [][2]int {
	var head, tail [][2]int
	from := 0
	for from < n && from < k && same(from, from) {
		head = append(head, [2]int{from, from})
		from++
	}
	for n > from && k > from && same(n-1, k-1) {
		n, k = n-1, k-1
		tail = append(tail, [2]int{n, k})
	}
	slices.Reverse(tail)
	w := k - from + 1
	best := make([]int, (n-from+1)*w)
	eq := make([]bool, len(best))
	for i := n - from - 1; i >= 0; i-- {
		for j := k - from - 1; j >= 0; j-- {
			at := i*w + j
			best[at] = max(best[at+w], best[at+1])
			if eq[at] = same(from+i, from+j); eq[at] {
				best[at] = max(best[at], best[at+w+1]+1)
			}
		}
	}
	out := head
	for i, j := 0, 0; i < n-from && j < k-from; {
		at := i*w + j
		switch {
		case eq[at] && best[at] == best[at+w+1]+1:
			out = append(out, [2]int{from + i, from + j})
			i, j = i+1, j+1
		case best[at+w] >= best[at+1]:
			i++
		default:
			j++
		}
	}
	return append(out, tail...)
}

// alike reports two statements of which one is the other, changed: the same
// variable stored to, the same instance called, or half the words the same.
func alike(a, b scl.Stmt) bool {
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case scl.Assign:
		x, _, _ := splitAssign(a)
		y, _, _ := splitAssign(b)
		return exprKey(x) == exprKey(y)
	case scl.Call:
		return raw(a.Tokens[:1]) == raw(b.Tokens[:1])
	}
	have, n := map[string]int{}, 0
	x, y := code(a.Tokens), code(b.Tokens)
	for _, t := range x {
		have[strings.ToLower(t.String())]++
	}
	for _, t := range y {
		if k := strings.ToLower(t.String()); have[k] > 0 {
			have[k]--
			n++
		}
	}
	return 4*n >= len(x)+len(y)
}

// say is a comment of the CPU's as it goes into the ST, "" for one that is
// there already or came from the writer.
func (m *merger) say(k scl.Token) string {
	p := plainComment(k.Text)
	for _, known := range []map[string]int{m.sent, m.here} {
		if known[p] > 0 {
			known[p]--
			return ""
		}
	}
	if setting.MatchString(k.Text) {
		m.lost = append(m.lost, fmt.Sprintf("line %d: the comment %s is not brought in: here it would be a setting", k.Line, k.Text))
		return ""
	}
	if strings.HasPrefix(k.Text, "(*") { // comments nest in ST
		return "(*" + strings.ReplaceAll(strings.TrimSuffix(k.Text[2:], "*)"), "(*", "( *") + "*)"
	}
	return k.Text
}

// setting is what nautilus reads in a comment: @allow and the like.
var setting = regexp.MustCompile(`\(\*\s*@`)

// list merges one list of statements: the ST's between start and end, which
// the writer wrote as o, and the CPU's c.
func (m *merger) list(ns []*node, start, end int, o, c []scl.Stmt) error {
	mine := map[*node]bool{}
	for _, n := range ns {
		mine[n] = true
	}
	os := real(o)
	owner := make([]*node, len(os))
	for i, s := range os {
		if l := s.Line - 2; l >= 0 && l < len(m.body) && mine[m.owner[m.body[l]]] {
			owner[i] = m.owner[m.body[l]]
		}
	}
	cs := real(c)
	notes := make([][]scl.Token, len(cs)+1) // the comments before each
	trails := map[int]bool{}                // notes[k][0] stands on the line cs[k-1] ends on
	k, line := 0, 0
	for _, s := range c {
		switch s.Kind {
		case scl.Empty:
		case scl.CommentStmt:
			if len(notes[k]) == 0 && k > 0 && s.Line == line {
				trails[k] = true
			}
			notes[k] = append(notes[k], s.Tokens[0])
		default:
			k++
			line = s.Tokens[len(s.Tokens)-1].Line
		}
	}

	// Which is which: first the statements that are the same, then between
	// those the ones that changed.
	toC := make([]int, len(os))
	for i := range toC {
		toC[i] = -1
	}
	toO := make([]int, len(cs))
	for i := range toO {
		toO[i] = -1
	}
	kept := make([]bool, len(os))
	i0, k0 := 0, 0
	for _, p := range append(align(len(os), len(cs), func(i, k int) bool { _, ok := m.same.stmt(cs[k], os[i]); return ok }), [2]int{len(os), len(cs)}) {
		for _, q := range align(p[0]-i0, p[1]-k0, func(i, k int) bool { return alike(os[i0+i], cs[k0+k]) }) {
			toC[i0+q[0]], toO[k0+q[1]] = k0+q[1], i0+q[0]
		}
		if p[0] < len(os) {
			toC[p[0]], toO[p[1]], kept[p[0]] = p[1], p[0], true
		}
		i0, k0 = p[0]+1, p[1]+1
	}

	// A statement of the ST can be several of the writer's. It goes when all
	// of them are gone, and changes when one of them did and the others are
	// as they were.
	changed, left := map[*node]int{}, map[*node]int{}
	for i, n := range owner {
		switch {
		case toC[i] < 0 && n == nil:
			return &Stop{Code: show(&os[i]), Why: "gone from the CPU, and nautilus generates it: it is not in your program"}
		case toC[i] < 0:
			changed[n]++
		case !kept[i]:
			changed[n]++
			left[n]++
		default:
			left[n]++
		}
	}
	for i, n := range owner {
		if n == nil || toC[i] >= 0 || m.gone[n] {
			continue
		}
		if left[n] > 0 {
			return &Stop{Code: show(&os[i]), Why: "gone from the CPU, and it is part of what nautilus writes for one statement of yours"}
		}
		m.gone[n] = true
		m.remove(n.span)
		m.did = append(m.did, "takes out "+firstLine(m.f.src[n.from:n.to]))
	}

	// place finds the ST statement a new one goes below.
	place := func(k int) (below *node, err error) {
		at, next := -1, -1
		for i := range os {
			switch {
			case toC[i] < 0:
			case toC[i] < k:
				at = i
			case next < 0:
				next = i
			}
		}
		if at >= 0 && next >= 0 && owner[at] != nil && owner[at] == owner[next] {
			return nil, &Stop{Line: cs[k].Line, Code: show(&cs[k]), Why: "it stands inside what nautilus writes for one statement of yours"}
		}
		for ; at >= 0; at-- {
			if n := owner[at]; n != nil && !m.gone[n] {
				return n, nil
			}
		}
		return nil, nil
	}
	in := m.f.indent(start) + m.t.unit
	if len(ns) > 0 {
		in = m.f.indent(ns[0].from)
	}
	put := func(below *node, lines []string) {
		switch {
		case below != nil:
			m.below(below.to, lines, in)
		case len(ns) > 0:
			m.above(ns[0], start, lines, in)
		default:
			m.below(start, lines, in)
		}
	}
	for k := 0; k <= len(cs); {
		// The comments above a statement that stays, or at the end.
		if k == len(cs) || toO[k] >= 0 {
			own := notes[k]
			var above *node
			if k < len(cs) {
				above = owner[toO[k]]
			}
			var before *node
			if k > 0 && toO[k-1] >= 0 {
				before = owner[toO[k-1]]
			}
			for j, t := range own {
				s := m.say(t)
				if s == "" {
					continue
				}
				m.did = append(m.did, "takes the comment "+firstLine(s))
				if j == 0 && trails[k] && before != nil && !strings.Contains(s, "\n") {
					if at, more := m.f.after(before.to); !more && at == before.to {
						m.edits = append(m.edits, edit{span{at, at}, " " + s})
						continue
					}
				}
				switch {
				case above != nil:
					m.edits = append(m.edits, edit{span{above.from, above.from}, s + "\n" + m.f.indent(above.from)})
				case before != nil:
					put(before, []string{in + s})
				default:
					var last *node
					for i := len(ns) - 1; i >= 0 && last == nil; i-- {
						if !m.gone[ns[i]] {
							last = ns[i]
						}
					}
					put(last, []string{in + s})
				}
			}
			if k < len(cs) {
				i := toO[k]
				switch {
				case !kept[i]:
					if err := m.pair(owner[i], os[i], cs[k], false, changed); err != nil {
						return at(err, cs[k])
					}
				case slices.ContainsFunc(cs[k].Tokens, func(t scl.Token) bool { return t.Kind == scl.Comment }):
					// Only its comments are looked at: where they have no
					// place, the statement still is what it was.
					edits, did, here, sent := len(m.edits), len(m.did), maps.Clone(m.here), maps.Clone(m.sent)
					if m.pair(owner[i], os[i], cs[k], true, changed) != nil {
						m.edits, m.did, m.here, m.sent = m.edits[:edits], m.did[:did], here, sent
						m.keep(cs[k])
					}
				}
			}
			k++
			continue
		}
		// A run of new statements, with the comments among them.
		from := k
		var run []scl.Stmt
		for ; k < len(cs) && toO[k] < 0; k++ {
			for _, t := range notes[k] {
				run = append(run, scl.Stmt{Kind: scl.CommentStmt, Line: t.Line, Tokens: []scl.Token{t}})
			}
			run = append(run, cs[k])
		}
		if trails[k] { // its last one's
			t := notes[k][0]
			run = append(run, scl.Stmt{Kind: scl.CommentStmt, Line: t.Line, Tokens: []scl.Token{t}})
			notes[k], trails[k] = notes[k][1:], false
		}
		if k == len(cs) {
			for _, t := range notes[k] {
				run = append(run, scl.Stmt{Kind: scl.CommentStmt, Line: t.Line, Tokens: []scl.Token{t}})
			}
		}
		below, err := place(from)
		if err != nil {
			return err
		}
		lines, err := m.t.stmts(run, in, m.say)
		if err != nil {
			return err
		}
		if len(lines) > 0 {
			put(below, lines)
			for _, s := range cs[from:k] {
				m.did = append(m.did, "puts in "+show(&s))
			}
		}
		if k == len(cs) {
			break
		}
	}
	return nil
}

func at(err error, s scl.Stmt) error {
	if e, ok := err.(*Stop); ok {
		if e.Line == 0 {
			e.Line = s.Line
		}
		if e.Code == "" {
			e.Code = show(&s)
		}
	}
	return err
}

func firstLine(s string) string {
	s, _, more := strings.Cut(s, "\n")
	s = strings.TrimRight(s, "\r")
	if more {
		s += " ..."
	}
	return s
}

// remove takes a statement out, and its line when nothing else is on it.
func (m *merger) remove(s span) {
	from, to := m.f.lineStart(s.from), s.to
	for to < len(m.f.src) && strings.IndexByte(" \t\r", m.f.src[to]) >= 0 {
		to++
	}
	if m.f.first(s.from) && to < len(m.f.src) && m.f.src[to] == '\n' {
		s = span{from, to + 1}
	}
	m.edits = append(m.edits, edit{s, ""})
}

// pair brings a statement of the ST, n, to what the CPU has for it.
func (m *merger) pair(n *node, o, c scl.Stmt, kept bool, changed map[*node]int) error {
	if n == nil || n.kind != o.Kind || !kept && changed[n] > 1 {
		return &Stop{Why: "it changed inside what nautilus writes around your program, where nautilus would write " + show(&o)}
	}
	for _, t := range within(c) {
		if s := m.say(t); s != "" {
			m.edits = append(m.edits, edit{span{n.from, n.from}, s + "\n" + m.f.indent(n.from)})
			m.did = append(m.did, "takes the comment "+firstLine(s))
		}
	}
	switch o.Kind {
	case scl.Assign:
		if kept {
			return nil
		}
		ot, _, ov := splitAssign(o)
		ct, op, cv := splitAssign(c)
		if exprKey(ot) != exprKey(ct) {
			return &Stop{Why: "another variable is stored to"}
		}
		if op == ":=" && m.constants(n.value, ov, cv) {
			return nil
		}
		_, v, _, err := assignment(c)
		if err != nil {
			return err
		}
		s, err := m.t.written(func() string { return m.t.expr(unparen(v), 0, false) })
		if err != nil {
			return err
		}
		return m.replace(n.value, s)
	case scl.If, scl.Case, scl.For, scl.While, scl.Repeat:
		if o.Kind == scl.Case && exprKey(o.Head) != exprKey(c.Head) {
			if err := m.head(n.head, o.Head, c.Head); err != nil {
				return err
			}
		}
		return m.arms(n, o, c)
	}
	if kept || m.constants(n.span, o.Tokens, c.Tokens) {
		return nil
	}
	return &Stop{Why: "of this kind of statement a pull takes only a changed constant yet; nautilus writes " + show(&o)}
}

// keep looks for comments in code the ST has no place for.
func (m *merger) keep(c scl.Stmt) {
	for _, t := range c.Tokens {
		if t.Kind == scl.Comment {
			if s := m.say(t); s != "" {
				m.lost = append(m.lost, fmt.Sprintf("line %d: the comment %s is not brought in: it stands in code nautilus generates", t.Line, t.Text))
			}
		}
	}
}

func (m *merger) replace(s span, text string) error {
	for _, c := range m.f.comments {
		if c.from >= s.from && c.to <= s.to {
			return &Stop{Why: "the ST has a comment inside what changed, which would be lost: " + m.f.src[c.from:c.to]}
		}
	}
	m.did = append(m.did, m.f.src[s.from:s.to]+" becomes "+text)
	m.edits = append(m.edits, edit{s, text})
	return nil
}

// head brings a condition or a selector to the CPU's.
func (m *merger) head(s span, o, c []scl.Token) error {
	if m.constants(s, o, c) {
		return nil
	}
	v, err := m.t.value(c)
	if err != nil {
		return err
	}
	return m.replace(s, v)
}

// constants takes a change that is in constants only, and changes just those
// in the ST: the nth 10 of the written code is the nth 10 of the ST. It
// answers false, and does nothing, where that does not hold.
func (m *merger) constants(s span, o, c []scl.Token) bool {
	o, c = code(o), code(c)
	if len(o) != len(c) {
		return false
	}
	var mine []st.Token
	for _, t := range m.f.toks {
		if t.Off < s.from || t.End > s.to {
			continue
		}
		switch t.Type {
		case st.TokenNumber, st.TokenBasedNumber, st.TokenString, st.TokenTimeLiteral, st.TokenTypedLiteral, st.TokenTrue, st.TokenFalse:
			mine = append(mine, t)
		}
	}
	key := func(t st.Token) string { return constKey(m.f.src[t.Off:t.End]) }
	var edits []edit
	var did []string
	for i := range o {
		if o[i].Kind != c[i].Kind || o[i].Kind != scl.Const && !strings.EqualFold(o[i].Text, c[i].Text) {
			return false
		}
		was := constKey(o[i].Text)
		if o[i].Kind != scl.Const || was == constKey(c[i].Text) {
			continue
		}
		nth, all := 0, 0
		for j, t := range o {
			if t.Kind == scl.Const && constKey(t.Text) == was {
				all++
				if j < i {
					nth++
				}
			}
		}
		var at []st.Token
		for _, t := range mine {
			if key(t) == was {
				at = append(at, t)
			}
		}
		if len(at) != all {
			return false
		}
		t := at[nth]
		edits = append(edits, edit{span{t.Off, t.End}, constant(c[i].Text)})
		did = append(did, m.f.src[t.Off:t.End]+" becomes "+constant(c[i].Text))
	}
	if len(edits) == 0 {
		return false
	}
	m.edits, m.did = append(m.edits, edits...), append(m.did, did...)
	return true
}

// arms merges the arms of an IF or a CASE, or a loop's one.
func (m *merger) arms(n *node, o, c scl.Stmt) error {
	split := func(as []scl.Arm) (headed []scl.Arm, other *scl.Arm) {
		for i, a := range as {
			if a.Head == nil {
				return as[:i], &as[i]
			}
		}
		return as, nil
	}
	oh, oe := split(o.Arms)
	ch, ce := split(c.Arms)
	nh := n.arms
	var ne *branch
	if k := len(nh); k > 0 && !nh[k-1].hasHead {
		nh, ne = nh[:k-1], nh[k-1]
	}
	if len(nh) != len(oh) || oe != nil && ne == nil {
		return &Stop{Why: "nautilus writes this statement of yours in another shape"}
	}
	last := n.end
	if ne != nil {
		last = ne.kw
	}
	body := func(b *branch, o, c []scl.Stmt) error { return m.list(b.body, b.start, b.to, o, c) }
	put := func(at int, lines []string) {
		in := m.f.indent(at)
		m.edits = append(m.edits, edit{span{at, at}, strings.TrimLeft(strings.Join(lines, "\n"), " \t") + "\n" + in})
	}
	gap := func(i, i1, k, k1 int) error {
		if i1-i == k1-k {
			for ; i < i1; i, k = i+1, k+1 {
				if o.Kind == scl.Case {
					if !m.constants(nh[i].head, oh[i].Head, ch[k].Head) {
						s, err := m.t.labels(ch[k].Head)
						if err != nil {
							return err
						}
						if err := m.replace(nh[i].head, s); err != nil {
							return err
						}
					}
				} else if o.Kind == scl.For {
					if !m.constants(nh[i].head, oh[i].Head, ch[k].Head) {
						return &Stop{Why: "of a FOR a pull takes only a changed constant yet"}
					}
				} else if err := m.head(nh[i].head, oh[i].Head, ch[k].Head); err != nil {
					return err
				}
				if err := body(nh[i], oh[i].Body, ch[k].Body); err != nil {
					return err
				}
			}
			return nil
		}
		for ; i < i1; i++ {
			if i == 0 && o.Kind == scl.If {
				return &Stop{Why: "the first condition of an IF is gone"}
			}
			m.edits = append(m.edits, edit{span{nh[i].kw, nh[i].to}, ""})
			m.did = append(m.did, "takes out the arm "+firstLine(m.f.src[nh[i].kw:nh[i].to]))
		}
		where := last
		if i1 < len(nh) {
			where = nh[i1].kw
		}
		if k < k1 && o.Kind == scl.If && i1 == 0 {
			return &Stop{Why: "a condition stands before the first of an IF"}
		}
		for ; k < k1; k++ {
			in := m.f.indent(where)
			if o.Kind == scl.Case {
				in = m.f.indent(n.from) + m.t.unit
				if len(nh) > 0 {
					in = m.f.indent(nh[0].kw)
				}
			}
			lines, err := m.t.arm(ch[k], in, m.say)
			if err != nil {
				return err
			}
			if o.Kind == scl.If {
				s, err := m.t.value(ch[k].Head)
				if err != nil {
					return err
				}
				lines[0] = in + "ELSIF " + s + " THEN"
			}
			put(where, lines)
			m.did = append(m.did, "puts in the arm "+strings.TrimSpace(lines[0]))
		}
		return nil
	}
	i, k := 0, 0
	for _, p := range append(align(len(oh), len(ch), func(i, k int) bool { return headKey(o.Kind, oh[i].Head) == headKey(o.Kind, ch[k].Head) }), [2]int{len(oh), len(ch)}) {
		if err := gap(i, p[0], k, p[1]); err != nil {
			return err
		}
		if p[0] < len(oh) {
			if err := body(nh[p[0]], oh[p[0]].Body, ch[p[1]].Body); err != nil {
				return err
			}
		}
		i, k = p[0]+1, p[1]+1
	}
	switch {
	case ne != nil && (oe != nil || ce != nil):
		var a, b []scl.Stmt
		if oe != nil {
			a = oe.Body
		}
		if ce != nil {
			b = ce.Body
		}
		return body(ne, a, b)
	case ne == nil && ce != nil && len(ce.Body) > 0:
		in := m.f.indent(n.end)
		lines, err := m.t.arm(*ce, in, m.say)
		if err != nil {
			return err
		}
		put(n.end, lines)
		m.did = append(m.did, "puts in an ELSE")
	}
	return nil
}

// apply makes the edits, which must not overlap.
func apply(src string, edits []edit) (string, error) {
	edits = slices.Clone(edits)
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].from < edits[j].from })
	crlf := strings.Contains(src, "\r\n")
	var b strings.Builder
	at := 0
	for _, e := range edits {
		if e.from < at {
			return "", fmt.Errorf("two changes meet at one place of the ST: %s", firstLine(src[e.from:]))
		}
		b.WriteString(src[at:e.from])
		if crlf {
			e.text = strings.ReplaceAll(strings.ReplaceAll(e.text, "\r\n", "\n"), "\n", "\r\n")
		}
		b.WriteString(e.text)
		at = e.to
	}
	b.WriteString(src[at:])
	return b.String(), nil
}
