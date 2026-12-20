package diff

import (
	"strings"
	"testing"
)

const (
	idA = "{0A1B2C3D-1111-4222-8333-444455556666}"
	idB = "{9F8E7D6C-7777-4888-9999-AAAABBBBCCCC}"
)

// withCtrlID gives the document's <Controller> a DataExchangeId ("" none).
func withCtrlID(doc []byte, id string) []byte {
	if id == "" {
		return doc
	}
	return []byte(strings.Replace(string(doc), `MinorRev="11">`, `MinorRev="11" DataExchangeId="`+id+`">`, 1))
}

// aliasX is an alias tag A of tag B, with a DataExchangeId ("" none).
func aliasX(id string) string {
	d := ""
	if id != "" {
		d = ` DataExchangeId="` + id + `"`
	}
	return tagX("B") + `<Tag Name="A" TagType="Alias" AliasFor="B" ExternalAccess="Read/Write"` + d + `/>`
}

// A DataExchangeId is compared by its value. The same GUID on both sides
// is the same; two GUIDs are a change. One the upload alone has, the
// controller's or an alias tag's, is the one Logix gives it when it imports it
// without (an alias: measured 2026-12-20, 38.11): EQUIVALENT, with a note. One
// the project gives and the controller lacks is a change.
func TestDataExchangeIDsAreComparedByValue(t *testing.T) {
	for _, c := range []struct {
		name         string
		upID, prID   string // the controller's
		upTag, prTag string // alias tag A's
		ctrl, tag    Verdict
	}{
		{"none", "", "", "", "", Same, Same},
		{"the same GUIDs", idA, idA, idB, idB, Same, Same},
		{"another controller GUID", idA, idB, "", "", Changed, Same},
		{"a controller GUID in the upload alone", idA, "", "", "", EquivalentText, Same},
		{"a controller GUID in the project alone", "", idA, "", "", Changed, Same},
		{"another alias tag GUID", "", "", idA, idB, Same, Changed},
		{"an alias tag GUID in the upload alone", "", "", idA, "", Same, EquivalentText},
		{"an alias tag GUID in the project alone", "", "", "", idA, Same, Changed},
	} {
		t.Run(c.name, func(t *testing.T) {
			up := withCtrlID(sections{tags: aliasX(c.upTag)}.xml(), c.upID)
			pr := withCtrlID(sections{tags: aliasX(c.prTag)}.xml(), c.prID)
			r, err := CompareXML(up, pr, Options{})
			if err != nil {
				t.Fatal(err)
			}
			want(t, verdictOf(t, r, "controller", "C"), c.ctrl)
			want(t, verdictOf(t, r, "tag", "A"), c.tag)
			ctrl := verdictOf(t, r, "controller", "C")
			if c.ctrl != Same && !strings.Contains(strings.Join(ctrl.Details, "\n"), "DataExchangeId") {
				t.Errorf("the controller's details do not name the DataExchangeId: %v", ctrl.Details)
			}
			if tag := verdictOf(t, r, "tag", "A"); c.tag != Same && !strings.Contains(strings.Join(tag.Details, "\n"), "DataExchangeId") {
				t.Errorf("the alias's details do not name the DataExchangeId: %v", tag.Details)
			}
			if c.ctrl == Changed && c.upID != "" && !strings.Contains(strings.Join(ctrl.Details, "\n"), c.prID) {
				t.Errorf("the details do not quote both GUIDs: %v", ctrl.Details)
			}
		})
	}
}

