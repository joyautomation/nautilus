package writer

import (
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/lint"
)

// warningRules are the Siemens target's rules that warn: the writer
// writes the construct, and the CPU can behave differently from nautilus.
// An `(* @allow <rule>: reason *)` pragma switches one off over its scope
// (the line, the POU or the file it sits in), and a project's
// check.disable switches it off everywhere. Every other siemens/ rule is
// an error, a construct the writer cannot write, and nothing switches it
// off.
var warningRules = map[string]bool{
	"siemens/divergence": true,
	ConversionRangeRule:  true,
	TimeRangeRule:        true,
	StringLengthRule:     true,
	StringParseRule:      true,
	PairStateRule:        true,
}

// IsWarningRule says whether id is one of the Siemens target's warning
// rules, which check.disable or an @allow pragma switches off.
func IsWarningRule(id string) bool { return warningRules[strings.ToLower(id)] }

// WarningRules lists the warning rules, sorted.
func WarningRules() []string {
	ids := make([]string, 0, len(warningRules))
	for id := range warningRules {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// allowWarnings drops the warnings an @allow pragma in their program's
// source switches off, and adds one on each pragma that names a siemens/
// ID it cannot switch off (an error rule, or no rule at all).
func allowWarnings(programs []Program, ws []Diag) (kept, silenced []Diag) {
	allows := map[string][]lint.TargetAllow{}
	var notes []Diag
	for _, p := range programs {
		for _, a := range lint.TargetAllows(p.Source) {
			allows[p.Path] = append(allows[p.Path], a)
			for _, id := range a.IDs {
				if strings.HasPrefix(id.ID, "siemens/") && !warningRules[id.ID] {
					notes = append(notes, Diag{Rule: lint.PragmaRule, Path: p.Path, Line: id.Line,
						Message: "@allow " + id.ID + ": " + id.ID + " is not a Siemens target warning, so this pragma switches nothing off (an error cannot be: the writer cannot write what it reports); the warnings it can switch off are " + strings.Join(WarningRules(), ", ")})
				}
			}
		}
	}
	for _, w := range ws {
		if why, ok := lint.AllowedBy(allows[w.Path], w.Rule, w.Line); ok && warningRules[w.Rule] {
			w.Reason = why
			silenced = append(silenced, w)
			continue
		}
		kept = append(kept, w)
	}
	return append(kept, notes...), silenced
}
