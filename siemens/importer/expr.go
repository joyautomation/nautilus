package importer

import (
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/siemens/scl"
)

// expr is an SCL expression. op is what it is: const, local, global, ident,
// member (args[0].text), index (args[0][args[1:]]), call (args[0] called with
// args[1:], names beside them: "x:=", "x=>" or ""), neg, pos, NOT, or a
// binary operator.
type expr struct {
	op, text string
	args     []*expr
	names    []string
	paren    bool // written in parentheses
	line     int
}

// How tight SCL's operators bind. NOT and a sign bind tighter than all.
// ** is not here: nobody's program was seen with it, so it is not read.
var precedence = map[string]int{
	"OR": 1, "XOR": 2, "AND": 3, "=": 4, "<>": 4,
	"<": 5, ">": 5, "<=": 5, ">=": 5, "+": 6, "-": 6, "*": 7, "/": 7, "MOD": 7,
}

const unaryPrec = 9

type exprParser struct {
	toks []scl.Token
	pos  int
}

type unread struct {
	line int
	what string
}

func code(toks []scl.Token) []scl.Token {
	var out []scl.Token
	for _, t := range toks {
		if t.Kind != scl.Comment {
			out = append(out, t)
		}
	}
	return out
}

// parseExpr reads toks, comments left out, as one expression.
func parseExpr(toks []scl.Token) (e *expr, err error) {
	p := &exprParser{toks: code(toks)}
	defer func() {
		if r := recover(); r != nil {
			u, ok := r.(unread)
			if !ok {
				panic(r)
			}
			e, err = nil, &Stop{Line: u.line, Why: u.what}
		}
	}()
	e = p.binary(1)
	if p.pos < len(p.toks) {
		p.fail("%s in an expression", p.toks[p.pos])
	}
	return e, nil
}

func (p *exprParser) fail(f string, a ...any) {
	line := 0
	if len(p.toks) > 0 {
		line = p.toks[min(p.pos, len(p.toks)-1)].Line
	}
	panic(unread{line, fmt.Sprintf(f, a...)})
}

func (p *exprParser) peek() scl.Token {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return scl.Token{}
}

func (p *exprParser) op(s string) bool {
	if t := p.peek(); t.Kind == scl.Op && t.Text == s {
		p.pos++
		return true
	}
	return false
}

func (p *exprParser) want(s string) {
	if !p.op(s) {
		p.fail("no %s where one should be", s)
	}
}

func (p *exprParser) binary(least int) *expr {
	l := p.unary()
	for {
		t := p.peek()
		op := t.Text
		if op == "&" {
			op = "AND"
		}
		n := precedence[op]
		if t.Kind != scl.Op || n < least {
			return l
		}
		p.pos++
		l = &expr{op: op, args: []*expr{l, p.binary(n + 1)}, line: t.Line}
	}
}

func (p *exprParser) unary() *expr {
	line := p.peek().Line
	for sign, op := range map[string]string{"-": "neg", "+": "pos", "NOT": "NOT"} {
		if p.op(sign) {
			return &expr{op: op, args: []*expr{p.unary()}, line: line}
		}
	}
	return p.postfix()
}

func (p *exprParser) postfix() *expr {
	t := p.peek()
	p.pos++
	e := &expr{text: t.Text, line: t.Line}
	switch t.Kind {
	case scl.Const:
		e.op = "const"
		return e
	case scl.Local:
		e.op = "local"
	case scl.Global:
		e.op = "global"
	case scl.Ident:
		e.op = "ident"
	default:
		p.pos--
		if !p.op("(") {
			p.fail("%s where a value should be", t)
		}
		e = p.binary(1)
		p.want(")")
		e.paren = true
		return e
	}
	for {
		switch {
		case p.op("."):
			m := p.peek()
			if m.Kind != scl.Ident && m.Kind != scl.Op || m.Text == "" || m.Kind == scl.Op && m.Text[0] != '%' {
				p.fail("%s after a dot", m)
			}
			p.pos++
			e = &expr{op: "member", text: m.Text, args: []*expr{e}, line: t.Line}
		case p.op("["):
			e = &expr{op: "index", args: []*expr{e}, line: t.Line}
			for {
				e.args = append(e.args, p.binary(1))
				if !p.op(",") {
					break
				}
			}
			p.want("]")
		case p.op("("):
			e = &expr{op: "call", args: []*expr{e}, line: t.Line}
			for !p.op(")") {
				if len(e.names) > 0 {
					p.want(",")
				}
				name := ""
				if p.pos+1 < len(p.toks) && p.peek().Kind == scl.Ident {
					if b := p.toks[p.pos+1]; b.Kind == scl.Op && (b.Text == ":=" || b.Text == "=>") {
						name = p.peek().Text + b.Text
						p.pos += 2
					}
				}
				e.names = append(e.names, name)
				e.args = append(e.args, p.binary(1))
			}
		default:
			return e
		}
	}
}

// key spells e so that two expressions with one key are one computation:
// every grouping is spelled out, whether it was written in parentheses or
// follows from precedence, so a - (b - c) is not a - b - c. Names have no
// case (as in SCL), text in a string has.
func (e *expr) key() string {
	var b strings.Builder
	e.write(&b)
	return b.String()
}