// What naut logix diff prints of an alias tag's id that only the controller
// has: the verdict, where the id comes from, and what keeps it. Exit 0.
func TestAliasDataExchangeIDInTheDiffsOutput(t *testing.T) {
	r, err := CompareXML(sections{tags: aliasX(idA)}.xml(), sections{tags: aliasX("")}.xml(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	r.Write(&out, false)
	const want = "EQUIVALENT-TEXT tag A\n" +
		"    DataExchangeId only in the upload: Logix gives an alias one when it imports it without. " +
		"A write or download of the whole project gives the alias another one; importing again (naut logix import) records the one it has\n"
	if !strings.Contains(out.String(), want) || r.ExitCode() != ExitSame {
		t.Errorf("exit %d, no %q in:\n%s", r.ExitCode(), want, out.String())
	}
}

// A module's DataExchangeId is part of the module: another GUID is a change.
func TestModuleDataExchangeIDIsCompared(t *testing.T) {
	mod := func(id string) string {
		return strings.Replace(moduleWith(""), `Inhibited="false">`, `Inhibited="false" DataExchangeId="`+id+`">`, 1)
	}
	r, err := CompareXML(sections{modules: mod(idA)}.xml(), sections{modules: mod(idB)}.xml(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	changed := false
	for _, it := range r.Items {
		if it.Kind == "module" {
			changed = changed || it.Verdict == Changed
		}
	}
	if !changed {
		t.Errorf("a module with another DataExchangeId is not CHANGED: %+v", r.Items)
	}
}

// A split render: the controller's GUID is the declarations piece's, and
// is compared with the upload's like a whole document's.
func TestDataExchangeIDAcrossRenders(t *testing.T) {
	up := withCtrlID(sections{tags: tagX("A"), programs: prog2(routineIn("R", "XIC(A)OTE(A);"))}.xml(), idA)
	for _, c := range []struct {
		id   string
		want Verdict
	}{{idA, Same}, {idB, Changed}, {"", EquivalentText}} {
		decls := withCtrlID(pieceDoc(tagX("A"), prog2(routineIn("R", "NOP();"))), c.id)
		program := withCtrlID(pieceDoc(tagX("A"), prog2(routineIn("R", "XIC(A)OTE(A);"))), c.id)
		r, err := CompareRenders(up, []Piece{{XML: program, Part: PartProgram}, {XML: decls, Part: PartDecls}}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		want(t, verdictOf(t, r, "controller", "C"), c.want)
	}
}

// An alias tag's is the declarations piece's, and judged the same way.
func TestAliasDataExchangeIDAcrossRenders(t *testing.T) {
	up := sections{tags: aliasX(idA), programs: prog2(routineIn("R", "XIC(A)OTE(A);"))}.xml()
	for _, c := range []struct {
		id   string
		want Verdict
	}{{idA, Same}, {idB, Changed}, {"", EquivalentText}} {
		decls := pieceDoc(aliasX(c.id), prog2(routineIn("R", "NOP();")))
		program := pieceDoc(aliasX(c.id), prog2(routineIn("R", "XIC(A)OTE(A);")))
		r, err := CompareRenders(up, []Piece{{XML: program, Part: PartProgram}, {XML: decls, Part: PartDecls}}, Options{})
		if err != nil {
			t.Fatal(err)
		}
		want(t, verdictOf(t, r, "tag", "A"), c.want)
	}
}

// A controller already changed for another reason stays CHANGED, and its
// details still name a DataExchangeId difference; a GUID only the upload
// has does not soften it.
func TestDataExchangeIDOnAChangedController(t *testing.T) {
	other := func(doc []byte) []byte {
		return []byte(strings.Replace(string(doc), `MinorRev="11"`, `MinorRev="12"`, 1))
	}
	for _, c := range []struct{ name, upID, prID string }{
		{"two GUIDs", idA, idB},
		{"a GUID in the upload alone", idA, ""},
	} {
		up := withCtrlID(sections{}.xml(), c.upID)
		pr := other(withCtrlID(sections{}.xml(), c.prID))
		r, err := CompareXML(up, pr, Options{})
		if err != nil {
			t.Fatal(err)
		}
		it := verdictOf(t, r, "controller", "C")
		want(t, it, Changed)
		if !strings.Contains(strings.Join(it.Details, "\n"), "DataExchangeId") {
			t.Errorf("%s: the details do not name the DataExchangeId: %v", c.name, it.Details)
		}
	}
}

// The project serial number is the controller's own: the writer sends
// 16#0000_0000, so it is not compared.
func TestProjectSNIsNotCompared(t *testing.T) {
	sn := func(v string) []byte {
		return []byte(strings.Replace(string(sections{}.xml()), `MinorRev="11">`, `MinorRev="11" ProjectSN="`+v+`">`, 1))
	}
	r, err := CompareXML(sn("16#1234_ABCD"), sn("16#0000_0000"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "controller", "C"), Same)
}
