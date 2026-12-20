package deploy

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A download keeps a structure's value by name where the two sides have the
// same members at other places of the packed data.

func pkType(name string, members ...string) string {
	return `<DataType Name="` + name + `" Class="User"><Members>` + strings.Join(members, "") + `</Members></DataType>`
}

func pkMember(name, typ string, more ...string) string {
	hidden := "false"
	if slices.Contains(more, "hidden") {
		hidden = "true"
		more = slices.DeleteFunc(slices.Clone(more), func(s string) bool { return s == "hidden" })
	}
	return `<Member Name="` + name + `" DataType="` + typ + `" Dimension="0" Hidden="` + hidden + `" ` + strings.Join(more, " ") + `/>`
}

func pkBit(name, host string, n int) string {
	return pkMember(name, "BIT", fmt.Sprintf(`Target="%s" BitNumber="%d"`, host, n))
}

// pkPanel is Panel: A, Held on bit 0 of a hidden SINT and Late on bit late,
// and the members of more.
func pkPanel(late int, more ...string) string {
	return pkType("Panel", append([]string{pkMember("A", "DINT"), pkMember("ZZPanel1", "SINT", "hidden"), pkBit("Held", "ZZPanel1", 0), pkBit("Late", "ZZPanel1", late)}, more...)...)
}

// pkTwoHosts is Panel with two hosts and Late on bit 3 of the one named.
func pkTwoHosts(late string) string {
	return pkType("Panel", pkMember("A", "DINT"), pkMember("ZZPanel1", "SINT", "hidden"), pkMember("ZZPanel2", "SINT", "hidden"),
		pkBit("Held", "ZZPanel1", 0), pkBit("More", "ZZPanel2", 0), pkBit("Late", late, 3))
}

func pkTag(name, typ, attrs, packed, named string) string {
	s := `<Tag Name="` + name + `" TagType="Base" DataType="` + typ + `" ` + attrs + `>`
	if packed != "" {
		s += `<Data Format="L5K"><![CDATA[` + packed + `]]></Data>`
	}
	if named != "" {
		s += `<Data Format="Decorated">` + named + `</Data>`
	}
	return s + `</Tag>`
}

func pkDoc(types, aois, tags string) string {
	return `<RSLogix5000Content><Controller Name="C"><DataTypes>` + types + `</DataTypes><AddOnInstructionDefinitions>` + aois +
		`</AddOnInstructionDefinitions><Tags>` + tags + `</Tags><Programs/></Controller></RSLogix5000Content>`
}

const pkLate = `<DataValueMember Name="A" DataType="DINT" Value="7"/><DataValueMember Name="Held" DataType="BOOL" Value="0"/><DataValueMember Name="Late" DataType="BOOL" Value="1"/>`

func pkStruct(typ, body string) string {
	return `<Structure DataType="` + typ + `">` + body + `</Structure>`
}

// pkBlock is an Add-On Instruction with a parameter Lvl and what more adds.
func pkBlock(name, params, locals string) string {
	return `<AddOnInstructionDefinition Name="` + name + `"><Parameters><Parameter Name="Lvl" TagType="Base" DataType="DINT" Usage="Input"/>` + params +
		`</Parameters><LocalTags>` + locals + `</LocalTags><Routines/></AddOnInstructionDefinition>`
}

// pkInner is a type of another name than Panel with Late on bit late.
func pkInner(name string, late int) string {
	return strings.Replace(pkPanel(late), `"Panel"`, `"`+name+`"`, 1)
}

// pkProtected is a source-protected Blk with a parameter Lvl and an InOut of
// Panel, and pkNoParams one whose clear part states no parameter.
const (
	pkUses      = `<Dependencies><Dependency Type="DataType" Name="Panel"/></Dependencies>QUJD</EncodedData>`
	pkNoParams  = `<EncodedData EncodedType="AddOnInstructionDefinition" Name="Blk">` + pkUses
	pkProtected = `<EncodedData EncodedType="AddOnInstructionDefinition" Name="Blk"><Parameters><Parameter Name="Lvl" TagType="Base" DataType="DINT" Usage="Input"/>` +
		`<Parameter Name="Io" TagType="Base" DataType="Panel" Usage="InOut"/></Parameters>` + pkUses
)

