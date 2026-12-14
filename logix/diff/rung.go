package diff

import (
	"fmt"
	"strings"
)

// A rung's neutral text is a sequence of elements: an instruction,
// NAME(arg,arg,...), or a branch, [leg,leg,...], each leg a sequence.
// Order is behaviour (Logix evaluates left to right and leg by leg), so
// the tree keeps it and compares it position by position.
type rungNode struct {
	// instruction: name and args; branch: legs.
	name string
	args []string
	legs [][]rungNode
	br   bool
}

type rungParser struct {
	s   string
	pos int
}

// parseRung reads a rung's text; ok is false for text it does not understand.
func parseRung(text string) (seq []rungNode, ok bool) {
	p := &rungParser{s: text}
	seq, term, err := p.sequence()
	if err != nil || term != ';' {
		return nil, false
	}
	p.skip()
	if p.pos != len(p.s) {
		return nil, false
	}
	return seq, true
}

func (p *rungParser) skip() {
	for p.pos < len(p.s) && strings.IndexByte(" \t\r\n", p.s[p.pos]) >= 0 {
		p.pos++
	}
}

// sequence reads elements until a terminator at this level: ';', ',' or
// ']' (consumed, and returned), or the end of text (0).
func (p *rungParser) sequence() ([]rungNode, byte, error) {
	var seq []rungNode
	for {
		p.skip()
		if p.pos >= len(p.s) {
			return seq, 0, nil
		}
		c := p.s[p.pos]
		switch {
		case c == ';' || c == ',' || c == ']':
			p.pos++
			return seq, c, nil
		case c == '[':
			p.pos++
			var legs [][]rungNode
			for {
				leg, term, err := p.sequence()
				if err != nil {
					return nil, 0, err
				}
				legs = append(legs, leg)
				if term == ']' {
					break
				}
				if term != ',' {
					return nil, 0, fmt.Errorf("branch not closed")
				}
			}
			seq = append(seq, rungNode{br: true, legs: legs})
		case isAlpha(c):
			j := p.pos
			for j < len(p.s) && isAlnum(p.s[j]) {
				j++
			}
			name := p.s[p.pos:j]
			p.pos = j
			p.skip()
			if p.pos >= len(p.s) || p.s[p.pos] != '(' {
				return nil, 0, fmt.Errorf("%s: no operand list", name)
			}
			args, err := p.args()
			if err != nil {
				return nil, 0, err
			}
			seq = append(seq, rungNode{name: name, args: args})
		default:
			return nil, 0, fmt.Errorf("unexpected %q", c)
		}
	}
}

// args reads "(a,b,c)" with nesting and quotes, returning the raw args.
func (p *rungParser) args() ([]string, error) {
	p.pos++ // (
	depth, start := 0, p.pos
	var out []string
	inStr := false
	for p.pos < len(p.s) {
		c := p.s[p.pos]
		switch {
		case inStr:
			if c == '$' {
				p.pos++
			} else if c == '\'' {
				inStr = false
			}
		case c == '\'':
			inStr = true
		case c == '(' || c == '[':
			depth++
		case c == ']':
			depth--
		case c == ')':
			if depth == 0 {
				out = append(out, p.s[start:p.pos])
				p.pos++
				return out, nil
			}
			depth--
		case c == ',' && depth == 0:
			out = append(out, p.s[start:p.pos])
			start = p.pos + 1
		}
		p.pos++
	}
	return nil, fmt.Errorf("operand list not closed")
}

// compareRung compares two parsed rungs: the worst verdict, and what differs.
func compareRung(u, p []rungNode, path string, a *acc) {
	if len(u) != len(p) {
		a.add(Changed, "%s: %d elements in the upload, %d in the project", path, len(u), len(p))
		return
	}
	for i := range u {
		x, y := u[i], p[i]
		here := fmt.Sprintf("%s element %d", path, i+1)
		switch {
		case x.br != y.br:
			a.add(Changed, "%s: a branch on one side, an instruction on the other", here)
		case x.br:
			if len(x.legs) != len(y.legs) {
				a.add(Changed, "%s: branch of %d legs vs %d", here, len(x.legs), len(y.legs))
				continue
			}
			for l := range x.legs {
				compareRung(x.legs[l], y.legs[l], fmt.Sprintf("%s leg %d", here, l+1), a)
			}
		default:
			if fold(x.name) != fold(y.name) {
				a.add(Changed, "%s: %s vs %s", here, x.name, y.name)
				continue
			}
			if x.name != y.name {
				a.add(EquivalentText, "%s: instruction spelled %s vs %s", here, x.name, y.name)
			}
			if len(x.args) != len(y.args) {
				a.add(Changed, "%s %s: %d operands vs %d", here, x.name, len(x.args), len(y.args))
				continue
			}
			for k := range x.args {
				compareOperand(x.name, k+1, x.args[k], y.args[k], here, a)
			}
		}
	}
}

