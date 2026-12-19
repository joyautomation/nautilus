package l5x

import (
	"reflect"
	"slices"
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

// passesPower are the instructions that hand the power they get on: coils,
// timers and counters, a message, the clock, and the data instructions
// nautilus has a form for.
var passesPower = strings.Fields("OTE OTL OTU OSR OSF TND TON TOF CTU MSG NOP GSV SSV COP CPS " +
	"MOVE MOV ADD SUB MUL DIV MOD NEG ABS SQR XPY CPT CLR SIZE")

// StopsPower reports that a series can keep the rung's power from what
// follows it: it holds a contact, a compare or anything else not known to
// pass power on, or a branch that can stop it in every leg. call answers for
// an Add-On Instruction call (isCall false for any other instruction). The
// writer and the importer both ask it, so a copy one writes as held
// (OutputCopy) the other reads as held.
func StopsPower(terms []Term, call func(in *Instr) (stops, isCall bool)) bool {
	return slices.ContainsFunc(terms, func(t Term) bool {
		if t.Instr == nil {
			return !slices.ContainsFunc(t.Legs, func(leg []Term) bool { return !StopsPower(leg, call) })
		}
		if stops, isCall := call(t.Instr); isCall {
			return stops
		}
		return !slices.Contains(passesPower, strings.ToUpper(t.Instr.Mnemonic))
	})
}
