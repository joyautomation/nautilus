package writer

import "strings"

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
		if from, clash := owns[strings.ToLower(t.Name)]; clash && lw.namesTag(t.Name) {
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
	for i := range lw.stLines {
		lw.stLines[i] = renameIdents(lw.stLines[i], rename, true)
	}
}

func (lw *lowered) progTagNamed(name string) string {
	for _, t := range lw.progTags {
		if strings.EqualFold(t.Name, name) {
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
	for _, l := range lw.stLines {
		if strings.Contains(renameIdents(l, probe, true), "\x00") {
			return true
		}
	}
	return false
}

// renameIdents renames whole identifiers in Logix rung or ST text: a tag's
// base name, never a member (.Name), never inside an ST string or comment.
// Identifiers are matched folded, as Logix names are.
func renameIdents(text string, rename map[string]string, st bool) string {
	var b strings.Builder
	i := 0
	for i < len(text) {
		c := text[i]
		if st {
			// Skip strings and comments whole: their text is not a name.
			switch {
			case c == '\'' || c == '"':
				j := i + 1
				for j < len(text) && text[j] != c {
					if text[j] == '$' && j+1 < len(text) {
						j++
					}
					j++
				}
				if j < len(text) {
					j++
				}
				b.WriteString(text[i:j])
				i = j
				continue
			case c == '(' && i+1 < len(text) && text[i+1] == '*':
				j := strings.Index(text[i+2:], "*)")
				end := len(text)
				if j >= 0 {
					end = i + 2 + j + 2
				}
				b.WriteString(text[i:end])
				i = end
				continue
			case c == '/' && i+1 < len(text) && text[i+1] == '/':
				b.WriteString(text[i:])
				return b.String()
			}
		}
		if isIdentStart(c) {
			j := i + 1
			for j < len(text) && isIdentPart(text[j]) {
				j++
			}
			word := text[i:j]
			member := i > 0 && text[i-1] == '.'
			if to, ok := rename[strings.ToLower(word)]; ok && !member {
				word = to
			}
			b.WriteString(word)
			i = j
			continue
		}
		if c >= '0' && c <= '9' {
			// A number (16#00FF, 1.5E3) is not a name, even where it has letters.
			j := i + 1
			for j < len(text) && (isIdentPart(text[j]) || text[j] == '#') {
				j++
			}
			b.WriteString(text[i:j])
			i = j
			continue
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func isIdentStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isIdentPart(c byte) bool { return isIdentStart(c) || c >= '0' && c <= '9' }
