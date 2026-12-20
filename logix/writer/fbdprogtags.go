package writer

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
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
	data       bool   // the init: is a list or a map: written by declareOwnedData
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
		own, named := l5x.ProgramTagName(v.Name, w.opts.Program)
		if _, _, isTag := ir.Lookup(w.opts.Tags, v.Name); !isTag && named {
			w.diagRule(ruleProgramTag, v.Line, "%s is named as program %s's tag %s is (%s_<Tag>), but the project neither marks it (logix: { program: %s } in the tag file) nor has it as a tag: its scope is not recorded, so it is not guessed", v.Name, w.opts.Program, own, w.opts.Program, w.opts.Program)
			return nil, true
		}
		return nil, false
	}
	if !strings.EqualFold(pt.Program, w.opts.Program) {
		w.diagRule(ruleProgramTag, v.Line, "%s is program %s's tag %s: routine %s of program %s cannot name it", v.Name, pt.Program, pt.Name, w.opts.Routine, w.opts.Program)
		return nil, true
	}
	o := &ownTag{from: v.Name, name: pt.Name}
	if d, _, ok := ir.Lookup(w.opts.Descs, v.Name); ok {
		o.own.desc = d
	}
	if a, _, ok := ir.Lookup(w.opts.LogixAttrs, v.Name); ok {
		o.own.attrs = a
	}
	if iv, _, ok := ir.Lookup(w.opts.Inits, v.Name); ok && iv != nil {
		switch iv.(type) {
		case []any, map[string]any:
			// An array's or a structure's start values: written by the
			// ladder and ST writer's own code (declareOwnedData).
			o.data = true
			return o, false
		}
		o.init = fmt.Sprint(iv)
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
		if other := w.tagCalled(o.name); other != nil && other != t {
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
	if d := t.description(); d != "" {
		wr(`<Description>`)
		wr(`%s`, cdata(d))
		wr(`</Description>`)
	}
}

// description is the tag's Logix description: the project's for a marked
// program tag, else its declaration's trailing comment.
func (t *fbdTag) description() string {
	if t.own != nil && t.own.desc != "" {
		return t.own.desc
	}
	return t.desc
}

// declDescriptions gives each tag its declaration's trailing comment as its
// description, as the ladder and ST writers do (declDescription): a VAR's
// only, less what the import says there by itself, and none when the line
// declares several.
func (w *fbdWriter) declDescriptions() {
	cs := fbcatalog.NewCommentSrc(w.src)
	for _, v := range w.m.Vars {
		t := w.tags[strings.ToLower(v.Name)]
		if t == nil || !strings.EqualFold(v.Section, "VAR") {
			continue
		}
		shared := false
		for _, o := range w.m.Vars {
			shared = shared || o.Line == v.Line && !strings.EqualFold(o.Name, v.Name)
		}
		if !shared {
			t.desc = l5x.DescriptionOf(cs.DeclComment(v.Line))
		}
	}
}

// declareOwnedData declares a marked program tag whose start values are a
// list or a map (an array's, a structure's) with the ladder and ST
// writer's own declaration (lowered.declare, as a controller tag the
// routine names, as an import's tag file has it), then takes the tag
// definition it makes under the program tag's name: emitTag writes it as it
// does there, so the two writers cannot differ on what a start value is.
// What that code cannot write is refused by name, never written as zero.
func (w *fbdWriter) declareOwnedData(v fbd.VarDecl, o *ownTag) {
	lw := &lowered{opts: w.opts, vars: map[string]ld.VarDecl{}, presetVars: map[string]bool{}, computedIdx: map[string]bool{},
		genNames: map[string]string{}, aois: map[string]*aoiDef{}, clocks: map[string]bool{}, clockUsed: map[string]bool{}}
	lw.loadTypes()
	lw.declare(ld.VarDecl{Name: v.Name, Type: v.Type, Section: "VAR_EXTERNAL", Line: v.Line})
	for _, d := range lw.diags {
		w.diagRule(d.Rule, d.Line, "%s", d.Message)
	}
	if len(lw.diags) > 0 {
		return
	}
	if len(lw.ctrlTags) != 1 {
		w.diagRule(ruleProgramTag, v.Line, "%s: its start values are not written by the FBD writer (its type is not one the ladder and ST writer writes values for)", v.Name)
		return
	}
	def := lw.ctrlTags[0]
	def.Name, def.Scope = o.name, w.opts.Program
	t := w.addTag(v.Name, def.DataType, w.opts.Program)
	t.dim, t.def = def.Dim, &def
}
