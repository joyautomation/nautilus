package writer

import (
	"strings"
	"testing"
)

const inoutAOILib = `FUNCTION_BLOCK Analog
VAR_INPUT Raw : REAL; END_VAR
VAR_OUTPUT Value : REAL; END_VAR
VAR calls : DINT; END_VAR
Value := Raw * 2.0;
calls := calls + 1;
END_FUNCTION_BLOCK
FUNCTION_BLOCK Monitor
VAR_IN_OUT AI : Analog; END_VAR
VAR_OUTPUT Seen : REAL; END_VAR
AI(Raw := 5.0);
Seen := AI.Value;
END_FUNCTION_BLOCK
`

// A VAR_IN_OUT of a block type is an Add-On Instruction InOut parameter of
// that AOI's type: the AOI body calls and reads it as any instance, and the
// program passes its own instance tag. The passed block's AOI is emitted
// even when the program never calls it itself.
func TestInOutParameterOfAnAOIType(t *testing.T) {
	doc, diags, err := WriteST(`PROGRAM Main
VAR a : Analog; m : Monitor; out : REAL; END_VAR
m(AI := a);
out := m.Seen;
END_PROGRAM
`, Options{Controller: "C", Libs: []string{inoutAOILib}})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		t.Error(d)
	}
	x := string(doc)
	for _, want := range []string{
		`<AddOnInstructionDefinition Name="Analog"`,
		`<Parameter Name="AI" TagType="Base" DataType="Analog" Usage="InOut" Required="true" Visible="true"/>`,
		`<![CDATA[Analog(AI, 5.0);]]>`,
		`<![CDATA[Seen := AI.Value;]]>`,
		`<Tag Name="a" TagType="Base" DataType="Analog"`,
		`<![CDATA[Monitor(m, a);]]>`,
	} {
		if !strings.Contains(x, want) {
			t.Errorf("the L5X lacks %s", want)
		}
	}
	if strings.Index(x, `<AddOnInstructionDefinition Name="Analog"`) > strings.Index(x, `<AddOnInstructionDefinition Name="Monitor"`) {
		t.Error("Monitor's definition comes before Analog's, which its parameter's type needs")
	}
}

// Logix passes an AOI only by reference: an AOI-typed VAR_INPUT or
// VAR_OUTPUT is refused, naming the section to use.
func TestAOITypedInputRefused(t *testing.T) {
	lib := strings.Replace(inoutAOILib, "VAR_IN_OUT AI : Analog; END_VAR", "VAR_INPUT AI : Analog; END_VAR", 1)
	diags, err := CheckST(`PROGRAM Main
VAR m : Monitor; END_VAR
m();
END_PROGRAM
`, lib)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range diags {
		got = append(got, d.String())
	}
	if j := strings.Join(got, "\n"); !strings.Contains(j, "VAR_INPUT AI: an Add-On Instruction instance is passed only by reference; declare it VAR_IN_OUT") {
		t.Errorf("diagnostics:\n%s", j)
	}
}

// IEC keeps an input a call leaves out at its last value. The Logix call
// binds every input, so an unbound one is written as the instance's own
// parameter, which keeps the stored value (it was written as 0, which
// wrote one).
func TestAOICallKeepsAnUnboundInput(t *testing.T) {
	lib := `FUNCTION_BLOCK Blend
VAR_INPUT A : REAL; B : REAL; On : BOOL; END_VAR
VAR_OUTPUT Y : REAL; END_VAR
Y := A + B;
END_FUNCTION_BLOCK
`
	doc, diags, err := WriteST(`PROGRAM Main
VAR m : Blend; x : REAL; END_VAR
m(B := x);
END_PROGRAM
`, Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if want := `<![CDATA[Blend(m, m.A, x, m.On);]]>`; !strings.Contains(string(doc), want) {
		t.Errorf("the L5X lacks %s:\n%s", want, doc)
	}
}

const mixLib = `FUNCTION_BLOCK Mix
VAR_INPUT
  OptIn : DINT; (* @logix required: false *)
  ReqIn : DINT;
END_VAR
VAR_IN_OUT Buf : ARRAY[0..3] OF DINT; END_VAR
VAR_OUTPUT
  ReqOut : DINT; (* @logix required: true *)
  OptOut : DINT;
END_VAR
ReqOut := ReqIn + OptIn;
OptOut := ReqOut;
Buf[0] := ReqOut;
END_FUNCTION_BLOCK
`

// A Logix ST call binds only the Required parameters: Required Inputs,
// InOuts and Required Outputs, in the definition's order (measured on a
// v38 controller: Mix(X, B, Bufs, O) builds; one operand more or fewer, or
// a non-required input among them, fails with RxSTX_E_MORE_OPERANDS or
// RxSTX_E_LESS_OPERANDS).
func TestAOICallBindsOnlyTheRequiredParameters(t *testing.T) {
	prog := func(call string) string {
		return "PROGRAM Main\nVAR_EXTERNAL B : DINT; O : DINT; O2 : DINT; Bufs : ARRAY[0..3] OF DINT; END_VAR\nVAR m : Mix; END_VAR\n" + call + "\nEND_PROGRAM\n"
	}
	doc, diags, err := WriteST(prog("m(ReqIn := B, Buf := Bufs, ReqOut => O, OptOut => O2);"), Options{Controller: "C", Libs: []string{mixLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	// The optional output is copied after the call; the required one is
	// an operand and is not copied again.
	if !strings.Contains(string(doc), "Mix(m, B, Bufs, O);") || !strings.Contains(string(doc), "O2 := m.OptOut;") || strings.Contains(string(doc), "O := m.ReqOut;") {
		t.Errorf("the call:\n%s", doc)
	}
	// A required input left out keeps its value; the optional input is no operand.
	doc, diags, err = WriteST(prog("m(Buf := Bufs, ReqOut => O);"), Options{Controller: "C", Libs: []string{mixLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if !strings.Contains(string(doc), "Mix(m, m.ReqIn, Bufs, O);") {
		t.Errorf("the call:\n%s", doc)
	}
	for _, c := range []struct{ call, want string }{
		{"m(OptIn := B, ReqIn := B, Buf := Bufs, ReqOut => O);", "input OptIn is not Required"},
		{"m(ReqIn := B, Buf := Bufs);", "output ReqOut is Required"},
	} {
		_, diags, err := WriteST(prog(c.call), Options{Controller: "C", Libs: []string{mixLib}})
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range diags {
			found = found || strings.Contains(d.Message, c.want)
		}
		if !found {
			t.Errorf("%s: diags %v lack %q", c.call, diags, c.want)
		}
	}
}
