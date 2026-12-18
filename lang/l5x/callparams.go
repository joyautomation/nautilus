package l5x

import "strings"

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
