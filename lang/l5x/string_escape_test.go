package l5x

import "testing"

// A STRING's ASCII DATA decodes its $ escapes as IEC 61131-3 does: $L is a
// line feed and $P a form feed (#1568: they read as a form feed and a
// vertical tab). $hh is the byte hh, as a live read of the tag gives it: a
// Logix STRING is SINTs (eip/logix decode.go keeps the raw bytes), so $80
// is one byte, not U+0080's two.
func TestDecodeASCIIEscapesAsST(t *testing.T) {
	for in, want := range map[string]string{
		"'a$Lb'":    "a\nb",
		"'a$lb'":    "a\nb",
		"'a$Pb'":    "a\fb",
		"'a$Nb$Rc'": "a\nb\rc",
		"'$80$FF'":  "\x80\xff",
		"'a$00b'":   "a\x00b",
		"'caf$E9'":  "caf\xe9",
		"'$41$$$''": "A$'",
		"'$T'":      "\t",
	} {
		if got := decodeASCII(in); got != want {
			t.Errorf("decodeASCII(%q) = %q, want %q", in, got, want)
		}
	}
}
