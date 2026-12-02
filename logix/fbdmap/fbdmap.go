// Package fbdmap is the one table of how Logix FBD instructions map to
// IEC 61131-3 functions and function blocks. The importer reads it from
// Logix to nautilus and the writer from nautilus to Logix, so an entry
// changes both directions at once.
package fbdmap

import (
	"fmt"
	"strings"
)

// Instr is how one Logix FBD instruction maps.
type Instr struct {
	Fn       string // the IEC function, or the function block's type
	Stateful bool
	// Ins lists the Logix input pins: a function's arguments in order,
	// a block's bindings in order.
	Ins []string
	// Pins maps a block's Logix input pin to its IEC pin.
	Pins map[string]string
	// Outs maps a Logix output pin to its IEC form: "" for a function's
	// value, "%s.Q" for a block's pin (%s the instance).
	Outs map[string]string
	// Types gives each Logix pin's type, input or output ("" = "BOOL").
	Types map[string]string
	// State maps a block's Logix output that holds state across scans to
	// the IEC output its initializer sets (a latch's Out to Q1): the
	// export's stored value is where the instance starts.
	State map[string]string
	// Identity is what an n-ary function's unfed input holds that
	// changes nothing; such an input is dropped.
	Identity string
	MinArgs  int
}

func pinsN(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return out
}

func compareInstr(fn string) Instr {
	return Instr{Fn: fn, Ins: []string{"SourceA", "SourceB"}, Outs: map[string]string{"Dest": ""},
		Types: map[string]string{"SourceA": "REAL", "SourceB": "REAL", "Dest": "BOOL"}, MinArgs: 2}
}

func mathInstr(fn string) Instr {
	return Instr{Fn: fn, Ins: []string{"SourceA", "SourceB"}, Outs: map[string]string{"Dest": ""},
		Types: map[string]string{"SourceA": "REAL", "SourceB": "REAL", "Dest": "REAL"}, MinArgs: 2}
}

// Instrs is the table. Logix FBD's compare and math blocks compute in
// REAL (their backing types are FBD_COMPARE and FBD_MATH), so their pins
// are REAL here too and an integer operand is converted explicitly.
var Instrs = map[string]Instr{
	"BAND": {Fn: "AND", Ins: pinsN("In", 8), Outs: map[string]string{"Out": ""}, Identity: "TRUE", MinArgs: 2},
	"BOR":  {Fn: "OR", Ins: pinsN("In", 8), Outs: map[string]string{"Out": ""}, Identity: "FALSE", MinArgs: 2},
	"BXOR": {Fn: "XOR", Ins: []string{"In1", "In2"}, Outs: map[string]string{"Out": ""}, MinArgs: 2},
	"BNOT": {Fn: "NOT", Ins: []string{"In"}, Outs: map[string]string{"Out": ""}, MinArgs: 1},
	"EQ":   compareInstr("EQ"), "EQU": compareInstr("EQ"),
	"NE": compareInstr("NE"), "NEQ": compareInstr("NE"),
	"GT": compareInstr("GT"), "GRT": compareInstr("GT"),
	"GE": compareInstr("GE"), "GEQ": compareInstr("GE"),
	"LT": compareInstr("LT"), "LES": compareInstr("LT"),
	"LE": compareInstr("LE"), "LEQ": compareInstr("LE"),
	"ADD": mathInstr("ADD"), "SUB": mathInstr("SUB"), "MUL": mathInstr("MUL"), "DIV": mathInstr("DIV"),
	// Logix SEL: Out is In2 when SelectorIn is set, else In1 — IEC's
	// SEL(G, IN0, IN1).
	"SEL": {Fn: "SEL", Ins: []string{"SelectorIn", "In1", "In2"}, Outs: map[string]string{"Out": ""},
		Types: map[string]string{"In1": "REAL", "In2": "REAL", "Out": "REAL"}, MinArgs: 3},
	"OSRI": {Fn: "R_TRIG", Stateful: true, Ins: []string{"InputBit"}, Pins: map[string]string{"InputBit": "CLK"},
		Outs: map[string]string{"OutputBit": "%s.Q"}},
	"OSFI": {Fn: "F_TRIG", Stateful: true, Ins: []string{"InputBit"}, Pins: map[string]string{"InputBit": "CLK"},
		Outs: map[string]string{"OutputBit": "%s.Q"}},
	// SETD is set-dominant (SR), RESD reset-dominant (RS).
	"SETD": {Fn: "SR", Stateful: true, Ins: []string{"Set", "Reset"}, Pins: map[string]string{"Set": "S1", "Reset": "R"},
		Outs: map[string]string{"Out": "%s.Q1", "OutNot": "NOT %s.Q1"}, State: map[string]string{"Out": "Q1"}},
	"RESD": {Fn: "RS", Stateful: true, Ins: []string{"Set", "Reset"}, Pins: map[string]string{"Set": "S", "Reset": "R1"},
		Outs: map[string]string{"Out": "%s.Q1", "OutNot": "NOT %s.Q1"}, State: map[string]string{"Out": "Q1"}},
	// TONR is not retentive (RTOR is): measured on Logix Echo, ACC clears
	// the scan TimerEnable drops and a new enable times from zero. That
	// is IEC's TON; with Reset wired it is the dialect's TONR, a TON with
	// a Reset pin (internal/dialect/logix).
	"TONR": {Fn: "TON", Stateful: true, Ins: []string{"TimerEnable", "PRE", "Reset"},
		Pins:  map[string]string{"TimerEnable": "IN", "PRE": "PT", "Reset": "Reset"},
		Outs:  map[string]string{"DN": "%s.Q", "ACC": "TIME_TO_DINT(%s.ET)"},
		Types: map[string]string{"PRE": "DINT", "ACC": "DINT"}},
}

