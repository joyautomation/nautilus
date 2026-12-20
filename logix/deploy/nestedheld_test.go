package deploy

import (
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Outer holds a Hold, whose call in Outer's body leaves every input out.
const outerLib = `FUNCTION_BLOCK Outer
VAR_INPUT
  In : BOOL;
END_VAR
VAR_OUTPUT
  Out : BOOL;
END_VAR
VAR
  inner : Hold;
  t1 : TON;
END_VAR
LD
  RUNG r (* the inner call leaves every input out *)
    In inner:Hold() ( Out )
  RUNG d (* a local timer *)
    In t1:TON(PT := T#5S)
END_LD
END_FUNCTION_BLOCK
`

// Top holds an Outer: the Hold is two blocks down.
const topLib = `FUNCTION_BLOCK Top
VAR_OUTPUT
  Out : BOOL;
END_VAR
VAR
  mid : Outer;
END_VAR
LD
  RUNG r (* runs the middle block *)
    mid:Outer() ( Out )
END_LD
END_FUNCTION_BLOCK
`

func outerSource(decl string) string {
	return "PROGRAM Main\nVAR\n  o : Outer;\n  Y : BOOL;\n" + decl + "END_VAR\nLD\n  RUNG r_o (* runs the outer block *)\n    o:Outer() ( Y )\nEND_LD\nEND_PROGRAM\n"
}

func outerDoc(t *testing.T, src string) []byte {
	t.Helper()
	raw, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Libs: []string{heldLib, outerLib, topLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	return raw
}

const (
	newInner = "Hold(inner,en_r_inner,inner.B,inner.N,inner.R,inner.T)"
	oldInner = "Hold(inner,en_r_inner,0,0,0,0)" // what the writer wrote before #1977
)

// An instance inside a block kept whole keeps the literal the block's old
// body stored in it (logix-stale-zero-nested): naut cannot read or set it
// there, so the plan names each input, once for every tag that holds it,
// and keeps the data as the controller has it.
func TestDownloadNamesAnOldLiteralInANestedInstance(t *testing.T) {
	const tail = ", and the download keeps Main.o, Main.o2 as the controller has it, where naut cannot read the input, and no later plan shows this: set it in Studio, on the instance, or give the tag a new name, so that the whole instance starts at the project's values and the download removes the old tag"
	src := outerSource("  o2 : Outer;\n")
	gen, err := l5x.Parse(outerDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, heldEdit(t, outerDoc(t, src), newInner, oldInner))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"Outer's local inner.B may hold 0, the literal the controller's Outer passes there, not the project's 1: the project's Outer leaves the input at its own value" + tail,
		"Outer's local inner.N may hold 0, the literal the controller's Outer passes there, not the project's 4: the project's Outer leaves the input at its own value" + tail,
		"Outer's local inner.R may hold 0, the literal the controller's Outer passes there, not the project's 2.5: the project's Outer leaves the input at its own value" + tail,
		"Outer's local inner.T may hold 0, the literal the controller's Outer passes there, not the project's 1500: the project's Outer leaves the input at its own value" + tail,
	}
	if !slices.Equal(p.InputsKept, want) || len(p.Inputs) != 0 {
		t.Errorf("InputsKept = %q\nInputs = %q", p.InputsKept, p.Inputs)
	}
	if !slices.Contains(p.Kept, "Main.o") || !slices.Contains(p.Kept, "Main.o2") {
		t.Errorf("Kept = %q", p.Kept)
	}
	if plan := strings.Join((&DownloadPlan{Values: p}).Lines(), "\n"); !strings.Contains(plan, "\n    "+want[0]) {
		t.Errorf("the plan lacks the line:\n%s", plan)
	}
}

// No line where nothing of the old literal can be left: the literal is the
// project's value, the project's body passes one too, or the download does
// not keep the holder whole.
func TestANestedInstanceThatIsFineIsNotNamed(t *testing.T) {
	src := outerSource("")
	for _, tc := range []struct {
		name              string
		running, project  []string // old, new pairs in each document
		kept, reset, line string   // a tag in Kept, in Reset; the line, "" for none
		not               string   // in no line
	}{
		{"the project's values", []string{newInner, "Hold(inner,en_r_inner,1,4,2.5,1500)"}, nil, "Main.o", "", "", ""},
		{"one of them another", []string{newInner, "Hold(inner,en_r_inner,1,4,2.5,9)"}, nil, "Main.o", "", "inner.T may hold 9", ""},
		{"the project passes the same literal", []string{newInner, oldInner}, []string{newInner, oldInner}, "Main.o", "", "", ""},
		{"the project passes another literal", []string{newInner, oldInner}, []string{newInner, "Hold(inner,en_r_inner,1,4,2.5,7)"}, "Main.o", "", "", ""},
		{"the new body writes it at the head of a rung", []string{newInner, oldInner}, []string{"XIC(In)OTE(en_r_inner);", "MOV(5,inner.N)XIC(In)OTE(en_r_inner);"}, "Main.o", "", "inner.B may hold 0", "inner.N"},
		{"an OTE writes it behind a contact", []string{newInner, oldInner}, []string{"XIC(inner.Q)OTE(Out);", "XIC(inner.Q)OTE(inner.B);"}, "Main.o", "", "inner.N may hold 0", "inner.B"},
		{"the new body writes the instance whole", []string{newInner, oldInner}, []string{"XIC(In)OTE(en_r_inner);", "COP(spare,inner,1)XIC(In)OTE(en_r_inner);"}, "Main.o", "", "", ""},
		// The line comes once: a write that may not run leaves it.
		{"a write behind a contact", []string{newInner, oldInner}, []string{"XIC(inner.Q)OTE(Out);", "XIC(inner.Q)OTE(Out)MOV(5,inner.N)XIC(inner.B)OTE(Out);"}, "Main.o", "", "inner.N may hold 0", ""},
		{"a write in a body that can skip a rung", []string{newInner, oldInner}, []string{"XIC(In)OTE(en_r_inner);", "MOV(5,inner.N)XIC(In)OTE(en_r_inner);", "XIC(inner.Q)OTE(Out);", "XIC(inner.Q)OTE(Out)JMP(L1);"}, "Main.o", "", "inner.N may hold 0", ""},
		{"a write of a member whose name starts the same", []string{newInner, oldInner}, []string{"XIC(In)OTE(en_r_inner);", "MOV(5,inner.NX)XIC(In)OTE(en_r_inner);"}, "Main.o", "", "inner.N may hold 0", ""},
		{"a local that is an array of blocks", []string{newInner, oldInner, `<LocalTag Name="inner" DataType="Hold"`, `<LocalTag Name="inner" DataType="Hold" Dimensions="2"`}, []string{`<LocalTag Name="inner" DataType="Hold"`, `<LocalTag Name="inner" DataType="Hold" Dimensions="2"`}, "Main.o", "", "", ""},
		// Two old calls: the literal that is the value is left out.
		{"two literals, one the value", []string{newInner, "Hold(inner,en_r_inner,1,4,2.5,1500)Hold(inner,en_r_inner,1,9,2.5,1500)"}, nil, "Main.o", "", "inner.N may hold 9, the literal the controller's Outer passes there, not the project's 4", ""},
		{"two literals, neither the value", []string{newInner, "Hold(inner,en_r_inner,1,0,2.5,1500)Hold(inner,en_r_inner,1,9,2.5,1500)"}, nil, "Main.o", "", "inner.N may hold 0 or 9, one of the literals the controller's Outer passes there, not the project's 4", ""},
		{"the holder's locals start at the new definition", []string{newInner, oldInner, "<![CDATA[[0,5000,0]]]>", "<![CDATA[[0,3000,0]]]>", `Name="PRE" DataType="DINT" Radix="Decimal" Value="5000"`, `Name="PRE" DataType="DINT" Radix="Decimal" Value="3000"`}, nil, "", "", "", ""},
		{"the holder is reset", []string{newInner, oldInner, `<LocalTag Name="inner"`, `<LocalTag Name="spare" DataType="DINT" Radix="Decimal" ExternalAccess="None"/><LocalTag Name="inner"`}, nil, "", "Main.o", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := heldEdit(t, outerDoc(t, src), tc.project...)
			gen, err := l5x.Parse(doc)
			if err != nil {
				t.Fatal(err)
			}
			p, err := PlanValues(gen, heldEdit(t, outerDoc(t, src), tc.running...))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Join(p.InputsKept, "\n")
			if (lines == "") != (tc.line == "") || !strings.Contains(lines, tc.line) || tc.not != "" && strings.Contains(lines, tc.not) {
				t.Errorf("InputsKept = %q, want %q and no %q", p.InputsKept, tc.line, tc.not)
			}
			if tc.kept != "" && !slices.Contains(p.Kept, tc.kept) {
				t.Errorf("Kept = %q", p.Kept)
			}
			if tc.reset != "" && !slices.ContainsFunc(p.Reset, func(r string) bool { return strings.HasPrefix(r, tc.reset+":") }) {
				t.Errorf("Reset = %q", p.Reset)
			}
			if tc.kept == "" && tc.reset == "" && !slices.ContainsFunc(p.Fresh, func(r string) bool { return strings.HasPrefix(r, "Main.o: parameters kept") }) {
				t.Errorf("Fresh = %q", p.Fresh)
			}
		})
	}
}

