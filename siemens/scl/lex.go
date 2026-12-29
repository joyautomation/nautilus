package scl

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

var keywords = set(`IF THEN ELSIF ELSE END_IF CASE OF END_CASE FOR TO BY DO END_FOR WHILE END_WHILE
	REPEAT UNTIL END_REPEAT EXIT CONTINUE RETURN GOTO REGION END_REGION`)

// wordOps are the operators spelled as words.
var wordOps = set(`AND OR XOR NOT MOD`)

// ops are the operators, brackets and separators, longest first.
var ops = strings.Fields(`:= => += -= *= /= ** <= >= <> .. + - * / = < > ( ) [ ] { } , ; : . &`)

func set(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}

func letter(r rune) bool { return r == '_' || unicode.IsLetter(r) }
func digit(r rune) bool  { return r >= '0' && r <= '9' }

// lexer splits SCL source into tokens.
type lexer struct {
	src  string
	pos  int
	line int
	prev Token
	// depth is how many ( are open: a quoted name before := is a
	// parameter there and a data block or tag outside.
	depth int
}

func (l *lexer) rest() string { return l.src[l.pos:] }

func (l *lexer) rune() rune {
	r, _ := utf8.DecodeRuneInString(l.rest())
	return r
}

// space skips blanks and line breaks.
func (l *lexer) space() {
	for l.pos < len(l.src) {
		switch l.src[l.pos] {
		case '\n':
			l.line++
		case ' ', '\t', '\r':
		default:
			return
		}
		l.pos++
	}
}

// while takes characters as long as ok holds.
func (l *lexer) while(ok func(rune) bool) string {
	from := l.pos
	for l.pos < len(l.src) {
		r, n := utf8.DecodeRuneInString(l.rest())
		if !ok(r) {
			break
		}
		l.pos += n
	}
	return l.src[from:l.pos]
}

func (l *lexer) word() string {
	return l.while(func(r rune) bool { return letter(r) || digit(r) })
}

// upTo takes the text up to and including end, on this line only if oneLine.
func (l *lexer) upTo(end string, oneLine bool, what string) string {
	i := strings.Index(l.rest(), end)
	if i < 0 || oneLine && strings.Contains(l.rest()[:i], "\n") {
		fail(l.line, "%s without its end", what)
	}
	s := l.rest()[:i]
	l.pos += i + len(end)
	return s
}

// next returns the next token and how the source spells it; Kind 0 at the end.
func (l *lexer) next() (t Token, raw string) {
	l.space()
	from := l.pos
	t.Line = l.line
	t.Kind, t.Text = l.scan()
	if t.Kind != Comment {
		l.prev = t
	}
	return t, l.src[from:l.pos]
}

func (l *lexer) scan() (TokenKind, string) {
	s := l.rest()
	if s == "" {
		return 0, ""
	}
	r := l.rune()
	switch {
	case strings.HasPrefix(s, "//"):
		text := l.while(func(r rune) bool { return r != '\n' })
		return Comment, blanks(strings.TrimSuffix(text, "\r"))
	case strings.HasPrefix(s, "(/*"):
		fail(l.line, "a multilingual comment (/* */)")
	case strings.HasPrefix(s, "(*"):
		l.pos += 2
		text := l.upTo("*)", false, "a comment")
		l.line += strings.Count(text, "\n")
		return Comment, "(*" + blanks(strings.ReplaceAll(text, "\r\n", "\n")) + "*)"
	case r == '\'':
		return Const, l.str()
	case r == '"':
		l.pos++
		name := l.upTo(`"`, true, "a quoted name")
		if l.prev.is(Op, ".") || l.depth > 0 && (l.prev.is(Op, "(") || l.prev.is(Op, ",")) && l.binds() {
			return Ident, name
		}
		return Global, name
	case r == '#':
		l.pos++
		if strings.HasPrefix(l.rest(), `"`) {
			l.pos++
			return Local, l.upTo(`"`, true, "a quoted name")
		}
		if name := l.word(); name != "" && !digit(rune(name[0])) {
			return Local, name
		}
		fail(l.line, "# without a name")
	case r == '%':
		l.pos++
		w := strings.ToUpper(l.word())
		if !l.prev.is(Op, ".") || !slice("%"+w) {
			fail(l.line, "a direct address (%%%s): it has no name", w)
		}
		return Op, "%" + w
	case digit(r):
		return Const, fold(l.number())
	case letter(r):
		return l.name()
	}
	for _, op := range ops {
		if strings.HasPrefix(s, op) {
			l.pos += len(op)
			switch op {
			case "(":
				l.depth++
			case ")":
				l.depth--
			}
			return Op, op
		}
	}
	fail(l.line, "the character %q", r)
	return 0, ""
}

