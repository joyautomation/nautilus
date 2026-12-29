package scl

// StmtKind is what a statement is.
type StmtKind int

const (
	Assign      StmtKind = iota + 1 // x := e; and x += e;
	Call                            // an instance or a function
	If                              // an arm per IF, ELSIF and ELSE
	Case                            // Head is the selector, an arm per label list and ELSE
	For                             // one arm; its head is i := 0 TO 3 BY 1
	While                           // one arm
	Repeat                          // one arm; its head is the UNTIL condition
	Exit                            // EXIT;
	Continue                        // CONTINUE;
	Return                          // RETURN;
	Empty                           // ;
	CommentStmt                     // a comment between statements, or after one on its line
)

// Stmt is one statement. Tokens holds all of it, its ; and the statements
// inside it included; Head and Arms are parts of it.
type Stmt struct {
	Kind   StmtKind
	Line   int // of its first token
	Tokens []Token
	Head   []Token
	// Pre are the comments between a CASE's OF and its first label.
	Pre  []Stmt
	Arms []Arm
}

// Arm is one branch: the tokens that choose it (none for an ELSE) and its
// statements.
type Arm struct {
	Head []Token
	Body []Stmt
}

type parser struct {
	toks []Token
	pos  int
}

// parse splits a body into statements. Expressions are checked only for
// brackets that match, a keyword inside one and two values side by side.
func parse(toks []Token) []Stmt {
	p := &parser{toks: toks}
	out := p.list(false)
	if p.pos < len(toks) {
		fail(toks[p.pos].Line, "%s without its beginning", toks[p.pos])
	}
	return out
}

func (p *parser) at(k TokenKind, text string) bool {
	return p.pos < len(p.toks) && p.toks[p.pos].is(k, text)
}

func (p *parser) line() int {
	switch {
	case p.pos < len(p.toks):
		return p.toks[p.pos].Line
	case len(p.toks) > 0:
		return p.toks[len(p.toks)-1].Line
	}
	return 1
}

func (p *parser) want(k TokenKind, text string) {
	if !p.at(k, text) {
		if p.pos < len(p.toks) {
			fail(p.line(), "%s where %s should be", p.toks[p.pos], text)
		}
		fail(p.line(), "the end of the code where %s should be", text)
	}
	p.pos++
}

// list takes statements up to a keyword that ends them, or in a CASE up to
// the next label.
func (p *parser) list(inCase bool) []Stmt {
	var out []Stmt
	for p.pos < len(p.toks) {
		t := p.toks[p.pos]
		if t.Kind == Keyword {
			switch t.Text {
			case "ELSIF", "ELSE", "END_IF", "END_CASE", "END_FOR", "END_WHILE", "UNTIL", "END_REPEAT":
				return out
			}
		}
		if inCase && p.label() {
			return out
		}
		from := p.pos
		s := Stmt{Line: t.Line}
		p.stmt(&s)
		s.Tokens = p.toks[from:p.pos]
		out = append(out, s)
	}
	return out
}

// label reports whether a CASE label starts here: names, constants, commas
// and ranges up to a colon.
func (p *parser) label() bool {
	for i, t := range p.toks[p.pos:] {
		switch {
		case t.is(Op, ":"):
			return i > 0
		case t.Kind == Comment && i > 0, t.Kind == Const, t.Kind == Local, t.Kind == Global,
			t.is(Op, ","), t.is(Op, ".."), t.is(Op, "-"):
		default:
			return false
		}
	}
	return false
}

func (p *parser) stmt(s *Stmt) {
	t := p.toks[p.pos]
	switch {
	case t.Kind == Comment:
		s.Kind = CommentStmt
		p.pos++
		return
	case t.is(Op, ";"):
		s.Kind = Empty
	case t.Kind == Keyword:
		p.pos++
		p.keyword(s, t)
	default:
		p.simple(s)
	}
	p.want(Op, ";")
}

