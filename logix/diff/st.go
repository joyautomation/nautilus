package diff

import (
	"strings"
)

// tokKind says what a structured-text token is, for comparing it.
type tokKind int

const (
	tIdent   tokKind = iota // a name or keyword: case-insensitive
	tNumber                 // a numeric literal: compared by value and type
	tString                 // 'text': exact
	tPunct                  // an operator or delimiter: exact
	tComment                // a comment: text, not behaviour
)

type token struct {
	kind tokKind
	text string
}

// lexST splits structured text into tokens. It is not a parser: it only
// has to tell names, numbers, strings, operators and comments apart.
func lexST(src string) []token {
	var out []token
	i := 0
	n := len(src)
	for i < n {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '(' && i+1 < n && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*)")
			end := n
			if j >= 0 {
				end = i + 2 + j + 2
			}
			out = append(out, token{tComment, src[i:end]})
			i = end
		case c == '/' && i+1 < n && src[i+1] == '*':
			j := strings.Index(src[i+2:], "*/")
			end := n
			if j >= 0 {
				end = i + 2 + j + 2
			}
			out = append(out, token{tComment, src[i:end]})
			i = end
		case c == '/' && i+1 < n && src[i+1] == '/':
			j := strings.IndexByte(src[i:], '\n')
			end := n
			if j >= 0 {
				end = i + j
			}
			out = append(out, token{tComment, strings.TrimRight(src[i:end], "\r")})
			i = end
		case c == '\'':
			j := i + 1
			for j < n && src[j] != '\'' {
				if src[j] == '$' && j+1 < n {
					j++
				}
				j++
			}
			if j < n {
				j++
			}
			out = append(out, token{tString, src[i:j]})
			i = j
		case isDigit(c):
			j := i
			for j < n && (isAlnum(src[j]) || src[j] == '#') {
				j++
			}
			// A real: digits '.' digits (not a bit select `a.1`, which
			// has a name before the point and never reaches here with
			// the point inside the number) and an exponent sign.
			if j < n && src[j] == '.' && j+1 < n && isDigit(src[j+1]) {
				j++
				for j < n && isAlnum(src[j]) {
					j++
				}
			}
			if j < n && (src[j] == '+' || src[j] == '-') && (src[j-1] == 'e' || src[j-1] == 'E') &&
				strings.ContainsAny(src[i:j-1], ".") && j+1 < n && isDigit(src[j+1]) {
				j++
				for j < n && isDigit(src[j]) {
					j++
				}
			}
			word := src[i:j]
			if _, ok := parseLiteral(word); ok {
				out = append(out, token{tNumber, word})
			} else {
				out = append(out, token{tIdent, word})
			}
			i = j
		case isAlpha(c):
			j := i
			for j < n && (isAlnum(src[j]) || src[j] == '#') {
				j++
			}
			out = append(out, token{tIdent, src[i:j]})
			i = j
		default:
			two := ""
			if i+1 < n {
				two = src[i : i+2]
			}
			switch two {
			case ":=", "<=", ">=", "<>", "**", "..", "=>":
				out = append(out, token{tPunct, two})
				i += 2
			default:
				out = append(out, token{tPunct, string(c)})
				i++
			}
		}
	}
	return out
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isAlpha(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c >= 0x80
}
func isAlnum(c byte) bool { return isAlpha(c) || isDigit(c) }

// compareST judges two ST bodies. Statements are significant (CHANGED when
// the token streams differ); identifier case, number spelling, comments
// and whitespace are EQUIVALENT-TEXT, never dropped.
func compareST(up, pr string, a *acc) {
	if up == pr {
		return
	}
	ut, pt := lexST(up), lexST(pr)
	var uc, pc []string
	var us, ps []token
	for _, t := range ut {
		if t.kind == tComment {
			uc = append(uc, t.text)
		} else {
			us = append(us, t)
		}
	}
	for _, t := range pt {
		if t.kind == tComment {
			pc = append(pc, t.text)
		} else {
			ps = append(ps, t)
		}
	}
	if len(us) != len(ps) {
		a.add(Changed, "ST has %d tokens in the upload, %d in the project%s", len(us), len(ps), firstDiff(us, ps))
		return
	}
	spelled := false
	for i := range us {
		x, y := us[i], ps[i]
		if x.kind != y.kind {
			a.add(Changed, "ST token %d: %q vs %q%s", i+1, x.text, y.text, context(us, i))
			return
		}
		switch x.kind {
		case tNumber:
			lx, _ := parseLiteral(x.text)
			ly, _ := parseLiteral(y.text)
			if !lx.equal(ly) {
				a.add(Changed, "ST number %q vs %q (value or type differs)%s", x.text, y.text, context(us, i))
				return
			}
			if x.text != y.text {
				spelled = true
			}
		case tIdent:
			if fold(x.text) != fold(y.text) {
				a.add(Changed, "ST token %d: %q vs %q%s", i+1, x.text, y.text, context(us, i))
				return
			}
			if x.text != y.text {
				spelled = true
			}
		default:
			if x.text != y.text {
				a.add(Changed, "ST token %d: %q vs %q%s", i+1, x.text, y.text, context(us, i))
				return
			}
		}
	}
	if spelled {
		a.add(EquivalentText, "ST spells a name or number differently (case or radix); same behaviour")
	}
	if strings.Join(uc, "\x00") != strings.Join(pc, "\x00") {
		a.add(EquivalentText, "ST comments differ (%d in the upload, %d in the project)", len(uc), len(pc))
	}
	if !spelled && strings.Join(uc, "\x00") == strings.Join(pc, "\x00") {
		a.add(EquivalentText, "ST differs only in whitespace or layout")
	}
}

func context(ts []token, i int) string {
	lo, hi := i-3, i+4
	if lo < 0 {
		lo = 0
	}
	if hi > len(ts) {
		hi = len(ts)
	}
	var b []string
	for _, t := range ts[lo:hi] {
		b = append(b, t.text)
	}
	return " (near: " + strings.Join(b, " ") + ")"
}

func firstDiff(a, b []token) string {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	for i := 0; i < n; i++ {
		if fold(a[i].text) != fold(b[i].text) {
			return context(a, i)
		}
	}
	return ""
}
