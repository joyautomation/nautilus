package writer_test

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// An FBD program's own variable has its declaration's trailing comment, every
// line of it, as its tag's description, as the ladder and ST writers read it;
// what the import says there by itself is not one.
func TestFBDProgramLocalDescriptionIsItsTrailingComment(t *testing.T) {
	f, diags := writeFBD(t, `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; Ext : BOOL; (* the tag file owns this *) END_VAR
VAR
    t : TON := (PT := T#5S); (* fill timer
        over two lines *)
    s : SR; /* a latch */
    Flag : BOOL; (* flag *)
    Lvl : REAL := 1.5; (* the level *)
    Arr : ARRAY [0..31] OF BOOL; (* bits *)
    Moved : BOOL; (* `+l5x.NoteMoved+`kept *)
    Pre : TIME; (* `+l5x.NotePresetTime+` *)
    One : BOOL; (* `+l5x.NoteOneShot+`S *)
    A : BOOL; B : BOOL; (* one comment, two names *)
    Mid : BOOL := TRUE (* in the declaration *);
    Plain : BOOL;
END_VAR
FBD
  t(IN := Go)
  s(S1 := Go, R := t.Q)
  Done := t.Q
  Flag := s.Q1
END_FBD
END_PROGRAM`)
	if diags != nil {
		t.Fatal(diags)
	}
	want := map[string]string{
		"t": "fill timer\nover two lines", "s": "a latch", "Flag": "flag", "Lvl": "the level", "Arr": "bits", "Moved": "kept",
		"Pre": "", "One": "", "A": "", "B": "", "Mid": "", "Plain": "",
	}
	for name, desc := range want {
		tg := progTag(f, name)
		if tg == nil {
			if desc != "" {
				t.Errorf("no tag %s", name)
			}
			continue
		}
		if tg.Description != desc {
			t.Errorf("%s: description %q, want %q", name, tg.Description, desc)
		}
	}
	if tg := progTag(f, "Ext"); tg != nil && tg.Description != "" {
		t.Errorf("a VAR_EXTERNAL's comment is a description: %q", tg.Description)
	}
	for _, c := range f.Controller.Tags {
		if strings.Contains(c.Description, "tag file owns") {
			t.Errorf("a controller tag has the VAR_EXTERNAL's comment: %q", c.Description)
		}
	}
}
