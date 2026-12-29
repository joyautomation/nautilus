package importer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/siemens/scl"
)

// span is a piece of the ST file, in bytes.
type span struct{ from, to int }

// node is one ST statement of the file being merged into.
type node struct {
	kind scl.StmtKind
	span // its semicolon included
	// An assignment's two sides, and a CASE's selector (head).
	target, value, head span
	arms                []*branch
	end                 int // where its END_IF or END_CASE begins
}

// branch is one arm: from kw (its ELSIF, its first label, its ELSE) with the
// head that chooses it, and the statements of body, which begin after start.
type branch struct {
	kw      int
	hasHead bool
	head    span
	start   int
	to      int // where the next arm or the END begins
	body    []*node
}

// stFile is an ST file as tokens.
type stFile struct {
	src      string
	toks     []st.Token
	comments []comment
	pos      int
	inCase   int
}

type comment struct {
	span
	text string // without its marks
}

type stError struct{ msg string }

func readST(src string) (*stFile, error) {
	toks, errs := st.LexErrors(src)
	if len(errs) > 0 {
		return nil, errs[0]
	}
	f := &stFile{src: src, toks: toks}
	at := 0
	for _, t := range toks {
		f.comments = append(f.comments, commentsIn(src, at, t.Off)...)
		at = t.End
	}
	return f, nil
}

// commentsIn finds the comments of src[from:to], which holds no code.
func commentsIn(src string, from, to int) []comment {
	var out []comment
	for i := from; i < to; {
		end := 0
		switch {
		case st.BlockCommentOpens(src, i):
			end, _ = st.BlockCommentEnd(src, i)
		case strings.HasPrefix(src[i:], "//"):
			if end = strings.IndexByte(src[i:], '\n'); end < 0 {
				end = to
			} else {
				end += i
			}
			end = i + len(strings.TrimRight(src[i:end], "\r"))
		default:
			i++
			continue
		}
		out = append(out, comment{span{i, end}, plainComment(src[i:end])})
		i = end
	}
	return out
}

// plainComment is a comment's words: no marks, one blank between two.
func plainComment(s string) string {
	switch {
	case strings.HasPrefix(s, "//"):
		s = s[2:]
	case strings.HasPrefix(s, "(*"), strings.HasPrefix(s, "/*"):
		s = strings.TrimSuffix(strings.TrimSuffix(s[2:], "*)"), "*/")
	}
	return strings.Join(strings.Fields(s), " ")
}

func (f *stFile) word(i int) string {
	if i >= len(f.toks) || f.toks[i].Type == st.TokenEOF {
		return ""
	}
	t := f.toks[i]
	return strings.ToUpper(f.src[t.Off:t.End])
}

func (f *stFile) here() string { return f.word(f.pos) }

func (f *stFile) fail(format string, a ...any) {
	line := 0
	if len(f.toks) > 0 {
		line = f.toks[min(f.pos, len(f.toks)-1)].Line
	}
	panic(stError{fmt.Sprintf(format, a...) + fmt.Sprintf(" (line %d of the ST)", line)})
}

var pouWords = map[string]string{"PROGRAM": "END_PROGRAM", "FUNCTION_BLOCK": "END_FUNCTION_BLOCK", "FUNCTION": "END_FUNCTION"}

// body reads the statements of the block name. start is where they begin.
func (f *stFile) body(name string) (stmts []*node, start int, err error) {
	defer func() {
		if r := recover(); r != nil {
			e, ok := r.(stError)
			if !ok {
				panic(r)
			}
			err = fmt.Errorf("%s", e.msg)
		}
	}()
	end := ""
	for f.pos = 0; f.pos < len(f.toks); f.pos++ {
		if e := pouWords[f.here()]; e != "" && strings.EqualFold(f.word(f.pos+1), name) {
			end = e
			break
		}
	}
	if end == "" {
		return nil, 0, fmt.Errorf("the file has no block %s", name)
	}
	f.pos += 2
	if f.here() == ":" { // a FUNCTION's type, STRING[20] included
		f.pos += 2
		if f.here() == "[" || f.here() == "(" {
			f.pos += 3
		}
	}
	for {
		// Its declarations: variables, and the types and blocks of its own.
		w := pouWords[f.here()]
		switch {
		case strings.HasPrefix(f.here(), "VAR"):
			w = "END_VAR"
		case f.here() == "TYPE":
			w = "END_TYPE"
		}
		if w == "" {
			break
		}
		for f.here() != w {
			if f.here() == "" {
				f.fail("no %s", w)
			}
			f.pos++
		}
		f.pos++
	}
	start = f.toks[f.pos-1].End
	stmts = f.list()
	if f.here() != end && f.here() != "" {
		f.fail("%s where a statement should be", f.here())
	}
	return stmts, start, nil
}

func (f *stFile) want(w string) {
	if f.here() != w {
		f.fail("%s where %s should be", f.here(), w)
	}
	f.pos++
}

// label reports whether the labels of a CASE arm come next.
func (f *stFile) label() bool {
	for i := f.pos; ; i++ {
		switch f.word(i) {
		case ":":
			return i > f.pos
		case "", ";", ":=", "(", "THEN", "OF", "DO":
			return false
		}
	}
}

func (f *stFile) list() []*node {
	var out []*node
	for {
		switch w := f.here(); w {
		case "", "ELSIF", "ELSE", "END_IF", "END_CASE", "END_FOR", "END_WHILE", "UNTIL", "END_REPEAT",
			"END_PROGRAM", "END_FUNCTION_BLOCK", "END_FUNCTION":
			return out
		case "REGION", "END_REGION":
			f.fail("a %s", w)
		}
		if f.inCase > 0 && f.label() {
			return out
		}
		out = append(out, f.stmt())
	}
}

