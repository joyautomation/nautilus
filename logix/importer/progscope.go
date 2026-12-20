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
	for _, t := range prog.Tags {
		if t.AliasFor != "" || !im.types[l5x.Ident(t.DataType)] || isZero(t.Value) {
			continue
		}
		if c := im.ctrl[strings.ToLower(l5x.Ident(prog.Name)+"_"+l5x.Ident(t.Name))]; c != nil {
			// <Program>_<Tag> is a controller tag's name: the tag stays the
			// program's VAR, as it was, with its rungs.
			im.proj.note(prog.Name, -1, "init", fmt.Sprintf("%s (%s): the export's start values are not carried, because %s_%s is a controller tag's name (%s); rename one of them in Logix and export again", t.Name, logixTypeOf(t), l5x.Ident(prog.Name), l5x.Ident(t.Name), c.Name))
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[strings.ToLower(t.Name)] = true
	}
	return out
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
