package deploy

import (
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Prot is a source-protected block that uses Delay, and p a tag of it.
const (
	protDef = `<EncodedData EncodedType="AddOnInstructionDefinition" Name="Prot" Revision="1.0" EncryptionConfig="8">` +
		`<Parameters><Parameter Name="Lvl" TagType="Base" DataType="DINT" Usage="Input"/></Parameters>` +
		`<Dependencies><Dependency Type="AddOnInstructionDefinition" Name="Delay"/></Dependencies>QUJD</EncodedData>`
	protTag = `<Tag Name="p" TagType="Base" DataType="Prot"><Data Format="L5K"><![CDATA[[1,5,[0,5000,0]]]]></Data>` +
		`<Data Format="Decorated"><Structure DataType="Prot"><DataValueMember Name="Lvl" DataType="DINT" Value="5"/></Structure></Data></Tag>`
)

// withProt is doc with Prot after its other definitions and p ahead of dly.
func withProt(t *testing.T, doc []byte) []byte {
	t.Helper()
	return heldEdit(t, doc, "</AddOnInstructionDefinitions>", protDef+"</AddOnInstructionDefinitions>", `<Tag Name="dly"`, protTag+`<Tag Name="dly"`)
}

// A tag of a source-protected block that uses a block whose local preset
// changed is kept whole, and the plan says naut cannot tell which preset it
// runs with (logix-protected-preset-silent): the protected definition holds
// the start value of what it stores. Only when the preset changed.
func TestDownloadNamesAProtectedBlockWhoseUsedPresetChanged(t *testing.T) {
	for _, tc := range []struct {
		pt, line string
	}{
		{"T#2S", "MainProgram.p: kept as the controller has it; the source-protected Prot uses Delay's local t1.PRE 5000 → 2000, and naut cannot tell which preset the instance runs with, which the protected definition decides: check it in Studio"},
		{"T#5S", ""},
	} {
		full, diags, err := writer.Write(aoiLocalsSource(tc.pt, "1000"), writer.Options{
			Controller: "P1699Lab", PeriodMs: 100,
			Tags: map[string]string{"A": "BOOL", "B": "BOOL"},
		})
		if err != nil || len(diags) > 0 {
			t.Fatalf("write: %v %v", err, diags)
		}
		project := withProt(t, full)
		gen, err := l5x.Parse(project)
		if err != nil {
			t.Fatal(err)
		}
		running := withProt(t, aoiLocalsRunning(t))
		p, err := PlanValues(gen, running)
		if err != nil {
			t.Fatal(err)
		}
		if want := slices.DeleteFunc([]string{tc.line}, func(s string) bool { return s == "" }); !slices.Equal(p.Unsure, want) {
			t.Errorf("%s: Unsure = %q, want %q", tc.pt, p.Unsure, want)
		}
		if !slices.Contains(p.Kept, "MainProgram.p") || slices.ContainsFunc(slices.Concat(p.Fresh, p.Reset), func(s string) bool { return strings.HasPrefix(s, "MainProgram.p:") }) {
			t.Errorf("%s: p not kept whole: kept %q fresh %q reset %q", tc.pt, p.Kept, p.Fresh, p.Reset)
		}
		merged, err := p.Apply(project)
		if err != nil {
			t.Fatal(err)
		}
		if d := tagData(t, merged, "MainProgram", "p"); !strings.Contains(d, "[1,5,[0,5000,0]]") {
			t.Errorf("%s: p's data is not the controller's:\n%s", tc.pt, d)
		}
		if tc.line != "" && !strings.Contains(p.Summary(), "1 kept that naut cannot vouch for (MainProgram.p: kept") {
			t.Errorf("summary: %s", p.Summary())
		}
		if plan := strings.Join((&DownloadPlan{Values: p}).Lines(), "\n"); tc.line != "" && !strings.Contains(plan, "\n    "+tc.line) {
			t.Errorf("the plan lacks the line:\n%s", plan)
		}
	}
}
