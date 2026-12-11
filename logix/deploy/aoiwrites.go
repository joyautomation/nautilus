package deploy

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/stmap"
	"github.com/joyautomation/nautilus/logix/writer"
)

func init() {
	for name, p := range stmap.Procs {
		rllWrites[name] = []int{p.Args - 1}
	}
}

// A stored setting on an Add-On Instruction parameter that the
// instruction's own logic writes cannot hold: the next scan overwrites it.
// The plan's token carries the controller's value of every setting the
// source states, so such a value moves between the plan and its
// confirmation and the plan could never be confirmed; and the
// post-download settings check would report the setting as not held.
// The download refuses it by name instead (#1762 b).

// rllWrites is the 0-based operands each ladder instruction writes, for
// the instructions nautilus emits or has met in real exports
// (writer.Mnemonics, writer.CorpusVocabulary) and their classic
// spellings. An empty list reads every operand. An instruction not in the
// table counts as writing every operand: a false refusal is an annoyance,
// a miss is a plan that cannot be confirmed.
var rllWrites = map[string][]int{
	// Inputs and comparisons: read only.
	"XIC": {}, "XIO": {},
	"EQ": {}, "NE": {}, "GT": {}, "GE": {}, "LT": {}, "LE": {},
	"EQU": {}, "NEQ": {}, "GRT": {}, "GEQ": {}, "LES": {}, "LEQ": {},
	"LIM": {}, "MEQ": {}, "CMP": {},
	"NOP": {}, "JMP": {}, "LBL": {}, "TND": {}, "AFI": {}, "MCR": {},
	// Coils and one-shots: the bit, and a one-shot's storage bit.
	"OTE": {0}, "OTL": {0}, "OTU": {0},
	"ONS": {0}, "OSR": {0, 1}, "OSF": {0, 1},
	// Timers and counters write their structure; RES resets one.
	"TON": {0}, "TOF": {0}, "RTO": {0}, "CTU": {0}, "CTD": {0}, "RES": {0},
	// Data: the destination.
	"MOV": {1}, "MOVE": {1}, "CLR": {0}, "CPT": {0},
	"ADD": {2}, "SUB": {2}, "MUL": {2}, "DIV": {2}, "MOD": {2},
	"ABS": {1}, "NEG": {1}, "SQR": {1},
	"COP": {1}, "CPS": {1}, "FLL": {1},
	"BTD": {2},
	// The string instructions write their last operand (logix/stmap).
	"GSV": {3}, "SSV": {},
	"MSG": {0},
}

