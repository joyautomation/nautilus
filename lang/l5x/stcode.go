package l5x

import (
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// STSameCode says whether two ST bodies hold the same code: the same
// tokens (parentheses included), differing at most in comments and white
// space. Text that does not read (a lexical error, or anything between the
// tokens that is not white space or a comment) is never the same as
// anything: a read-back that cannot be read stays a failure.
func STSameCode(a, b string) bool {
	ta, ok := stCodeTokens(a)
	if !ok {
		return false
	}
	tb, ok := stCodeTokens(b)
	if !ok || len(ta) != len(tb) {
		return false
	}
	for i := range ta {
		if ta[i].Type != tb[i].Type || ta[i].Literal != tb[i].Literal {
			return false
		}
	}
	return true
}

func stCodeTokens(text string) ([]st.Token, bool) {
	toks, errs := st.LexErrors(text)
	if len(errs) > 0 {
		return nil, false
	}
	if n := len(toks); n > 0 && toks[n-1].Type == st.TokenEOF {
		toks = toks[:n-1]
	}
	at := 0
	for _, t := range toks {
		if !onlyBlanksAndComments(text[at:t.Off]) {
			return nil, false
		}
		at = t.End
	}
	if !onlyBlanksAndComments(text[at:]) {
		return nil, false
	}
	return toks, true
}

// onlyBlanksAndComments is whether gap holds nothing but white space and
// comments.
func onlyBlanksAndComments(gap string) bool {
	for i := 0; i < len(gap); {
		switch c := gap[i]; {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '/' && i+1 < len(gap) && gap[i+1] == '/':
			j := strings.IndexByte(gap[i:], '\n')
			if j < 0 {
				return true
			}
			i += j
		case st.BlockCommentOpens(gap, i):
			end, closed := st.BlockCommentEnd(gap, i)
			if !closed {
				return false
			}
			i = end
		default:
			return false
		}
	}
	return true
}
