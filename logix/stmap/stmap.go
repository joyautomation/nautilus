// Package stmap is the one table of how the Logix string instructions an
// ST routine calls in procedure form map to IEC 61131-3 functions in
// assignment form (#1842). The importer reads it from Logix to nautilus,
// the writer from nautilus to Logix, and the deploy's AOI-write check for
// each instruction's destination, so an entry changes every direction at
// once.
//
// Logix writes a string instruction as a statement whose last operand is
// the destination, CONCAT(a, b, dest); nautilus writes the function's
// value into it, dest := CONCAT(a, b). The operands keep their order, so
// the two forms say the same thing to whichever runtime reads them.
//
// What the controller does at an edge (text that is not a number, a result
// longer than the destination) is NOT MEASURED on a controller, and NOT
// checked against Rockwell's published instruction reference: no SDK host
// could run one, and the reference was not readable offline. Each entry's
// Unmeasured says what nautilus does there; the importer notes it and the
// writer warns with it, until #1842's checklist is run on a controller.
package stmap

import "strings"

// Proc is one Logix string instruction with an IEC form.
type Proc struct {
	Name string // the Logix instruction, upper case
	// Fn is the IEC function its value is; a %s in it is the
	// destination's type (STOD into an INT is STRING_TO_INT).
	Fn string
	// Args is the operand count, the destination included; the
	// destination is always the last.
	Args int
	// Source is the type every source operand has, Dests the types the
	// destination may have: "STRING", "DINT", "INT" or "REAL".
	Source string
	Dests  []string
	// Unmeasured is what nautilus does where the controller's behaviour
	// is not measured.
	Unmeasured string
}

// Procs are the instructions with an IEC form, by name.
var Procs = map[string]Proc{
	"CONCAT": {Name: "CONCAT", Fn: "CONCAT", Args: 3, Source: "STRING", Dests: []string{"STRING"},
		Unmeasured: "a result longer than the destination's length (82, or a string type's own): nautilus's STRING is unbounded and keeps all of it"},
	"DTOS": {Name: "DTOS", Fn: "DINT_TO_STRING", Args: 2, Source: "DINT", Dests: []string{"STRING"},
		Unmeasured: "the text written: nautilus writes the decimal digits, with a leading - when negative"},
	"STOD": {Name: "STOD", Fn: "STRING_TO_%s", Args: 2, Source: "STRING", Dests: []string{"DINT", "INT"},
		Unmeasured: "text that is not a whole number, or one past the destination's type: nautilus faults the scan"},
	"STOR": {Name: "STOR", Fn: "STRING_TO_REAL", Args: 2, Source: "STRING", Dests: []string{"REAL"},
		Unmeasured: "text that is not a number: nautilus faults the scan"},
}

// Refused are the string instructions with no mapping yet, and why.
var Refused = map[string]string{
	"MID":    "not mapped until measured on a controller (#1842)",
	"INSERT": "not mapped until measured on a controller (#1842)",
	"DELETE": "not mapped until measured on a controller (#1842)",
	"FIND":   "not mapped until measured on a controller (#1842)",
	"RTOS":   "not mapped until measured on a controller (#1842)",
	"UPPER":  "IEC 61131-3 has no upper-case function (#1842)",
	"LOWER":  "IEC 61131-3 has no lower-case function (#1842)",
}

// FnFor is the IEC function the instruction is when its destination has
// type dest (one of Dests), upper case.
func (p Proc) FnFor(dest string) string {
	if strings.Contains(p.Fn, "%s") {
		return strings.ReplaceAll(p.Fn, "%s", strings.ToUpper(dest))
	}
	return p.Fn
}

// ByFn is the instruction whose IEC function fn is, and the destination
// type that function gives.
func ByFn(fn string) (p Proc, dest string, ok bool) {
	fn = strings.ToUpper(fn)
	for _, p := range Procs {
		for _, d := range p.Dests {
			if p.FnFor(d) == fn {
				return p, d, true
			}
		}
	}
	return Proc{}, "", false
}

// StringUnmeasured is what a string type's alias carries as a note: the
// length a Logix string type bounds, which nautilus's STRING does not.
const StringUnmeasured = "a value longer than the type's length: nautilus's STRING is unbounded and keeps all of it"

// CompareUnmeasured is what an equality compare of two strings carries:
// written as it is, a Logix string compare whose rules are not measured.
const CompareUnmeasured = "texts that differ in case or in length: nautilus compares the two texts byte for byte"

// AppendUnmeasured is what CONCAT's append form carries: the destination
// is also its first operand (Logix CONCAT(Buf, x, Buf), nautilus
// Buf := CONCAT(Buf, x)). Imported, the write-back is the instruction the
// controller already runs; what is not measured is whether nautilus's
// compute-then-store matches the controller's handling of the overlap.
// The destination as any other operand is refused until measured.
const AppendUnmeasured = "a destination that is also its first operand (Buf := CONCAT(Buf, x)): nautilus computes the whole result, then stores it"

// Appends reports CONCAT's append form, the one overlap mapped: the
// destination is the first source and no other. ok is false for any
// other overlap of destination and sources, which stays refused.
func Appends(name string, sources []string, dest string, same func(a, b string) bool) (appends, ok bool) {
	for i, s := range sources {
		if !same(s, dest) {
			continue
		}
		if name != "CONCAT" || i != 0 {
			return false, false
		}
		appends = true
	}
	return appends, true
}

// NotMeasured is the sentence every note and warning about one of these
// ends with.
const NotMeasured = "what Logix does there is not measured on a controller and not checked against Rockwell's published reference (#1842)"