// compareOperand: names are case-insensitive and spacing is not behaviour;
// a lone numeric literal is compared by value and type; anything else
// that differs is CHANGED.
func compareOperand(instr string, n int, u, p, here string, a *acc) {
	if u == p {
		return
	}
	nu, np := normOperand(u), normOperand(p)
	if nu == np {
		a.add(EquivalentText, "%s %s operand %d: %q vs %q (case or spacing)", here, instr, n, clip(u), clip(p))
		return
	}
	if sameExpr(u, p) {
		a.add(EquivalentText, "%s %s operand %d: %q vs %q (the same expression: spacing, case or redundant parentheses)", here, instr, n, clip(u), clip(p))
		return
	}
	if lu, ok := parseLiteral(strings.TrimSpace(u)); ok {
		if lp, ok := parseLiteral(strings.TrimSpace(p)); ok && lu.equal(lp) {
			a.add(EquivalentText, "%s %s operand %d: %q vs %q (same value and type)", here, instr, n, u, p)
			return
		}
	}
	a.add(Changed, "%s %s operand %d: %q vs %q", here, instr, n, clip(u), clip(p))
}

// normOperand folds case outside quotes and collapses whitespace, dropping
// it only next to punctuation: "NOT a" and "NOTa" (a tag) are different
// operands, "a + b" and "a+b" are not.
func normOperand(s string) string {
	var b strings.Builder
	inStr, space := false, false
	word := func(c byte) bool { return isAlnum(c) }
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			b.WriteByte(c)
			if c == '$' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else if c == '\'' {
				inStr = false
			}
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			space = true
			continue
		}
		if space {
			out := b.String()
			if len(out) > 0 && word(out[len(out)-1]) && word(c) {
				b.WriteByte(' ')
			}
			space = false
		}
		if c == '\'' {
			inStr = true
		}
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		b.WriteByte(c)
	}
	return b.String()
}

// passThrough are the outputs that hand the rung condition on unchanged,
// so outputs in series at the end of a rung and the same outputs in a
// parallel branch there do the same, in the same order.
var passThrough = map[string]bool{"ote": true, "otl": true, "otu": true, "tnd": true}

func isPass(n rungNode) bool { return !n.br && passThrough[fold(n.name)] }

// tail peels a rung's end: the elements before it, and its pass-through
// outputs in order, flattened out of any branch that holds only those.
func tail(seq []rungNode) (head, outs []rungNode) {
	i := len(seq)
	var rev [][]rungNode
	for i > 0 {
		n := seq[i-1]
		if isPass(n) {
			rev = append(rev, []rungNode{n})
		} else if n.br && allPassLegs(n) {
			var legs []rungNode
			for _, l := range n.legs {
				legs = append(legs, l[0])
			}
			rev = append(rev, legs)
		} else {
			break
		}
		i--
	}
	for k := len(rev) - 1; k >= 0; k-- {
		outs = append(outs, rev[k]...)
	}
	return seq[:i], outs
}

func allPassLegs(n rungNode) bool {
	for _, l := range n.legs {
		if len(l) != 1 || !isPass(l[0]) {
			return false
		}
	}
	return len(n.legs) > 0
}

// compareTop compares a whole rung. Only at its end, a series of
// pass-through outputs and a branch of them in the same order are
// EQUIVALENT-TEXT; everything else is order- and shape-strict.
func compareTop(u, p []rungNode, path string, a *acc) {
	hu, ou := tail(u)
	hp, op := tail(p)
	if len(ou) > 0 && len(op) > 0 && len(hu) == len(hp) {
		probe := &acc{}
		compareRung(hu, hp, path, probe)
		compareRung(ou, op, path+" outputs", probe)
		if probe.v < Changed {
			// Equal as flattened. If the shape itself differs, say so.
			shape := &acc{}
			compareRung(u, p, path, shape)
			if shape.v >= Changed {
				probe.add(EquivalentText, "%s: outputs at the rung's end are in series on one side and a branch on the other; same order, same behaviour", path)
			}
			a.v = worse(a.v, probe.v)
			a.details = append(a.details, probe.details...)
			return
		}
	}
	compareRung(u, p, path, a)
}