// blanks gives a comment as TIA keeps it: a tab becomes one blank.
func blanks(s string) string { return strings.ReplaceAll(s, "\t", " ") }

// slice reports whether s is a slice access: %X3, %B0, %W1, %D1.
func slice(s string) bool {
	if len(s) < 3 || !strings.ContainsRune("XBWD", rune(s[1])) {
		return false
	}
	return strings.Trim(s[2:], "0123456789") == ""
}

// str takes a string literal, as it is written.
func (l *lexer) str() string {
	from := l.pos
	for l.pos++; l.pos < len(l.src); l.pos++ {
		switch l.src[l.pos] {
		case '$':
			l.pos++
		case '\n':
			fail(l.line, "a string without its end")
		case '\'':
			l.pos++
			return l.src[from:l.pos]
		}
	}
	fail(l.line, "a string without its end")
	return ""
}

func (l *lexer) digits() { l.while(func(r rune) bool { return digit(r) || r == '_' }) }

// number takes 12, 1_000, 16#FF, 1.5, 1.0E-3; not the dots of 3..5.
func (l *lexer) number() string {
	from := l.pos
	l.digits()
	if strings.HasPrefix(l.rest(), "#") {
		l.pos++
		if l.word() == "" {
			fail(l.line, "a number without digits after #")
		}
		return l.src[from:l.pos]
	}
	if s := l.rest(); len(s) > 1 && s[0] == '.' && digit(rune(s[1])) {
		l.pos++
		l.digits()
	}
	l.exponent()
	if letter(l.rune()) && l.pos < len(l.src) {
		fail(l.line, "a number followed by a letter")
	}
	return l.src[from:l.pos]
}

func (l *lexer) exponent() {
	s := l.rest()
	if s == "" || s[0] != 'e' && s[0] != 'E' {
		return
	}
	n := 1
	if len(s) > 1 && (s[1] == '+' || s[1] == '-') {
		n = 2
	}
	if len(s) > n && digit(rune(s[n])) {
		l.pos += n
		l.digits()
	}
}

// Types whose constants hold - and : (DT#2026-12-28-10:00:00).
var dateTypes = set(`D DATE LD LDATE TOD TIME_OF_DAY LTOD LTIME_OF_DAY DT DATE_AND_TIME LDT DTL`)

// name takes a word: a keyword, an operator, a typed constant or a name.
func (l *lexer) name() (TokenKind, string) {
	from := l.pos
	w := l.word()
	if strings.HasPrefix(l.rest(), "#") { // T#2s, LINT#-5, WORD#16#FF, STRING#'x'
		l.pos++
		if strings.HasPrefix(l.rest(), "'") {
			l.str()
			return Const, fold(l.src[from:l.pos])
		}
		if s := l.rest(); s != "" && (s[0] == '-' || s[0] == '+') {
			l.pos++
		}
		at := l.pos
		if r := l.rune(); digit(r) {
			date := dateTypes[strings.ToUpper(w)]
			l.while(func(r rune) bool {
				if r == '.' || date && (r == '-' || r == ':') {
					next := l.src[l.pos+1:]
					return next != "" && digit(rune(next[0]))
				}
				return digit(r) || letter(r) || r == '#'
			})
			if u := l.src[at:l.pos]; strings.HasSuffix(strings.ToUpper(u), "E") && strings.Contains(strings.ToUpper(w), "REAL") {
				l.pos-- // the exponent's sign stopped it
				l.exponent()
			}
		} else {
			l.word() // BOOL#TRUE
		}
		if l.pos == at {
			fail(l.line, "the constant %s without a value", l.src[from:l.pos])
		}
		return Const, fold(l.src[from:l.pos])
	}
	if l.prev.is(Op, ".") {
		return Ident, w
	}
	u := strings.ToUpper(w)
	switch {
	case u == "TRUE" || u == "FALSE":
		return Const, u
	case l.binds():
		return Ident, w // a parameter
	case wordOps[u]:
		return Op, u
	case keywords[u]:
		return Keyword, u
	}
	return Ident, w
}

// binds reports whether := or => comes next.
func (l *lexer) binds() bool {
	s := strings.TrimLeft(l.rest(), " \t\r\n")
	return strings.HasPrefix(s, ":=") || strings.HasPrefix(s, "=>")
}
