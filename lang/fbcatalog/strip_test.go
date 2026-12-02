package fbcatalog

import (
	"strings"
	"testing"
)

// Both IEC block-comment forms are blanked, each nesting with its own
// pair, newlines kept; a /* quoted in a string is text.
func TestStripCommentsSlashStar(t *testing.T) {
	sp := strings.Repeat
	src := "a /* b /* c */ d\n */ e 'f /* g' h (* i */ j *) k"
	want := "a " + sp(" ", len("/* b /* c */ d")) + "\n" + sp(" ", len(" */")) +
		" e 'f /* g' h " + sp(" ", len("(* i */ j *)")) + " k"
	if got := StripComments(src); got != want {
		t.Fatalf("StripComments =\n%q\nwant\n%q", got, want)
	}
}
