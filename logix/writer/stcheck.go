package writer

import (
	"strings"
	"unicode/utf8"
)

// The check on the finished text (logix-st-comments, ruling A).
//
// The writer builds a routine's lines from the source text where that says
// what the tree says (stsource.go). Whatever the path that builds the text
// believes, the lines that are about to go into the L5X are read here, once
// more, by a small lexer that shares no code with it and follows Logix's
// rules, not nautilus's: block comments do not nest, `//` runs to the end of
// the line, a character Logix's ST has no use for is a failure (nautilus's
// own lexer skips it), `&` is AND, and a REGION line adds tokens the tree
// does not have, so it fails on its tokens. The tokens it reads must be the tokens of the
// tree's own rendering of the same routine, apart from the parentheses
// (which the operator table in stsource.go decides on, and which change no
// token). Text that differs is never sent.

// stCheckTokens reads text as Logix does and returns its tokens (comments
// and white space set aside, case folded, parentheses left out). ok is false
// when text holds anything Logix's ST has no token for.
func stCheckTokens(text string) (toks []string, ok bool) {
	i, n := 0, len(text)
	// The L5X is XML 1.0: a byte it cannot hold, in a comment as anywhere,
	// makes the file unreadable.
	if !utf8.ValidString(text) {
		return nil, false
	}
	if unwritableLine(text) > 0 {
		return nil, false
	}
	isAlpha := func(c byte) bool { return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
	isDigit := func(c byte) bool { return c >= '0' && c <= '9' }
	for i < n {
		c := text[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '(' && i+1 < n && text[i+1] == '*':
			j := strings.Index(text[i+2:], "*)")
			if j < 0 {
				return nil, false
			}
			i += 2 + j + 2 // the first "*)" closes it: no nesting
		case c == '/' && i+1 < n && text[i+1] == '*':
			j := strings.Index(text[i+2:], "*/")
			if j < 0 {
				return nil, false
			}
			i += 2 + j + 2
		case c == '/' && i+1 < n && text[i+1] == '/':
			for i < n && text[i] != '\n' {
				i++
			}
		case c == '(' || c == ')':
			i++ // parentheses decide nothing here
		case c == '\'':
			j := i + 1
			for j < n && text[j] != '\'' && text[j] != '\n' {
				if text[j] == '$' {
					j++
				}
				j++
			}
			if j >= n || text[j] != '\'' {
				return nil, false
			}
			toks = append(toks, text[i:j+1])
			i = j + 1
		case isAlpha(c) || isDigit(c):
			j := i
			for j < n && (isAlpha(text[j]) || isDigit(text[j])) {
				j++
			}
			// 16#FF, T#5s, INT#7: a prefix, '#', then the value.
			if j < n && text[j] == '#' {
				j++
				for j < n && (isAlpha(text[j]) || isDigit(text[j]) || text[j] == '.' && j+1 < n && isDigit(text[j+1])) {
					j++
				}
			} else if isDigit(c) {
				// 1.5, 1e5, 1.5e-3 (but not 1..3, and not a member).
				if j+1 < n && text[j] == '.' && isDigit(text[j+1]) {
					j++
					for j < n && (isAlpha(text[j]) || isDigit(text[j])) {
						j++
					}
				}
				if j+1 < n && (text[j-1] == 'e' || text[j-1] == 'E') && (text[j] == '+' || text[j] == '-') && isDigit(text[j+1]) {
					j++
					for j < n && isDigit(text[j]) {
						j++
					}
				}
			}
			word := strings.ToLower(text[i:j])
			toks = append(toks, word)
			i = j
		default:
			if i+1 < n {
				switch two := text[i : i+2]; two {
				case ":=", "<=", ">=", "<>", "**", "..", "=>":
					toks = append(toks, two)
					i += 2
					continue
				}
			}
			switch c {
			case '+', '-', '*', '/', '=', '<', '>', '[', ']', ',', ';', ':', '.', '%':
				toks = append(toks, string(c))
			case '&':
				toks = append(toks, "and") // Logix's AND
			default:
				return nil, false
			}
			i++
		}
	}
	return toks, true
}

// stCheckSame says whether the finished lines hold the tokens of the tree's
// rendering. A text the check cannot read is never the same.
func stCheckSame(finished, tree []string) bool {
	a, ok := stCheckTokens(strings.Join(finished, "\n"))
	if !ok {
		return false
	}
	b, ok := stCheckTokens(strings.Join(tree, "\n"))
	if !ok || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// unwritableLine is the line of the first byte of text an XML 1.0 file
// cannot hold (a control character, or invalid UTF-8), 0 if there is none.
func unwritableLine(text string) int {
	line := 1
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		if r == utf8.RuneError && n <= 1 {
			return line
		}
		if !(r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD && r != 0xFFFE || r >= 0x10000) {
			return line
		}
		if r == '\n' {
			line++
		}
		i += n
	}
	return 0
}
