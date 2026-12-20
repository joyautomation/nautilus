package l5x

import "strings"

// The comments `naut logix import` puts on a declaration of its own making
// (no Logix tag has them as its description). A declaration's trailing
// comment is the tag's description, so the writer must tell these apart:
// DescriptionOf gives "" for each, and the importer builds its comments
// from these constants, so the two cannot drift.
const (
	// NoteMoved leads the comment of a controller tag the import declared
	// inside its program; the tag's own description, if any, follows it.
	NoteMoved = "controller-scoped in the export, and written back there (target.logix.controller-scoped in nautilus.yaml). "
	// NoteOneShot leads the comment of a one-shot's edge variable.
	NoteOneShot = "the Logix one-shot on "
	// NotePresetTime is the comment of a TIME variable that feeds a preset.
	NotePresetTime = "DINT milliseconds in the export; feeds a timer preset"
	// NotePresetOf leads the comment of a variable that holds a PRE.
	NotePresetOf = "the export's "
	// NoteWallClock and NoteSetClock are the comments of the calendar blocks.
	NoteWallClock = "the controller's calendar (Logix GSV WallClockTime LocalDateTime)"
	NoteSetClock  = "sets the controller's calendar (Logix SSV WallClockTime LocalDateTime)"
)

// DescriptionOf is the description a declaration's trailing comment gives
// its tag: the comment less what the import itself said there.
func DescriptionOf(comment string) string {
	if strings.HasPrefix(comment, strings.TrimSpace(NoteMoved)) {
		return strings.TrimSpace(strings.TrimPrefix(comment, strings.TrimSpace(NoteMoved)))
	}
	for _, p := range []string{NoteOneShot, NotePresetTime, NotePresetOf, NoteWallClock, NoteSetClock} {
		if strings.HasPrefix(comment, p) {
			return ""
		}
	}
	return comment
}

// StartsLikeNote reports whether a description would read back as one of
// the import's own notes (DescriptionOf would drop or trim it), so a
// comment cannot carry it.
func StartsLikeNote(desc string) bool {
	return DescriptionOf(desc) != desc
}
