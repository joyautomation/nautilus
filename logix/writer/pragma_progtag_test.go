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

// The FBD writer reads a program tag's pragma as the others do: a bad one
// is an error naming its line.
func TestFBDProgramTagPragmaIsChecked(t *testing.T) {
	src := "PROGRAM P\nVAR\n  Q : REAL; (* @logix radix: Hex *)\nEND_VAR\nVAR_EXTERNAL L : REAL; END_VAR\nFBD\n  Q := L\nEND_FBD\nEND_PROGRAM"
	diags, err := CheckProgram("p.fbd", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if strings.Contains(d.Message, "radix Hex is not one Logix lets a REAL show") && d.Line == 3 {
			return
		}
	}
	t.Errorf("want the radix error on line 3, got %v", diags)
}

func constDiags(t *testing.T, path, src string, opts Options) []Diag {
	t.Helper()
	opts.Controller = "C"
	_, diags, err := WriteProgram(path, src, opts)
	if err != nil {
		t.Fatal(err)
	}
	var out []Diag
	for _, d := range diags {
		if d.Rule == ruleConstantWrite {
			out = append(out, d)
		}
	}
	return out
}

// Every way logic writes a Constant is refused, with the line and where the
// Constant came from; the same program reading it is not.
func TestConstantWritesAreRefusedEverywhere(t *testing.T) {
	ldHead := "PROGRAM P\nVAR\n  K : DINT; (* @logix constant: true *)\n  KA : ARRAY [0..3] OF DINT; (* @logix constant: true *)\n  T : TON; (* @logix constant: true *)\n  X : DINT;\n  B : BOOL;\n  C : BOOL; (* @logix constant: true *)\nEND_VAR\nVAR_EXTERNAL Run : BOOL; END_VAR\nLD\n  RUNG r (* run *)\n"
	for name, c := range map[string]struct{ path, src string }{
		"nested st":    {"p.st", "PROGRAM P\nVAR\n  K : DINT; (* @logix constant: true *)\n  X : DINT;\nEND_VAR\nIF X > 1 THEN\n  CASE X OF\n    2: K := 1;\n  END_CASE;\nEND_IF;\nEND_PROGRAM\n"},
		"st instance":  {"p.st", "PROGRAM P\nVAR\n  T : TON; (* @logix constant: true *)\n  B : BOOL;\nEND_VAR\nT(IN := B, PT := T#1S);\nEND_PROGRAM\n"},
		"ld coil bit":  {"p.ld", ldHead + "    Run ( K.3 )\nEND_LD\nEND_PROGRAM\n"},
		"ld coil elem": {"p.ld", ldHead + "    Run ( KA[1] )\nEND_LD\nEND_PROGRAM\n"},
		"ld assign":    {"p.ld", ldHead + "    Run { K := 1 }\nEND_LD\nEND_PROGRAM\n"},
		"ld output":    {"p.ld", ldHead + "    Run T2:TON(PT := T#1S, Q => C)\nEND_LD\nEND_PROGRAM\n"},
		"ld call con":  {"p.ld", ldHead + "    Run T:TON(PT := T#1S, Q => B)\nEND_LD\nEND_PROGRAM\n"},
	} {
		ds := constDiags(t, c.path, c.src, Options{})
		if len(ds) == 0 {
			t.Errorf("%s: not refused", name)
			continue
		}
		if !strings.Contains(ds[0].Message, "@logix constant: true on line") || ds[0].Line == 0 {
			t.Errorf("%s: want a line and the Constant's source, got %v", name, ds[0])
		}
	}
	// A Constant from the tag file, written at controller scope.
	ds := constDiags(t, "p.st", "PROGRAM P\nVAR_EXTERNAL K : DINT; END_VAR\nK := 1;\nEND_PROGRAM\n",
		Options{LogixAttrs: map[string]TagAttrs{"K": {Constant: true}}, Tags: map[string]string{"K": "DINT"}})
	if len(ds) != 1 || !strings.Contains(ds[0].Message, "tag file logix: key") {
		t.Errorf("a controller Constant written: %v", ds)
	}
}