// TypeOf is a pin's type in the table, BOOL unless it says otherwise.
func (d Instr) TypeOf(pin string) string {
	for k, v := range d.Types {
		if strings.EqualFold(k, pin) {
			return v
		}
	}
	return "BOOL"
}

// Backing is the data type of each instruction's backing tag, the tag a
// block's Operand names (Studio creates it with the block).
var Backing = map[string]string{
	"BAND": "FBD_BOOLEAN_AND", "BOR": "FBD_BOOLEAN_OR", "BXOR": "FBD_BOOLEAN_XOR", "BNOT": "FBD_BOOLEAN_NOT",
	"EQ": "FBD_COMPARE", "EQU": "FBD_COMPARE", "NE": "FBD_COMPARE", "NEQ": "FBD_COMPARE",
	"GT": "FBD_COMPARE", "GRT": "FBD_COMPARE", "GE": "FBD_COMPARE", "GEQ": "FBD_COMPARE",
	"LT": "FBD_COMPARE", "LES": "FBD_COMPARE", "LE": "FBD_COMPARE", "LEQ": "FBD_COMPARE",
	"ADD": "FBD_MATH", "SUB": "FBD_MATH", "MUL": "FBD_MATH", "DIV": "FBD_MATH",
	"SEL": "SELECT", "OSRI": "FBD_ONESHOT", "OSFI": "FBD_ONESHOT",
	"SETD": "DOMINANT_SET", "RESD": "DOMINANT_RESET", "TONR": "FBD_TIMER",
}

// written is the instruction the writer emits for each IEC name, in
// Studio v38's own spelling (GT, not GRT): the table's first key for it.
var written = func() map[string]string {
	out := map[string]string{}
	for _, k := range []string{"BAND", "BOR", "BXOR", "BNOT", "EQ", "NE", "GT", "GE", "LT", "LE",
		"ADD", "SUB", "MUL", "DIV", "SEL", "OSRI", "OSFI", "SETD", "RESD", "TONR"} {
		out[Instrs[k].Fn] = k
	}
	return out
}()

// ForIEC is the Logix instruction an IEC function or function block is
// written as, and its table entry; ok is false when Logix FBD has none.
func ForIEC(fn string) (logix string, d Instr, ok bool) {
	logix, ok = written[strings.ToUpper(fn)]
	if !ok {
		return "", Instr{}, false
	}
	return logix, Instrs[logix], true
}

// LogixPin is the Logix pin a block's IEC input binds (TON's IN is
// TimerEnable), or "" when the instruction has no such pin. A function's
// inputs are positional: its n-th argument is Ins[n].
func (d Instr) LogixPin(iec string) string {
	for k, v := range d.Pins {
		if strings.EqualFold(v, iec) {
			return k
		}
	}
	return ""
}
