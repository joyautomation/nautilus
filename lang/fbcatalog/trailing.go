package fbcatalog

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// CommentSrc is a source prepared for reading the comments that trail its
// declarations: its text, the same text with every comment blanked
// (StripComments), and the offset each line starts at — computed once per
// source, not per declaration. The logix writer (a tag's description) and
// the language server (hover) read comments through it, so they agree.
type CommentSrc struct {
	src, code string
	starts    []int
}

// NewCommentSrc prepares src for TrailingComment and DeclComment.
func NewCommentSrc(src string) *CommentSrc {
	c := &CommentSrc{src: src, code: StripComments(src), starts: []int{0}}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			c.starts = append(c.starts, i+1)
		}
	}
	return c
}

// Code is the source with every comment blanked, line for line.
func (c *CommentSrc) Code() string { return c.code }

// TrailingComment is the comment that follows code on a source line (1-based)
// — `Mode : DINT; (* the skid's mode *)` — or "" when the line has none.
// A block comment, (* … *) or /* … */, may run onto the lines after it (a
// multi-line description); each of its lines is trimmed, and the lines are
// joined with "\n". A (* @… *) pragma is not prose and gives "". A comment
// on a line of its own documents nothing here: it is not trailing.
func (c *CommentSrc) TrailingComment(line int) string { return c.trailing(line, false) }

// DeclComment is TrailingComment for a variable declaration: the comment
// counts only when it comes after the declaration's `;`, so one in the
// middle of it (`A : (* mid *) BOOL;`, `:= TRUE (* note *);`) is none.
func (c *CommentSrc) DeclComment(line int) string { return c.trailing(line, true) }

func (c *CommentSrc) trailing(line int, afterSemi bool) string {
	if c == nil || line < 1 || line > len(c.starts) {
		return ""
	}
	src, code := c.src, c.code
	start, end := c.starts[line-1], len(src)
	if line < len(c.starts) {
		end = c.starts[line] - 1
	}
	open := -1
	for i := start; i < end; i++ {
		if src[i] != code[i] {
			open = i
			break
		}
	}
	if open < 0 {
		return ""
	}
	before := strings.TrimSpace(code[start:open])
	if before == "" || afterSemi && !strings.HasSuffix(before, ";") {
		return ""
	}
	var text string
	if strings.HasPrefix(src[open:], "//") {
		text = src[open+2 : end]
	} else {
		blockEnd, ok := st.BlockCommentEnd(src, open)
		if !ok {
			return ""
		}
		text = src[open+2 : blockEnd-2]
	}
	text = strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n"))
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	text = strings.Join(lines, "\n")
	if strings.HasPrefix(text, "@") {
		return ""
	}
	return text
}

// Src is the source text.
func (c *CommentSrc) Src() string { return c.src }

// Lines is the number of lines in the source.
func (c *CommentSrc) Lines() int { return len(c.starts) }
