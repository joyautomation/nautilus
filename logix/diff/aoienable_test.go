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
