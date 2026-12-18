package main

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/stmap"
)

// Twenty "not measured on a controller" notes are one line with a count and
// the places; --verbose gives every one; a note of another kind and a rung's
// note are untouched.
func TestImportNotesFoldByKind(t *testing.T) {
	var notes []importer.Note
	for i := 0; i < 20; i++ {
		owner := "Main/Calc"
		if i%2 == 1 {
			owner = "AOI:Fmt"
		}
		notes = append(notes, importer.Note{Owner: owner, Rung: -1, Reason: "st-string", Text: "a call is written. On x; " + stmap.NotMeasured})
	}
	notes = append(notes, importer.Note{Owner: "Main/Calc", Rung: -1, Reason: "layout-merged", Text: "merged"})
	notes = append(notes, importer.Note{Owner: "Main/Calc", Rung: 3, Reason: "st-string", Text: "rung " + stmap.NotMeasured})

	got := projectNoteLines(notes, false)
	if len(got) != 2 {
		t.Fatalf("%d lines, want 2:\n%s", len(got), strings.Join(got, "\n"))
	}
	for _, want := range []string{"20 notes (st-string)", "Main/Calc, AOI:Fmt", "--verbose"} {
		if !strings.Contains(got[1], want) {
			t.Errorf("folded line lacks %q: %s", want, got[1])
		}
	}
	if !strings.Contains(got[0], "layout-merged") {
		t.Errorf("the other kind is not as it was: %s", got[0])
	}
	if all := projectNoteLines(notes, true); len(all) != 21 {
		t.Errorf("--verbose gives %d lines, want 21", len(all))
	}
}

// The import says which deploy keys it left out, and how to set each, and
// never offers to fill in writes, downloads or serial.
func TestDeployKeysLine(t *testing.T) {
	bare := deployKeysLine(importer.Options{})
	for _, want := range []string{"comm-path", "--comm-path", "host", "--host", "agent", "NAUTILUS_LOGIXD_URL", "yours to add"} {
		if !strings.Contains(bare, want) {
			t.Errorf("line lacks %q: %s", want, bare)
		}
	}
	set := deployKeysLine(importer.Options{CommPath: "x", Host: "y"})
	if strings.Contains(set, "comm-path (") || strings.Contains(set, "host (") || !strings.Contains(set, "agent") {
		t.Errorf("given keys are listed as missing: %s", set)
	}
}