// Two blocks down, the line names the block that holds the instance.
func TestDownloadNamesAnOldLiteralTwoBlocksDown(t *testing.T) {
	src := "PROGRAM Main\nVAR\n  top : Top;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r_t (* runs the top block *)\n    top:Top() ( Y )\nEND_LD\nEND_PROGRAM\n"
	gen, err := l5x.Parse(outerDoc(t, src))
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, heldEdit(t, outerDoc(t, src), newInner, "Hold(inner,en_r_inner,1,4,2.5,0)"))
	if err != nil {
		t.Fatal(err)
	}
	want := "Outer's local inner.T may hold 0, the literal the controller's Outer passes there, not the project's 1500: the project's Outer leaves the input at its own value, and the download keeps Main.top as the controller has it"
	if len(p.InputsKept) != 1 || !strings.HasPrefix(p.InputsKept[0], want) {
		t.Errorf("InputsKept = %q", p.InputsKept)
	}
}

// The literal is compared with what the input starts at inside the holder:
// the holder's own value for its local where it states one (N := 0 here),
// else the block's default.
func TestANestedInputStartsAtTheHoldersValue(t *testing.T) {
	lib := strings.Replace(outerLib, "inner : Hold;", "inner : Hold := (N := 0);", 1)
	write := func() []byte {
		raw, diags, err := writer.Write(outerSource(""), writer.Options{Controller: "DemoLine", Libs: []string{heldLib, lib}})
		if err != nil || len(diags) > 0 {
			t.Fatalf("write: %v %v", err, diags)
		}
		return raw
	}
	const n = `<DataValueMember Name="N" DataType="DINT" Radix="Decimal" Value="0"/>`
	for _, tc := range []struct {
		name    string
		project []string
		n       string // in the line of N, "" for no line
	}{
		{"the holder's value", nil, ""},
		{"the holder states none", []string{"<LocalTag Name=\"inner\" DataType=\"Hold\" ExternalAccess=\"None\">\n<DefaultData Format=\"Decorated\">\n<Structure DataType=\"Hold\">\n<DataValueMember Name=\"EnableIn\" DataType=\"BOOL\" Value=\"1\"/>\n<DataValueMember Name=\"EnableOut\" DataType=\"BOOL\" Value=\"0\"/>\n<DataValueMember Name=\"Run\" DataType=\"BOOL\" Value=\"0\"/>\n<DataValueMember Name=\"B\" DataType=\"BOOL\" Value=\"1\"/>\n" + n, "<LocalTag Name=\"inner\" DataType=\"Hold\" ExternalAccess=\"None\">\n<DefaultData Format=\"Decorated\">\n<Structure DataType=\"Hold\">\n<DataValueMember Name=\"EnableIn\" DataType=\"BOOL\" Value=\"1\"/>\n<DataValueMember Name=\"EnableOut\" DataType=\"BOOL\" Value=\"0\"/>\n<DataValueMember Name=\"Run\" DataType=\"BOOL\" Value=\"0\"/>\n<DataValueMember Name=\"B\" DataType=\"BOOL\" Value=\"1\"/>\n"},
			"inner.N may hold 0, the literal the controller's Outer passes there, not the project's 4:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gen, err := l5x.Parse(heldEdit(t, write(), tc.project...))
			if err != nil {
				t.Fatal(err)
			}
			p, err := PlanValues(gen, heldEdit(t, write(), newInner, oldInner))
			if err != nil {
				t.Fatal(err)
			}
			var lines []string
			for _, l := range p.InputsKept {
				lines = append(lines, l[:strings.Index(l, " may hold")])
			}
			want := []string{"Outer's local inner.B", "Outer's local inner.R", "Outer's local inner.T"}
			if tc.n != "" {
				want = []string{"Outer's local inner.B", "Outer's local inner.N", "Outer's local inner.R", "Outer's local inner.T"}
			}
			if !slices.Equal(lines, want) || tc.n != "" && !strings.Contains(strings.Join(p.InputsKept, "\n"), tc.n) {
				t.Errorf("InputsKept = %q", p.InputsKept)
			}
		})
	}
}

