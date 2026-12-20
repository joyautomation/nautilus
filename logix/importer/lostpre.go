package importer

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A TIMER or COUNTER tag's PRE (and a counter's ACC) is carried where a call
// binds it: each TON, TOF or CTU runs on the PRE its element has in the
// export (presetOf), so an element a rung runs at a literal index keeps its
// PRE. An element no rung runs (one only read, or one nothing names) has no
// call to carry it, and a program's TIMER is a VAR of its program, which
// starts at zero: the write gave the controller 0 for it, silently. A counter's
// ACC is state no call carries either. (A TON's ACC is recomputed, and an
// RTO or CTD is not imported at all, so neither is said here.)
//
// noteLostPresets says what is not carried, one note per tag, naming the
// elements, so the loss is read from the import and not found by a diff.

// lostSeen is what the ladder of a scope runs: per tag (lower-cased base
// name), the literal elements a TON, TOF or CTU runs (-1 for the tag
// itself), and tags a call runs at a computed index or that a text routine
// names, which are not judged here (the first is refused loudly, #2009; the
// second is lowered elsewhere).
type lostSeen struct {
	run  map[string]map[int]bool
	skip map[string]bool
	// textIds and rungIds are the identifiers (lower-cased, whole) of the
	// scope's text routines and of its ladder: a tag a text routine names is
	// not judged, one no rung names at all is not created by a write.
	textIds, rungIds map[string]bool
	// blind: a source-protected routine may run any tag of the scope, which
	// no count of what the readable ladder runs can rule out: nothing is
	// judged unrun.
	blind bool
}

func newLostSeen() *lostSeen {
	return &lostSeen{run: map[string]map[int]bool{}, skip: map[string]bool{}, textIds: map[string]bool{}, rungIds: map[string]bool{}}
}

func (s *lostSeen) add(o *lostSeen) {
	s.blind = s.blind || o.blind
	for k, m := range o.run {
		if s.run[k] == nil {
			s.run[k] = map[int]bool{}
		}
		for i := range m {
			s.run[k][i] = true
		}
	}
	for k := range o.skip {
		s.skip[k] = true
	}
	for k := range o.textIds {
		s.textIds[k] = true
	}
	for k := range o.rungIds {
		s.rungIds[k] = true
	}
}

// seenIn reads the routines of one program: its ladder's calls, and the text
// of its other routines.
func seenIn(routines []*l5x.Routine) *lostSeen {
	s := newLostSeen()
	for _, r := range routines {
		if r.Type != "RLL" {
			addIdents(s.textIds, r.Text+" "+string(r.Raw))
			continue
		}
		for _, rg := range r.Rungs {
			addIdents(s.rungIds, rg.Text)
			terms, err := l5x.ParseRung(rg.Text)
			if err != nil {
				addIdents(s.textIds, rg.Text)
				continue
			}
			walkTerms(terms, func(in *l5x.Instr) {
				switch strings.ToUpper(in.Mnemonic) {
				case "TON", "TOF", "CTU":
				default:
					return
				}
				if len(in.Args) == 0 {
					return
				}
				inst := strings.TrimSpace(in.Args[0])
				k := strings.ToLower(baseOf(inst))
				idx := -1
				if rest := inst[len(baseOf(inst)):]; rest != "" {
					var n int
					if c, err := fmt.Sscanf(rest, "[%d]", &n); err != nil || c != 1 || rest != fmt.Sprintf("[%d]", n) {
						s.skip[k] = true
						return
					}
					idx = n
				}
				if s.run[k] == nil {
					s.run[k] = map[int]bool{}
				}
				s.run[k][idx] = true
			})
		}
	}
	return s
}

// noteLostPresets notes each program and controller TIMER or COUNTER tag
// whose export values have no carrier. Run after the programs are imported.
func (im *importer) noteLostPresets() {
	c := im.file.Controller
	ctrlSeen := newLostSeen()
	ctrlSeen.blind = im.hidden("")
	for _, prog := range c.Programs {
		if len(im.selected) > 0 && !im.selected[strings.ToLower(prog.Name)] {
			continue
		}
		s := seenIn(prog.Routines)
		s.blind = im.hidden(prog.Name)
		for _, t := range prog.Tags {
			if im.starts[prog.Name][strings.ToLower(t.Name)] && strings.EqualFold(t.DataType, "TIMER") {
				continue // a tag of the project with the timer's init: nothing is lost
			}
			im.noteLostIn(prog.Name, t, s, false)
		}
		// A program tag of the same name hides the controller's.
		for _, t := range prog.Tags {
			delete(s.run, strings.ToLower(t.Name))
			delete(s.skip, strings.ToLower(t.Name))
			delete(s.textIds, strings.ToLower(t.Name))
			delete(s.rungIds, strings.ToLower(t.Name))
		}
		ctrlSeen.add(s)
	}
	// An Add-On Instruction's locals: the default each new instance starts
	// with, carried the same way (a call in the instruction's logic binds it).
	for _, a := range c.AOIs {
		if im.aois[strings.ToLower(a.Name)] != a {
			continue // not imported
		}
		s := seenIn(a.Routines)
		for _, t := range a.LocalTags {
			im.noteLostIn(a.Name, t, s, true)
		}
	}
	for _, t := range c.Tags {
		if !t.Constant {
			im.noteLostIn("", t, ctrlSeen, false)
		}
	}
}