func TestKeepValuesOfATypePackedOtherwise(t *testing.T) {
	const local = `<LocalTag Name="G" DataType="Panel"/>`
	const inout = `<Parameter Name="Io" TagType="Base" DataType="Panel" Usage="InOut"/>`
	pkLint := strings.Replace(pkProtected, `"DINT"`, `"LINT"`, 1)
	lvl := pkStruct("Blk", `<DataValueMember Name="Lvl" DataType="DINT" Value="50"/>`)
	p1 := func(more string) string { return pkStruct("Panel", pkLate+more) }
	str := func(text string) string {
		return `<StructureMember Name="S" DataType="STRING"><DataValueMember Name="LEN" DataType="DINT" Radix="Decimal" Value="2"/>` +
			`<DataValueMember Name="DATA" DataType="STRING" Radix="ASCII"><![CDATA[` + text + `]]></DataValueMember></StructureMember>`
	}
	date := func(v string) string {
		return `<DataValueMember Name="At" DataType="LINT" Radix="Date/Time" Value="` + v + `"/>`
	}
	plain := pkType("Panel", pkMember("A", "DINT"), pkMember("Held", "BOOL"), pkMember("Late", "BOOL"))
	const moved = "Panel is packed otherwise than on the controller"
	for _, c := range []struct {
		name             string
		have, want       string // the types on the controller and in the project
		haveAOI, wantAOI string
		typ, attrs       string // of the tag t1 (Panel)
		packed, named    string // its data on the controller
		// Which list of the plan names t1, and the line there ("" = Kept,
		// with the packed data).
		byName, fresh, reset string
	}{
		{name: "the same bits", have: pkPanel(3), want: pkPanel(3), packed: "[7,8]", named: p1("")},
		{name: "another name for the hidden host", have: pkPanel(3), want: strings.ReplaceAll(pkPanel(3), "ZZPanel1", "ZZPanel9"), packed: "[7,8]", named: p1("")},
		{name: "a bit moved", have: pkPanel(3), want: pkPanel(4), packed: "[7,8]", named: p1(""), byName: "1 kept by name: " + moved + " (t1)"},
		{name: "a wider host", have: pkPanel(3), want: strings.Replace(pkPanel(3), `"SINT"`, `"INT"`, 1), packed: "[7,8]", named: p1(""), byName: "1 kept by name: " + moved + " (t1)"},
		{name: "the host moved", have: pkPanel(3), want: pkType("Panel", pkMember("ZZPanel1", "SINT", "hidden"), pkMember("A", "DINT"), pkBit("Held", "ZZPanel1", 0), pkBit("Late", "ZZPanel1", 3)),
			packed: "[7,8]", named: p1(""), byName: "1 kept by name: " + moved + " (t1)"},
		{name: "a second host", have: pkPanel(3), want: pkType("Panel", pkMember("A", "DINT"), pkMember("ZZPanel1", "SINT", "hidden"), pkBit("Held", "ZZPanel1", 0), pkMember("ZZPanel2", "SINT", "hidden"), pkBit("Late", "ZZPanel2", 3)),
			packed: "[7,8]", named: p1(""), byName: "1 kept by name: " + moved + " (t1)"},
		{name: "a bit on the other of two hosts", have: pkTwoHosts("ZZPanel1"), want: pkTwoHosts("ZZPanel2"), packed: "[7,8,0]", named: p1(""), byName: "1 kept by name: " + moved + " (t1)"},
		{name: "a project that states no bits", have: pkPanel(3), want: plain, packed: "[7,8]", named: p1(""), byName: "1 kept by name: " + moved + " (t1)"},
		{name: "no bits on either side", have: plain, want: plain, packed: "[7,0,1]", named: p1("")},
		{name: "an array", have: pkPanel(3), want: pkPanel(4), attrs: `Dimensions="1"`, packed: "[[7,8]]",
			named: `<Array DataType="Panel" Dimensions="1"><Element Index="[0]">` + p1("") + `</Element></Array>`, byName: "1 kept by name: " + moved + " (t1)"},
		{name: "in another type", have: pkPanel(3) + pkType("Line", pkMember("In", "Panel")), want: pkPanel(4) + pkType("Line", pkMember("In", "Panel")), typ: "Line", packed: "[[7,8]]",
			named: pkStruct("Line", `<StructureMember Name="In" DataType="Panel">`+pkLate+`</StructureMember>`), byName: "1 kept by name: " + moved + " (t1)"},
		{name: "a type beside it that the tag does not hold", have: pkPanel(3) + pkType("Line", pkMember("B", "DINT")), want: pkPanel(4) + pkType("Line", pkMember("B", "DINT")), typ: "Line", packed: "[5]",
			named: pkStruct("Line", `<DataValueMember Name="B" DataType="DINT" Value="5"/>`)},
		{name: "a timer in it", have: pkPanel(3, pkMember("T", "TIMER")), want: pkPanel(4, pkMember("T", "TIMER")), packed: "[7,8,[-1069702864,60000,58000]]", named: p1(`<StructureMember Name="T" DataType="TIMER"/>`),
			byName: "1 kept by name: " + moved + ", and the status bits of a timer, counter or control that have no name are left out (t1)"},
		{name: "a string in it", have: pkPanel(3, pkMember("S", "STRING")), want: pkPanel(4, pkMember("S", "STRING")), packed: "[7,8,[2,'a$$$00$00']]", named: p1(str("'a$$'")),
			byName: "1 kept by name: " + moved + " (t1)"},
		{name: "a string with text past its length", have: pkPanel(3, pkMember("S", "STRING")), want: pkPanel(4, pkMember("S", "STRING")), packed: "[7,8,[2,'abcd$00$00']]", named: p1(str("'ab'")),
			byName: "1 kept by name: " + moved + ", and the characters past a string's length are left out (t1)"},
		{name: "a date", have: pkPanel(3, pkMember("At", "LINT")), want: pkPanel(4, pkMember("At", "LINT")), packed: "[7,8,0]", named: p1(date("DT#1970-01-01-00:00:00.000_000Z")),
			byName: "1 kept by name: " + moved + " (t1)"},

		{name: "a date the export does not spell", have: pkPanel(3, pkMember("At", "LINT")), want: pkPanel(4, pkMember("At", "LINT")), packed: "[7,8,-9]", named: p1(date("&lt;Date/Time value is out of range>")),
			reset: "t1: " + moved + ", and it holds a date out of range, which the controller's export does not spell, so its running value is lost"},
		{name: "a string Studio does not read back", have: pkPanel(3, pkMember("S", "STRING")), want: pkPanel(4, pkMember("S", "STRING")), packed: "[7,8,[2,'x']]", named: p1(str("']]]]><![CDATA[>'")),
			reset: "t1: " + moved + `, and a string in it holds "]]>", which Studio does not read back, so its running value is lost`},
		{name: "a hidden member that holds no bits", have: pkPanel(3, pkMember("Raw", "DINT", "hidden")), want: pkPanel(4, pkMember("Raw", "DINT", "hidden")), packed: "[7,8,5]", named: p1(""),
			reset: "t1: " + moved + ", and Panel.Raw is hidden, so the controller's export has it in the packed data alone, so its running value is lost"},
		{name: "a hidden member only the controller has", have: pkPanel(3, pkMember("Raw", "DINT", "hidden")), want: pkPanel(3), packed: "[7,8,5]", named: p1(""),
			reset: "t1: " + moved + ", and Panel.Raw is hidden, so the controller's export has it in the packed data alone, so its running value is lost"},
		{name: "a visible host", have: strings.Replace(pkPanel(3), `Hidden="true"`, `Hidden="false"`, 1), want: strings.Replace(pkPanel(4), `Hidden="true"`, `Hidden="false"`, 1), packed: "[7,8]", named: p1(""),
			reset: "t1: " + moved + ", and Panel.ZZPanel1 holds bits and is a member of its own, so its running value is lost"},
		{name: "a type of Logix's own that is not measured", have: pkPanel(3, pkMember("M", "AXIS_VIRTUAL")), want: pkPanel(4, pkMember("M", "AXIS_VIRTUAL")), packed: "[7,8,[1]]", named: p1(""),
			reset: "t1: " + moved + ", and it holds AXIS_VIRTUAL data, which is not known to be whole by name, so its running value is lost"},
		{name: "no data by name", have: pkPanel(3), want: pkPanel(4), packed: "[7,8]",
			reset: "t1: " + moved + ", and the controller's export has it in the packed data alone, so its running value is lost"},
		{name: "a block in it", have: pkPanel(3, pkMember("B", "Blk")), want: pkPanel(4, pkMember("B", "Blk")), haveAOI: pkBlock("Blk", "", ""), wantAOI: pkBlock("Blk", "", ""), packed: "[7,8,[1,5]]", named: p1(""),
			reset: "t1: " + moved + ", and the controller's export has the locals of the Blk in it in the packed data alone, so its running value is lost"},

		{name: "a block with it in a local", have: pkPanel(3), want: pkPanel(4), haveAOI: pkBlock("Blk", "", local), wantAOI: pkBlock("Blk", "", local), typ: "Blk", packed: "[1,5,[7,8]]", named: lvl,
			fresh: "t1: parameters kept, locals start at the new definition (in its locals " + moved + ")"},
		{name: "a block with a block with it in a local", have: pkPanel(3), want: pkPanel(4), haveAOI: pkBlock("In", "", local) + pkBlock("Blk", "", `<LocalTag Name="I" DataType="In"/>`),
			wantAOI: pkBlock("In", "", local) + pkBlock("Blk", "", `<LocalTag Name="I" DataType="In"/>`), typ: "Blk", packed: "[1,5,[1,5,[7,8]]]", named: lvl,
			fresh: "t1: parameters kept, locals start at the new definition (in its locals " + moved + ")"},
		{name: "an array of such blocks", have: pkPanel(3), want: pkPanel(4), haveAOI: pkBlock("Blk", "", local), wantAOI: pkBlock("Blk", "", local), typ: "Blk", attrs: `Dimensions="1"`, packed: "[[1,5,[7,8]]]",
			named: `<Array DataType="Blk" Dimensions="1"><Element Index="[0]">` + lvl + `</Element></Array>`,
			reset: "t1: its locals start at the new definition (in its locals " + moved + ") and the controller's export does not carry its parameters apart from them, so its running value is lost"},
		{name: "a block whose parameter is a date the export does not spell", have: pkPanel(3), want: pkPanel(4), haveAOI: pkBlock("Blk", `<Parameter Name="At" TagType="Base" DataType="LINT" Usage="Input"/>`, local),
			wantAOI: pkBlock("Blk", `<Parameter Name="At" TagType="Base" DataType="LINT" Usage="Input"/>`, local), typ: "Blk", packed: "[1,5,-9,[7,8]]", named: pkStruct("Blk", date("&lt;Date/Time value is out of range>")),
			reset: "t1: its locals start at the new definition (in its locals " + moved + ") and it holds a date out of range, which the controller's export does not spell, so its running value is lost"},
		{name: "a block that only refers to it", have: pkPanel(3), want: pkPanel(4), haveAOI: pkBlock("Blk", inout, ""), wantAOI: pkBlock("Blk", inout, ""), typ: "Blk", packed: "[1,5]", named: lvl},
		{name: "a block with a local whose type has another name and other bits", have: pkInner("Inner", 3), want: pkInner("Inner2", 4),
			haveAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner"/>`), wantAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner2"/>`), typ: "Blk", packed: "[1,5,[7,8]]", named: lvl,
			fresh: "t1: parameters kept, locals start at the new definition (in its locals Inner2 is packed otherwise than on the controller)"},
		{name: "and the controller has the new name too", have: pkInner("Inner", 3) + pkInner("Inner2", 4), want: pkInner("Inner2", 4),
			haveAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner"/>`), wantAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner2"/>`), typ: "Blk", packed: "[1,5,[7,8]]", named: lvl,
			fresh: "t1: parameters kept, locals start at the new definition (in its locals Inner2 is packed otherwise than on the controller)"},
		{name: "a local whose type has another name alone", have: pkInner("Inner", 3), want: pkInner("Inner2", 3),
			haveAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner"/>`), wantAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner2"/>`), typ: "Blk", packed: "[1,5,[7,8]]", named: lvl},
		{name: "a block's block with such a local, under another name itself", have: pkInner("Inner", 3), want: pkInner("Inner2", 4),
			haveAOI: pkBlock("In", "", `<LocalTag Name="G" DataType="Inner"/>`) + pkBlock("Blk", "", `<LocalTag Name="I" DataType="In"/>`),
			wantAOI: pkBlock("In2", "", `<LocalTag Name="G" DataType="Inner2"/>`) + pkBlock("Blk", "", `<LocalTag Name="I" DataType="In2"/>`), typ: "Blk", packed: "[1,5,[1,5,[7,8]]]", named: lvl,
			fresh: "t1: parameters kept, locals start at the new definition (in its locals Inner2 is packed otherwise than on the controller)"},
		{name: "an array of blocks with such a local", have: pkInner("Inner", 3), want: pkInner("Inner2", 4),
			haveAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner"/>`), wantAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner2"/>`), typ: "Blk", attrs: `Dimensions="1"`, packed: "[[1,5,[7,8]]]",
			named: `<Array DataType="Blk" Dimensions="1"><Element Index="[0]">` + lvl + `</Element></Array>`,
			reset: "t1: its locals start at the new definition (in its locals Inner2 is packed otherwise than on the controller) and the controller's export does not carry its parameters apart from them, so its running value is lost"},
		{name: "a block with such a local in a structure", have: pkInner("Inner", 3) + pkType("Line", pkMember("B", "Blk")), want: pkInner("Inner2", 4) + pkType("Line", pkMember("B", "Blk")),
			haveAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner"/>`), wantAOI: pkBlock("Blk", "", `<LocalTag Name="G" DataType="Inner2"/>`), typ: "Line", packed: "[[1,5,[7,8]]]",
			named: pkStruct("Line", `<StructureMember Name="B" DataType="Blk"/>`),
			reset: "t1: Inner2 is packed otherwise than on the controller, and the controller's export has the locals of the Blk in it in the packed data alone, so its running value is lost"},

		{name: "another size of a hidden array", have: pkPanel(3, strings.Replace(pkMember("Raw", "DINT", "hidden"), `"0"`, `"2"`, 1)), want: pkPanel(3, strings.Replace(pkMember("Raw", "DINT", "hidden"), `"0"`, `"4"`, 1)), packed: "[7,8,[1,2]]", named: p1(""),
			reset: "t1: " + moved + ", and Panel.Raw is hidden, so the controller's export has it in the packed data alone, so its running value is lost"},
		{name: "a member's type in another case", have: pkPanel(3), want: strings.Replace(pkPanel(3), `"SINT"`, `"sint"`, 1), packed: "[7,8]", named: p1("")},
		{name: "a hidden member only the project has", have: pkPanel(3), want: pkPanel(3, pkMember("Raw", "DINT", "hidden")), packed: "[7,8]", named: p1(""),
			reset: "t1: " + moved + ", and the project's Panel has the hidden member Raw, which the controller's has not, so its running value is lost"},

		{name: "a protected block that uses it", have: pkPanel(3), want: pkPanel(4), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", packed: "[1,5,[7,8]]", named: lvl,
			fresh: "t1: parameters kept, locals not sent, so they should start at the definition, which is not measured for a protected block (in what the protected block Blk uses, " + moved + ")"},
		{name: "a protected block that uses nothing packed otherwise", have: pkPanel(3), want: pkPanel(3), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", packed: "[1,5,[7,8]]", named: lvl},
		{name: "a protected block whose data lacks a parameter", have: pkPanel(3), want: pkPanel(4), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", packed: "[1,5,[7,8]]",
			named: pkStruct("Blk", `<DataValueMember Name="Go" DataType="BOOL" Value="1"/>`),
			reset: "t1: in what the protected block Blk uses, " + moved + ", and the controller's export does not show every parameter of it, so its running value is lost"},
		{name: "a protected block whose data has another parameter", have: pkPanel(3), want: pkPanel(4), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", packed: "[1,5,0,[7,8]]",
			named: pkStruct("Blk", `<DataValueMember Name="Lvl" DataType="DINT" Value="50"/><DataValueMember Name="Out" DataType="DINT" Value="3"/>`),
			reset: "t1: in what the protected block Blk uses, " + moved + ", and the controller's export has Out in it, which is no parameter of the project's block, so its running value is lost"},
		{name: "a protected block that does not state EnableIn and EnableOut", have: pkPanel(3), want: pkPanel(4), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", packed: "[3,5,[7,8]]",
			named: pkStruct("Blk", `<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/><DataValueMember Name="EnableOut" DataType="BOOL" Value="1"/><DataValueMember Name="Lvl" DataType="DINT" Value="50"/>`),
			fresh: "t1: parameters kept, locals not sent, so they should start at the definition, which is not measured for a protected block (in what the protected block Blk uses, " + moved + ")"},
		{name: "a protected block whose parameter has another type", have: pkPanel(3), want: pkPanel(4), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", packed: "[1,5.0,[7,8]]",
			named: pkStruct("Blk", `<DataValueMember Name="Lvl" DataType="REAL" Value="5.0"/>`),
			reset: "t1: in what the protected block Blk uses, " + moved + ", and the controller's export has Lvl in it as REAL, which is DINT in the project's block, so its running value is lost"},
		{name: "a protected block with a date out of range", have: pkPanel(3), want: pkPanel(4), haveAOI: pkLint, wantAOI: pkLint, typ: "Blk", packed: "[1,5,[7,8]]",
			named: pkStruct("Blk", strings.Replace(date("&lt;Date/Time value is out of range>"), `"At"`, `"Lvl"`, 1)),
			reset: "t1: in what the protected block Blk uses, " + moved + ", and it holds a date out of range, which the controller's export does not spell, so its running value is lost"},
		{name: "a protected block that states no parameter", have: pkPanel(3), want: pkPanel(4), haveAOI: pkNoParams, wantAOI: pkNoParams, typ: "Blk", packed: "[1,5,[7,8]]", named: lvl,
			reset: "t1: in what the protected block Blk uses, " + moved + ", and the controller's export does not show every parameter of it, so its running value is lost"},
		{name: "a protected block with no data by name", have: pkPanel(3), want: pkPanel(4), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", packed: "[1,5,[7,8]]",
			reset: "t1: in what the protected block Blk uses, " + moved + ", and the controller's export does not show every parameter of it, so its running value is lost"},
		{name: "an array of protected blocks", have: pkPanel(3), want: pkPanel(4), haveAOI: pkProtected, wantAOI: pkProtected, typ: "Blk", attrs: `Dimensions="1"`, packed: "[[1,5,[7,8]]]",
			named: `<Array DataType="Blk" Dimensions="1"><Element Index="[0]">` + lvl + `</Element></Array>`,
			reset: "t1: in what the protected block Blk uses, " + moved + ", and it is an array, whose parameters are not sent apart from its locals, so its running value is lost"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.typ == "" {
				c.typ = "Panel"
			}
			const own = `<Data Format="L5K"><![CDATA[own]]></Data>`
			have := pkDoc(c.have, c.haveAOI, pkTag("t1", c.typ, c.attrs, c.packed, c.named))
			doc := []byte(pkDoc(c.want, c.wantAOI, `<Tag Name="t1" TagType="Base" DataType="`+c.typ+`" `+c.attrs+`>`+own+`</Tag>`))
			gen, err := l5x.Parse(doc)
			if err != nil {
				t.Fatal(err)
			}
			p, err := PlanValues(gen, []byte(have))
			if err != nil {
				t.Fatal(err)
			}
			merged, err := p.Apply(doc)
			if err != nil {
				t.Fatal(err)
			}
			// What the download sends of it, and the lists that say so.
			packed, named := `<Data Format="L5K"><![CDATA[`+c.packed+`]]></Data>`, `<Data Format="Decorated">`+c.named+`</Data>`
			sent, kept, lists := packed+"\n"+named, []string{"t1"}, map[string]string{}
			switch {
			case c.byName != "":
				sent, lists["by name"] = named, c.byName
			case c.fresh != "":
				sent, kept, lists["fresh"] = named, nil, c.fresh
			case c.reset != "":
				sent, kept, lists["reset"] = own, nil, c.reset
			}
			if !strings.Contains(string(merged), c.attrs+`>`+sent+`</Tag>`) {
				t.Errorf("the download sends\n%s\nwant\n%s", merged, sent)
			}
			if !slices.Equal(p.Kept, kept) {
				t.Errorf("kept = %q, want %q", p.Kept, kept)
			}
			for list, got := range map[string][]string{"by name": p.ByName, "fresh": p.Fresh, "reset": p.Reset} {
				if strings.Join(got, "|") != lists[list] {
					t.Errorf("%s = %q\nwant %q", list, got, lists[list])
				}
			}
			// The plan a person confirms, and the one line, have it too.
			for _, want := range lists {
				if plan := strings.Join((&DownloadPlan{Values: p}).Lines(), "\n"); !strings.Contains(plan, want) {
					t.Errorf("the plan does not say %q:\n%s", want, plan)
				}
				if !strings.Contains(p.Summary(), want) {
					t.Errorf("the summary does not say %q: %s", want, p.Summary())
				}
			}
		})
	}
}