// operandBase is the tag an operand names: "P" for P, P.3, P.Sub, P[2].
var operandBase = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)`)

func namesBase(operand, name string) bool {
	m := operandBase.FindStringSubmatch(operand)
	return m != nil && strings.EqualFold(m[1], name)
}

// aoiWrites says whether a's own logic writes parameter param, and the
// routine that does ("" for an Output, which the instruction produces).
func aoiWrites(a *l5x.AddOnInstruction, param string) (string, bool) {
	for _, p := range a.Parameters {
		if strings.EqualFold(p.Name, param) && strings.EqualFold(p.Usage, "Output") {
			return "", true
		}
	}
	for _, r := range a.Routines {
		if routineWrites(r, param) {
			return r.Name, true
		}
	}
	return "", false
}

// routineWrites says whether routine r writes tag name.
func routineWrites(r *l5x.Routine, name string) bool {
	switch strings.ToUpper(r.Type) {
	case "RLL":
		for _, g := range r.Rungs {
			if rungWrites(g.Text, name) {
				return true
			}
		}
		return false
	case "ST":
		return stWrites(r.Text, name)
	case "FBD":
		body, err := l5x.ParseFBD(r)
		if err != nil {
			return mentions(r.Raw, name)
		}
		for _, sh := range body.Sheets {
			for _, el := range sh.Elements {
				switch el.Kind {
				case "IRef", "ICon", "OCon", "TextBox":
				default:
					// An ORef writes its operand; a block or an
					// instruction writes its backing tag.
					if namesBase(el.Operand, name) {
						return true
					}
				}
			}
		}
		return false
	}
	// SFC or a body this does not read: any mention counts.
	return mentions(r.Raw, name) || stWrites(r.Text, name) || rungsMention(r.Rungs, name)
}

// rungWrites says whether a ladder rung writes tag name: an operand the
// instruction writes (rllWrites), or any operand of an instruction the
// table does not know. A rung that does not parse writes it if it names it.
func rungWrites(text, name string) bool {
	terms, err := l5x.ParseRung(text)
	if err != nil {
		return mentions([]byte(text), name)
	}
	found := false
	var walk func([]l5x.Term)
	walk = func(ts []l5x.Term) {
		for _, t := range ts {
			if in := t.Instr; in != nil {
				pos, known := rllWrites[strings.ToUpper(in.Mnemonic)]
				for i, a := range in.Args {
					if !namesBase(a, name) {
						continue
					}
					if !known || slices.Contains(pos, i) {
						found = true
					}
				}
			}
			for _, leg := range t.Legs {
				walk(leg)
			}
		}
	}
	walk(terms)
	return found
}

// stCall finds a call at the start of an ST statement (after ;, a
// keyword that opens a statement list, or a CASE label's colon): the
// callee writes what it is handed (a timer, a one-shot, a move).
var stCall = regexp.MustCompile(`(?i)(?:^|;|:|\bTHEN\b|\bELSE\b|\bDO\b|\bREPEAT\b)\s*[A-Za-z_][A-Za-z0-9_.]*\s*\(`)

// stWrites says whether ST text writes tag name: an assignment to it (or
// to a member or element of it), or a call statement handed it.
func stWrites(text, name string) bool {
	if text == "" {
		return false
	}
	src := fbcatalog.StripComments(text)
	q := regexp.QuoteMeta(name)
	assign := regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_.])` + q + `(?:\s*(?:\.\s*[A-Za-z0-9_]+|\[[^\]]*\]))*\s*:=`)
	if assign.MatchString(src) {
		return true
	}
	for _, loc := range stCall.FindAllStringIndex(src, -1) {
		args, ok := callArgs(src, loc[1])
		if !ok {
			return mentions([]byte(src[loc[1]:]), name)
		}
		for _, a := range args {
			// A named argument hands its value: IN := x, Q => y.
			if i := strings.Index(a, ":="); i >= 0 {
				a = a[i+2:]
			} else if i := strings.Index(a, "=>"); i >= 0 {
				a = a[i+2:]
			}
			if namesBase(a, name) {
				return true
			}
		}
	}
	return false
}

// callArgs splits the argument list that starts after the '(' at open,
// at its top-level commas; false when the parentheses do not close.
func callArgs(src string, open int) ([]string, bool) {
	depth, start := 0, open
	var out []string
	for i := open; i < len(src); i++ {
		switch src[i] {
		case '(', '[':
			depth++
		case ']':
			depth--
		case ')':
			if depth == 0 {
				return append(out, src[start:i]), true
			}
			depth--
		case ',':
			if depth == 0 {
				out = append(out, src[start:i])
				start = i + 1
			}
		}
	}
	return nil, false
}

// mentions says whether raw names tag name as a whole word.
func mentions(raw []byte, name string) bool {
	re := regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])` + regexp.QuoteMeta(name) + `(?:[^A-Za-z0-9_]|$)`)
	return re.Match(bytes.TrimSpace(raw))
}

func rungsMention(rungs []l5x.Rung, name string) bool {
	for _, g := range rungs {
		if mentions([]byte(g.Text), name) {
			return true
		}
	}
	return false
}

// aoiSettingRefusals names each setting the source states on an Add-On
// Instruction instance's parameter that the instruction's own logic
// writes, by the definition on the controller (upload; the plan refuses
// one defined otherwise). tagTypes maps a setting's tag key to its type.
func aoiSettingRefusals(settings []writer.CodeValue, tagTypes map[string]string, upload *l5x.File) []string {
	var out []string
	for _, v := range settings {
		if v.Kind != writer.SettingKind {
			continue
		}
		a := aoiOf(upload, tagTypes[tagKey(v.Scope, v.Tag)])
		if a == nil {
			continue
		}
		param, _, _ := strings.Cut(v.Member, ".")
		routine, writes := aoiWrites(a, param)
		if !writes {
			continue
		}
		label := v.Tag
		if v.Scope != "" {
			label = v.Scope + "." + v.Tag
		}
		why := fmt.Sprintf("Add-On Instruction %s's own logic writes %s (routine %s)", a.Name, param, routine)
		if routine == "" {
			why = fmt.Sprintf("%s is an output of Add-On Instruction %s, which its logic writes", param, a.Name)
		}
		out = append(out, fmt.Sprintf("%s.%s: %s, so a stored setting on it would not hold; take it out of the initializer", label, v.Member, why))
	}
	return out
}
