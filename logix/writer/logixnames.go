package writer

import (
	"fmt"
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

// logixTypeWords are the keywords a type or block cannot have for a name
// because Logix has a type or an instruction of its own there.
var logixTypeWords = map[string]string{
	"BOOL": "a type", "INT": "a type", "DINT": "a type", "REAL": "a type", "LREAL": "a type", "STRING": "a type", "FOR": "an instruction",
}

// logixSTWords are the keywords Logix's structured text has too. A tag may
// be called one; a statement cannot name it.
var logixSTWords = map[string]bool{
	"IF": true, "THEN": true, "ELSIF": true, "ELSE": true, "END_IF": true, "CASE": true, "OF": true, "END_CASE": true,
	"FOR": true, "TO": true, "BY": true, "DO": true, "END_FOR": true, "WHILE": true, "END_WHILE": true,
	"REPEAT": true, "UNTIL": true, "END_REPEAT": true, "EXIT": true,
}

// operatorWhy is why a name made of one of Logix's operators or literals
// (mod_) is refused.
func operatorWhy(shown, word string) string {
	return fmt.Sprintf("%s: on the controller this would be called %s, which Logix reads as its own operator or literal; give it another name", shown, word)
}

// typeNameWhy is why a type or block of this name is refused, "" when it is
// not.
func typeNameWhy(name string) string {
	if word, ok := l5x.OperatorName(name); ok {
		return operatorWhy(name, word)
	}
	if was := l5x.LogixName(name); was != name {
		if what := logixTypeWords[strings.ToUpper(was)]; what != "" {
			return fmt.Sprintf("%s: on the controller this would be called %s, which is %s of Logix's own; give it another name", name, strings.ToUpper(was), what)
		}
	}
	return ""
}

// SameLogixName is why two of a project's tags cannot both be written: they
// are one tag on the controller.
func SameLogixName(a, b, logix string) string {
	if b < a {
		a, b = b, a
	}
	return fmt.Sprintf("tags %s and %s are both the controller's %s: rename one of them, or remove it", a, b, logix)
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
			m.Name, m.DataType, m.host = l5x.LogixName(m.Name), l5x.LogixName(m.DataType), l5x.LogixName(m.host)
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
		a.Lines = logixLines(a.Lines)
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
		if why := typeNameWhy(t.Name); why != "" {
			lw.diag(ruleName, t.Line, "", "type %s", why)
		}
	}
	for _, u := range lw.writtenTypes() {
		if why := typeNameWhy(u.Name); why != "" {
			lw.diag(ruleName, u.Line, "", "type %s", why)
		}
	}
	lineOf := func(name string) int { return lw.vars[strings.ToLower(name)].Line }
	for _, a := range lw.aoiOrder {
		if why := typeNameWhy(a.Name); why != "" {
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
				lw.diag(ruleName, t.Line, "", "%s", SameLogixName(prev.Name, t.Name, l5x.LogixName(t.Name)))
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
	said := map[string]bool{}
	l5x.EachIdent(text, true, func(name string, member bool) {
		was := l5x.LogixName(name)
		if member || was == name || said[strings.ToLower(name)] || !logixSTWords[strings.ToUpper(was)] {
			return
		}
		said[strings.ToLower(name)] = true
		lw.diag(ruleName, lineOf(name), "", "%s: on the controller this would be called %s, which Logix's structured text reads as a word of its own, and %s names it in structured text; give it another name", name, was, where)
	})
}

func sortedStrTypes(m map[string]*strType) []*strType {
	out := make([]*strType, 0, len(m))
	for _, t := range m {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
