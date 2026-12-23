package st

import "strings"

// The mark is reserved to the transpilers (#2112): written by hand it would
// leave a variable out of the live values an operator watches. So a source
// file, in any language, must not hold it. These two work on the file as
// written, before any transpiler has added its own.

// GeneratedMarks is where src holds GeneratedMark as a comment of its own:
// not inside a string, a line comment or another comment.
func GeneratedMarks(src string) []Pos {
	l := &Lexer{input: src, line: 1, col: 1}
	l.lex()
	var at []Pos
	for _, off := range l.marks {
		before := src[:off]
		at = append(at, Pos{
			Line: 1 + strings.Count(before, "\n"),
			Col:  off - strings.LastIndex(before, "\n"),
		})
	}
	return at
}

// DropGeneratedMarks turns every such mark in src into a plain comment of
// the same length, so positions hold.
func DropGeneratedMarks(src string) string {
	l := &Lexer{input: src, line: 1, col: 1}
	l.lex()
	if len(l.marks) == 0 {
		return src
	}
	out := []byte(src)
	for _, off := range l.marks {
		out[off+strings.Index(GeneratedMark, "@")] = ' '
	}
	return string(out)
}