// An array of holders (which a naut project does not state, a controller
// can hold) is named as one tag.
func TestDownloadNamesAnOldLiteralInAnArrayOfHolders(t *testing.T) {
	const one = `<Structure DataType="Outer">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="In" DataType="BOOL" Value="0"/>
<DataValueMember Name="Out" DataType="BOOL" Value="0"/>
</Structure>`
	array := []string{
		`<Tag Name="o" TagType="Base" DataType="Outer" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
` + one,
		`<Tag Name="o" TagType="Base" DataType="Outer" Dimensions="2" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated">
<Array DataType="Outer" Dimensions="2"><Element Index="[0]">` + one + `</Element><Element Index="[1]">` + one + `</Element></Array>`,
		"Outer(o,1)", "Outer(o[0],1)",
	}
	src := outerSource("")
	gen, err := l5x.Parse(heldEdit(t, outerDoc(t, src), array...))
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, heldEdit(t, outerDoc(t, src), append([]string{newInner, "Hold(inner,en_r_inner,1,4,2.5,0)"}, array...)...))
	if err != nil {
		t.Fatal(err)
	}
	want := "Outer's local inner.T may hold 0, the literal the controller's Outer passes there, not the project's 1500: the project's Outer leaves the input at its own value, and the download keeps Main.o as the controller has it"
	if len(p.InputsKept) != 1 || !strings.HasPrefix(p.InputsKept[0], want) || !slices.Contains(p.Kept, "Main.o") {
		t.Errorf("InputsKept = %q\nKept = %q\nReset = %q", p.InputsKept, p.Kept, p.Reset)
	}
}