// addIdents adds the identifiers of a text to the set, whole and lower-cased.
func addIdents(set map[string]bool, text string) {
	for _, w := range lostIdentRe.FindAllString(text, -1) {
		set[strings.ToLower(w)] = true
	}
}

var lostIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// listed is up to the first lostShown items of a long list, then how many more.
func listed(items []string) string {
	const lostShown = 8
	if len(items) <= lostShown {
		return strings.Join(items, ", ")
	}
	return strings.Join(items[:lostShown], ", ") + fmt.Sprintf(" and %d more", len(items)-lostShown)
}

// noteLostIn notes one tag. scope is the program's name, "" for a controller
// tag; aoi says it is an Add-On Instruction's local.
func (im *importer) noteLostIn(scope string, t *l5x.Tag, s *lostSeen, aoi bool) {
	dt := strings.ToUpper(t.DataType)
	if t.AliasFor != "" || (dt != "TIMER" && dt != "COUNTER") {
		return
	}
	k := strings.ToLower(t.Name)
	if s.skip[k] || s.textIds[k] {
		return
	}
	var elems []any
	array := t.Dimensions != ""
	switch {
	case !array:
		elems = []any{t.Value}
	case strings.ContainsAny(t.Dimensions, " ,"):
		return // two dimensions: no nautilus declaration, noted as before
	default:
		var ok bool
		if elems, ok = t.Value.([]any); !ok {
			return
		}
	}
	run := s.run[k]
	if scope == "" && len(run) == 0 && !s.rungIds[k] {
		return // no rung names it at controller scope: the tag is not created, and the import says so
	}
	member := func(v any, name string) int64 {
		m, _ := v.(map[string]any)
		for n, x := range m {
			if strings.EqualFold(n, name) {
				if i, ok := x.(int64); ok {
					return i
				}
			}
		}
		return 0
	}
	var pre, acc []string
	for i, e := range elems {
		at := ""
		if array {
			at = fmt.Sprintf("[%d]", i)
		}
		carried := run[i]
		if !array {
			carried = run[-1]
		}
		if v := member(e, "PRE"); v != 0 && !carried {
			pre = append(pre, fmt.Sprintf("%s=%d", at, v))
		}
		if v := member(e, "ACC"); v != 0 && dt == "COUNTER" {
			acc = append(acc, fmt.Sprintf("%s=%d", at, v))
		}
	}
	if len(pre) == 0 && len(acc) == 0 {
		return
	}
	var parts []string
	if len(pre) > 0 {
		why := "no TON, TOF or CTU runs it"
		if array {
			why = "no TON, TOF or CTU runs that element"
			if len(pre) > 1 {
				why = "no TON, TOF or CTU runs those elements"
			}
		}
		if s.blind {
			// the readable ladder does not; a source-protected routine may
			why = strings.Replace(why, "no TON", "no readable TON", 1) + ", but a source-protected routine may"
		}
		parts = append(parts, "PRE"+listed(pre)+" ("+why+")")
	}
	if len(acc) > 0 {
		parts = append(parts, "ACC"+listed(acc)+" (a counter's count is state no call carries)")
	}
	then := "so a write gives the controller 0"
	if aoi {
		then = "so each new instance starts with 0"
	}
	carried := " is not carried, "
	if s.blind && !aoi {
		// the tags file has the value, and a write onto an upload leaves the tag alone
		carried, then = " is in the tags file, no call of nautilus runs it, ", "and a write onto an upload keeps the tag as the controller has it"
	}
	im.proj.note(scope, -1, "init", t.Name+" ("+logixTypeOf(t)+"): the export's "+strings.Join(parts, "; ")+carried+then)
}
