package importer

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// Logix converts a DINT to REAL where it meets one; nautilus wants it
// said. The writer (writer/convert.go intToReal) drops DINT_TO_REAL in two
// places, and only there is it put back, so a write-back is the
// controller's own text: the whole right-hand side of a REAL assignment or
// REAL AOI input, and beside a bare REAL tag or literal. Anywhere else the
// writer would spell it (x * 1.0), so the text is left for `naut check`.

// dintRef says whether src is a bare reference to a DINT. resolve maps a
// name in the text to the Logix tag name, or is nil.
func (rw *stRewrite) dintRef(src string, resolve func(string) string) bool {
	e, err := st.ParseExpr(src)
	if err != nil {
		return false
	}
	switch e.(type) {
	case *st.IdentExpr, *st.MemberExpr, *st.IndexExpr:
	default:
		return false
	}
	if resolve != nil {
		for x := e; ; {
			switch v := x.(type) {
			case *st.MemberExpr:
				x = v.Object
				continue
			case *st.IndexExpr:
				x = v.Array
				continue
			case *st.IdentExpr:
				v.Name = resolve(v.Name)
			}
			break
		}
	}
	return rw.exprType(e) == "DINT"
}

// intRealPass wraps the DINT operand of + - * / whose other operand is a
// bare REAL reference or literal. It runs after the other passes, on spans,
// so the rest of the text stays as written.
func (rw *stRewrite) intRealPass(text string) string {
	toks, offs := tokens(text)
	var edits []textEdit
	for i, t := range toks {
		mul := t.Type == st.TokenStar || t.Type == st.TokenSlash
		if !mul && t.Type != st.TokenPlus && t.Type != st.TokenMinus {
			continue
		}
		ls, le := operandRun(toks, i-1, -1)
		rs, re := operandRun(toks, i+1, +1)
		// Each side must be the whole of the operator's operand: nothing
		// around it may bind it first.
		if ls < 0 || rs < 0 || !wholeLeft(toks, ls-1, mul) || !wholeRight(toks, re+1, mul) {
			continue
		}
		span := func(a, b int) (int, int) {
			return offs[a], offs[b] + len(toks[b].Literal)
		}
		lf, lt := span(ls, le)
		rf, rt := span(rs, re)
		for _, side := range [][4]int{{lf, lt, rf, rt}, {rf, rt, lf, lt}} {
			src := text[side[0]:side[1]]
			other, err := st.ParseExpr(text[side[2]:side[3]])
			if err == nil && rw.exprType(other) == "REAL" && rw.dintRef(src, nil) {
				edits = append(edits, textEdit{side[0], side[1], "DINT_TO_REAL(" + src + ")"})
			}
		}
	}
	return splice(text, edits)
}

// wholeLeft: the token ahead of a left operand does not bind it before the
// operator after it does.
func wholeLeft(toks []st.Token, i int, mul bool) bool {
	if i < 0 {
		return true
	}
	switch toks[i].Type {
	case st.TokenStar, st.TokenSlash, st.TokenMod:
		return false
	case st.TokenPlus, st.TokenMinus:
		// After * or /, a binary + or - is looser, a sign tighter.
		return mul && i > 0 && endsOperand(toks[i-1])
	}
	return true
}

// wholeRight is the same for the token after a right operand.
func wholeRight(toks []st.Token, i int, mul bool) bool {
	if i >= len(toks) || mul {
		return true
	}
	switch toks[i].Type {
	case st.TokenStar, st.TokenSlash, st.TokenMod:
		return false
	}
	return true
}

func endsOperand(t st.Token) bool {
	switch t.Type {
	case st.TokenIdent, st.TokenNumber, st.TokenRParen, st.TokenRBracket:
		return true
	}
	return strings.EqualFold(t.Literal, "TRUE") || strings.EqualFold(t.Literal, "FALSE")
}
