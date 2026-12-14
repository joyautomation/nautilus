package diff

import "strings"

// A CPT or CMP operand is a whole expression, and Logix reads it by its
// grammar, not its spelling: spacing, case and redundant parentheses
// ((a+b)+c, a + b) mean the same thing. sameExpr parses both sides to a
// tree and compares the trees, so a parenthesis that changes the order of
// evaluation ((a-b)-c against a-(b-c)) still differs. It judges the Logix
// side as Logix has it: nothing here comes from the nautilus languages. A
// text it cannot parse is never called the same.

// binary operators, loosest first; every level is left-associative. The
// unary - + NOT come next, and ** binds tighter than they do, as Logix's
// order of operations has it (-a**2 is -(a**2); IEC 61131-3 reads it the
// other way, which is why the diff never takes it from there).
var exprLevels = [][]string{
	{"OR"}, {"XOR"}, {"AND"},
	{"=", "<>", "<", "<=", ">", ">="},
	{"+", "-"},
	{"*", "/", "MOD"},
}

type exprParser struct {
	toks []string
	pos  int
	bad  bool
}

// sameExpr reports whether u and p parse to the same expression.
func sameExpr(u, p string) bool {
	tu, ok := exprTree(u)
	if !ok {
		return false
	}
	tp, ok := exprTree(p)
	return ok && tu == tp
}

// exprTree is the expression's tree as a fully parenthesised string.
func exprTree(s string) (string, bool) {
	toks, ok := exprTokens(s)
	if !ok || len(toks) == 0 {
		return "", false
	}
	ps := &exprParser{toks: toks}
	t := ps.level(0)
	if ps.bad || ps.pos != len(ps.toks) {
		return "", false
	}
	return t, true
}

func exprTokens(s string) ([]string, bool) {
	var out []string
	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case isIdentStartByte(c) || c >= '0' && c <= '9' || c == '.' && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9':
			// a name with its members and indexes, a number, 16#FF, 1.5e-3
			j := i
			depth := 0
			for j < len(s) {
				d := s[j]
				switch {
				case depth > 0 && (d == '"' || d == '\''):
					return nil, false // a string index: its case and spaces are its value
				case depth > 0 && (d == ' ' || d == '\t' || d == '\r' || d == '\n'):
					// a space between two operands (a[1 2]) is no index
					if wordByte(prevNonSpace(s, j)) && wordByte(nextNonSpace(s, j)) {
						return nil, false
					}
				case d == '[':
					depth++
				case d == ']':
					depth--
				case depth > 0:
				case isIdentStartByte(d) || d >= '0' && d <= '9' || d == '.' || d == '#':
				case (d == '+' || d == '-') && j > i && (s[j-1] == 'e' || s[j-1] == 'E') && c >= '0' && c <= '9':
				default:
					goto done
				}
				j++
			}
		done:
			if depth != 0 {
				return nil, false
			}
			out = append(out, strings.ToUpper(strings.Join(strings.Fields(s[i:j]), "")))
			i = j
		case strings.HasPrefix(s[i:], "**"), strings.HasPrefix(s[i:], "<>"), strings.HasPrefix(s[i:], "<="), strings.HasPrefix(s[i:], ">="):
			out = append(out, s[i:i+2])
			i += 2
		case strings.ContainsRune("+-*/=<>(),", rune(c)):
			out = append(out, string(c))
			i++
		default:
			return nil, false
		}
	}
	return out, true
}

func wordByte(c byte) bool {
	return isIdentStartByte(c) || c >= '0' && c <= '9' || c == '.' || c == '#'
}

func prevNonSpace(s string, j int) byte {
	for j--; j >= 0; j-- {
		if s[j] != ' ' && s[j] != '\t' && s[j] != '\r' && s[j] != '\n' {
			return s[j]
		}
	}
	return 0
}

func nextNonSpace(s string, j int) byte {
	for ; j < len(s); j++ {
		if s[j] != ' ' && s[j] != '\t' && s[j] != '\r' && s[j] != '\n' {
			return s[j]
		}
	}
	return 0
}

func isIdentStartByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '_'
}

func (p *exprParser) peek() string {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return ""
}

func (p *exprParser) level(n int) string {
	if n == len(exprLevels) {
		return p.unary()
	}
	left := p.level(n + 1)
	for !p.bad {
		op := p.peek()
		found := false
		for _, o := range exprLevels[n] {
			found = found || op == o
		}
		if !found {
			return left
		}
		p.pos++
		right := p.level(n + 1)
		left = "(" + op + " " + left + " " + right + ")"
	}
	return left
}

func (p *exprParser) unary() string {
	switch t := p.peek(); t {
	case "-", "+", "NOT":
		p.pos++
		return "(u" + t + " " + p.unary() + ")"
	}
	return p.power()
}

// power is a primary and the ** chain on it: right-associative, its
// right operand may carry a unary (a**-b).
func (p *exprParser) power() string {
	base := p.primary()
	if !p.bad && p.peek() == "**" {
		p.pos++
		return "(** " + base + " " + p.unary() + ")"
	}
	return base
}

func (p *exprParser) primary() string {
	t := p.peek()
	if t == "" {
		p.bad = true
		return ""
	}
	p.pos++
	if t == "(" {
		inner := p.level(0)
		if p.peek() != ")" {
			p.bad = true
			return ""
		}
		p.pos++
		return inner
	}
	if !isIdentStartByte(t[0]) && !(t[0] >= '0' && t[0] <= '9') && t[0] != '.' {
		p.bad = true
		return ""
	}
	if p.peek() == "(" { // a function: ABS(x), SQR(x), MAX(a,b)
		p.pos++
		var args []string
		for !p.bad {
			args = append(args, p.level(0))
			if p.peek() == "," {
				p.pos++
				continue
			}
			break
		}
		if p.peek() != ")" {
			p.bad = true
			return ""
		}
		p.pos++
		return "(" + t + "() " + strings.Join(args, " ") + ")"
	}
	return t
}
