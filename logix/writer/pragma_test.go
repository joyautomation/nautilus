package writer

import (
	"strings"
	"testing"
)

const pragmaLib = `TYPE Limits : STRUCT
  Hi : REAL; (* @logix external-access: "Read Only", radix: Exponential *)
  Mask : DINT; (* @logix radix: Hex, hidden: true *)
  Plain : DINT;
END_STRUCT
END_TYPE

FUNCTION_BLOCK Valve (* @logix revision: "2.1", vendor: Acme, class: Safety *)
VAR_INPUT
  Cmd : BOOL; (* @logix required: false, visible: false *)
  Gain : DINT; (* @logix radix: Octal, external-access: "Read Only" *)
END_VAR
VAR_OUTPUT
  Open : BOOL; (* @logix external-access: None *)
END_VAR
VAR
  Held : DINT; (* @logix external-access: "Read/Write", radix: Hex *)
END_VAR
Open := Cmd;
Held := Gain;
END_FUNCTION_BLOCK
`

const pragmaProg = `PROGRAM P
VAR_EXTERNAL Run : BOOL; L : Limits; END_VAR
VAR v : Valve; END_VAR
v(Cmd := Run);
END_PROGRAM
`

func TestPragmaReachesTheWrittenDefinitions(t *testing.T) {
	out, diags, err := WriteProgram("p.st", pragmaProg, Options{Controller: "C", Libs: []string{pragmaLib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	doc := string(out)
	for _, want := range []string{
		`<Member Name="Hi" DataType="REAL" Dimension="0" Radix="Exponential" Hidden="false" ExternalAccess="Read Only"`,
		`<Member Name="Mask" DataType="DINT" Dimension="0" Radix="Hex" Hidden="true" ExternalAccess="Read/Write"`,
		`<Member Name="Plain" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"`,
		`Class="Safety" Revision="2.1" Vendor="Acme"`,
		`<Parameter Name="Cmd" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false" Visible="false" ExternalAccess="Read/Write">`,
		`<Parameter Name="Gain" TagType="Base" DataType="DINT" Usage="Input" Radix="Octal" Required="true" Visible="true" ExternalAccess="Read Only">`,
		`<Parameter Name="Open" TagType="Base" DataType="BOOL" Usage="Output" Radix="Decimal" Required="false" Visible="true" ExternalAccess="None">`,
		`<LocalTag Name="Held" DataType="DINT" Radix="Hex" ExternalAccess="Read/Write">`,
		`<DataValue DataType="DINT" Radix="Octal" Value="8#00_000_000_000"/>`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("the written definitions lack %s", want)
		}
	}
}

// A pragma that cannot be used is an error naming its line, never ignored.
func TestPragmaErrorsNameTheirLine(t *testing.T) {
	for _, c := range []struct{ lib, want string }{
		{"TYPE T : STRUCT\n  A : REAL; (* @logix radix: Hex *)\nEND_STRUCT\nEND_TYPE\n", "radix Hex is not one Logix lets a REAL show"},
		{"TYPE T : STRUCT\n  A : DINT; (* @logix required: false *)\nEND_STRUCT\nEND_TYPE\n", "does not apply to a UDT member"},
		{"TYPE T : STRUCT\n  A : DINT; (* @logix bogus: 1 *)\nEND_STRUCT\nEND_TYPE\n", "unknown key"},
		{"TYPE T : STRUCT\n  A : DINT;\n\n  (* @logix radix: Hex *)\n\n  B : DINT;\nEND_STRUCT\nEND_TYPE\n", "binds to nothing"},
	} {
		_, diags, _ := WriteProgram("p.st", "PROGRAM P\nVAR_EXTERNAL x : T; END_VAR\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{c.lib}})
		found := false
		for _, d := range diags {
			found = found || (strings.Contains(d.Message, c.want) && d.Rule == rulePragma && d.Line > 0)
		}
		if !found {
			t.Errorf("%q: diags %v lack %q", c.lib, diags, c.want)
		}
	}
}

// A ladder block reads its pragmas the same way.
func TestPragmaOnALadderBlock(t *testing.T) {
	lib := "(* @logix class: Safety *)\nFUNCTION_BLOCK Valve\nVAR_INPUT\n  (* @logix required: false *)\n  Cmd : BOOL;\n  Gain : DINT; (* @logix radix: Octal *)\nEND_VAR\nVAR_OUTPUT\n  Open : BOOL;\nEND_VAR\nLD\n  RUNG r (* open *)\n    Cmd ( Open )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	prog := "PROGRAM P\nVAR_EXTERNAL Run : BOOL; END_VAR\nVAR v : Valve; END_VAR\nLD\n  RUNG r (* run *)\n    Run v:Valve(Gain := 3)\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := WriteProgram("p.ld", prog, Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	for _, want := range []string{`Class="Safety"`, `Name="Cmd" TagType="Base" DataType="BOOL" Usage="Input" Radix="Decimal" Required="false"`, `Name="Gain" TagType="Base" DataType="DINT" Usage="Input" Radix="Octal"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("lacks %s", want)
		}
	}
}
