package diff

import (
	"strings"
	"testing"
)

func tagVal(name, v string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="DINT"><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="` + v + `"/></Data></Tag>`
}

// A controller tag only an FBD declarations piece speaks for, whose value
// differs from the upload's, is REFUSED with both halves of the cause: an
// FBD routine write sends no controller-tag data, and a whole-project write
// would differ. The same piece not marked FBDDecls (a ladder or ST project's
// declarations) is a plain CHANGED.
func TestFBDDeclsDifferenceIsRefusedNotChanged(t *testing.T) {
	up := sections{tags: tagVal("A", "5"), programs: prog2(routineIn("R", "NOP();"))}.xml()
	for _, c := range []struct {
		name string
		fbd  bool
		want Verdict
	}{{"fbd decls", true, Refused}, {"ordinary decls", false, Changed}} {
		t.Run(c.name, func(t *testing.T) {
			decls := pieceDoc(tagVal("A", "0"), prog2(routineIn("R", "NOP();")))
			prog := pieceDoc(tagVal("A", "0"), prog2(routineIn("R", "NOP();")))
			r, err := CompareRenders(up, []Piece{{XML: prog, Part: PartProgram}, {XML: decls, Part: PartDecls, FBDDecls: c.fbd}}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			it := verdictOf(t, r, "tag", "A")
			want(t, it, c.want)
			if c.want == Refused {
				d := strings.Join(it.Details, " ")
				if !strings.Contains(d, "sends no AOI definition or controller-tag data") || !strings.Contains(d, "WOULD differ") || !strings.Contains(d, "initial value differs") {
					t.Errorf("cause lacks a half: %v", it.Details)
				}
			}
		})
	}
}

// A tag the FBD piece declares equal to the upload's is SAME, not refused.
func TestFBDDeclsEqualTagIsSame(t *testing.T) {
	up := sections{tags: tagVal("A", "5"), programs: prog2(routineIn("R", "NOP();"))}.xml()
	decls := pieceDoc(tagVal("A", "5"), prog2(routineIn("R", "NOP();")))
	prog := pieceDoc(tagVal("A", "5"), prog2(routineIn("R", "NOP();")))
	r, err := CompareRenders(up, []Piece{{XML: prog, Part: PartProgram}, {XML: decls, Part: PartDecls, FBDDecls: true}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "tag", "A"), Same)
}

func aoiBody(name, ptype, local, rung string) string {
	return `<AddOnInstructionDefinition Name="` + name + `" Revision="1.0"><Parameters><Parameter Name="P" TagType="Base" DataType="` + ptype + `" Usage="Input" Required="true" Visible="true"/></Parameters>` +
		`<LocalTags><LocalTag Name="` + local + `" DataType="DINT"><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data></LocalTag></LocalTags>` +
		`<Routines><Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text>` + rung + `</Text></Rung></RLLContent></Routine></Routines></AddOnInstructionDefinition>`
}

func udtOf(name, member string) string {
	return `<DataType Name="` + name + `" Family="NoFamily" Class="User"><Members><Member Name="m" DataType="` + member + `" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType>`
}

// the rows an AOI and a type produce when the project's declarations differ.
var fbdDeclRows = []struct{ kind, name string }{
	{"aoi-param", "Blk.P"}, {"routine", "AOI:Blk/Logic"}, {"tag", "AOI:Blk.L2"}, {"udt-member", "U.m"},
}

// Whatever only an FBD declarations piece speaks for, of any kind it can
// produce (an AOI's parameters, body and local tags, a type and its
// members), is REFUSED, never CHANGED: when the FBD piece is the only
// declaration piece, and when another whole-project piece declares other
// things beside it.
func TestFBDDeclsEveryKindIsRefused(t *testing.T) {
	up := sections{aois: aoiBody("Blk", "DINT", "L", "NOP();") + aoiBody("Other", "DINT", "L", "NOP();"), udts: udtOf("U", "DINT") + udtOf("V", "DINT")}
	fbd := sections{aois: aoiBody("Blk", "REAL", "L2", "XIC(a)OTE(b);"), udts: udtOf("U", "REAL")}.xml()
	other := sections{aois: aoiBody("Other", "DINT", "L", "NOP();"), udts: udtOf("V", "DINT")}.xml()
	for _, c := range []struct {
		name   string
		pieces []Piece
	}{
		{"only piece", []Piece{{XML: fbd, Part: PartDecls, FBDDecls: true}}},
		{"beside a whole piece", []Piece{{XML: other, Part: PartAll}, {XML: fbd, Part: PartDecls, FBDDecls: true}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, err := CompareRenders(up.xml(), c.pieces, Options{})
			if err != nil {
				t.Fatal(err)
			}
			want(t, verdictOf(t, r, "aoi", "Blk"), Refused)
			want(t, verdictOf(t, r, "udt", "U"), Refused)
			for _, row := range fbdDeclRows {
				it := verdictOf(t, r, row.kind, row.name)
				if it.Verdict != Refused || !strings.Contains(strings.Join(it.Details, " "), "WOULD differ") {
					t.Errorf("%s %s = %s %v, want REFUSED with the cause", row.kind, row.name, it.Verdict, it.Details)
				}
			}
		})
	}
}

// An Add-On Instruction or type another whole-project piece also renders is
// judged for real: a difference there is CHANGED, the FBD piece does not
// soften it.
func TestFBDDeclsSharedWithAWholePieceStaysChanged(t *testing.T) {
	up := sections{aois: aoiBody("Blk", "DINT", "L", "NOP();"), udts: udtOf("U", "DINT")}
	both := sections{aois: aoiBody("Blk", "REAL", "L2", "XIC(a)OTE(b);"), udts: udtOf("U", "REAL")}.xml()
	r, err := CompareRenders(up.xml(), []Piece{{XML: both, Part: PartAll}, {XML: both, Part: PartDecls, FBDDecls: true}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "aoi", "Blk"), Changed)
	want(t, verdictOf(t, r, "udt", "U"), Changed)
	for _, row := range fbdDeclRows {
		want(t, verdictOf(t, r, row.kind, row.name), Changed)
	}
}
