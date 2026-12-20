package l5x

import (
	"regexp"
	"strings"
)

// Where the Logix writer moves part of a nautilus rung onto rungs of its
// own, the controller runs that part at another point of the scan than
// nautilus does. An output copy (`Out => t`, OutputCopy) runs on a rung
// after the whole rung, so whatever the rung runs after the call and
// before the copy that names t sees the value t had before the call;
// nautilus copies at the call. A preset or a reset the writer sets ahead
// (MOVE(v,k.PRE), cond RES(k)) runs on a rung before the whole rung, so a
// write of v earlier on the rung comes after it on the controller;
// nautilus reads v at the block. The writer refuses such a rung, and the
// import does not fold the copy or the preset into the call: both ask
// NamesTag.

// Instrs are the instructions of terms, branches included, in the order a
// controller runs them: left to right, a branch's legs top to bottom.
func Instrs(terms []Term) []*Instr {
	var out []*Instr
	for _, t := range terms {
		if t.Instr != nil {
			out = append(out, t.Instr)
		}
		for _, leg := range t.Legs {
			out = append(out, Instrs(leg)...)
		}
	}
	return out
}

var operandIdentRe = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_:]*`)

// OperandTags are the tags an operand names, lower case: its base tag and
// every tag in an index (Level[i].Hi names level and i), not a member or
// a bit.
func OperandTags(operand string) []string {
	var out []string
	for _, at := range operandIdentRe.FindAllStringIndex(operand, -1) {
		if at[0] > 0 && operand[at[0]-1] == '.' {
			continue
		}
		out = append(out, strings.ToLower(operand[at[0]:at[1]]))
	}
	return out
}

// PureRead reports an instruction that only reads its operands: a contact,
// a compare, a LIMIT.
func PureRead(in *Instr) bool {
	switch strings.ToUpper(in.Mnemonic) {
	case "XIC", "XIO", "LIMIT", "EQ", "EQU", "NE", "NEQ", "GT", "GRT", "GE", "GEQ", "LT", "LES", "LE", "LEQ", "CMP":
		return true
	}
	return false
}

// BoxDest is the operand a data instruction stores into (MOVE's second, a
// CPT's first), "" for an instruction that is not one.
func BoxDest(in *Instr) string {
	at := -1
	switch strings.ToUpper(in.Mnemonic) {
	case "MOV", "MOVE", "NEG", "ABS", "SQR", "COP", "CPS":
		at = 1
	case "ADD", "SUB", "MUL", "DIV", "MOD", "XPY":
		at = 2
	case "CPT", "CLR":
		at = 0
	}
	if at < 0 || at >= len(in.Args) {
		return ""
	}
	return strings.TrimSpace(in.Args[at])
}

// Written are the operands of in that it may store into: a coil's
// operand, a data instruction's destination, and for any other that is
// not a pure read every operand (in doubt it writes). CallStores says
// more for a call of a block whose definition is known.
func Written(in *Instr) []string {
	switch m := strings.ToUpper(in.Mnemonic); {
	case PureRead(in):
		return nil
	case (m == "OTE" || m == "OTL" || m == "OTU") && len(in.Args) == 1:
		return in.Args
	case BoxDest(in) != "":
		return []string{BoxDest(in)}
	}
	return in.Args
}

// CallStores are the operands a call of a block stores into: its instance
// (its members) and each operand for an Output or InOut parameter. usages
// are the usages of the parameters its operands after the instance are for,
// in order (AddOnInstruction.CallParams).
func CallStores(in *Instr, usages []string) []string {
	var out []string
	for k, a := range in.Args {
		if k == 0 || k <= len(usages) && usages[k-1] != "Input" {
			out = append(out, a)
		}
	}
	return out
}

// NamesTag is the first of ins that names tag t, nil for none: by any road,
// a member, bit or element of it, the whole of it, an index into it at any
// element (in doubt it is the same element), or a tag in t's own index
// (a write there moves the copy). same gives the names one tag has in the
// scope, aliases either way, lower case, the name itself among them (nil:
// a tag has one name). With stores set, only what an instruction may store
// into counts (Written, CallStores): there an index is read, so only the
// operand's base tag counts.
func NamesTag(ins []*Instr, t string, same func(string) []string, stores func(*Instr) []string) *Instr {
	names := map[string]bool{}
	for _, b := range OperandTags(t) {
		names[b] = true
		if same != nil {
			for _, n := range same(b) {
				names[strings.ToLower(n)] = true
			}
		}
	}
	for _, in := range ins {
		if stores == nil {
			for _, a := range in.Args {
				for _, b := range OperandTags(a) {
					if names[b] {
						return in
					}
				}
			}
			continue
		}
		for _, a := range stores(in) {
			if b := OperandTags(a); len(b) > 0 && names[b[0]] {
				return in
			}
		}
	}
	return nil
}
