package writer

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A Logix program's own tags, given back (target.logix.programs).
//
// `naut logix import` makes one nautilus program per routine of a Logix
// program, so the routines' shared program tags become tags of the
// project named <Program>_<Tag>, each marked with its program (a tag
// file's logix: { program: P }). Options.ProgramTags carries those marks:
// the writer gives each back as program P's tag Tag, and names it Tag in
// the routine's text, so the routine reads what it read before the import.
// A tag of another program is that program's to write: it is left out
// here, and a routine that names one is refused (a Logix routine cannot
// see another program's tags).

// ProgramTag is one project tag that is a Logix program's own tag.
type ProgramTag struct {
	// Program is the Logix program; Name the tag's name there.
	Program, Name string
}

// ruleProgramTag refuses a routine naming another program's tag.
const ruleProgramTag = "logix/program-tag"

// programTagsBack moves the project's program tags (Options.ProgramTags)
// from controller scope to the program, under their own names, and renames
// them in the rungs and the ST text. Runs at the end of lowering, after
// every tag is made, so the emitters see program tags like any other.
func (lw *lowered) programTagsBack() {
	lw.refuseProgramTagWords()
	if len(lw.opts.ProgramTags) == 0 {
		return
	}
	rename, spelled := map[string]string{}, map[string]string{}
	var kept []tagDef
	for _, t := range lw.ctrlTags {
		pt, ok := lw.opts.ProgramTags[strings.ToLower(t.Name)]
		if !ok {
			kept = append(kept, t)
			continue
		}
		if !strings.EqualFold(pt.Program, lw.opts.Program) {
			if lw.namesTag(t.Name) {
				lw.diag(ruleProgramTag, t.Line, "", "%s is program %s's tag %s, and this routine is in program %s: a Logix routine sees only its own program's tags and the controller's", t.Name, pt.Program, pt.Name, lw.opts.Program)
			}
			continue // the other program's routines write it
		}
		if prev := lw.progTagNamed(pt.Name); prev != "" {
			lw.diag(ruleProgramTag, t.Line, "", "%s is program %s's tag %s, which the routine also declares as %s", t.Name, pt.Program, pt.Name, prev)
			kept = append(kept, t)
			continue
		}
		rename[strings.ToLower(t.Name)] = pt.Name
		spelled[strings.ToLower(t.Name)] = t.Name
		t.Name, t.Scope = pt.Name, lw.opts.Program
		lw.progTags = append(lw.progTags, t)
	}
	// A controller tag the routine also names, under the name a program tag
	// takes back: the rename would make both one tag. Refused by name (a
	// same-named controller tag the routine does not name is the program
	// tag's to hide, as in Logix).
	owns := map[string]string{}
	for from, to := range rename {
		owns[strings.ToLower(to)] = from
	}
	for _, t := range kept {
		if from, clash := owns[strings.ToLower(l5x.LogixName(t.Name))]; clash && lw.namesTag(t.Name) {
			lw.diag(ruleProgramTag, t.Line, "", "the routine names controller tag %s and %s, which is program %s's tag %s: written back, both would be the program's tag; rename one of them", t.Name, spelled[from], lw.opts.Program, rename[from])
		}
	}
	lw.ctrlTags = kept
	if len(rename) == 0 {
		return
	}
	for i := range lw.rungs {
		lw.rungs[i].Text = renameIdents(lw.rungs[i].Text, rename, false)
	}
	// The whole routine at once: a block comment spans lines.
	lw.stLines = strings.Split(renameIdents(strings.Join(lw.stLines, "\n"), rename, true), "\n")
	if lw.stSrc != nil {
		// The check on the finished text again: the rename read the source's
		// text (comments included) as it reads any, and the tree's text
		// the same way.
		lw.stTree = strings.Split(renameIdents(strings.Join(lw.stTree, "\n"), rename, true), "\n")
		lw.recheckST()
	}
}

// refuseProgramTagWords is refuseSTWords for the Logix program's own tags an
// ST routine names (Line_by_ is program Line's By). It runs before the
// rename: after it the tag's name in the text is the word itself.
func (lw *lowered) refuseProgramTagWords() {
	if len(lw.stLines) == 0 {
		return
	}
	for _, t := range lw.ctrlTags {
		for _, tags := range []map[string]ProgramTag{lw.opts.ProgramTags, lw.opts.checkTags} {
			pt, ok := tags[strings.ToLower(t.Name)]
			if ok && logixSTWords[strings.ToUpper(pt.Name)] && namedIn(lw.stLines, t.Name) {
				lw.diag(ruleName, t.Line, "", "%s", stWordWhy(programTagShown(t.Name, pt), pt.Name, "the routine"))
			}
		}
	}
}

// programTagShown is a project tag with the program's tag it stands for.
func programTagShown(name string, pt ProgramTag) string {
	return fmt.Sprintf("%s (program %s's tag %s)", name, pt.Program, pt.Name)
}

// recheckST checks the finished ST text against the tree's once both are
// renamed, and falls back to the tree's where they differ.
func (lw *lowered) recheckST() {
	if !stCheckSame(lw.stLines, lw.stTree) {
		lw.stLines = lw.stTree
		lw.warnSTSource(lw.opts.Program, 1+strings.Count(lw.stSrc.src[:lw.stSrc.b0], "\n"), len(lw.stSrc.coms) > 0, lw.stSrc.src)
	}
}

func (lw *lowered) progTagNamed(name string) string {
	for _, t := range lw.progTags {
		if strings.EqualFold(l5x.LogixName(t.Name), name) {
			return t.Name
		}
	}
	return ""
}

// namesTag reports whether the routine's text names the tag.
func (lw *lowered) namesTag(name string) bool {
	probe := map[string]string{strings.ToLower(name): "\x00"}
	for _, r := range lw.rungs {
		if strings.Contains(renameIdents(r.Text, probe, false), "\x00") {
			return true
		}
	}
	return namedIn(lw.stLines, name)
}

// namedIn reports whether ST text names the tag.
func namedIn(st []string, name string) bool {
	probe := map[string]string{strings.ToLower(name): "\x00"}
	return strings.Contains(renameIdents(strings.Join(st, "\n"), probe, true), "\x00")
}

// renameIdents is l5x.RenameIdents: the import renames a promoted
// program tag in a rung kept as Logix text with the same function, so a
// write gives that text back.
func renameIdents(text string, rename map[string]string, st bool) string {
	return l5x.RenameIdents(text, rename, st)
}
