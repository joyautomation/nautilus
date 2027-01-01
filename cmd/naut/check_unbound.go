package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/writable"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/lint"
)

// What keeps tags/declared-unbound quiet for one tag, besides a program, a
// screen or an alarm (#2188): a writable list that opens it to an outside
// writer, or an @allow pragma in a comment on its own entry.

const unboundRule = "tags/declared-unbound"

// writerOpens reports whether a pattern of ps opens the tag or member at path,
// of type t (nil for a scalar), or anything below it. elements also walks
// an array's elements, which an OPC UA client writes and a Sparkplug
// command does not.
func writerOpens(ps writable.Patterns, path string, t *ir.Type, elements bool) bool {
	if len(ps) == 0 {
		return false
	}
	if ps.Allows(path) {
		return true
	}
	switch {
	case t == nil:
	case t.Kind == ir.TypeStruct && t.Struct != nil:
		for _, f := range t.Struct.Fields {
			if writerOpens(ps, path+"."+f.Name, f.Type, elements) {
				return true
			}
		}
	case t.Kind == ir.TypeArray && elements:
		for i := range t.ArrLen {
			if writerOpens(ps, fmt.Sprintf("%s[%d]", path, t.ArrLoBound+i), t.Elem, elements) {
				return true
			}
		}
	}
	return false
}

// entryAllows reads the @allow pragmas in the comment on one tag's entry:
// which of the rules a tag's entry can switch off are switched off, and what
// is wrong with them (as for a pragma in a program: no reason still takes
// effect).
// allowed holds each switched-off rule's reason.
func entryAllows(comment string) (allowed map[string]string, notes []lint.Finding) {
	if !strings.Contains(comment, "@allow") {
		return nil, nil
	}
	allowed = map[string]string{}
	notes = lint.ReasonFindings(comment)
	for _, a := range lint.TargetAllows(comment) {
		for _, t := range a.IDs {
			if t.ID == unboundRule || t.ID == bareTimeRule || t.ID == unreadMemberRule {
				if allowed[t.ID] == "" {
					allowed[t.ID] = a.Why
				}
				continue
			}
			notes = append(notes, lint.Finding{Rule: lint.PragmaRule, Message: fmt.Sprintf(
				"@allow %s: on a tag's entry only %s, %s and %s can be switched off, so this pragma switches nothing off", t.ID, unboundRule, bareTimeRule, unreadMemberRule)})
		}
	}
	return allowed, slices.Clip(notes)
}
