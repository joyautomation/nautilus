package importer

import "testing"

// Only the flag itself is respelled: not text in a comment or a string, a
// member, or the tail of a longer path.
func TestFirstScanPass(t *testing.T) {
	for src, want := range map[string]string{
		"x := s : fs OR NOT (S:FS);": "x := FIRST_SCAN() OR NOT (FIRST_SCAN());",
		"(* S:FS *) x := 'S:FS';":    "(* S:FS *) x := 'S:FS';",
		"x := a.S:FS;":               "x := a.S:FS;",
		"x := a:S:FS;":               "x := a:S:FS;",
		"x := S:FSX;":                "x := S:FSX;",
	} {
		if got := firstScanPass(src); got != want {
			t.Errorf("%s became %s, want %s", src, got, want)
		}
	}
}
