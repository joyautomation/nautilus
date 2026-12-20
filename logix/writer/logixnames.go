package writer

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// The controller's own names.
//
// A Logix tag, type, member or block called like a word of IEC 61131-3
// (Retain, Type, Return) has an underscore after its name in nautilus,
// where the word is the language's. The controller has no such name, so
// what is lowered takes its own back (l5x.LogixName) here, in one place, at
// the end: everything before this speaks the project's names, which is what
// a diagnostic shows and what the manifest is looked up by, and everything
// after it (the document, the code values, the definitions written) the
// controller's.

// logixTypeWords are the names a type or block cannot have because Logix
// has a type or an instruction of its own there (measured on a controller:
// a type or block called Timer is refused, one called Xic is taken by a type).
var logixTypeWords = map[string]string{
	"BOOL": "a type", "SINT": "a type", "INT": "a type", "DINT": "a type", "LINT": "a type", "UINT": "a type",
	"REAL": "a type", "LREAL": "a type", "STRING": "a type", "TIME": "a type", "TIMER": "a type", "COUNTER": "a type",
	"FOR": "an instruction",
}

// operatorWhy is why a name made of one of Logix's operators or literals
// (mod_) is refused.
func operatorWhy(shown, word string) string {
	return fmt.Sprintf("%s: on the controller this would be called %s, which Logix reads as its own operator or literal; give it another name", shown, word)
}

// reservedWhy is why a name that is one of the words Logix refuses for a
// tag, a type, a block, a parameter or a local (l5x.ReservedWord) is refused.
func reservedWhy(shown, word string) string {
	return fmt.Sprintf("%s: on the controller this would be called %s, a word Logix does not take as the name of a tag, type, block, parameter or local; rename it", shown, word)
}

// typeNameWhy is why a type or block of this name, as a tag's type or a
// call's, is refused, "" when it is not. A name that is a system type's own
// (BOOL) is only refused when it was a keyword respelled (Bool_): used as it
// stands it is the system type.
func typeNameWhy(name string) string {
	if word, ok := l5x.OperatorName(name); ok {
		return operatorWhy(name, word)
	}
	was := l5x.LogixName(name)
	if what := logixTypeWords[strings.ToUpper(was)]; what != "" && was != name {
		return typeWordWhy(name, was, what)
	}
	if l5x.ReservedWord(was) {
		return reservedWhy(name, strings.ToUpper(was))
	}
	return ""
}

// declaredNameWhy is typeNameWhy for a type or block the project declares:
// there a system type's name (Timer) is refused as it stands too.
func declaredNameWhy(name string) string {
	if why := typeNameWhy(name); why != "" {
		return why
	}
	if what := logixTypeWords[strings.ToUpper(name)]; what != "" {
		return typeWordWhy(name, name, what)
	}
	return ""
}

// standsForSystemType says whether a declared type is the import's stand-in
// for Logix's own TIMER or COUNTER: the name, and every member's name and
// type, of the system type's (what lang/l5x declares for them), no other.
// The project declares it so that a structure can have a member of it; the
// controller already has the type, and it is not written. A type of that
// name with other members, or the same names of other types, is the user's
// own and is refused (Logix cancels an import that redefines a system type).
func standsForSystemType(u *udt) bool {
	type member struct{ name, typ string }
	want := map[string][]member{
		"TIMER":   {{"PRE", "DINT"}, {"ACC", "DINT"}, {"EN", "BOOL"}, {"TT", "BOOL"}, {"DN", "BOOL"}},
		"COUNTER": {{"PRE", "DINT"}, {"ACC", "DINT"}, {"CU", "BOOL"}, {"CD", "BOOL"}, {"DN", "BOOL"}, {"OV", "BOOL"}, {"UN", "BOOL"}},
	}[strings.ToUpper(u.Name)]
	if want == nil || len(u.Members) != len(want) {
		return false
	}
	for _, m := range u.Members {
		if m.Dim != 0 || m.Struct != nil || m.Str || !slices.ContainsFunc(want, func(w member) bool {
			return strings.EqualFold(w.name, m.Name) && strings.EqualFold(w.typ, m.DataType)
		}) {
			return false
		}
	}
	return true
}

// blockNameWhy is declaredNameWhy for a block, which cannot be called like an
// instruction either (Xic): a call of it would read as the instruction. The
// instructions are the writer's own (Mnemonics), those it emits and the
// controller has been measured to refuse; a type may have such a name.
func blockNameWhy(name string) string {
	if why := declaredNameWhy(name); why != "" {
		return why
	}
	was := l5x.LogixName(name)
	if slices.ContainsFunc(Mnemonics, func(m string) bool { return strings.EqualFold(m, was) }) {
		return typeWordWhy(name, was, "an instruction")
	}
	return ""
}

func typeWordWhy(name, was, what string) string {
	return fmt.Sprintf("%s: on the controller this would be called %s, which is %s of Logix's own; give it another name", name, strings.ToUpper(was), what)
}

