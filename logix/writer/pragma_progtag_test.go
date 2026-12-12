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

const inOutBlock = `TYPE Box : STRUCT
  V : DINT;
END_STRUCT
END_TYPE

FUNCTION_BLOCK Bump
VAR_IN_OUT
  N : Box;
END_VAR
N.V := N.V + 1;
END_FUNCTION_BLOCK
`

func TestConstantTagOnAnInOutIsRefused(t *testing.T) {
	st := "PROGRAM P\nVAR\n  K : Box; (* @logix constant: true *)\n  B : Bump;\nEND_VAR\nB(N := K);\nEND_PROGRAM\n"
	ldp := "PROGRAM P\nVAR\n  K : Box; (* @logix constant: true *)\n  B : Bump;\nEND_VAR\nVAR_EXTERNAL Run : BOOL; END_VAR\nLD\n  RUNG r (* run *)\n    Run B:Bump(N := K)\nEND_LD\nEND_PROGRAM\n"
	for name, c := range map[string][2]string{"st": {"p.st", st}, "ld": {"p.ld", ldp}} {
		_, diags, _ := WriteProgram(c[0], c[1], Options{Controller: "C", Libs: []string{inOutBlock}})
		found := false
		for _, d := range diags {
			found = found || (d.Rule == ruleConstantWrite && strings.Contains(d.Message, "VAR_IN_OUT") && d.Line > 0)
		}
		if !found {
			t.Errorf("%s: want a constant-write refusal on the VAR_IN_OUT, got %v", name, diags)
		}
	}
}

// A Constant tag with a value is how a constant gets it: written, not refused.
func TestConstantTagWithAnInitIsWritten(t *testing.T) {
	out, diags, err := WriteProgram("p.st", "PROGRAM P\nVAR\n  K : DINT := 42; (* @logix constant: true *)\n  X : DINT;\nEND_VAR\nX := K;\nEND_PROGRAM\n", Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if !strings.Contains(string(out), `Constant="true"`) || !strings.Contains(string(out), `Value="42"`) {
		t.Errorf("a Constant tag with a value lost one:\n%s", out)
	}
}

// A pragma on an FBD program's own tag is an error naming our gap, not
// silence.
func TestFBDProgramTagPragmaIsAGap(t *testing.T) {
	src := "PROGRAM P\nVAR\n  Q : REAL; (* @logix radix: Exponential *)\nEND_VAR\nVAR_EXTERNAL L : REAL; END_VAR\nFBD\n  Q := ABS(L)\nEND_FBD\nEND_PROGRAM"
	diags, err := CheckProgram("p.fbd", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if strings.Contains(d.Message, "doesn't read @logix on FBD program tags") && d.Line == 3 {
			return
		}
	}
	t.Errorf("want the FBD gap on line 3, got %v", diags)
}