func TestConstantReadsAreNotRefused(t *testing.T) {
	st := "PROGRAM P\nVAR\n  K : DINT := 3; (* @logix constant: true *)\n  A : ARRAY [0..9] OF DINT;\n  X : DINT;\n  B : BOOL;\nEND_VAR\nB := K >= 1;\nX := K;\nA[K] := K;\nFOR X := 0 TO K DO B := NOT B; END_FOR;\nEND_PROGRAM\n"
	if ds := constDiags(t, "p.st", st, Options{}); len(ds) > 0 {
		t.Errorf("reads refused in ST: %v", ds)
	}
	ld := "PROGRAM P\nVAR\n  K : DINT := 3; (* @logix constant: true *)\n  X : DINT;\n  B : BOOL;\nEND_VAR\nVAR_EXTERNAL Run : BOOL; END_VAR\nLD\n  RUNG r (* run *)\n    Run GE(K, 1) ( B )\n  RUNG q (* two *)\n    Run { X := K }\nEND_LD\nEND_PROGRAM\n"
	if ds := constDiags(t, "p.ld", ld, Options{}); len(ds) > 0 {
		t.Errorf("reads refused in LD: %v", ds)
	}
}

// One source per tag: a pragma on a VAR the project moves to controller
// scope is an error pointing at the tag file.
func TestPragmaOnAControllerScopedVarIsRefused(t *testing.T) {
	_, diags, _ := WriteProgram("p.st", "PROGRAM P\nVAR\n  K : DINT := 3; (* @logix radix: Hex *)\nEND_VAR\nEND_PROGRAM\n",
		Options{Controller: "C", ControllerScoped: []string{"K"}, LogixAttrs: map[string]TagAttrs{"K": {Constant: true, ExternalAccess: "Read Only"}}})
	for _, d := range diags {
		if d.Rule == rulePragma && strings.Contains(d.Message, "tag file's logix: key") && d.Line == 3 {
			return
		}
	}
	t.Errorf("want the one-source error on line 3, got %v", diags)
}

// A BOOL shown in Hex, Binary or Octal keeps the attribute; its data stays
// 0/1 (the Studio spelling of the value is NOT MEASURED).
func TestBoolRadixPragmaIsCarried(t *testing.T) {
	for _, r := range []string{"Hex", "Binary", "Octal"} {
		out, diags, err := WriteProgram("p.st", "PROGRAM P\nVAR\n  B : BOOL; (* @logix radix: "+r+" *)\nEND_VAR\nEND_PROGRAM\n", Options{Controller: "C"})
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		if !strings.Contains(string(out), `<Tag Name="B" TagType="Base" DataType="BOOL" Radix="`+r+`" Constant="false"`) {
			t.Errorf("BOOL %s: radix not written:\n%s", r, out)
		}
	}
}

func TestFBDConstantWriteIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		vars string
		opts Options
		line int
	}{
		"pragma":   {"VAR\n  X : BOOL; (* @logix constant: true *)\nEND_VAR\nVAR_EXTERNAL A : BOOL; END_VAR\n", Options{}, 7},
		"tag file": {"VAR_EXTERNAL X : BOOL; A : BOOL; END_VAR\n", Options{LogixAttrs: map[string]TagAttrs{"X": {Constant: true}}}, 0},
	} {
		opts := c.opts
		opts.Controller = "C"
		diags, err := CheckProgram("p.fbd", "PROGRAM P\n"+c.vars+"FBD\n  X := AND(A, A)\nEND_FBD\nEND_PROGRAM")
		if name == "tag file" {
			_, diags, err = WriteRoutine("p.fbd", "PROGRAM P\n"+c.vars+"FBD\n  X := AND(A, A)\nEND_FBD\nEND_PROGRAM", Options{Controller: "C", Program: "P", Routine: "Main", LogixAttrs: c.opts.LogixAttrs})
		}
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diags {
			found = found || (d.Rule == ruleConstantWrite && d.Line > 0)
		}
		if !found {
			t.Errorf("%s: want a constant-write refusal, got %v", name, diags)
		}
	}
}

func TestConstantMemberOnAnInOutIsRefusedInLD(t *testing.T) {
	lib := "TYPE Box : STRUCT\n  V : DINT;\nEND_STRUCT\nEND_TYPE\nTYPE Pack : STRUCT\n  K : Box;\nEND_STRUCT\nEND_TYPE\n\nFUNCTION_BLOCK Bump\nVAR_IN_OUT\n  N : Box;\nEND_VAR\nN.V := N.V + 1;\nEND_FUNCTION_BLOCK\n"
	prog := "PROGRAM P\nVAR\n  KS : Pack; (* @logix constant: true *)\n  B : Bump;\nEND_VAR\nVAR_EXTERNAL Run : BOOL; END_VAR\nLD\n  RUNG r (* run *)\n    Run B:Bump(N := KS.K)\nEND_LD\nEND_PROGRAM\n"
	if ds := constDiags(t, "p.ld", prog, Options{Libs: []string{lib}}); len(ds) == 0 {
		t.Errorf("a member of a Constant on an IN_OUT was not refused")
	}
}