// The plan names each type the download writes over with another layout: the
// count of logic differences does not have it. One whose members changed is
// a difference of its own, and one of one side alone is dropped or new.
func TestPlanNamesATypePackedOtherwise(t *testing.T) {
	parse := func(types string) *l5x.File {
		f, err := l5x.Parse([]byte(pkDoc(types, "", "")))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	more := func(name, member string) string { return pkType(name, pkMember(member, "DINT")) }
	have := parse(pkPanel(3) + pkInner("Same", 3) + pkInner("Alone", 3) + more("Grown", "A"))
	want := parse(pkPanel(4) + pkInner("Same", 3) + pkInner("New", 4) + pkType("Grown", pkMember("A", "DINT"), pkMember("B", "DINT")))
	p := makePlan(planInput{gen: want, before: have, genRaw: []byte("<a/>"), o: Options{ResetValues: true}})
	p.Diffs = []string{}
	got := strings.Join(p.Lines(), "\n")
	const line = "data type Panel: packed otherwise than on the controller, and the download writes the project's layout over it"
	if !slices.Equal(p.Repacked, []string{"Panel"}) || !strings.Contains(got, line+"\n  logic: 0 difference(s)") {
		t.Errorf("repacked = %q, want Panel; the plan:\n%s", p.Repacked, got)
	}
	if p := makePlan(planInput{gen: have, before: have, genRaw: []byte("<a/>")}); len(p.Repacked) > 0 {
		t.Errorf("repacked = %q for the controller's own types", p.Repacked)
	}
}

// Tags that go by name for one reason share a line.
func TestKeepValuesByNameGroupsTheTags(t *testing.T) {
	tags := pkTag("p2", "Panel", "", "[7,8]", pkStruct("Panel", pkLate)) + pkTag("p1", "Panel", "", "[7,8]", pkStruct("Panel", pkLate))
	gen, err := l5x.Parse([]byte(pkDoc(pkPanel(4), "", tags)))
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, []byte(pkDoc(pkPanel(3), "", tags)))
	if err != nil {
		t.Fatal(err)
	}
	if want := "2 kept by name: Panel is packed otherwise than on the controller (p1, p2)"; len(p.ByName) != 1 || p.ByName[0] != want {
		t.Errorf("by name = %q, want %q", p.ByName, want)
	}
}

