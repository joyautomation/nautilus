package importer

import (
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/siemens/scl"
)

// translator turns the CPU's statements into ST. It is allowed to be wrong:
// what it writes is proved afterwards (Pull). So it knows names by the
// writer's spelling of them and asks for no declaration.
type translator struct {
	prefix, tags string            // the block prefix and the tags' data block
	timers       map[string]string // a timer by its latch, in lower case both
	names        map[string]string // the block's own names, as it spells them
	unit         string            // one indentation
}

var (
	plainName  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	conversion = regexp.MustCompile(`^[A-Z]+_TO_[A-Z]+$`)
	timeConst  = regexp.MustCompile(`^(L?T|L?TIME)#`)
)

func (t *translator) stop(e *expr, why string) {
	panic(unread{e.line, why})
}

func (t *translator) name(e *expr, n string) string {
	if !plainName.MatchString(n) {
		t.stop(e, "the name \""+n+"\" cannot be written in ST")
	}
	return n
}

// constant is a constant as people write it: T#30S is T#30s.
func constant(s string) string {
	if timeConst.MatchString(s) {
		p, v, _ := strings.Cut(s, "#")
		return p + "#" + strings.ToLower(v)
	}
	return s
}

// guarded are the writer's division functions, which give 0 for a division
// by 0 as nautilus does.
var guarded = map[string]string{"div_lint": "/", "mod_lint": "MOD", "div_real": "/", "div_lreal": "/"}

// expr writes e in ST. wide is inside arithmetic the writer widened to 64
// bits, whose conversions are its own.
func (t *translator) expr(e *expr, parent int, wide bool) string {
	s, prec := t.bare(e, wide)
	if prec < parent || e.paren && prec < unaryPrec+1 {
		return "(" + s + ")"
	}
	return s
}

func (t *translator) bare(e *expr, wide bool) (string, int) {
	const value = unaryPrec + 1
	switch e.op {
	case "const":
		return constant(e.text), value
	case "local":
		if strings.HasPrefix(strings.ToLower(e.text), "naut_") || t.timers[strings.ToLower(e.text)] != "" {
			t.stop(e, "#"+e.text+" is a variable nautilus generates: it is not in your program")
		}
		return t.name(e, e.text), value
	case "global":
		t.stop(e, "\""+e.text+"\" has no name in the project")
	case "ident":
		t.stop(e, e.text+" has no name in the project")
	case "member":
		return t.member(e), value
	case "index":
		var idx []string
		for _, a := range e.args[1:] {
			idx = append(idx, t.expr(a, 0, false))
		}
		return t.expr(e.args[0], value, false) + "[" + strings.Join(idx, ", ") + "]", value
	case "call":
		return t.call(e, wide)
	case "NOT":
		return "NOT " + t.expr(e.args[0], unaryPrec, wide), unaryPrec
	case "neg":
		return "-" + t.expr(e.args[0], unaryPrec, wide), unaryPrec
	case "pos":
		t.stop(e, "a + in front of a value")
	}
	p := precedence[e.op]
	if p == 4 || p == 5 {
		wide = widened(e.args[0]) || widened(e.args[1])
	}
	return t.expr(e.args[0], p, wide) + " " + e.op + " " + t.expr(e.args[1], p+1, wide), p
}

// widened reports arithmetic whose operands are converted to LINT.
func widened(e *expr) bool {
	switch e.op {
	case "+", "-", "*", "/", "MOD", "neg":
		for _, a := range e.args {
			if _, ok := narrower(a); ok || widened(a) {
				return true
			}
		}
	}
	return false
}

// narrower is what a conversion to LINT converts.
func narrower(e *expr) (*expr, bool) {
	if e.op != "call" || e.args[0].op != "ident" || len(e.args) != 2 || e.names[0] != "" {
		return nil, false
	}
	from, ok := strings.CutSuffix(strings.ToUpper(e.args[0].text), "_TO_LINT")
	if !ok {
		return nil, false
	}
	x := e.args[1]
	for _, bits := range []string{"BYTE", "WORD", "DWORD"} { // by its unsigned value
		if y, ok := x.callOf(bits + "_TO_" + from); ok {
			return y, true
		}
	}
	return x, true
}