// namesForLogix gives everything lowered its name on the controller. It runs
// once, on the program's lowering, after every tag is made and the program
// tags are back under their own names.
func (lw *lowered) namesForLogix() {
	lw.refuseLogixNames()
	seen := map[*udt]bool{}
	var typ func(u *udt)
	typ = func(u *udt) {
		if u == nil || seen[u] {
			return
		}
		seen[u] = true
		u.Name = l5x.LogixName(u.Name)
		for i := range u.Members {
			m := &u.Members[i]
			m.Name, m.DataType = l5x.LogixMemberName(m.Name), l5x.LogixName(m.DataType)
			typ(m.Struct)
		}
	}
	tags := func(ts []tagDef) {
		for i := range ts {
			t := &ts[i]
			t.Name, t.DataType, t.Alias = l5x.LogixName(t.Name), l5x.LogixName(t.DataType), l5x.LogixNames(t.Alias, false)
			typ(t.Struct)
			for j := range t.AOIData {
				t.AOIData[j].Name = l5x.LogixName(t.AOIData[j].Name)
			}
			if t.Message != nil {
				t.Message.Local = l5x.LogixNames(t.Message.Local, false)
			}
		}
	}
	rungs := func(rs []rungOut) {
		for i := range rs {
			rs[i].Text = l5x.LogixNames(rs[i].Text, false)
		}
	}
	moved := func(m map[string]bool) map[string]bool {
		out := make(map[string]bool, len(m))
		for k, v := range m {
			out[l5x.LogixNames(k, false)] = v
		}
		return out
	}
	tags(lw.ctrlTags)
	tags(lw.progTags)
	rungs(lw.rungs)
	rungs(lw.sideRungs)
	lw.movedPre = moved(lw.movedPre)
	for _, a := range lw.aoiOrder {
		a.Name = l5x.LogixName(a.Name)
		for i := range a.Params {
			p := &a.Params[i]
			p.Name, p.DataType = l5x.LogixName(p.Name), l5x.LogixName(p.DataType)
			typ(p.Struct)
		}
		tags(a.Locals)
		for i := range a.Locals {
			a.Locals[i].Scope = a.Name // a local's scope is its block
		}
		rungs(a.Rungs)
		a.movedPre = moved(a.movedPre)
		a.Lines, a.tree = logixLines(a.Lines), logixLines(a.tree)
		a.recheckBody()
	}
	strs := make(map[string]*strType, len(lw.strTypes))
	for _, t := range lw.strTypes {
		t.Name = l5x.LogixName(t.Name)
		strs[strings.ToLower(t.Name)] = t
	}
	used := make(map[string]*strType, len(lw.usedStr))
	for _, t := range lw.usedStr {
		used[strings.ToLower(t.Name)] = t
	}
	lw.strTypes, lw.usedStr = strs, used
	if len(lw.stLines) == 0 {
		return
	}
	// The same text for the finished lines and the tree's, then the check
	// again: both were read the one way, and must still say the same.
	lw.stLines = logixLines(lw.stLines)
	if lw.stSrc != nil {
		lw.stTree = logixLines(lw.stTree)
		lw.recheckST()
	}
}

// logixLines is ST text under the controller's names; the whole of it at
// once, since a block comment spans lines.
func logixLines(lines []string) []string {
	if len(lines) == 0 {
		return lines
	}
	return strings.Split(l5x.LogixNames(strings.Join(lines, "\n"), true), "\n")
}

// refuseLogixNames reports, in the project's spelling, the names that have
// no place on the controller: a type or block Logix has one of its own for,
// a word of Logix's structured text in a routine written in it, and two
// tags that are one there.
func (lw *lowered) refuseLogixNames() {
	for _, t := range sortedStrTypes(lw.usedStr) {
		if why := declaredNameWhy(t.Name); why != "" {
			lw.diag(ruleName, t.Line, "", "type %s", why)
		}
	}
	for _, u := range lw.writtenTypes() {
		if standsForSystemType(u) {
			continue
		}
		if why := declaredNameWhy(u.Name); why != "" {
			lw.diag(ruleName, u.Line, "", "type %s", why)
		}
	}
	lineOf := func(name string) int { return lw.vars[strings.ToLower(name)].Line }
	for _, a := range lw.aoiOrder {
		if why := blockNameWhy(a.Name); why != "" {
			lw.diag(ruleName, 0, "", "block %s", why)
		}
		lw.refuseSTWords(strings.Join(a.Lines, "\n"), "block "+a.Name, func(string) int { return 0 })
	}
	lw.refuseSTWords(strings.Join(lw.stLines, "\n"), "the routine", lineOf)
	for _, tags := range [][]tagDef{lw.ctrlTags, lw.progTags} {
		by := map[string]tagDef{}
		for _, t := range tags {
			k := strings.ToLower(l5x.LogixName(t.Name))
			if prev, dup := by[k]; dup && !strings.EqualFold(prev.Name, t.Name) {
				lw.diag(ruleName, t.Line, "", "%s", l5x.SameName(prev.Name, t.Name, l5x.LogixName(t.Name)))
				continue
			}
			by[k] = t
		}
	}
}

// refuseSTWords refuses a name of the ST text that Logix's structured text
// reads as a word of its own (if_ would be IF). A member is none: it stands
// after a dot.
func (lw *lowered) refuseSTWords(text, where string, lineOf func(string) int) {
	l5x.EachIdent(text, true, func(name string, member bool) {
		was := l5x.LogixName(name)
		if member || was == name || !l5x.ReservedWord(was) {
			return
		}
		lw.diag(ruleName, lineOf(name), "", "%s", stWordWhy(name, was, where))
	})
}

// stWordWhy is why a name that is a word of Logix's structured text is
// refused where the ST text of a routine or block names it.
func stWordWhy(shown, word, where string) string {
	return fmt.Sprintf("%s: on the controller this would be called %s, which Logix's structured text reads as a word of its own, and %s names it in structured text; give it another name", shown, word, where)
}

func sortedStrTypes(m map[string]*strType) []*strType {
	out := make([]*strType, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
