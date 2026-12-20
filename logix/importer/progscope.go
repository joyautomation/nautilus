package importer

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A program of one routine declares its own tags as VAR of that program,
// and a VAR has no start value for a structure: an export that stores one for
// a program-scope structure tag (a recipe, a history) would be imported
// zeroed, and `naut logix diff` of the untouched import said CHANGED. Such a
// tag becomes a tag of the project instead, named <Program>_<Tag> and marked
// with its program (logix: { program: P }), as the tags of a program that
// became several are: the tag file carries its values and a write puts it
// back in the program.

// promotedStructs are the tags (lower-cased) of a program of one routine
// that become tags of the project: those of a structure type, or an array of
// one, whose export value is not all at its type's start.
func (im *importer) promotedStructs(prog *l5x.Program) map[string]bool {
	var out map[string]bool
	var seen *lostSeen
	// The names of the program's own tags, lower-cased: <Program>_<Tag> must
	// not be one of them (any type, any case).
	own := map[string]bool{}
	ladder := true // an ST or FBD program types a TON FBD_TIMER, which has no init:
	for _, t := range prog.Tags {
		own[strings.ToLower(l5x.Ident(t.Name))] = true
	}
	for _, r := range prog.Routines {
		ladder = ladder && r.Type == "RLL"
	}
	for _, t := range prog.Tags {
		if t.AliasFor != "" || isZero(t.Value) {
			continue
		}
		if !(im.types[l5x.Ident(t.DataType)] || im.plainArray(t)) {
			// A plain TIMER no rung runs has no call to carry its PRE: it
			// is a tag of the project, with the init: a controller TON has.
			if seen == nil {
				seen = seenIn(prog.Routines)
			}
			if !ladder || !im.idleTimer(t, seen) {
				continue
			}
		}
		if o := own[strings.ToLower(l5x.Ident(prog.Name)+"_"+l5x.Ident(t.Name))]; o {
			// <Program>_<Tag> is the name of a tag of the program: the two
			// would be one declaration, so the tag stays the program's VAR.
			if strings.EqualFold(t.DataType, "TIMER") {
				continue // noteLostPresets says what is lost
			}
			im.proj.note(prog.Name, -1, "init", fmt.Sprintf("%s (%s): the export's start values are not carried, because %s_%s is the name of another tag of the program; rename one of them in Logix and export again", t.Name, logixTypeOf(t), l5x.Ident(prog.Name), l5x.Ident(t.Name)))
			continue
		}
		if c := im.ctrl[strings.ToLower(l5x.Ident(prog.Name)+"_"+l5x.Ident(t.Name))]; c != nil {
			// <Program>_<Tag> is a controller tag's name: the tag stays the
			// program's VAR, as it was, with its rungs.
			if strings.EqualFold(t.DataType, "TIMER") {
				continue // noteLostPresets says what is lost
			}
			im.proj.note(prog.Name, -1, "init", fmt.Sprintf("%s (%s): the export's start values are not carried, because %s_%s is a controller tag's name (%s); rename one of them in Logix and export again", t.Name, logixTypeOf(t), l5x.Ident(prog.Name), l5x.Ident(t.Name), c.Name))
			continue
		}
		if path := im.stringValueIn(t.DataType, t.Value); path != "" {
			// The Logix target writes a string empty (#1842), so the write
			// of a tag with text in it is refused by name, and with it the
			// whole routine: the tag stays the program's VAR, noted.
			im.proj.note(prog.Name, -1, "init", fmt.Sprintf("%s (%s): the export's start values are not carried, because its %s holds text and the Logix target writes a string empty (#1842); the tag starts at zero", t.Name, logixTypeOf(t), path))
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[strings.ToLower(t.Name)] = true
	}
	return out
}

// idleTimer reports a program's plain (not array) TIMER that nothing runs or
// names, whose state is a TON's (timerInit has a form for it) and not at zero.
func (im *importer) idleTimer(t *l5x.Tag, s *lostSeen) bool {
	k := strings.ToLower(t.Name)
	if !strings.EqualFold(t.DataType, "TIMER") || t.Dimensions != "" || s.skip[k] || s.textIds[k] || len(s.run[k]) > 0 {
		return false
	}
	_, why := timerInit(t.Value)
	return why == ""
}

// plainArray reports an array tag of an elementary type: its values are in the
// tag file's init: as a controller tag's are. (An array of strings is not in
// the Logix subset, so it stays the program's, noted as before; an array of
// TIMER, COUNTER or an Add-On Instruction is the program's VAR, as it was.)
func (im *importer) plainArray(t *l5x.Tag) bool {
	if t.Dimensions == "" || strings.ContainsAny(t.Dimensions, " ,") {
		return false // not an array, or a multi-dimensional one (typeText has no form for it)
	}
	return elementary[strings.ToUpper(t.DataType)]
}

// promotes reports a tag the scope names <Program>_<Tag> as a tag of the
// project: every tag of a program of several routines, or the structures
// promotedStructs picked.
func (s *scope) promotes(t *l5x.Tag) bool {
	return s.promoted != "" && (s.only == nil || s.only[strings.ToLower(t.Name)])
}

// soleProgram: the project is one Logix program (of the export's, or the
// one selected), so its tags go back to it by target.logix.program.
func (im *importer) soleProgram() bool {
	n := 0
	for _, p := range im.file.Controller.Programs {
		if len(im.selected) == 0 || im.selected[strings.ToLower(p.Name)] {
			n++
		}
	}
	return n == 1
}