func (t *translator) member(e *expr) string {
	o := e.args[0]
	switch o.op {
	case "global":
		if strings.EqualFold(o.text, t.tags) {
			return t.name(e, e.text)
		}
	case "member": // a tag tasks share, in the task's own copy
		if d := o.args[0]; d.op == "global" && t.scan(d.text) && strings.EqualFold(o.text, "tags") {
			return t.name(e, e.text)
		}
	case "local":
		if timer := t.timers[strings.ToLower(o.text)]; timer != "" {
			return t.names[timer] + "." + strings.ToUpper(e.text)
		}
	}
	m := e.text
	if m[0] != '%' {
		m = t.name(e, m)
	}
	return t.expr(o, unaryPrec+1, false) + "." + m
}

func (t *translator) scan(db string) bool {
	return strings.HasPrefix(strings.ToLower(db), strings.ToLower(t.prefix+"Scan_"))
}

func (t *translator) call(e *expr, wide bool) (string, int) {
	f := e.args[0]
	if v, _, ok := unwrap(e); ok {
		return t.bare(v, true)
	}
	if wide {
		if x, ok := narrower(e); ok {
			return t.bare(x, false)
		}
	}
	if f.op == "global" && len(e.args) == 3 && strings.EqualFold(e.names[0], "A:=") && strings.EqualFold(e.names[1], "B:=") {
		if op := guarded[strings.TrimPrefix(strings.ToLower(f.text), strings.ToLower(t.prefix))]; op != "" {
			in := strings.HasSuffix(strings.ToLower(f.text), "_lint")
			return t.expr(e.args[1], precedence[op], in) + " " + op + " " + t.expr(e.args[2], precedence[op]+1, in), precedence[op]
		}
	}
	if x, ok := e.callOf("LWORD_TO_LREAL"); ok && x.op == "const" {
		if s, ok := bitPattern(x.text); ok {
			if s[0] == '-' {
				return s, unaryPrec
			}
			return s, unaryPrec + 1
		}
	}
	if f.op == "ident" && conversion.MatchString(strings.ToUpper(f.text)) && len(e.args) == 2 && e.names[0] == "" {
		return strings.ToUpper(f.text) + "(" + t.expr(unparen(e.args[1]), 0, false) + ")", unaryPrec + 1
	}
	t.stop(e, "a pull does not translate a call of "+f.text+" yet")
	return "", 0
}

// bitPattern is the number a constant's bits are, LWORD_TO_LREAL(16#...):
// the writer spells a number so where TIA would round it.
func bitPattern(s string) (string, bool) {
	hex, ok := strings.CutPrefix(s, "16#")
	bits, err := strconv.ParseUint(strings.ReplaceAll(hex, "_", ""), 16, 64)
	v := math.Float64frombits(bits)
	if !ok || err != nil || math.IsNaN(v) || math.IsInf(v, 0) || bits == 1<<63 {
		return "", false
	}
	if a := math.Abs(v); a != 0 && (a < 1e-6 || a >= 1e15) {
		m, e, _ := strings.Cut(strconv.FormatFloat(v, 'E', -1, 64), "E")
		if !strings.Contains(m, ".") {
			m += ".0"
		}
		return m + "E" + e, true
	}
	n := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.Contains(n, ".") {
		n += ".0"
	}
	return n, true
}

func unparen(e *expr) *expr {
	c := *e
	c.paren = false
	return &c
}

// value writes a whole expression: a condition, or what is stored.
func (t *translator) value(toks []scl.Token) (string, error) {
	e, err := parseExpr(toks)
	if err != nil {
		return "", err
	}
	return t.written(func() string { return t.expr(unparen(e), 0, false) })
}

func (t *translator) written(f func() string) (s string, err error) {
	defer func() {
		if r := recover(); r != nil {
			u, ok := r.(unread)
			if !ok {
				panic(r)
			}
			s, err = "", &Stop{Line: u.line, Why: u.what}
		}
	}()
	return f(), nil
}

// labels writes a CASE arm's labels.
func (t *translator) labels(toks []scl.Token) (string, error) {
	var b strings.Builder
	for _, k := range code(toks) {
		switch {
		case k.Kind == scl.Const:
			b.WriteString(constant(k.Text))
		case k.Kind == scl.Local && plainName.MatchString(k.Text):
			b.WriteString(k.Text)
		case k.Kind == scl.Op && k.Text == ",":
			b.WriteString(", ")
		case k.Kind == scl.Op:
			b.WriteString(k.Text)
		default:
			return "", &Stop{Line: k.Line, Code: text(toks), Why: "a CASE label a pull does not translate"}
		}
	}
	return b.String(), nil
}

