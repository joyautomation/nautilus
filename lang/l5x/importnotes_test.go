package l5x

import "testing"

// Every comment the import puts on a declaration it made itself is no
// description; the tag's own description, after a moved tag's note, is.
func TestDescriptionOfSkipsWhatTheImportSays(t *testing.T) {
	for _, c := range []struct{ name, comment, want string }{
		{"plain", "a pump", "a pump"},
		{"several lines", "a\nb", "a\nb"},
		{"empty", "", ""},
		{"moved, no description", NoteMoved[:len(NoteMoved)-1], ""},
		{"moved, described", NoteMoved + "the fill timer\nover two lines", "the fill timer\nover two lines"},
		{"one-shot", NoteOneShot + "S: nautilus keeps its edge here", ""},
		{"preset TIME", NotePresetTime, ""},
		{"preset of", NotePresetOf + "T.PRE (milliseconds); the logic writes it", ""},
		{"wall clock", NoteWallClock, ""},
		{"set clock", NoteSetClock, ""},
	} {
		if got := DescriptionOf(c.comment); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
