package importer

import (
	"math"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// A Logix compare with a REAL on one side converts the other side to REAL,
// a 32-bit float; nautilus compares in float64 and refuses to mix a DINT
// into a REAL (IEC's table), so the import writes the conversion
// (DINT_TO_REAL rounds to 32 bits) and the writer folds it back. Only an
// operand a REAL cannot hold exactly needs it: a DINT, UDINT, LINT or
// ULINT tag, or an integer literal past 2^24.

// cmpOperand is one side of a compare: its type ("" unknown) and, for a
// literal, its text.
type cmpOperand struct {
	typ string
	lit string
}

func wideInt(t string) bool {
	switch strings.ToUpper(t) {
	case "DINT", "UDINT", "LINT", "ULINT":
		return true
	}
	return false
}

// f32Exact reports a REAL literal that a 32-bit float holds exactly. One
// it does not hold stays a float64 on the nautilus side (REAL literals are
// not rounded yet), so a conversion beside it would make the compare
// disagree with Logix's, which rounds both: leave that compare as it was.
func f32Exact(lit string) bool {
	v, err := strconv.ParseFloat(strings.TrimSpace(lit), 64)
	return err == nil && float64(float32(v)) == v
}

// beyondReal reports an integer literal a REAL does not hold exactly.
func beyondReal(lit string) bool {
	v, ok := litValue(lit)
	return ok && math.Abs(v) > 1<<24
}

// realConv names the conversion for an operand: DINT_TO_REAL(x), or for a
// literal past DINT's range LINT_TO_REAL.
func realConv(o cmpOperand) string {
	if o.lit != "" {
		if v, ok := litValue(o.lit); ok && math.Abs(v) > math.MaxInt32 {
			return "LINT_TO_REAL"
		}
		return "DINT_TO_REAL"
	}
	return strings.ToUpper(o.typ) + "_TO_REAL"
}

// wrapReal is the conversion of one operand as the program spells it. A
// literal is converted as the integer it is, not as the REAL its
// neighbour's type made of it: a negative one is a typed literal
// (DINT#-16777217), which the LD source accepts where a bare -N is not an
// operand.
func wrapReal(o cmpOperand, rendered string) string {
	if o.lit != "" {
		rendered = strings.TrimPrefix(strings.TrimSpace(o.lit), "+")
		if strings.HasPrefix(rendered, "-") {
			rendered = strings.TrimSuffix(strings.TrimSuffix(realConv(o), "_TO_REAL"), "") + "#" + rendered
		}
	}
	return realConv(o) + "(" + rendered + ")"
}

// needsRealConv reports whether self takes the conversion beside other.
func needsRealConv(self, other cmpOperand) bool {
	if !strings.EqualFold(other.typ, "REAL") || other.lit != "" && !f32Exact(other.lit) {
		return false
	}
	if self.lit != "" {
		return self.typ != "REAL" && !strings.ContainsAny(self.lit, ".eE") && beyondReal(self.lit)
	}
	return wideInt(self.typ)
}

// cmpOperandOf reads a compare operand of a ladder rung.
func (rt *routine) cmpOperandOf(a string) cmpOperand {
	a = strings.TrimSpace(a)
	if numLit.MatchString(a) {
		if intLiteral(a) {
			return cmpOperand{typ: "DINT", lit: a}
		}
		return cmpOperand{typ: "REAL", lit: a}
	}
	return cmpOperand{typ: rt.operandType(a)}
}

// compareOperand renders operand a of a compare (rendered), converted to
// REAL when the other side is a REAL it would meet.
func (rt *routine) compareOperand(a, rendered, other string) string {
	self, o := rt.cmpOperandOf(a), rt.cmpOperandOf(other)
	if needsRealConv(self, o) {
		return wrapReal(self, rendered)
	}
	return rendered
}

// compareOperands renders the operands of a compare of several (LIMIT):
// each converts when any other is a REAL; one inexact REAL literal among
// them leaves all as they were.
func (rt *routine) compareOperands(raw, rendered []string) []string {
	ops := make([]cmpOperand, len(raw))
	real := false
	for i, a := range raw {
		ops[i] = rt.cmpOperandOf(a)
		if strings.EqualFold(ops[i].typ, "REAL") {
			if ops[i].lit != "" && !f32Exact(ops[i].lit) {
				return rendered
			}
			real = true
		}
	}
	out := make([]string, len(rendered))
	for i := range rendered {
		out[i] = rendered[i]
		if real && needsRealConv(ops[i], cmpOperand{typ: "REAL"}) {
			out[i] = wrapReal(ops[i], rendered[i])
		}
	}
	return out
}

// inexactRealLiteral reports a REAL literal among a compare's operands
// that a 32-bit float does not hold.
func (rt *routine) inexactRealLiteral(ops []string) bool {
	for _, o := range ops {
		c := rt.cmpOperandOf(o)
		if c.typ == "REAL" && c.lit != "" && !f32Exact(c.lit) {
			return true
		}
	}
	return false
}

// cmpPass is the same for a Logix ST routine: in `a = b`, `a < b` and the
// rest, a bare operand a REAL cannot hold exactly is wrapped in its
// conversion when the other side is a REAL. Edits are by source span, so
// the rest of the text stays as written.
func (rw *stRewrite) cmpPass(text string) string {
	toks, offs := tokens(text)
	if toks == nil {
		return text
	}
	var edits []textEdit
	for i, t := range toks {
		switch t.Type {
		case st.TokenEqual, st.TokenNotEqual, st.TokenLess, st.TokenLessEq, st.TokenGreater, st.TokenGreaterEq:
		default:
			continue
		}
		ls, le := operandRun(toks, i-1, -1)
		rs, re := operandRun(toks, i+1, +1)
		if ls < 0 || rs < 0 || !cmpBefore(toks, ls-1) || !cmpAfter(toks, re+1) {
			continue
		}
		lEnd := offs[ls] + len(strings.TrimRight(text[offs[ls]:offs[le+1]], " \t\r\n"))
		rEnd := offs[rs] + len(strings.TrimRight(text[offs[rs]:offs[re+1]], " \t\r\n"))
		lt, rt := text[offs[ls]:lEnd], text[offs[rs]:rEnd]
		lo, ok1 := rw.cmpOperandOf(lt)
		ro, ok2 := rw.cmpOperandOf(rt)
		if !ok1 || !ok2 {
			continue
		}
		if needsRealConv(lo, ro) {
			edits = append(edits, textEdit{offs[ls], lEnd, wrapReal(lo, lt)})
		}
		if needsRealConv(ro, lo) {
			edits = append(edits, textEdit{offs[rs], rEnd, wrapReal(ro, rt)})
		}
	}
	return splice(text, edits)
}

// cmpOperandOf types an operand of ST text: a reference by its tag, a
// number by its spelling; ok is false for anything else.
func (rw *stRewrite) cmpOperandOf(src string) (cmpOperand, bool) {
	e, err := st.ParseExpr(src)
	if err != nil {
		return cmpOperand{}, false
	}
	if n, isNum := e.(*st.NumberLit); isNum {
		if n.Base != 10 {
			return cmpOperand{}, false
		}
		if strings.ContainsAny(n.Value, ".eE") {
			return cmpOperand{typ: "REAL", lit: n.Value}, true
		}
		return cmpOperand{typ: "DINT", lit: n.Value}, true
	}
	t := rw.exprType(e)
	if t == "" {
		return cmpOperand{}, false
	}
	return cmpOperand{typ: t}, true
}

// operandRun finds the bare operand (a reference with members and
// indexes, or a number) that ends at toks[from] going left (dir -1) or
// starts there going right (dir +1): its first and last token, or -1.
func operandRun(toks []st.Token, from, dir int) (first, last int) {
	i := from
	for i >= 0 && i < len(toks) {
		switch toks[i].Type {
		case st.TokenIdent, st.TokenDot, st.TokenNumber:
			i += dir
			continue
		case st.TokenRBracket, st.TokenLBracket:
			open, closeT := st.TokenLBracket, st.TokenRBracket
			if dir < 0 {
				open, closeT = closeT, open
			}
			if toks[i].Type != open {
				return -1, -1
			}
			depth := 0
			for ; i >= 0 && i < len(toks); i += dir {
				switch toks[i].Type {
				case open:
					depth++
				case closeT:
					depth--
				case st.TokenEOF, st.TokenSemicolon:
					return -1, -1
				}
				if depth == 0 {
					break
				}
			}
			i += dir
			continue
		}
		break
	}
	lo, hi := i+1, from
	if dir > 0 {
		lo, hi = from, i-1
	}
	if lo > hi || lo < 0 || hi >= len(toks) {
		return -1, -1
	}
	if k := toks[lo].Type; k != st.TokenIdent && k != st.TokenNumber {
		return -1, -1
	}
	if k := toks[hi].Type; k != st.TokenIdent && k != st.TokenNumber && k != st.TokenRBracket {
		return -1, -1
	}
	return lo, hi
}

// cmpBefore: the token ahead of a left operand is one that starts an
// operand of a condition (not an operator that binds tighter).
func cmpBefore(toks []st.Token, i int) bool {
	if i < 0 {
		return true
	}
	switch toks[i].Type {
	case st.TokenIf, st.TokenElsif, st.TokenWhile, st.TokenUntil, st.TokenAnd, st.TokenOr, st.TokenXor, st.TokenNot, st.TokenLParen, st.TokenAssign, st.TokenComma:
		return true
	}
	return false
}

// cmpAfter: the token after a right operand ends the comparison.
func cmpAfter(toks []st.Token, i int) bool {
	if i >= len(toks) {
		return true
	}
	switch toks[i].Type {
	case st.TokenThen, st.TokenDo, st.TokenAnd, st.TokenOr, st.TokenXor, st.TokenRParen, st.TokenSemicolon, st.TokenComma, st.TokenEOF, st.TokenEndRepeat:
		return true
	}
	return false
}