// stmts writes statements, a line each, indented by in. Comments go where
// they are, except those say refuses.
func (t *translator) stmts(ss []scl.Stmt, in string, say func(scl.Token) string) ([]string, error) {
	var out []string
	last := 0 // the CPU's line the last statement ended on
	for _, s := range ss {
		end := s.Tokens[len(s.Tokens)-1].Line
		if s.Kind == scl.CommentStmt {
			c := say(s.Tokens[0])
			switch {
			case c == "":
			case s.Line == last && len(out) > 0 && !strings.Contains(c, "\n"):
				out[len(out)-1] += " " + c
				last = 0 // one a line
			default:
				out = append(out, in+c)
			}
			continue
		}
		for _, k := range within(s) {
			if c := say(k); c != "" {
				out = append(out, in+c)
			}
		}
		lines, err := t.stmt(s, in, say)
		if err != nil {
			if e, ok := err.(*Stop); ok {
				if e.Line == 0 {
					e.Line = s.Line
				}
				if e.Code == "" {
					e.Code = text(s.Tokens)
				}
			}
			return nil, err
		}
		if len(lines) > 0 {
			last = end
		}
		out = append(out, lines...)
	}
	return out, nil
}

// within lists the comments inside s that stand in no list of statements.
func within(s scl.Stmt) []scl.Token {
	parts := [][]scl.Token{s.Tokens}
	if len(s.Arms) > 0 {
		parts = [][]scl.Token{s.Head}
		for _, p := range s.Pre {
			parts = append(parts, p.Tokens)
		}
		for _, a := range s.Arms {
			parts = append(parts, a.Head)
		}
	}
	var out []scl.Token
	for _, p := range parts {
		for i, k := range p {
			// The number beside its bits is in the ST as itself.
			beside := i > 3 && p[i-4].Text == "LWORD_TO_LREAL" && p[i-2].Kind == scl.Const
			if k.Kind == scl.Comment && !beside {
				out = append(out, k)
			}
		}
	}
	return out
}

func (t *translator) stmt(s scl.Stmt, in string, say func(scl.Token) string) ([]string, error) {
	switch s.Kind {
	case scl.Empty:
		return nil, nil
	case scl.Assign:
		target, value, _, err := assignment(s)
		if err != nil {
			return nil, err
		}
		if t.flag(target) {
			return nil, nil // the writer puts it back
		}
		line, err := t.written(func() string {
			return in + t.expr(target, 0, false) + " := " + t.expr(unparen(value), 0, false) + ";"
		})
		return []string{line}, err
	case scl.If:
		var out []string
		word := "IF "
		for _, a := range s.Arms {
			if a.Head == nil {
				if len(a.Body) == 0 {
					continue
				}
				out = append(out, in+"ELSE")
			} else {
				c, err := t.value(a.Head)
				if err != nil {
					return nil, err
				}
				out = append(out, in+word+c+" THEN")
			}
			word = "ELSIF "
			body, err := t.stmts(a.Body, in+t.unit, say)
			if err != nil {
				return nil, err
			}
			out = append(out, body...)
		}
		return append(out, in+"END_IF;"), nil
	case scl.Case:
		c, err := t.value(s.Head)
		if err != nil {
			return nil, err
		}
		out := []string{in + "CASE " + c + " OF"}
		for _, a := range s.Arms {
			at := in + t.unit
			if a.Head == nil {
				at = in // ELSE stands under its CASE
			}
			lines, err := t.arm(a, at, say)
			if err != nil {
				return nil, err
			}
			out = append(out, lines...)
		}
		return append(out, in+"END_CASE;"), nil
	}
	return nil, &Stop{Line: s.Line, Code: text(s.Tokens), Why: "a pull does not translate this kind of statement yet"}
}

// arm writes one arm of a CASE.
func (t *translator) arm(a scl.Arm, in string, say func(scl.Token) string) ([]string, error) {
	head := in + "ELSE"
	if a.Head != nil {
		l, err := t.labels(a.Head)
		if err != nil {
			return nil, err
		}
		head = in + l + ":"
	}
	body, err := t.stmts(a.Body, in+t.unit, say)
	return append([]string{head}, body...), err
}

// flag reports the mark a task sets beside a shared tag it wrote.
func (t *translator) flag(target *expr) bool {
	e := target
	for e.op == "member" || e.op == "index" {
		if o := e.args[0]; e.op == "member" && o.op == "global" {
			return t.scan(o.text) && strings.EqualFold(e.text, "assigned")
		}
		e = e.args[0]
	}
	return false
}
