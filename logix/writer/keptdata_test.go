package writer

import (
	"strings"
	"testing"
)

// A kept tag's data goes in place of the writer's own only while the
// writer would write the tag as it did at the import (KeptTag.Print): the
// check at the moment of writing, so a text that differs from the saved
// project (an editor's download) never sends a stale value. An online edit's
// tags carry no data, kept or not.
func TestKeptTagData(t *testing.T) {
	src := "PROGRAM P\nVAR Count : DINT := 5; Other : DINT; END_VAR\nCount := Count + 1;\nOther := Count;\nEND_PROGRAM\n"
	kept := `<Data Format="L5K">
<![CDATA[42]]>
</Data>
<Data Format="Decorated">
<DataValue DataType="DINT" Radix="Decimal" Value="42"/>
</Data>`
	prints := map[string]string{}
	if _, diags, err := WriteProgram("p.st", src, Options{Controller: "C", TagPrints: prints}); err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if prints["P.Count"] == "" || prints["P.Other"] == "" {
		t.Fatalf("prints %v", prints)
	}
	write := func(src, print string) (string, []string) {
		var warned []string
		o := Options{Controller: "C", Warn: func(w string) { warned = append(warned, w) },
			Definitions: &Carried{Tags: []KeptTag{{Label: "P.Count", Data: kept, Print: print}}}}
		doc, diags, err := WriteProgram("p.st", src, o)
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		return string(doc), warned
	}
	data := func(doc, label string) string {
		els, err := TagElements([]byte(doc))
		if err != nil {
			t.Fatal(err)
		}
		for _, el := range els {
			if el.Label == label {
				return strings.TrimSpace(el.Data)
			}
		}
		t.Fatalf("no %s in\n%s", label, doc)
		return ""
	}
	doc, warned := write(src, prints["P.Count"])
	if data(doc, "P.Count") != kept || len(warned) != 0 {
		t.Errorf("as imported, Count is written with\n%s\n(warned %q)", data(doc, "P.Count"), warned)
	}
	if strings.Count(doc, `<Tag Name="Count"`) != 1 || !strings.Contains(data(doc, "P.Other"), `Value="0"`) {
		t.Errorf("the other tags are not the writer's own:\n%s", doc)
	}
	// Its initial value edited in the text written.
	doc, warned = write(strings.Replace(src, ":= 5;", ":= 7;", 1), prints["P.Count"])
	if strings.Contains(data(doc, "P.Count"), "42") || !strings.Contains(data(doc, "P.Count"), `Value="7"`) {
		t.Errorf("an edited Count still goes as kept:\n%s", data(doc, "P.Count"))
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "tag P.Count starts at the project's value, not at the import's upload") {
		t.Errorf("warned %q", warned)
	}
	// An online edit's partial writes no value.
	o := Options{Controller: "C", Definitions: &Carried{Tags: []KeptTag{{Label: "P.Count", Data: kept, Print: prints["P.Count"]}}}}
	rungs, diags, err := WriteRungs(src, o)
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	if strings.Contains(string(rungs), "CDATA[42]") {
		t.Errorf("an online partial carries the kept data:\n%s", rungs)
	}
}

// TagPrint leaves a description out: it is no part of the tag's data.
func TestTagPrintLeavesTheDescriptionOut(t *testing.T) {
	a := "<Tag Name=\"X\" DataType=\"DINT\">\n<Description>\n<![CDATA[one]]>\n</Description>\n<Data Format=\"L5K\">\n<![CDATA[0]]>\n</Data>\n</Tag>\n"
	b := strings.Replace(a, "one", "two", 1)
	c := strings.Replace(a, "CDATA[0]", "CDATA[1]", 1)
	if TagPrint(a) != TagPrint(b) || TagPrint(a) == TagPrint(c) {
		t.Errorf("prints: %s %s %s", TagPrint(a), TagPrint(b), TagPrint(c))
	}
}

// A description's text passes through whole, even a line of it that looks
// like data.
func TestWithDataLeavesTheDescriptionWhole(t *testing.T) {
	el := "<Tag Name=\"A\" TagType=\"Base\" DataType=\"DINT\">\n<Description>\n<![CDATA[note\n<Data Format=\"L5K\">\n</Tag>]]>\n</Description>\n<Data Format=\"L5K\">\n<![CDATA[0]]>\n</Data>\n</Tag>\n"
	got := withData(el, "<Data Format=\"L5K\">\n<![CDATA[42]]>\n</Data>")
	want := "<Tag Name=\"A\" TagType=\"Base\" DataType=\"DINT\">\n<Description>\n<![CDATA[note\n<Data Format=\"L5K\">\n</Tag>]]>\n</Description>\n<Data Format=\"L5K\">\n<![CDATA[42]]>\n</Data>\n</Tag>\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}
