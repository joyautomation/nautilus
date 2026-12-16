package diff

import (
	"strings"
	"testing"
)

// Logix lists in each exported type and Add-On Instruction the ones it uses,
// and the writer sends no such list. A list that says no more than the
// definition itself is no difference; any other one still is.
func TestDependenciesTheDefinitionAccountsFor(t *testing.T) {
	list := func(entries ...string) string {
		out := "<Dependencies>"
		for _, e := range entries {
			kind, name, _ := strings.Cut(e, " ")
			out += `<Dependency Type="` + kind + `" Name="` + name + `"/>`
		}
		return out + "</Dependencies>"
	}
	udt := func(access, deps string) sections {
		return sections{udts: `<DataType Name="U" Family="NoFamily" Class="User"><Members>` +
			`<Member Name="s" DataType="Step" Dimension="4" Radix="NullType" Hidden="false" ExternalAccess="` + access + `"/></Members>` + deps + `</DataType>`}
	}
	aoiWith := func(routine, deps string) sections {
		return sections{aois: `<AddOnInstructionDefinition Name="A" Revision="1.0"><Parameters>` +
			`<Parameter Name="p" TagType="Base" DataType="Step" Usage="InOut" Constant="false"/></Parameters>` +
			`<LocalTags><LocalTag Name="inner" DataType="Scaler" ExternalAccess="None"/></LocalTags>` +
			`<Routines>` + routine + `</Routines>` + deps + `</AddOnInstructionDefinition>`}
	}
	const code = `<Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text>Scaler(inner,x);</Text></Rung></RLLContent></Routine>`
	aoi := func(deps string) sections { return aoiWith(code, deps) }
	const rw = "Read/Write"
	uses := list("DataType Step", "AddOnInstructionDefinition Scaler")
	for _, c := range []struct {
		name, kind, item string
		up, pr           sections
		want             Verdict
	}{
		{"a type's", "udt", "U", udt(rw, list("DataType Step")), udt(rw, ""), Same},
		{"an instruction's, by parameter and local tag", "aoi", "A", aoi(uses), aoi(""), Same},
		{"another case of the name", "udt", "U", udt(rw, list("DataType STEP")), udt(rw, ""), Same},
		{"on the project's side alone", "aoi", "A", aoi(""), aoi(uses), Same},
		{"in another order", "aoi", "A", aoi(uses), aoi(list("AddOnInstructionDefinition Scaler", "DataType Step")), Same},

		{"a real difference beside it", "udt", "U", udt(rw, list("DataType Step")), udt("None", ""), Changed},
		{"a name the type does not use", "udt", "U", udt(rw, list("DataType Step", "DataType Other")), udt(rw, ""), Changed},
		{"a name the instruction does not use", "aoi", "A", aoi(list("AddOnInstructionDefinition Other")), aoi(""), Changed},
		{"such a name on the project's side", "udt", "U", udt(rw, list("DataType Step")), udt(rw, list("DataType Other")), Changed},
		{"another kind of entry", "aoi", "A", aoi(list("Module Scaler")), aoi(""), Changed},
		{"an attribute not known", "udt", "U", udt(rw, strings.Replace(list("DataType Step"), `"/>`, `" Revision="2.0"/>`, 1)), udt(rw, ""), Changed},
		{"one on the list itself", "udt", "U", udt(rw, strings.Replace(list("DataType Step"), `<Dependencies>`, `<Dependencies Level="1">`, 1)), udt(rw, ""), Changed},
		{"an element not known", "udt", "U", udt(rw, `<Dependencies><Needs Type="DataType" Name="Step"/></Dependencies>`), udt(rw, ""), Changed},
		{"an entry that holds an element", "udt", "U", udt(rw, `<Dependencies><Dependency Type="DataType" Name="Step"><Added/></Dependency></Dependencies>`), udt(rw, ""), Changed},
		{"an entry that holds text", "udt", "U", udt(rw, `<Dependencies><Dependency Type="DataType" Name="Step">more</Dependency></Dependencies>`), udt(rw, ""), Changed},
		{"text on the list itself", "udt", "U", udt(rw, `<Dependencies>more<Dependency Type="DataType" Name="Step"/></Dependencies>`), udt(rw, ""), Changed},
		{"an entry without a name, beside a member without a type", "udt", "U",
			sections{udts: `<DataType Name="U" Class="User"><Members><Member Name="s"/></Members>` + list("DataType ") + `</DataType>`},
			sections{udts: `<DataType Name="U" Class="User"><Members><Member Name="s"/></Members></DataType>`}, Changed},
		{"a list on another kind of item", "program", "P",
			sections{programs: strings.Replace(prog1(""), "<Tags/>", "<Dependencies/><Tags/>", 1)}, sections{programs: prog1("")}, Changed},
		{"another empty element", "udt", "U", udt(rw, "<Added/>"), udt(rw, ""), Changed},
		{"a definition with encoded parts", "aoi", "A",
			aoiWith(`<EncodedData EncodedType="Routine" Name="Logic">abc</EncodedData>`, uses),
			aoiWith(`<EncodedData EncodedType="Routine" Name="Logic">abc</EncodedData>`, ""), Changed},
	} {
		t.Run(c.name, func(t *testing.T) {
			want(t, verdictOf(t, cmpXML(t, c.up, c.pr), c.kind, c.item), c.want)
		})
	}
}
