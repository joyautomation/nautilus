package l5x

import "testing"

// A STRING's ASCII DATA decodes its $ escapes as IEC 61131-3 and nautilus's
// own ST literals do (st.UnquoteString): $L is a line feed, $P a form feed,
// $hh the character hh. #1568: $L read as a form feed, $P as a vertical tab,
// and $hh as a raw byte (invalid UTF-8 above $7F).
func TestDecodeASCIIEscapesAsST(t *testing.T) {
	for in, want := range map[string]string{
		"'a$Lb'":    "a\nb",
		"'a$lb'":    "a\nb",
		"'a$Pb'":    "a\fb",
		"'a$Nb$Rc'": "a\nb\rc",
		"'caf$E9'":  "café",
		"'$41$$$''": "A$'",
		"'$T'":      "\t",
	} {
		if got := decodeASCII(in); got != want {
			t.Errorf("decodeASCII(%q) = %q, want %q", in, got, want)
		}
	}
}
