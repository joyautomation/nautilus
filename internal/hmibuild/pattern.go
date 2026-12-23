package hmibuild

import (
	"strconv"
	"strings"
)

// patternStart is the plain text that the path of a computed import() or
// require() begins with: all of it before the first part that is only known
// when it runs. call is the source from the import on, as the bundler prints
// it. The bundler puts the path together the same way: strings, templates and
// what is added to them, in brackets or not. ok is false for text it cannot
// read.
func patternStart(call string) (text string, ok bool) {
	open := strings.IndexByte(call, '(')
	if open < 0 {
		return "", true
	}
	r := &fixedText{s: call[open+1:]}
	text, _ = r.sum()
	return text, !r.bad
}

type fixedText struct {
	s   string // what is still to read
	bad bool
}

// sum reads parts with + between them. whole is false when it ends before a
// part that is not plain text.
func (r *fixedText) sum() (text string, whole bool) {
	for {
		part, whole := r.part()
		if whole {
			r.space()
			// Followed by anything else, it is part of something that is not
			// plain text: "a".concat(x), "a" * x.
			if r.s != "" && !strings.ContainsRune("+),}", rune(r.s[0])) {
				return text, false
			}
		}
		text += part
		if !whole {
			return text, false
		}
		if !strings.HasPrefix(r.s, "+") {
			return text, true
		}
		r.s = r.s[1:]
	}
}

func (r *fixedText) part() (text string, whole bool) {
	r.space()
	if r.s == "" {
		return "", false
	}
	c := r.s[0]
	switch c {
	case '(':
		r.s = r.s[1:]
		text, whole = r.sum()
		if whole && !r.closed(')') {
			return "", false // ("a", x) is x
		}
		return text, whole
	case '"', '\'', '`':
		r.s = r.s[1:]
		return r.quoted(c)
	}
	return "", false
}

func (r *fixedText) quoted(quote byte) (text string, whole bool) {
	var b strings.Builder
	for r.s != "" {
		switch {
		case r.s[0] == quote:
			r.s = r.s[1:]
			return b.String(), true
		case quote == '`' && strings.HasPrefix(r.s, "${"):
			r.s = r.s[2:]
			in, whole := r.sum()
			if whole && !r.closed('}') {
				return b.String(), false
			}
			b.WriteString(in)
			if !whole {
				return b.String(), false
			}
		case strings.HasPrefix(r.s, `\$`), strings.HasPrefix(r.s, "\\`"), strings.HasPrefix(r.s, `\'`), strings.HasPrefix(r.s, `\"`):
			b.WriteByte(r.s[1])
			r.s = r.s[2:]
		case r.s[0] == '\\':
			c, _, rest, err := strconv.UnquoteChar(r.s, 0)
			if err != nil {
				r.bad = true
				return b.String(), false
			}
			b.WriteRune(c)
			r.s = rest
		default:
			b.WriteByte(r.s[0])
			r.s = r.s[1:]
		}
	}
	return b.String(), false
}

func (r *fixedText) closed(by byte) bool {
	r.space()
	if r.s == "" || r.s[0] != by {
		return false
	}
	r.s = r.s[1:]
	return true
}

// space skips space and comments.
func (r *fixedText) space() {
	for {
		r.s = strings.TrimLeft(r.s, " \t\r\n")
		end := ""
		switch {
		case strings.HasPrefix(r.s, "/*"):
			end = "*/"
		case strings.HasPrefix(r.s, "//"):
			end = "\n"
		default:
			return
		}
		_, r.s, _ = strings.Cut(r.s[2:], end)
	}
}