// Another block's call in the new body writes the input only through an
// Output or InOut: an Input of it reads.
func TestANestedInputAnotherCallMayWrite(t *testing.T) {
	const bump = "FUNCTION_BLOCK Bump\nVAR_IN_OUT\n  X : ARRAY[0..1] OF DINT;\nEND_VAR\nVAR_OUTPUT\n  Q : BOOL;\nEND_VAR\nX[0] := X[0] + 1;\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM Main\nVAR\n  o : Outer;\n  b : Bump;\n  c : ARRAY[0..1] OF DINT;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r_o (* runs the outer block *)\n    o:Outer() ( Y )\n  RUNG r_b (* bumps c *)\n    b:Bump(X := c) ( Y )\nEND_LD\nEND_PROGRAM\n"
	write := func() []byte {
		raw, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Libs: []string{heldLib, outerLib, bump}})
		if err != nil || len(diags) > 0 {
			t.Fatalf("write: %v %v", err, diags)
		}
		return raw
	}
	for _, tc := range []struct{ name, rung, n string }{
		{"an Input of another call", "Hold(spare,1,inner.N,0,0,0)", "inner.N may hold 0"},
		{"an InOut of another call", "Bump(b2,inner.N)", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gen, err := l5x.Parse(heldEdit(t, write(), "XIC(In)OTE(en_r_inner);", tc.rung+"XIC(In)OTE(en_r_inner);"))
			if err != nil {
				t.Fatal(err)
			}
			p, err := PlanValues(gen, heldEdit(t, write(), newInner, oldInner))
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Join(p.InputsKept, "\n")
			if !strings.Contains(lines, "inner.B may hold 0") || (tc.n == "") == strings.Contains(lines, "inner.N may hold 0") {
				t.Errorf("InputsKept = %q", p.InputsKept)
			}
		})
	}
}

