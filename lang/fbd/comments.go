package fbd

import "github.com/joyautomation/nautilus/lang/st"

// stripComments returns src with every comment's body blanked to spaces —
// `(* ... *)` and `/* ... */` block comments (which nest, IEC 61131-3 3rd
// edition) and
// `//` line comments — while leaving line and column positions untouched:
// comment characters (delimiters included) become ' ', newlines stay
// newlines. The result has exactly the same length and line count as src.
//
// String literals ('...' and "...") are skipped whole, ending where
// lang/st's lexer ends them (st.StringEnd), and never mistaken for a
// comment delimiter — a "(*", "*)" or "//" quoted inside one does not open
// or close a comment. (A package-local copy of fbcatalog.StripComments,
// which lang/ld uses.)
//
// Every STRUCTURAL scan in this package — is this line FBD / END_FBD, a
// PROGRAM / FUNCTION_BLOCK header, a VAR* section opener / END_VAR — must
// test against stripComments' output, not the raw source. Otherwise a
// `(* ... *)` block comment whose text happens to start a line with one of
// those keywords (documentation showing example FBD, say) gets scanned as
// if it were real code.
func stripComments(src string) string {
	out := []byte(src)
	for i := 0; i < len(out); {
		switch {
		case out[i] == '\'' || out[i] == '"':
			// A string, '…' or "…", skipped whole as st reads it ($'
			// and $" never close it), so a (* or // inside is text.
			i, _ = st.StringEnd(src, i)
		case out[i] == '/' && i+1 < len(out) && out[i+1] == '/':
			for i < len(out) && out[i] != '\n' {
				out[i] = ' '
				i++
			}
		case st.BlockCommentOpens(src, i):
			// A block comment, (* … *) or /* … */, nested per IEC
			// (st.BlockCommentEnd); newlines stay so lines stay aligned.
			end, _ := st.BlockCommentEnd(src, i)
			for ; i < end; i++ {
				if out[i] != '\n' {
					out[i] = ' '
				}
			}
		default:
			i++
		}
	}
	return string(out)
}
