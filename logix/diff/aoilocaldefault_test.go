package diff

import (
	"strings"
	"testing"
)

// An upload holds a structured AOI local's default in both forms, the
// writer's project in the Decorated one alone (#2187).
func TestAOILocalPackedDefault(t *testing.T) {
	param := func(name, typ, usage string) string {
		return `<Parameter Name="` + name + `" TagType="Base" DataType="` + typ + `" Usage="` + usage + `"/>`
	}
	doc := func(locals, attr, defaults string) []byte {
		return []byte(`<RSLogix5000Content SchemaRevision="1.0"><Controller Name="X"><AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Inner"><Parameters>` + param("EnableIn", "BOOL", "Input") + param("EnableOut", "BOOL", "Output") +
			param("Raw", "DINT", "Input") + param("Gain", "REAL", "Input") + param("On", "BOOL", "Output") +
			`</Parameters>` + locals + `<Routines/></AddOnInstructionDefinition>
<AddOnInstructionDefinition Name="Outer"><Parameters/><LocalTags><LocalTag Name="Limit" DataType="Inner" ExternalAccess="None"` + attr + `>` + defaults +
			`</LocalTag></LocalTags><Routines/></AddOnInstructionDefinition>
</AddOnInstructionDefinitions></Controller></RSLogix5000Content>`)
	}
	l5k := func(v string) string { return `<DefaultData Format="L5K"><![CDATA[` + v + `]]></DefaultData>` }
	dec := `<DefaultData Format="Decorated"><Structure DataType="Inner">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/><DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="Raw" DataType="DINT" Radix="Decimal" Value="7"/><DataValueMember Name="Gain" DataType="REAL" Radix="Float" Value="1.5"/>
<DataValueMember Name="On" DataType="BOOL" Value="1"/></Structure></DefaultData>`
	own := `<LocalTags><LocalTag Name="Sum" DataType="DINT"/></LocalTags>`
	zero := strings.Replace(dec, `Value="1.5"`, `Value="0.0"`, 1)
	two := strings.Replace(dec, `</Structure>`, `</Structure><Structure DataType="Inner"/>`, 1)
	for _, c := range []struct {
		name, locals, attr, packed, dec string
		want                            Verdict
	}{
		{"same values", "", "", "[5,7,1.50000000e+000]", dec, Same},
		{"EnableOut set in the L5K", "", "", "[7,7,1.50000000e+000]", dec, Same},
		{"another integer", "", "", "[5,8,1.50000000e+000]", dec, Changed},
		{"another REAL", "", "", "[5,7,2.50000000e+000]", dec, Changed},
		{"a negative zero", "", "", "[5,7,-0.00000000e+000]", zero, Changed},
		{"another BOOL", "", "", "[1,7,1.50000000e+000]", dec, Changed},
		{"a bit no BOOL holds", "", "", "[13,7,1.50000000e+000]", dec, Changed},
		{"an element more", "", "", "[5,7,1.50000000e+000,0]", dec, Changed},
		{"the block has locals", own, "", "[5,7,1.50000000e+000,0]", dec, Changed},
		{"an array local", "", ` Dimensions="2"`, "[5,7,1.50000000e+000]", dec, Changed},
		{"two Decorated structures", "", "", "[5,7,1.50000000e+000]", two, Changed},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := CompareXML(doc(c.locals, c.attr, l5k(c.packed)+c.dec), doc(c.locals, c.attr, c.dec), Options{})
			if err != nil {
				t.Fatal(err)
			}
			it := verdictOf(t, r, "tag", "AOI:Outer.Limit")
			want(t, it, c.want)
			if c.want == Changed && !strings.Contains(strings.Join(it.Details, " "), `Format="L5K"`) {
				t.Errorf("details = %q", it.Details)
			}
		})
	}

	// A default that really differs: both of the upload's forms say Raw 8.
	eight := strings.Replace(dec, `Value="7"`, `Value="8"`, 1)
	r, err := CompareXML(doc("", "", l5k("[5,8,1.50000000e+000]")+eight), doc("", "", dec), Options{})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "tag", "AOI:Outer.Limit"), Changed)
}

// A render's piece may hold the outer block without the inner one's
// definition: the upload's proves it, so the two sides still agree.
func TestAOILocalPackedDefaultInAPieceWithoutTheBlock(t *testing.T) {
	block := `<AddOnInstructionDefinition Name="Inner"><Parameters><Parameter Name="EnableIn" TagType="Base" DataType="BOOL" Usage="Input"/></Parameters><LocalTags/><Routines/></AddOnInstructionDefinition>`
	doc := func(blocks string) []byte {
		return []byte(`<RSLogix5000Content SchemaRevision="1.0"><Controller Name="X"><AddOnInstructionDefinitions>` + blocks +
			`<AddOnInstructionDefinition Name="Outer"><Parameters/><LocalTags><LocalTag Name="Limit" DataType="Inner"><DefaultData Format="L5K"><![CDATA[[1]]]></DefaultData>` +
			`<DefaultData Format="Decorated"><Structure DataType="Inner"><DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/></Structure></DefaultData>` +
			`</LocalTag></LocalTags><Routines/></AddOnInstructionDefinition></AddOnInstructionDefinitions></Controller></RSLogix5000Content>`)
	}
	r, err := CompareRenders(doc(block), []Piece{{XML: doc(""), Part: PartAll}, {XML: doc(block), Part: PartAll}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "tag", "AOI:Outer.Limit"), Same)
}
