package l5x

import (
	"fmt"
	"sort"
	"strings"
)

// The logic-only view of an export, for drift (docs/design/logix-authoring.md
// §5.7). Normalize answers "is this the same export?", which is the right
// question for a project file. A RUNNING controller's export is never the
// same: its tag values move every scan. Drift against a controller asks a
// narrower question — is the LOGIC the same? — and that is: the programs,
// their routines, every rung's text and comment, and every tag's name,
// scope, type and shape. Never a value.

// Logic is what a controller runs, with no values in it.
type Logic struct {
	Tags     map[string]string // "<scope>/<name>" → "<DataType>[dims]"
	Routines map[string]*RoutineLogic
}

// RoutineLogic is one routine's body, keyed "Program/Routine".
type RoutineLogic struct {
	Type  string
	Rungs []Rung // RLL: Text and Comment are compared
	Text  string // ST
	// FBD is an FBD routine's sheets, elements and wires (fbdlogic.go),
	// without Studio's IDs and element order.
	FBD string
}

// routineLogic is one routine's logic view.
func routineLogic(r *Routine) *RoutineLogic {
	l := &RoutineLogic{Type: r.Type, Rungs: r.Rungs, Text: r.Text}
	if isFBDBody(r) {
		l.FBD = fbdLogic(r)
	}
	return l
}

// LogicOf extracts the logic-only view.
func LogicOf(f *File) *Logic {
	l := &Logic{Tags: map[string]string{}, Routines: map[string]*RoutineLogic{}}
	if f == nil || f.Controller == nil {
		return l
	}
	addTag := func(scope string, t *Tag) {
		shape := t.DataType
		if t.Dimensions != "" {
			shape += "[" + t.Dimensions + "]"
		}
		if t.TagType == "Alias" || t.AliasFor != "" {
			// An alias is its target (#1700): a retarget is a tag
			// difference, as an alias that became a base tag is.
			shape = aliasShape + strings.Join(strings.Fields(t.AliasFor), "")
		}
		l.Tags[scope+"/"+t.Name] = shape
	}
	for _, t := range f.Controller.Tags {
		addTag("", t)
	}
	for _, p := range f.Controller.Programs {
		for _, t := range p.Tags {
			addTag(p.Name, t)
		}
		for _, r := range p.Routines {
			l.Routines[p.Name+"/"+r.Name] = routineLogic(r)
		}
	}
	// An Add-On Instruction is logic too: its interface as "tags" under
	// the AOI: scope and its routines beside the programs'. A changed
	// block is a changed controller, and deploy treats both kinds of
	// difference as structural.
	for _, a := range f.Controller.AOIs {
		for _, p := range a.Parameters {
			shape := p.DataType + " " + p.Usage
			if p.Dimension > 0 {
				shape = fmt.Sprintf("%s[%d] %s", p.DataType, p.Dimension, p.Usage)
			}
			l.Tags["AOI:"+a.Name+"/"+p.Name] = shape
		}
		for _, t := range a.LocalTags {
			addTag("AOI:"+a.Name, t)
		}
		for _, r := range a.Routines {
			l.Routines["AOI:"+a.Name+"/"+r.Name] = routineLogic(r)
		}
	}
	return l
}

// aliasShape starts an alias tag's shape: "alias of Local:1:I.Data.3".
const aliasShape = "alias of "

// sameShape compares two tag shapes. An alias's target is compared
// without regard to case, as Logix names are.
func sameShape(a, b string) bool {
	if strings.HasPrefix(a, aliasShape) && strings.HasPrefix(b, aliasShape) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// LogicDiff lists every logic difference between two exports, in the
// words an engineer needs: which tag, which rung, what each side has.
// Empty means the same logic.
func LogicDiff(a, b *Logic) []string {
	d, _ := logicDiff(a, b, false)
	return d
}

// LogicDiffRead is LogicDiff for a read-back after a send: an ST body that
// differs in comments or layout alone, with the same code (STSameCode), is
// no difference, as `naut logix diff` judges it (EQUIVALENT-TEXT); notes
// names each such routine. Any difference in the code itself, and text
// that does not read, stays a difference.
func LogicDiffRead(a, b *Logic) (diffs, notes []string) {
	return logicDiff(a, b, true)
}

func logicDiff(a, b *Logic, readBack bool) (out, notes []string) {
	for _, k := range sortedTagKeys(a.Tags, b.Tags) {
		av, aok := a.Tags[k]
		bv, bok := b.Tags[k]
		switch {
		case !bok:
			out = append(out, fmt.Sprintf("tag %s (%s): only on the first side", tagLabel(k), av))
		case !aok:
			out = append(out, fmt.Sprintf("tag %s (%s): only on the second side", tagLabel(k), bv))
		case !sameShape(av, bv):
			out = append(out, fmt.Sprintf("tag %s: %s vs %s", tagLabel(k), av, bv))
		}
	}
	for _, k := range sortedRoutineKeys(a.Routines, b.Routines) {
		ar, aok := a.Routines[k]
		br, bok := b.Routines[k]
		switch {
		case !bok:
			out = append(out, fmt.Sprintf("routine %s: only on the first side", k))
			continue
		case !aok:
			out = append(out, fmt.Sprintf("routine %s: only on the second side", k))
			continue
		}
		if ar.Type != br.Type {
			out = append(out, fmt.Sprintf("routine %s: %s vs %s", k, ar.Type, br.Type))
			continue
		}
		if ar.Text != br.Text {
			if readBack && STSameCode(ar.Text, br.Text) {
				notes = append(notes, fmt.Sprintf("routine %s: its comments or layout came back changed (the code is the same)", k))
			} else {
				out = append(out, fmt.Sprintf("routine %s: ST body differs", k))
			}
		}
		if fbdFold(ar.FBD) != fbdFold(br.FBD) {
			out = append(out, fbdDiff(k, ar.FBD, br.FBD)...)
		}
		n := len(ar.Rungs)
		if len(br.Rungs) != n {
			out = append(out, fmt.Sprintf("routine %s: %s vs %d", k, rungCount(n), len(br.Rungs)))
			if len(br.Rungs) < n {
				n = len(br.Rungs)
			}
		}
		for i := 0; i < n; i++ {
			x, y := ar.Rungs[i], br.Rungs[i]
			if x.Text != y.Text {
				out = append(out, fmt.Sprintf("routine %s rung %d:\n    %s\n    %s", k, i, x.Text, y.Text))
			} else if x.Comment != y.Comment {
				out = append(out, fmt.Sprintf("routine %s rung %d: comment differs", k, i))
			}
		}
	}
	return out, notes
}

func tagLabel(k string) string {
	scope, name, _ := strings.Cut(k, "/")
	if scope == "" {
		return name
	}
	return scope + "." + name
}

func sortedTagKeys(a, b map[string]string) []string {
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedRoutineKeys(a, b map[string]*RoutineLogic) []string {
	seen := map[string]bool{}
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// rungCount is "1 rung" or "n rungs".
func rungCount(n int) string {
	if n == 1 {
		return "1 rung"
	}
	return fmt.Sprintf("%d rungs", n)
}
