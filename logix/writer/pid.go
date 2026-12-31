package writer

import (
	_ "embed"
	"fmt"
	"math"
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

// pidTwinText is what of the twin's definition an import compares:
// everything an edit in Logix Designer could change and the writer would
// write back its own way. What Designer stamps by itself (dates, authors,
// software revision, radix, access) is left out, and a default of zero is
// the same as none.
func pidTwinText(a *l5x.AddOnInstruction) string {
	var b strings.Builder
	line := func(v ...any) { fmt.Fprintln(&b, v...) }
	// Standard is what a definition with no Class is.
	line(a.Revision, a.Vendor, strings.TrimPrefix(a.Class, "Standard"), a.Description, a.ExecutePrescan, a.ExecutePostscan, a.ExecuteEnableInFalse)
	for _, p := range a.Parameters {
		line(p.Name, p.DataType, p.Dimension, p.Usage, p.TagType, p.AliasFor, p.Required, p.Visible, p.Description, nonZero(p.Default))
	}
	for _, t := range a.LocalTags {
		v := nonZero(t.Value)
		if t.DataType == "FBD_TIMER" {
			// Designer stores a timer's whole data, EnableIn set on a new
			// one; the writer states none, and the call sets its preset.
			v = nil
		}
		line(t.Name, t.DataType, t.Dimensions, t.Description, v)
	}
	for _, r := range a.Routines {
		line(r.Name, r.Type)
		for _, l := range strings.Split(r.Text, "\n") {
			if l = strings.TrimSpace(l); l != "" {
				line(l)
			}
		}
	}
	return b.String()
}

// nonZero is a stored value without what is at zero: nil for all of it.
func nonZero(v any) any {
	switch v := v.(type) {
	case bool:
		if !v {
			return nil
		}
	case int64:
		if v == 0 {
			return nil
		}
	case float64:
		if v == 0 && !math.Signbit(v) {
			return nil
		}
	case map[string]any:
		out := map[string]any{}
		for k, m := range v {
			if m = nonZero(m); m != nil {
				out[k] = m
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	return v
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
// this writer writes it: its name and definition. An edited copy is a
// block of its own.
func IsPIDTwin(a *l5x.AddOnInstruction) bool {
	return a.Name == pidAOI && slices.Contains(writtenPIDTwins(), pidTwinText(a))
}
