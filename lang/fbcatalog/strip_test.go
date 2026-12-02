package fbcatalog

import (
	"strings"
	"testing"
)

// Both block-comment forms are blanked, newlines kept: /* … */ to its
// first */, (* … *) nested. A /* quoted in a string is text.
func TestStripCommentsSlashStar(t *testing.T) {
	sp := strings.Repeat
	src := "a /* b /* c\n */ d e 'f /* g' h (* i */ (* j *) *) k"
	want := "a " + sp(" ", len("/* b /* c")) + "\n" + sp(" ", len(" */")) +
		" d e 'f /* g' h " + sp(" ", len("(* i */ (* j *) *)")) + " k"
	if got := StripComments(src); got != want {
		t.Fatalf("StripComments =\n%q\nwant\n%q", got, want)
	}
}
