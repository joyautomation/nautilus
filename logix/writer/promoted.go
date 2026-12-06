package writer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Promoted names back to program tags (gap f).
//
// `naut logix import` makes one nautilus PROGRAM per Logix routine, so a
// Logix program's own tags, which its routines share, become controller
// tags of the project named <Program>_<Tag> (MainProgram_PumpOff). Written
// back as they are, they would be controller tags the controller does not
// have, and an online import creates a missing context tag without a word
// (measured on Echo, 2026-12-02): the routine would run against a new,
// empty tag while the program's own tag stood still.
//
// The import's name alone does not say which it was: a controller tag can
// be called MainProgram_PumpOff too. The controller's own tag list does,
// so the map is fed from an upload (Options.Upload): a <Program>_<Tag>
// name the program has as Tag goes back to that program tag, one the
// controller has as a controller tag stays one, and a name that is both,
// or neither, is refused by name: the routine is not written.

// UploadTags is a controller's tag names, read from an upload of it
// (UploadTagsOf): what Options.Upload maps promoted names against.
type UploadTags struct {
	controller map[string]string            // lower-case name → name
	programs   map[string]map[string]string // lower-case program → lower-case tag → tag
}

// UploadTagsOf reads the tag names of an upload: the controller's tags
// and each program's.
func UploadTagsOf(f *l5x.File) *UploadTags {
	u := &UploadTags{controller: map[string]string{}, programs: map[string]map[string]string{}}
	if f == nil || f.Controller == nil {
		return u
	}
	for _, t := range f.Controller.Tags {
		u.controller[strings.ToLower(t.Name)] = t.Name
	}
	for _, p := range f.Controller.Programs {
		tags := map[string]string{}
		for _, t := range p.Tags {
			tags[strings.ToLower(t.Name)] = t.Name
		}
		u.programs[strings.ToLower(p.Name)] = tags
	}
	return u
}

// PromotedNameError is a routine not written because a name the import
// promoted (<Program>_<Tag>) does not map back to one tag on the
// controller (Options.Upload). Problems has one sentence per name.
type PromotedNameError struct {
	Program  string
	Problems []string
}

func (e *PromotedNameError) Error() string {
	return fmt.Sprintf("logix writer: %s, so the routine is not written (an import names program %s's tags %s_<Tag>; the controller's tag list says which tag each one is)",
		strings.Join(e.Problems, "; "), e.Program, e.Program)
}

// errUploadNotFBD refuses Options.Upload for a ladder or ST write: the map
// is the FBD routine's so far, and a write that ignored it would give the
// promoted names back as controller tags without a word.
func errUploadNotFBD(opts Options) error {
	if opts.Upload == nil {
		return nil
	}
	return fmt.Errorf("logix writer: Options.Upload (promoted names back to program tags) is for an FBD routine only; a ladder or ST write does not map them yet")
}

// mapPromoted gives each controller-scoped tag named <Program>_<Tag> back
// to program Tag when the upload has it there, before any tag is
// generated (so a generated name never takes the program tag's). It is a
// no-op without Options.Upload.
func (w *fbdWriter) mapPromoted() error {
	u := w.opts.Upload
	if u == nil {
		return nil
	}
	prog := w.opts.Program
	prefix := strings.ToLower(prog) + "_"
	progTags := u.programs[strings.ToLower(prog)]
	var problems []string
	w.promoted = map[string]string{}
	for _, k := range w.tagOrder {
		t := w.tags[k]
		if t.scope != "" || !strings.HasPrefix(k, prefix) || len(k) == len(prefix) {
			continue
		}
		ctrl, inCtrl := u.controller[k]
		own, inProg := progTags[k[len(prefix):]]
		switch {
		case inCtrl && inProg:
			problems = append(problems, fmt.Sprintf("%s could be controller tag %s or program %s's tag %s, which the controller both has", t.name, ctrl, prog, own))
		case inProg:
			if other, taken := w.tags[strings.ToLower(own)]; taken && other != t {
				problems = append(problems, fmt.Sprintf("%s is program %s's tag %s, which the routine also declares as %s", t.name, prog, own, other.name))
				continue
			}
			w.promoted[k] = own
			w.names[strings.ToLower(own)] = true
		case !inCtrl:
			problems = append(problems, fmt.Sprintf("%s is neither a controller tag nor program %s's tag %s on the controller", t.name, prog, t.name[len(prefix):]))
		}
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		return &PromotedNameError{Program: prog, Problems: problems}
	}
	for k, own := range w.promoted {
		t := w.tags[k]
		t.name, t.scope = own, prog
	}
	return nil
}

// logixOperand is an element's operand as written: a promoted name
// (mapPromoted) as its program tag, the member or index after it kept.
func (w *fbdWriter) logixOperand(op string) string {
	if len(w.promoted) == 0 {
		return op
	}
	end := strings.IndexAny(op, ".[")
	if end < 0 {
		end = len(op)
	}
	if own, ok := w.promoted[strings.ToLower(op[:end])]; ok {
		return own + op[end:]
	}
	return op
}
