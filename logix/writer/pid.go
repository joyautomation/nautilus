package writer

import _ "embed"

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
