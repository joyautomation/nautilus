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
