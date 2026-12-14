package diff

import (
	"fmt"
	"testing"
)

func aoiDef(name string) string {
	return `<AddOnInstructionDefinition Name="` + name + `" Revision="1.0"><Parameters/></AddOnInstructionDefinition>`
}

func aoiInst(name, dt string, in, out, q int) string {
	dec := fmt.Sprintf(`<Structure DataType="%s"><DataValueMember Name="EnableIn" DataType="BOOL" Value="%d"/>`+
		`<DataValueMember Name="EnableOut" DataType="BOOL" Value="%d"/><DataValueMember Name="Q" DataType="BOOL" Value="%d"/></Structure>`, dt, in, out, q)
	return `<Tag Name="` + name + `" TagType="Base" DataType="` + dt + `" Constant="false" ExternalAccess="Read/Write">` +
		`<Data Format="Decorated">` + dec + `</Data></Tag>`
}

// An AOI instance that differs only in EnableIn/EnableOut (Decorated) is
// SAME; any other member, or a non-AOI type's member of that name, is CHANGED.
func TestAOIInstanceEnableMembersAreScanState(t *testing.T) {
	cases := []struct {
		name   string
		up, pr string
		want   Verdict
	}{
		{"EnableIn and EnableOut differ", aoiInst("A", "Mot", 1, 1, 0), aoiInst("A", "Mot", 1, 0, 0), Same},
		{"EnableIn differs", aoiInst("A", "Mot", 0, 0, 0), aoiInst("A", "Mot", 1, 0, 0), Same},
		{"another member differs", aoiInst("A", "Mot", 1, 1, 1), aoiInst("A", "Mot", 1, 0, 0), Changed},
		{"not an AOI", aoiInst("A", "FBD_X", 1, 1, 0), aoiInst("A", "FBD_X", 1, 0, 0), Changed},
	}
	for _, c := range cases {
		r := cmpXML(t, sections{aois: aoiDef("Mot"), tags: c.up}, sections{aois: aoiDef("Mot"), tags: c.pr})
		if it := verdictOf(t, r, "tag", "A"); it.Verdict != c.want {
			t.Errorf("%s: %s, want %s: %v", c.name, it.Verdict, c.want, it.Details)
		}
	}
}

func aoiInstNested(dt string, outer, inner int) string {
	return fmt.Sprintf(`<Tag Name="A" TagType="Base" DataType="%s" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated">`+
		`<Structure DataType="%s"><DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/><DataValueMember Name="EnableOut" DataType="BOOL" Value="%d"/>`+
		`<StructureMember Name="U" DataType="Cfg"><DataValueMember Name="EnableOut" DataType="BOOL" Value="%d"/></StructureMember></Structure></Data></Tag>`,
		dt, dt, outer, inner)
}

func aoiArray(a, b int) string {
	return fmt.Sprintf(`<Tag Name="A" TagType="Base" DataType="Mot" Dimensions="2" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Array DataType="Mot" Dimensions="2">`+
		`<Element Index="[0]"><Structure DataType="Mot"><DataValueMember Name="EnableIn" DataType="BOOL" Value="%d"/></Structure></Element>`+
		`<Element Index="[1]"><Structure DataType="Mot"><DataValueMember Name="EnableOut" DataType="BOOL" Value="%d"/></Structure></Element></Array></Data></Tag>`, a, b)
}

// Only the instance's own EnableIn/EnableOut are scan status: a member of a
// UDT member that has the same name is data, and an array's elements each
// mask their own.
func TestAOIEnableMaskIsOnlyTheInstancesOwn(t *testing.T) {
	r := cmpXML(t, sections{aois: aoiDef("Mot"), tags: aoiInstNested("Mot", 1, 1)}, sections{aois: aoiDef("Mot"), tags: aoiInstNested("Mot", 0, 1)})
	if it := verdictOf(t, r, "tag", "A"); it.Verdict != Same {
		t.Errorf("own EnableOut: %s %v", it.Verdict, it.Details)
	}
	r = cmpXML(t, sections{aois: aoiDef("Mot"), tags: aoiInstNested("Mot", 1, 1)}, sections{aois: aoiDef("Mot"), tags: aoiInstNested("Mot", 1, 0)})
	if it := verdictOf(t, r, "tag", "A"); it.Verdict != Changed {
		t.Errorf("a UDT member's EnableOut: %s, want CHANGED", it.Verdict)
	}
	r = cmpXML(t, sections{aois: aoiDef("Mot"), tags: aoiArray(1, 1)}, sections{aois: aoiDef("Mot"), tags: aoiArray(0, 0)})
	if it := verdictOf(t, r, "tag", "A"); it.Verdict != Same {
		t.Errorf("array of instances: %s %v", it.Verdict, it.Details)
	}
}
