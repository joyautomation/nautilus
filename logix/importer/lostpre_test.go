package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A tag a text routine names is left alone by its whole identifier, without
// case: T10 in an ST routine does not silence T1, nor the letter t a tag T.
func TestLostPresetsMatchWholeIdentifiers(t *testing.T) {
	st := &l5x.Routine{Name: "R", Type: "ST", Text: "t10 := 1; tt1 := 2; Q := T_[3];"}
	s := seenIn([]*l5x.Routine{st})
	for _, name := range []string{"t10", "tt1", "t_"} {
		if !s.textIds[name] {
			t.Errorf("%s is named by the text", name)
		}
	}
	for _, name := range []string{"t1", "t", "t_[3]"} {
		if s.textIds[name] {
			t.Errorf("%s is not named by the text", name)
		}
	}
	im := &importer{proj: &Project{}}
	timer := func(name string) *l5x.Tag {
		return &l5x.Tag{Name: name, DataType: "TIMER", Value: map[string]any{"PRE": int64(100)}}
	}
	for _, name := range []string{"T1", "T10"} {
		im.noteLostIn("Main", timer(name), s, false)
	}
	if len(im.proj.Notes) != 1 || !strings.Contains(im.proj.Notes[0].Text, "T1 (TIMER)") {
		t.Errorf("want one note, for T1 alone: %v", im.proj.Notes)
	}
}
