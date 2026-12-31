package diff

import (
	"strings"
	"testing"
)

// -0.0 == 0.0 in Go, but a controller holding one does not hold the other:
// a sign-bit change in a stored value is CHANGED.
func TestNegativeZeroIsAChange(t *testing.T) {
	doc := func(tag string) []byte {
		return []byte(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" SoftwareRevision="38.01" TargetName="M" TargetType="Controller" ContainsContext="false">
<Controller Name="M" ProcessorType="1756-L85E" MajorRev="38" MinorRev="11"><DataTypes/><Tags>` + tag + `</Tags></Controller></RSLogix5000Content>`)
	}
	open := func(dims string) string {
		return `<Tag Name="V" TagType="Base" DataType="REAL"` + dims + ` Radix="Float" Constant="false" ExternalAccess="Read/Write">`
	}
	scalar := func(v string) string {
		return open("") + `<Data Format="Decorated"><DataValue DataType="REAL" Radix="Float" Value="` + v + `"/></Data></Tag>`
	}
	array := func(v string) string {
		return open(` Dimensions="2"`) + `<Data Format="Decorated"><Array DataType="REAL" Dimensions="2" Radix="Float"><Element Index="[0]" Value="1.0"/><Element Index="[1]" Value="` + v + `"/></Array></Data></Tag>`
	}
	member := func(v string) string {
		return `<Tag Name="V" TagType="Base" DataType="U" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="U"><DataValueMember Name="R" DataType="REAL" Radix="Float" Value="` + v + `"/></Structure></Data></Tag>`
	}
	for _, c := range []struct {
		name, up, pr string
		want         Verdict
	}{
		{"scalar", scalar("-0.0"), scalar("0.0"), Changed},
		{"scalar, the other way", scalar("0.0"), scalar("-0.0"), Changed},
		{"scalar against no data", scalar("-0.0"), open("") + `</Tag>`, Changed},
		{"scalar both negative", scalar("-0.0"), scalar("-0.0"), Same},
		{"array element", array("-0.0"), array("0.0"), Changed},
		{"array both negative", array("-0.0"), array("-0.0"), Same},
		{"structure member", member("-0.0"), member("0.0"), Changed},
		{"structure both negative", member("-0.0"), member("-0.0"), Same},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := CompareXML(doc(c.up), doc(c.pr), Options{})
			if err != nil {
				t.Fatal(err)
			}
			it := verdictOf(t, r, "tag", "V")
			want(t, it, c.want)
			if c.want == Changed && !strings.Contains(strings.Join(it.Details, " "), "initial value differs") {
				t.Errorf("details = %q", it.Details)
			}
		})
	}

	aoi := func(v string) []byte {
		return []byte(strings.Replace(string(doc("")), "<Tags></Tags>", `<AddOnInstructionDefinitions><AddOnInstructionDefinition Name="A" Revision="1.0"><Parameters>`+
			`<Parameter Name="Gain" TagType="Base" DataType="REAL" Usage="Input" Radix="Float" Required="false" Visible="true" ExternalAccess="Read/Write"><DefaultData Format="Decorated"><DataValue DataType="REAL" Radix="Float" Value="`+v+`"/></DefaultData></Parameter>`+
			`</Parameters><LocalTags/><Routines/></AddOnInstructionDefinition></AddOnInstructionDefinitions>`, 1))
	}
	t.Run("parameter default", func(t *testing.T) {
		r, err := CompareXML(aoi("-0.0"), aoi("0.0"), Options{})
		if err != nil {
			t.Fatal(err)
		}
		want(t, verdictOf(t, r, "aoi-param", "A.Gain"), Changed)
	})
}

// The raw pass drops a zero scalar's Data (a tag with none reads as zero);
// a -0.0's Data is not that.
func TestNegativeZeroDataIsNotDropped(t *testing.T) {
	for v, want := range map[string]bool{"0.0": true, "-0.0": false} {
		tag := &xnode{name: "Tag", attrs: [][2]string{{"DataType", "REAL"}}}
		data := &xnode{name: "Data", attrs: [][2]string{{"Format", "Decorated"}}, kids: []*xnode{
			{name: "DataValue", attrs: [][2]string{{"DataType", "REAL"}, {"Value", v}}},
		}}
		if got := zeroScalarData(tag, data); got != want {
			t.Errorf("zeroScalarData(%s) = %v, want %v", v, got, want)
		}
	}
}