// The controller's body is read with the controller's block: here the
// project renamed Hold to Hold2.
func TestDownloadNamesAnOldLiteralInARenamedNestedBlock(t *testing.T) {
	src := outerSource("")
	raw, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Libs: []string{
		strings.ReplaceAll(heldLib, "Hold", "Hold2"), strings.ReplaceAll(outerLib, "Hold", "Hold2")}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	gen, err := l5x.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, heldEdit(t, outerDoc(t, src), newInner, "Hold(inner,en_r_inner,1,4,2.5,0)"))
	if err != nil {
		t.Fatal(err)
	}
	want := "Outer's local inner.T may hold 0, the literal the controller's Outer passes there, not the project's 1500"
	if len(p.InputsKept) != 1 || !strings.HasPrefix(p.InputsKept[0], want) || !slices.Contains(p.Kept, "Main.o") {
		t.Errorf("InputsKept = %q\nKept = %q", p.InputsKept, p.Kept)
	}
}

// A tag of any type that stores the holder is named with it: a
// source-protected block that uses Outer, a structure with an Outer in it
// (neither of which a naut project states). Each is kept whole, as before.
func TestDownloadNamesEveryTagThatStoresTheHolder(t *testing.T) {
	const (
		prot = `<EncodedData EncodedType="AddOnInstructionDefinition" Name="Prot" Revision="1.0" EncryptionConfig="8">` +
			`<Parameters><Parameter Name="Lvl" TagType="Base" DataType="DINT" Usage="Input"/></Parameters>` +
			`<Dependencies><Dependency Type="AddOnInstructionDefinition" Name="Outer"/></Dependencies>QUJD</EncodedData>`
		box  = `<DataType Name="Box" Family="NoFamily" Class="User"><Members><Member Name="b" DataType="Outer" Dimension="0" Radix="NullType" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType>`
		tags = `<Tag Name="p" TagType="Base" DataType="Prot"><Data Format="L5K"><![CDATA[[1,5,[1,0]]]]></Data>` +
			`<Data Format="Decorated"><Structure DataType="Prot"><DataValueMember Name="Lvl" DataType="DINT" Value="5"/></Structure></Data></Tag>` +
			`<Tag Name="x" TagType="Base" DataType="Box"><Data Format="L5K"><![CDATA[[[1,[3,0]]]]]></Data>` +
			`<Data Format="Decorated"><Structure DataType="Box"><StructureMember Name="b" DataType="Outer"><DataValueMember Name="In" DataType="BOOL" Value="0"/></StructureMember></Structure></Data></Tag>`
	)
	add := func(doc []byte) []byte {
		return heldEdit(t, doc, "<DataTypes/>", "<DataTypes>"+box+"</DataTypes>", "</AddOnInstructionDefinitions>", prot+"</AddOnInstructionDefinitions>", `<Tag Name="o"`, tags+`<Tag Name="o"`)
	}
	src := outerSource("")
	project := add(outerDoc(t, src))
	gen, err := l5x.Parse(project)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, add(heldEdit(t, outerDoc(t, src), newInner, "Hold(inner,en_r_inner,1,4,2.5,0)")))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.InputsKept) != 1 || !strings.Contains(p.InputsKept[0], "the download keeps Main.o, Main.p, Main.x as the controller has it") {
		t.Errorf("InputsKept = %q", p.InputsKept)
	}
	if !slices.Contains(p.Kept, "Main.p") || !slices.Contains(p.Kept, "Main.x") || len(p.Reset)+len(p.Fresh) != 0 {
		t.Errorf("Kept = %q\nReset = %q\nFresh = %q", p.Kept, p.Reset, p.Fresh)
	}
	merged, err := p.Apply(project)
	if err != nil {
		t.Fatal(err)
	}
	if d := tagData(t, merged, "Main", "p") + tagData(t, merged, "Main", "x"); !strings.Contains(d, "[1,5,[1,0]]") || !strings.Contains(d, "[[1,[3,0]]]") {
		t.Errorf("p and x are not the controller's:\n%s", d)
	}
}
