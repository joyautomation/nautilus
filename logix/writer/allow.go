package writer

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/lint"
)

// warningRules are the Logix target's rules that warn: the writer writes
// the construct, just not as nautilus would. An `(* @allow <rule>: reason
// *)` pragma switches one off over its scope (the POU it sits in, as for
// a structure rule). Every other rule is an error, a construct the writer
// cannot write, and no pragma switches it off.
var warningRules = map[string]bool{
	PairStateRule:   true,
	LocalModuleRule: true,
	RestartRule:     true,
	STSourceRule:    true,
	// Project-level, naut check (#1795): check.disable only.
	DownloadsNoAgentRule:   true,
	DownloadsNoSerialRule:  true,
	DefinitionsRefusedRule: true,
	TagDataUnkeptRule:      true,
	// A tag left out of a write of every tag, the project's as a whole.
	TagNotWrittenRule: true,
	// Two aliases of one input point: legal on Logix, and in imported
	// controllers; two of one output point is logix/alias-shared, an error.
	AliasSharedInputRule: true,
	// A string instruction's edge behaviour, not measured (#1842).
	StringUnmeasuredRule: true,
	// A rung kept as Logix text: written back as it is, never run by
	// nautilus (verbatim.go).
	ruleVerbatimRung: true,
	// A counter's reset: RES with no reset to write.
	ruleResetUnused: true,
}

// IsWarningRule says whether id is one of the target's warning rules,
// which a project's check.disable or a POU's @allow switches off; known
// says whether it is a rule of the target at all (an error otherwise).
func IsWarningRule(id string) (warning, known bool) {
	id = strings.ToLower(id)
	return warningRules[id], isRule(id)
}

// WarningRules lists the warning rules, sorted.
func WarningRules() []string { return warningIDs() }

// tagged is a warning's text as Options.Warn hands it on: the message,
// then its rule, as naut check prints a diagnostic.
func tagged(rule, msg string) string { return msg + " [" + rule + "]" }

// logixAllows reads the @allow pragmas in src for the Logix target: the
// ones that switch a warning off, and a warning on each ID a pragma names
// that it cannot switch off (an error rule, or no Logix rule at all).
func logixAllows(src string) (allows []lint.TargetAllow, notes []Diag) {
	for _, a := range lint.TargetAllows(src) {
		for _, id := range a.IDs {
			if !strings.HasPrefix(id.ID, "logix/") || warningRules[id.ID] {
				continue
			}
			msg := "@allow " + id.ID + ": "
			if isRule(id.ID) {
				msg += id.ID + " is an error, not a warning, so this pragma does not switch it off: the writer cannot write what it reports; change the construct"
			} else {
				msg += id.ID + " is not a Logix target rule, so this pragma switches nothing off"
				if ids := warningIDs(); len(ids) > 0 {
					msg += "; the warnings it can switch off are " + strings.Join(ids, ", ")
				} else {
					msg += "; the Logix target has no warning to switch off"
				}
			}
			notes = append(notes, Diag{Rule: lint.PragmaRule, Line: id.Line, Message: msg})
		}
		allows = append(allows, a)
	}
	return allows, notes
}

// switchedOff says whether the project (Options.Quiet) or a pragma over
// line switches the warning rule off, and the pragma's reason.
func switchedOff(opts Options, allows []lint.TargetAllow, rule string, line int) (why string, off bool) {
	if warningRules[rule] {
		why, off = lint.AllowedBy(allows, rule, line)
	}
	return why, off || opts.Quiet[rule]
}

// addWarning is the one way a warning of the target is recorded: given, or
// marked switched off (so naut check can list it) and not handed to
// Options.Warn. line is where a pragma would cover it, which is not d.Line
// for a warning about a library block.
func addWarning(warns *[]Diag, opts Options, allows []lint.TargetAllow, line int, d Diag) {
	d.Why, d.Off = switchedOff(opts, allows, d.Rule, line)
	*warns = append(*warns, d)
	if !d.Off && opts.Warn != nil {
		opts.Warn(tagged(d.Rule, d.Message))
	}
}

func isRule(id string) bool {
	for _, r := range Rules {
		if r.ID == id {
			return true
		}
	}
	return false
}

func warningIDs() []string {
	ids := make([]string, 0, len(warningRules))
	for id := range warningRules {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// blockAllows reads a block's @allow pragmas from its own source, and
// reports a pragma there that switches nothing off as the program's
// pragmas are reported: as a warning, naming the block and its line.
func (lw *lowered) blockAllows(name, src string) {
	allows, notes := logixAllows(src)
	lw.allows = allows
	top := lw.top()
	for _, n := range notes {
		msg := fmt.Sprintf("block %s, line %d of its source: %s", name, n.Line, n.Message)
		if top.noted == nil {
			top.noted = map[string]bool{}
		}
		if top.noted[msg] {
			continue
		}
		top.noted[msg] = true
		addWarning(&top.warns, top.opts, nil, 0, Diag{Rule: n.Rule, Message: msg})
	}
}
