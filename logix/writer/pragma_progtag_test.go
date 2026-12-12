package writer

import (
	"strings"
	"testing"
)

const progTagSrc = `PROGRAM P
VAR
  Mask : DINT := 255; (* @logix radix: Hex, external-access: "Read Only" *)
  Limit : DINT := 7; (* @logix constant: true *)
  Plain : DINT := 1;
  Wide : DINT := 16; (* @logix radix: Octal *)
END_VAR
Plain := Mask + Limit + Wide;
END_PROGRAM
`

func TestProgramTagPragmaReachesTheTag(t *testing.T) {
	out, diags, err := WriteProgram("p.st", progTagSrc, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	doc := string(out)
	for _, want := range []string{
		`<Tag Name="Mask" TagType="Base" DataType="DINT" Radix="Hex" Constant="false" ExternalAccess="Read Only">`,
		`<DataValue DataType="DINT" Radix="Hex" Value="16#0000_00ff"/>`,
		`<Tag Name="Limit" TagType="Base" DataType="DINT" Radix="Decimal" Constant="true" ExternalAccess="Read/Write">`,
		`<Tag Name="Plain" TagType="Base" DataType="DINT" Radix="Decimal" Constant="false" ExternalAccess="Read/Write">`,
		`<Tag Name="Wide" TagType="Base" DataType="DINT" Radix="Octal" Constant="false" ExternalAccess="Read/Write">`,
		`Value="8#00_000_000_020"`,
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("missing %s\n%s", want, doc)
		}
	}
}

func TestConstantTagWriteIsRefused(t *testing.T) {
	for name, src := range map[string]string{
		"assignment": "PROGRAM P\nVAR\n  K : DINT := 7; (* @logix constant: true *)\nEND_VAR\nK := 8;\nEND_PROGRAM\n",
		"member of":  "PROGRAM P\nVAR\n  K : ARRAY [0..3] OF DINT; (* @logix constant: true *)\nEND_VAR\nK[1] := 8;\nEND_PROGRAM\n",
		"output":     "PROGRAM P\nVAR\n  K : BOOL; (* @logix constant: true *)\n  T : TON;\nEND_VAR\nT(IN := TRUE, PT := T#1S, Q => K);\nEND_PROGRAM\n",
		"for":        "PROGRAM P\nVAR\n  K : DINT; (* @logix constant: true *)\n  X : DINT;\nEND_VAR\nFOR K := 0 TO 3 DO X := X + 1; END_FOR;\nEND_PROGRAM\n",
	} {
		_, diags, _ := WriteProgram("p.st", src, Options{Controller: "C"})
		found := false
		for _, d := range diags {
			found = found || (d.Rule == ruleConstantWrite && d.Line > 0)
		}
		if !found {
			t.Errorf("%s: want a constant-write refusal, got %v", name, diags)
		}
	}
	// Reading a constant, and a constant with a value, are fine.
	_, diags, err := WriteProgram("p.st", progTagSrc, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
}

func TestConstantTagCoilIsRefusedOnALadder(t *testing.T) {
	prog := "PROGRAM P\nVAR\n  K : BOOL; (* @logix constant: true *)\nEND_VAR\nVAR_EXTERNAL Run : BOOL; END_VAR\nLD\n  RUNG r (* run *)\n    Run ( K )\nEND_LD\nEND_PROGRAM\n"
	_, diags, _ := WriteProgram("p.ld", prog, Options{Controller: "C"})
	for _, d := range diags {
		if d.Rule == ruleConstantWrite && d.Line > 0 {
			return
		}
	}
	t.Errorf("want a constant-write refusal on the coil, got %v", diags)
}