// A download of one FBD routine sends the context tags as the upload has
// them, packed data included, and no definition of their types: the copy
// keeps the controller's own, so nothing there can be packed otherwise. A
// partial that came to carry one would need the check PlanValues has.
func TestFBDDownloadSendsNoDefinitionOfAType(t *testing.T) {
	src := strings.NewReplacer("END_VAR\nFBD", "    Pnl : Panel;\nEND_VAR\nFBD", "Line_Run := Dly.Q", "Line_Run := AND(Dly.Q, Pnl.Late)").Replace(fbdSrc)
	o := fbdWopts()
	o.Upload = fbdUploadTags()
	o.Libs = []string{"TYPE Panel : STRUCT\n  A : DINT;\n  Held : BOOL; (* @logix bit: ZZZZZZZZZZPanel1.0 *)\n  Late : BOOL; (* @logix bit: ZZZZZZZZZZPanel1.4 *)\nEND_STRUCT\nEND_TYPE\n"}
	raw, diags, err := writer.WriteRoutine("main.fbd", src, o)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	if s := string(raw); !strings.Contains(s, `Name="Pnl" TagType="Base" DataType="Panel"`) || strings.Contains(s, "<Member ") {
		t.Errorf("the partial has no tag Pnl, or a type's members:\n%s", s)
	}
}
