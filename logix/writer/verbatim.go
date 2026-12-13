package writer

import (
	"fmt"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
)

// A rung kept as Logix text (@logix verbatim, lang/ld/verbatim.go): an
// import keeps a rung it cannot carry as its text, and the writer sends
// that text back unchanged. Nautilus never runs it; every analysis takes
// each of its operands as read and written.
//
// The text names tags by their nautilus names, as the import renamed them
// (a promoted program tag is <Program>_<Tag>, which programTagsBack
// renames back like every other rung's). Before it goes out, the tags its
// text names must be exactly the pragma's operands, each a declared
// variable, and it may name no rack point: a hand edit of either, or a
// rename of a variable the text names, is refused, never written as text
// that no longer says what the program means.

// ruleVerbatimOperands refuses a verbatim rung whose text and operands
// disagree. An error: no pragma switches it off.
const ruleVerbatimOperands = "logix/verbatim-operands"

func (lw *lowered) verbatimRung(r ld.Rung, notes string) {
	v := r.Verbatim
	if v.Vendor != "" && v.Vendor != "logix" {
		lw.diag(ruleVerbatimOperands, r.Line, r.Name, "rung %s is kept as %s text, which a Logix controller does not run", r.Name, v.Vendor)
		return
	}
	text := strings.TrimSuffix(strings.TrimSpace(v.Text), ";")
	refs, err := l5x.RungOperands(text + ";")
	if err != nil {
		lw.diag(ruleVerbatimOperands, r.Line, r.Name, "rung %s is kept as Logix text that does not parse as a rung (%v)", r.Name, err)
		return
	}
	if len(refs.Modules) > 0 {
		lw.diag(ruleVerbatimOperands, r.Line, r.Name, "rung %s's Logix text names rack point %s; name it through an alias tag", r.Name, refs.Modules[0])
		return
	}
	if !l5x.SameNames(refs.Tags, v.Operands) {
		lw.diag(ruleVerbatimOperands, r.Line, r.Name, "rung %s's Logix text names %s, and its operands are %s; they must be the same names", r.Name, nameList(refs.Tags), nameList(v.Operands))
		return
	}
	for _, name := range refs.Tags {
		v, ok := lw.vars[strings.ToLower(name)]
		if !ok {
			lw.diag(ruleVerbatimOperands, r.Line, r.Name, "rung %s's Logix text names %s, which is not a declared variable", r.Name, name)
			return
		}
		if kind := verbatimInstanceKind(v.Type); kind != "" {
			lw.diag(ruleVerbatimOperands, r.Line, r.Name, "rung %s's Logix text names %s, a %s instance: its preset and state go out only with a rung that calls it as a block, never in kept text", r.Name, name, kind)
			return
		}
	}
	lw.verbatimWarn(r)
	lw.rungs = append(lw.rungs, rungOut{Text: text, Comment: rungComment(notes, v.Comment), Source: r.Name, Line: r.Line})
}

// verbatimInstanceKind is the Logix kind (TIMER, COUNTER, MESSAGE) of a
// variable of type typ, or of its elements, when it is a timer, counter
// or MSG instance; "" otherwise. Kept text never names one: the import
// keeps such a rung as a comment (importer/rung.go), and a hand-written
// one would send the instance out with no preset (a TON done at once).
func verbatimInstanceKind(typ string) string {
	typ = strings.ToUpper(strings.TrimSpace(typ))
	if j := strings.LastIndex(typ, " OF "); strings.HasPrefix(typ, "ARRAY") && j >= 0 {
		typ = strings.TrimSpace(typ[j+4:])
	}
	switch typ {
	case "TON", "TOF", "TONR", "TP", "RTO", "TIMER", "FBD_TIMER":
		return "TIMER"
	case "CTU", "CTD", "CTUD", "COUNTER", "FBD_COUNTER":
		return "COUNTER"
	case "READ", "WRITE", "MESSAGE":
		return "MESSAGE"
	}
	if k := blockTypes[typ]; k != "" {
		return k
	}
	return ""
}

func nameList(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	return "'" + strings.Join(names, ", ") + "'"
}

// verbatimWarn says once per rung that it goes out as kept: written, never
// run or simulated by nautilus.
func (lw *lowered) verbatimWarn(r ld.Rung) {
	if lw.opts.Quiet[ruleVerbatimRung] || allowed(lw.allows, ruleVerbatimRung, r.Line) {
		return
	}
	top := lw.top()
	msg := fmt.Sprintf("rung %s is kept as Logix text (@logix verbatim: %s): it is written back unchanged, and nautilus does not run or simulate it", r.Name, r.Verbatim.Reason)
	line := r.Line
	if lw != top {
		msg = fmt.Sprintf("block %s, line %d of its source: %s", lw.opts.Program, r.Line, msg)
		line = 0
	}
	top.warns = append(top.warns, Diag{Rule: ruleVerbatimRung, Line: line, Rung: r.Name, Message: msg})
	if top.opts.Warn != nil {
		top.opts.Warn(tagged(ruleVerbatimRung, msg))
	}
}
