package importer

import (
	"fmt"
	"slices"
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
	// named are the tags some rung of the scope names at all.
	named map[string]bool
}

func newLostSeen() *lostSeen {
	return &lostSeen{run: map[string]map[int]bool{}, skip: map[string]bool{}, named: map[string]bool{}}
}

func (s *lostSeen) add(o *lostSeen) {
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
	for k := range o.named {
		s.named[k] = true
	}
}

// seenIn reads the routines of one program: its ladder's calls, and the text
// of its other routines.
func seenIn(routines []*l5x.Routine, tags []string) *lostSeen {
	s := newLostSeen()
	var text, rungs strings.Builder
	for _, r := range routines {
		if r.Type != "RLL" {
			text.WriteString(strings.ToLower(r.Text + string(r.Raw)))
			continue
		}
		for _, rg := range r.Rungs {
			rungs.WriteString(strings.ToLower(rg.Text) + "\n")
			terms, err := l5x.ParseRung(rg.Text)
			if err != nil {
				text.WriteString(strings.ToLower(rg.Text))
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
	all := text.String()
	for _, t := range tags {
		if strings.Contains(all, strings.ToLower(t)) {
			s.skip[strings.ToLower(t)] = true
		}
		if strings.Contains(rungs.String(), strings.ToLower(t)) {
			s.named[strings.ToLower(t)] = true
		}
	}
	return s
}

// noteLostPresets notes each program and controller TIMER or COUNTER tag
// whose export values have no carrier. Run after the programs are imported.
func (im *importer) noteLostPresets() {
	c := im.file.Controller
	ctrlNames := make([]string, 0, len(c.Tags))
	for _, t := range c.Tags {
		ctrlNames = append(ctrlNames, t.Name)
	}
	ctrlSeen := newLostSeen()
	for _, prog := range c.Programs {
		if len(im.selected) > 0 && !im.selected[strings.ToLower(prog.Name)] {
			continue
		}
		s := seenIn(prog.Routines, append(slices.Clone(ctrlNames), lostTagNames(prog.Tags)...))
		for _, t := range prog.Tags {
			im.noteLostIn(prog.Name, t, s, false)
		}
		// A program tag of the same name hides the controller's.
		for _, t := range prog.Tags {
			delete(s.run, strings.ToLower(t.Name))
			delete(s.skip, strings.ToLower(t.Name))
		}
		ctrlSeen.add(s)
	}
	// An Add-On Instruction's locals: the default each new instance starts
	// with, carried the same way (a call in the instruction's logic binds it).
	for _, a := range c.AOIs {
		if im.aois[strings.ToLower(a.Name)] != a {
			continue // not imported
		}
		s := seenIn(a.Routines, lostTagNames(a.LocalTags))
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

func lostTagNames(tags []*l5x.Tag) []string {
	out := make([]string, len(tags))
	for i, t := range tags {
		out[i] = t.Name
	}
	return out
}

// noteLostIn notes one tag. scope is the program's name, "" for a controller
// tag; aoi says it is an Add-On Instruction's local.
func (im *importer) noteLostIn(scope string, t *l5x.Tag, s *lostSeen, aoi bool) {
	dt := strings.ToUpper(t.DataType)
	if t.AliasFor != "" || (dt != "TIMER" && dt != "COUNTER") {
		return
	}
	k := strings.ToLower(t.Name)
	if s.skip[k] {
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
	if scope == "" && len(run) == 0 && !s.named[k] {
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
		parts = append(parts, "PRE"+strings.Join(pre, ", ")+" ("+why+")")
	}
	if len(acc) > 0 {
		parts = append(parts, "ACC"+strings.Join(acc, ", ")+" (a counter's count is state no call carries)")
	}
	then := "so a write gives the controller 0"
	if aoi {
		then = "so each new instance starts with 0"
	}
	im.proj.note(scope, -1, "init", t.Name+" ("+logixTypeOf(t)+"): the export's "+strings.Join(parts, "; ")+" is not carried, "+then)
}
