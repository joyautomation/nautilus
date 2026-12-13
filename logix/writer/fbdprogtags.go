package writer

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
)

// A split program's own tags in an FBD routine, from the project.
//
// The import names a Logix program's own tags <Program>_<Tag> and marks
// them in the tag file (logix: { program: P }, Options.ProgramTags). Given
// that map and no upload (Options.Upload, which deploy maps names against),
// an FBD routine writes each marked tag back as program P's tag, under its
// own name, with the project's initial value, description and Logix
// attributes: the upload is not an input. A <Program>_<Tag> name the
// project neither marks nor has as a tag is refused by name: its scope is
// not recorded, and guessing it would compare the upload with itself.

// ownTag is one marked tag an FBD routine declares.
type ownTag struct {
	from, name string // the routine's name for it, and the program tag's
	init       string // the manifest's init:, as an ST literal ("" none)
	own        fbdOwn
}

// projectProgramTag is a VAR_EXTERNAL's program tag, nil when the project
// does not make it one; refused is set when its scope is not recorded.
func (w *fbdWriter) projectProgramTag(v fbd.VarDecl) (owned *ownTag, refused bool) {
	if w.opts.ProgramTags == nil || w.opts.Upload != nil || w.opts.Program == "" {
		return nil, false
	}
	k := strings.ToLower(v.Name)
	pt, marked := w.opts.ProgramTags[k]
	if !marked {
		prefix := strings.ToLower(w.opts.Program) + "_"
		if _, _, isTag := ir.Lookup(w.opts.Tags, v.Name); !isTag && strings.HasPrefix(k, prefix) && len(k) > len(prefix) {
			w.diagRule(ruleProgramTag, v.Line, "%s is named as program %s's tag %s is (%s_<Tag>), but the project neither marks it (logix: { program: %s } in the tag file) nor has it as a tag: its scope is not recorded, so it is not guessed", v.Name, w.opts.Program, v.Name[len(prefix):], w.opts.Program, w.opts.Program)
			return nil, true
		}
		return nil, false
	}
	if !strings.EqualFold(pt.Program, w.opts.Program) {
		w.diagRule(ruleProgramTag, v.Line, "%s is program %s's tag %s: routine %s of program %s cannot name it", v.Name, pt.Program, pt.Name, w.opts.Routine, w.opts.Program)
		return nil, true
	}
	o := &ownTag{from: v.Name, name: pt.Name}
	if iv, _, ok := ir.Lookup(w.opts.Inits, v.Name); ok && iv != nil {
		if _, list := iv.([]any); list {
			w.diagRule(ruleProgramTag, v.Line, "%s: an array program tag's initial values are not written by the FBD writer yet", v.Name)
			return nil, true
		}
		if _, isMap := iv.(map[string]any); isMap {
			w.diagRule(ruleProgramTag, v.Line, "%s: a structure program tag's initial values are not written by the FBD writer yet", v.Name)
			return nil, true
		}
		o.init = fmt.Sprint(iv)
	}
	if d, _, ok := ir.Lookup(w.opts.Descs, v.Name); ok {
		o.own.desc = d
	}
	if a, _, ok := ir.Lookup(w.opts.LogixAttrs, v.Name); ok {
		o.own.attrs = a
	}
	return o, false
}

// ownedDeclared gives each declared marked tag its program name and what
// the project says about it, and maps the routine's operands to that name.
func (w *fbdWriter) ownedDeclared(owneds []*ownTag) {
	for _, o := range owneds {
		k := strings.ToLower(o.from)
		t, ok := w.tags[k]
		if !ok {
			continue // refused while declaring
		}
		if other, taken := w.tags[strings.ToLower(o.name)]; taken && other != t {
			w.diagRule(ruleProgramTag, 0, "%s is program %s's tag %s, which the routine also declares as %s", o.from, w.opts.Program, o.name, other.name)
			continue
		}
		own := o.own
		t.name, t.own = o.name, &own
		if w.promoted == nil {
			w.promoted = map[string]string{}
		}
		w.promoted[k] = o.name
		w.names[strings.ToLower(o.name)] = true
	}
}

// ownDesc writes a marked program tag's description, the project's.
func ownDesc(wr func(string, ...any), t *fbdTag) {
	if t.own == nil || t.own.desc == "" {
		return
	}
	wr(`<Description>`)
	wr(`%s`, cdata(t.own.desc))
	wr(`</Description>`)
}
