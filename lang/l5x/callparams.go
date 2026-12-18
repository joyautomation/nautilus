package l5x

import (
	"reflect"
	"strings"
)

// TakesOperand says a call of an Add-On Instruction, in ladder or ST,
// passes an operand for a parameter: a Required Input, a Required Output or
// an InOut (which always is). Any other keeps the instance's own value. It
// is the one rule the writer, the importer and the deploy read (measured on
// a v38 build: a count off by one, or two operands swapped, is refused).
func TakesOperand(usage string, required bool) bool {
	return usage == "InOut" || required && (usage == "Input" || usage == "Output")
}

// CallParams are the parameters a call's operands after the instance are
// for, one each, in the definition's order, whatever their usage.
func (a *AddOnInstruction) CallParams() []*Parameter {
	var out []*Parameter
	for i := range a.Parameters {
		p := &a.Parameters[i]
		if !strings.EqualFold(p.Name, "EnableIn") && !strings.EqualFold(p.Name, "EnableOut") && TakesOperand(p.Usage, p.Required) {
			out = append(out, p)
		}
	}
	return out
}

// OutputCopy is the rung the Logix writer puts after a call of inst to copy
// its output out, which the call has no operand for, into target. held: the
// call may be skipped, and target then keeps its value. That rung reads
// inst.EnableIn, where Logix stores the rung-in of the call: the call's
// condition may have changed since, and EnableOut is the logic's to clear.
// The BOOL form is one OTE that holds itself, so going to Run still clears
// target, as any OTE does (an OTL would leave it on).
func OutputCopy(inst, out, target string, isBool, held bool) string {
	out, ran := inst+"."+out, inst+".EnableIn"
	switch {
	case held && isBool:
		return "[XIC(" + ran + ") XIC(" + out + ") ,XIO(" + ran + ") XIC(" + target + ") ]OTE(" + target + ")"
	case held:
		return "XIC(" + ran + ")MOVE(" + out + "," + target + ")"
	case isBool:
		return "XIC(" + out + ")OTE(" + target + ")"
	}
	return "MOVE(" + out + "," + target + ")"
}

// ReadOutputCopy reads a rung that is, instruction for instruction, the
// OutputCopy of one of a's outputs from inst.
func ReadOutputCopy(a *AddOnInstruction, inst string, rung []Term, held bool) (out, target string, ok bool) {
	if len(rung) == 0 || rung[len(rung)-1].Instr == nil || len(rung[len(rung)-1].Instr.Args) == 0 {
		return "", "", false
	}
	args := rung[len(rung)-1].Instr.Args
	target = args[len(args)-1]
	for i := range a.Parameters {
		p := &a.Parameters[i]
		if p.Usage != "Output" || strings.EqualFold(p.Name, "EnableOut") || TakesOperand(p.Usage, p.Required) {
			continue
		}
		want, err := ParseRung(OutputCopy(inst, p.Name, target, strings.EqualFold(p.DataType, "BOOL"), held) + ";")
		if err == nil && reflect.DeepEqual(want, rung) {
			return p.Name, target, true
		}
	}
	return "", "", false
}