// until moves to the word w and gives what was before it.
func (f *stFile) until(w string) span {
	from := f.toks[f.pos].Off
	for f.here() != w {
		if h := f.here(); h == "" || h == ";" {
			f.fail("no %s", w)
		}
		f.pos++
	}
	s := span{from, max(from, f.toks[max(f.pos-1, 0)].End)}
	f.pos++
	return s
}

func (f *stFile) stmt() *node {
	n := &node{}
	n.from = f.toks[f.pos].Off
	nested := func() []*node {
		c := f.inCase
		f.inCase = 0
		defer func() { f.inCase = c }()
		return f.list()
	}
	arm := func(b *branch, body func() []*node) {
		b.start = f.toks[f.pos-1].End
		b.body = body()
		b.to = f.toks[f.pos].Off
		n.arms = append(n.arms, b)
	}
	closing := func(w string) {
		n.end = f.toks[f.pos].Off
		f.want(w)
	}
	switch w := f.here(); w {
	case ";":
		n.kind = scl.Empty
	case "IF":
		n.kind = scl.If
		for w := "IF"; w == "IF" || f.here() == w; w = "ELSIF" {
			b := &branch{kw: f.toks[f.pos].Off, hasHead: true}
			f.pos++
			b.head = f.until("THEN")
			arm(b, nested)
		}
		if f.here() == "ELSE" {
			f.pos++
			arm(&branch{kw: f.toks[f.pos-1].Off}, nested)
		}
		closing("END_IF")
	case "CASE":
		n.kind = scl.Case
		f.pos++
		n.head = f.until("OF")
		f.inCase++
		for f.label() {
			b := &branch{kw: f.toks[f.pos].Off, hasHead: true}
			b.head = f.until(":")
			arm(b, f.list)
		}
		f.inCase--
		if f.here() == "ELSE" {
			f.pos++
			arm(&branch{kw: f.toks[f.pos-1].Off}, nested)
		}
		closing("END_CASE")
	case "FOR", "WHILE":
		n.kind = scl.For
		if w == "WHILE" {
			n.kind = scl.While
		}
		b := &branch{kw: f.toks[f.pos].Off, hasHead: true}
		f.pos++
		b.head = f.until("DO")
		arm(b, nested)
		closing("END_" + w)
	case "REPEAT":
		n.kind = scl.Repeat
		f.pos++
		b := &branch{kw: f.toks[f.pos-1].Off, hasHead: true}
		arm(b, nested)
		f.want("UNTIL")
		b.head = f.until("END_REPEAT")
		n.end = f.toks[f.pos-1].Off
	case "EXIT", "CONTINUE", "RETURN":
		n.kind = map[string]scl.StmtKind{"EXIT": scl.Exit, "CONTINUE": scl.Continue, "RETURN": scl.Return}[w]
		f.pos++
	default:
		n.kind = scl.Call
		first := f.pos
		depth := 0
		for ; f.here() != ";"; f.pos++ {
			switch f.here() {
			case "":
				f.fail("a statement without its semicolon")
			case "(", "[":
				depth++
			case ")", "]":
				depth--
			case ":=":
				if depth == 0 && n.kind == scl.Call && f.pos > first {
					n.kind = scl.Assign
					n.target = span{n.from, f.toks[f.pos-1].End}
					n.value.from = f.toks[f.pos+1].Off
				}
			}
		}
		if f.pos == first {
			f.fail("a statement that begins with ;")
		}
		if n.kind == scl.Assign {
			n.value.to = f.toks[f.pos-1].End
		}
	}
	n.to = f.toks[max(f.pos-1, 0)].End
	if f.here() == ";" {
		n.to = f.toks[f.pos].End
		f.pos++
	}
	return n
}

// spread is the file with every statement, and the condition of every ELSIF,
// at the start of a line of its own: a line of it then names one statement,
// which the writer's line map needs (two statements may share a line of the
// file). owner says which, by line.
func (f *stFile) spread(stmts []*node) (src string, owner map[int]*node) {
	var breaks []int
	var walk func(ss []*node)
	walk = func(ss []*node) {
		for _, n := range ss {
			breaks = append(breaks, n.from)
			for i, a := range n.arms {
				if n.kind == scl.If && i > 0 && a.hasHead {
					breaks = append(breaks, a.head.from)
				}
				walk(a.body)
			}
		}
	}
	walk(stmts)
	sort.Ints(breaks)
	var b strings.Builder
	at := 0
	for _, p := range breaks {
		b.WriteString(f.src[at:p] + "\n")
		at = p
	}
	b.WriteString(f.src[at:])
	line := func(off int) int {
		return 1 + strings.Count(f.src[:off], "\n") + sort.SearchInts(breaks, off+1)
	}
	owner = map[int]*node{}
	own := func(n *node, s span) {
		for l := line(s.from); l <= line(s.to-1); l++ {
			owner[l] = n
		}
	}
	walk = func(ss []*node) {
		for _, n := range ss {
			if len(n.arms) == 0 {
				own(n, n.span)
				continue
			}
			own(n, span{n.from, n.from + 1})
			for _, a := range n.arms {
				if a.hasHead && n.kind != scl.Case {
					own(n, a.head)
				}
				walk(a.body)
			}
		}
	}
	walk(stmts)
	return b.String(), owner
}
