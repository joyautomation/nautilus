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
