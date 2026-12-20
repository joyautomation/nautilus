package l5x

import (
	"regexp"
	"slices"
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

// Canon is operand with every alias at its head replaced by what it stands
// for (an alias of an alias followed), lower case. alias gives what a tag
// is an alias for, "" for a tag that is none (nil: no aliases).
func Canon(operand string, alias func(string) string) string {
	op := strings.ToLower(strings.TrimSpace(operand))
	for range 8 {
		b := operandIdentRe.FindStringIndex(op)
		if alias == nil || b == nil || b[0] != 0 {
			break
		}
		a := alias(op[:b[1]])
		if a == "" {
			break
		}
		op = strings.ToLower(strings.TrimSpace(a)) + op[b[1]:]
	}
	return op
}

var pathPartRe = regexp.MustCompile(`^\.([A-Za-z0-9_]+)|^\[([^\]]*)\]`)

// overlaps reports that two operands, Canon'd, may be the same storage:
// one tag, and the path of one a prefix of the other's. Two members or
// bits of other names, or two elements at other literal indexes, are not;
// an element at an index a tag gives is, in doubt, any element.
func overlaps(x, y string) bool {
	bx, by := operandIdentRe.FindStringIndex(x), operandIdentRe.FindStringIndex(y)
	if bx == nil || by == nil || bx[0] != 0 || by[0] != 0 || x[:bx[1]] != y[:by[1]] {
		return false
	}
	x, y = x[bx[1]:], y[by[1]:]
	for x != "" && y != "" {
		px, py := pathPartRe.FindStringSubmatch(x), pathPartRe.FindStringSubmatch(y)
		if px == nil || py == nil {
			return true
		}
		x, y = x[len(px[0]):], y[len(py[0]):]
		switch {
		case px[1] != "" && py[1] != "" && number(px[1]) != number(py[1]):
			return false
		case px[1] == "" && py[1] == "" && literal(px[2]) && literal(py[2]) && number(px[2]) != number(py[2]):
			return false
		}
	}
	return true
}

// literal reports an index of plain decimal numbers only (1, or 0, 1).
func literal(index string) bool {
	for _, n := range strings.Split(index, ",") {
		if n = strings.TrimSpace(n); n == "" || strings.Trim(n, "0123456789") != "" {
			return false
		}
	}
	return true
}

// number is a member name, a bit number or an index as compared: each
// plain decimal number in it without its leading zeros (Wd.00 is Wd.0).
func number(s string) string {
	parts := strings.Split(s, ",")
	for k, n := range parts {
		n = strings.TrimSpace(n)
		if n != "" && strings.Trim(n, "0123456789") == "" {
			if n = strings.TrimLeft(n, "0"); n == "" {
				n = "0"
			}
		}
		parts[k] = n
	}
	return strings.Join(parts, ",")
}

// NamesTag is the first of ins that names operand t, nil for none: by any
// road, a member, bit or element of it, the structure it sits in, an
// alias either way (alias, as for Canon), an index that names t's tag, or
// t's own index's tag (a write there moves the copy). Another member, bit
// or literal element of one structure is other storage; an element at an
// index a tag gives may be any. With stores set, only what an instruction
// may store into counts (Written, CallStores): there an index is read.
func NamesTag(ins []*Instr, t string, alias func(string) string, stores func(*Instr) []string) *Instr {
	// tags are an operand's tag and its indexes' tags, aliases followed
	tags := func(c string) []string {
		out := OperandTags(c)
		for k := 1; k < len(out); k++ {
			if b := OperandTags(Canon(out[k], alias)); len(b) > 0 {
				out[k] = b[0]
			}
		}
		return out
	}
	tc := Canon(t, alias)
	tt := tags(tc)
	if len(tt) == 0 {
		return nil
	}
	names := func(a string, indexes bool) bool {
		ac := Canon(a, alias)
		at := tags(ac)
		if len(at) == 0 {
			return false
		}
		if overlaps(tc, ac) || slices.Contains(tt[1:], at[0]) {
			return true
		}
		return indexes && slices.Contains(at[1:], tt[0])
	}
	for _, in := range ins {
		args, indexes := in.Args, true
		if stores != nil {
			args, indexes = stores(in), false
		}
		for _, a := range args {
			if names(a, indexes) {
				return in
			}
		}
	}
	return nil
}