func (e *expr) write(b *strings.Builder) {
	b.WriteString("(" + e.op)
	switch e.op {
	case "const":
		b.WriteString(" " + constKey(e.text))
	case "local", "global", "ident", "member":
		fmt.Fprintf(b, " %q", strings.ToLower(e.text))
	}
	for i, a := range e.args {
		b.WriteByte(' ')
		if e.op == "call" && i > 0 {
			b.WriteString(strings.ToLower(e.names[i-1]))
		}
		a.write(b)
	}
	b.WriteByte(')')
}

var realRe = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?(E[+-]?[0-9]+)?$`)

// constKey is a constant's value where two spellings of one value are the
// same to TIA: T#1m and T#60s, 1_000 and 1000, 1.50 and 1.5. The base and a
// type before the # stay: 16#0F is a bit string where 15 is a number.
func constKey(s string) string {
	if strings.Contains(s, "'") {
		return s
	}
	u := strings.ToUpper(s)
	if p, v, ok := strings.Cut(u, "#"); ok {
		switch p {
		case "T", "TIME":
			if d, ok := duration(v); ok {
				return "T#" + d.String()
			}
		}
		return u
	}
	u = strings.ReplaceAll(u, "_", "")
	if !realRe.MatchString(u) {
		return u
	}
	if !strings.ContainsAny(u, ".E") {
		n, _ := new(big.Int).SetString(u, 10)
		return n.String()
	}
	f, err := strconv.ParseFloat(u, 64)
	if err != nil || digits(u) > 15 {
		return u // TIA keeps 15 digits: not the value it names
	}
	return "R#" + strconv.FormatFloat(f, 'E', -1, 64)
}

// digits counts the significant digits of a real literal.
func digits(s string) int {
	m, _, _ := strings.Cut(s, "E")
	m = strings.TrimLeft(strings.Replace(m, ".", "", 1), "0")
	return len(strings.TrimRight(m, "0"))
}

var durationRe = regexp.MustCompile(`^(-?)(?:([0-9]+)D)?(?:([0-9]+)H)?(?:([0-9]+)M)?(?:([0-9]+)S)?(?:([0-9]+)MS)?$`)

// duration reads a TIME constant's 1M30S, whole numbers of each unit only.
func duration(s string) (time.Duration, bool) {
	m := durationRe.FindStringSubmatch(strings.ReplaceAll(s, "_", ""))
	if m == nil {
		return 0, false
	}
	var sum time.Duration
	seen := false
	for i, unit := range []time.Duration{24 * time.Hour, time.Hour, time.Minute, time.Second, time.Millisecond} {
		if m[i+2] == "" {
			continue
		}
		n, err := strconv.ParseInt(m[i+2], 10, 32)
		if err != nil {
			return 0, false
		}
		seen = true
		sum += time.Duration(n) * unit
	}
	if m[1] == "-" {
		sum = -sum
	}
	return sum, seen
}

// Integer types by width and sign.
var intTypes = map[string]struct {
	bits   uint
	signed bool
}{
	"SINT": {8, true}, "INT": {16, true}, "DINT": {32, true},
	"USINT": {8, false}, "UINT": {16, false}, "UDINT": {32, false},
}

// callOf is a call of the function name with one argument that has no name.
func (e *expr) callOf(name string) (*expr, bool) {
	if e.op != "call" || len(e.args) != 2 || e.names[0] != "" || e.args[0].op != "ident" || !strings.EqualFold(e.args[0].text, name) {
		return nil, false
	}
	return e.args[1], true
}

func (e *expr) isBinary(op string) bool { return e.op == op && len(e.args) == 2 }
func (e *expr) isConst(text string) bool {
	return e.op == "const" && strings.EqualFold(e.text, text)
}

// unwrap takes apart the integer store siemens/writer writes: arithmetic at
// 64 bits, wrapped to the type t of what it is stored in. Every constant of
// the wrap is compared, so what is not exactly that is not taken for it.
func unwrap(e *expr) (value *expr, t string, ok bool) {
	for t, w := range intTypes {
		x, ok := e.callOf("LINT_TO_" + t)
		if !ok {
			continue
		}
		mod := "LINT#" + strconv.FormatUint(1<<w.bits, 10)
		half := "LINT#" + strconv.FormatUint(1<<(w.bits-1), 10)
		if w.signed {
			if !x.isBinary("-") || !x.args[1].isConst(half) {
				return nil, "", false
			}
			x = x.args[0]
		}
		// (v MOD m + m) MOD m
		if !x.isBinary("MOD") || !x.args[1].isConst(mod) {
			return nil, "", false
		}
		x = x.args[0]
		if !x.isBinary("+") || !x.args[1].isConst(mod) {
			return nil, "", false
		}
		x = x.args[0]
		if !x.isBinary("MOD") || !x.args[1].isConst(mod) {
			return nil, "", false
		}
		x = x.args[0]
		if w.signed {
			if !x.isBinary("+") || !x.args[1].isConst(half) {
				return nil, "", false
			}
			x = x.args[0]
		}
		return x, t, true
	}
	return nil, "", false
}