func (p *parser) keyword(s *Stmt, t Token) {
	switch t.Text {
	case "IF":
		s.Kind = If
		head := p.until("THEN")
		s.Arms = []Arm{{head, p.list(false)}}
		for p.at(Keyword, "ELSIF") {
			p.pos++
			head := p.until("THEN")
			s.Arms = append(s.Arms, Arm{head, p.list(false)})
		}
		if p.at(Keyword, "ELSE") {
			p.pos++
			s.Arms = append(s.Arms, Arm{nil, p.list(false)})
		}
		p.want(Keyword, "END_IF")
	case "CASE":
		s.Kind = Case
		s.Head = p.until("OF")
		s.Pre = p.list(true)
		for _, c := range s.Pre {
			if c.Kind != CommentStmt {
				fail(c.Line, "a statement before the first label of a CASE")
			}
		}
		for p.pos < len(p.toks) && p.label() {
			from := p.pos
			for !p.at(Op, ":") {
				p.pos++
			}
			head := p.toks[from:p.pos]
			p.pos++
			s.Arms = append(s.Arms, Arm{head, p.list(true)})
		}
		if p.at(Keyword, "ELSE") {
			p.pos++
			if p.at(Op, ":") {
				fail(t.Line, "ELSE with a colon")
			}
			s.Arms = append(s.Arms, Arm{nil, p.list(false)})
		}
		p.want(Keyword, "END_CASE")
	case "FOR":
		s.Kind = For
		head := p.until("DO")
		s.Arms = []Arm{{head, p.list(false)}}
		p.want(Keyword, "END_FOR")
	case "WHILE":
		s.Kind = While
		head := p.until("DO")
		s.Arms = []Arm{{head, p.list(false)}}
		p.want(Keyword, "END_WHILE")
	case "REPEAT":
		s.Kind = Repeat
		body := p.list(false)
		p.want(Keyword, "UNTIL")
		s.Arms = []Arm{{p.until("END_REPEAT"), body}}
	case "EXIT":
		s.Kind = Exit
	case "CONTINUE":
		s.Kind = Continue
	case "RETURN":
		s.Kind = Return
	default:
		fail(t.Line, "%s", t.Text)
	}
}

// until takes an expression up to and including the keyword end. FOR's own
// TO and BY may stand in it.
func (p *parser) until(end string) []Token {
	from := p.pos
	p.expr(end)
	head := p.toks[from:p.pos]
	if len(head) == 0 {
		fail(p.line(), "nothing before %s", end)
	}
	p.want(Keyword, end)
	return head
}

// expr moves to the first ; or keyword outside the expression. Two values
// with nothing between them are a missing ; or operator.
func (p *parser) expr(end string) {
	var open []string
	value := false // the token before is a value or ends one
	for ; p.pos < len(p.toks); p.pos++ {
		t := p.toks[p.pos]
		if t.Kind == Keyword {
			if end == "DO" && (t.Text == "TO" || t.Text == "BY") && len(open) == 0 {
				value = false
				continue
			}
			break
		}
		if t.Kind == Comment {
			continue
		}
		if t.Kind != Op {
			if value {
				fail(t.Line, "%s where a ; or an operator should be", t)
			}
			value = true
			continue
		}
		value = t.Text == ")" || t.Text == "]" || slice(t.Text)
		if t.Text == ";" {
			break
		}
		switch t.Text {
		case "(":
			open = append(open, ")")
		case "[":
			open = append(open, "]")
		case ")", "]":
			if len(open) == 0 || open[len(open)-1] != t.Text {
				fail(t.Line, "%s without its beginning", t.Text)
			}
			open = open[:len(open)-1]
		}
	}
	if len(open) > 0 {
		fail(p.line(), "a bracket without its %s", open[len(open)-1])
	}
}

// simple takes an assignment or a call, up to its semicolon.
func (p *parser) simple(s *Stmt) {
	from := p.pos
	p.expr("")
	depth := 0
	for i, t := range p.toks[from:p.pos] {
		if t.Kind != Op {
			continue
		}
		switch t.Text {
		case "(", "[":
			depth++
		case ")", "]":
			depth--
		case ":=", "+=", "-=", "*=", "/=":
			if depth == 0 && i > 0 && s.Kind == 0 {
				s.Kind = Assign
			}
		}
	}
	first := p.toks[from]
	if s.Kind == 0 && p.pos > from && p.lastCode(from).is(Op, ")") {
		s.Kind = Call
	}
	if s.Kind == 0 || first.Kind != Local && first.Kind != Global && first.Kind != Ident {
		fail(first.Line, "a statement that starts with %s", first)
	}
}

// lastCode is the last token before pos that is not a comment.
func (p *parser) lastCode(from int) Token {
	for i := p.pos - 1; i > from; i-- {
		if p.toks[i].Kind != Comment {
			return p.toks[i]
		}
	}
	return p.toks[from]
}
