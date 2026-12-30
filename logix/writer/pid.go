package writer

import (
	_ "embed"
	"slices"
	"strings"
	"sync"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// nautilus's PID on Logix.
//
// Neither Logix instruction behaves like it (PID is positional with its own
// gains, modes and windup; PIDE is velocity form and has no ladder form), so
// the writer writes nautilus's own as an Add-On Instruction: pid.st, a twin
// of lang/ir/builtins_pid.go in IEC ST, lowered like any project block
// (aoi.go). TestPIDTwinMatchesNautilus runs the two side by side.
//
// Where the controller still differs: a REAL is 32 bits there and 64 in
// nautilus, so a very small error*dt stops moving a large integral.

//go:embed pid.st
var pidST string

// pidAOI is the Add-On Instruction's name: PID is a Logix mnemonic.
const pidAOI = "NT_PID"

// isPIDType reports whether a block type is nautilus's PID.
func isPIDType(typ string) bool { return strings.EqualFold(typ, "PID") }

// pidTwinText is what of the twin's definition an import compares: the
// interface, the local tags and the logic, marker line included.
func pidTwinText(a *l5x.AddOnInstruction) string {
	var b strings.Builder
	for _, p := range a.Parameters {
		b.WriteString(p.Name + " " + p.DataType + " " + p.Usage + "\n")
	}
	for _, t := range a.LocalTags {
		b.WriteString(t.Name + " " + t.DataType + " " + t.Dimensions + "\n")
	}
	for _, r := range a.Routines {
		b.WriteString(r.Name + " " + r.Type + "\n")
		for _, l := range strings.Split(r.Text, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				b.WriteString(l + "\n")
			}
		}
	}
	return b.String()
}

// writtenPIDTwins is pidTwinText of the definition as this writer writes
// it: with the block's own text, and as the tree renders it (TreeSTBlocks).
var writtenPIDTwins = sync.OnceValue(func() []string {
	var out []string
	for _, tree := range []bool{false, true} {
		doc, diags, err := WriteST("PROGRAM p\nVAR c : PID; END_VAR\nc();\nEND_PROGRAM\n", Options{TreeSTBlocks: tree})
		if err != nil || len(diags) > 0 {
			continue
		}
		f, err := l5x.Parse(doc)
		if err != nil {
			continue
		}
		for _, a := range f.Controller.AOIs {
			if a.Name == pidAOI {
				out = append(out, pidTwinText(a))
			}
		}
	}
	return out
})

// IsPIDTwin reports whether an Add-On Instruction is nautilus's PID as
// this writer writes it: its name, marker and body. An edited copy is a
// block of its own.
func IsPIDTwin(a *l5x.AddOnInstruction) bool {
	return a.Name == pidAOI && slices.Contains(writtenPIDTwins(), pidTwinText(a))
}
