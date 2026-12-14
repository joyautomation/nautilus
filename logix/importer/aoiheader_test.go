package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An imported Add-On Instruction's header (who made and last edited it,
// when, the Logix Designer version, its Description, and a missing Class)
// comes back from the write as the export had it; the writer stamps its
// own only on a block authored in nautilus.
func TestAOIHeaderRoundTrips(t *testing.T) {
	src, libs, program := conformance(t, "aoi")
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	head := regexp.MustCompile(`<AddOnInstructionDefinition [^>]*>\n<Description>\n<!\[CDATA\[[^\]]*\]\]>\n</Description>`)
	m := head.FindString(string(doc))
	if m == "" {
		t.Fatalf("no AOI header in\n%s", doc)
	}
	rewrite := regexp.MustCompile(` Class="[^"]*"`).ReplaceAllString(m, "")
	rewrite = regexp.MustCompile(`CreatedBy="[^"]*"`).ReplaceAllString(rewrite, `CreatedBy="CORP\\ann"`)
	rewrite = regexp.MustCompile(`CreatedDate="[^"]*"`).ReplaceAllString(rewrite, `CreatedDate="2011-02-03T04:05:06.789Z"`)
	rewrite = regexp.MustCompile(`EditedBy="[^"]*"`).ReplaceAllString(rewrite, `EditedBy="CORP\\bob"`)
	rewrite = regexp.MustCompile(`EditedDate="[^"]*"`).ReplaceAllString(rewrite, `EditedDate="2014-05-06T07:08:09.001Z"`)
	rewrite = regexp.MustCompile(`SoftwareRevision="[^"]*"`).ReplaceAllString(rewrite, `SoftwareRevision="v20.01"`)
	rewrite = regexp.MustCompile(`<!\[CDATA\[[^\]]*\]\]>`).ReplaceAllLiteralString(rewrite, `<![CDATA[Starts "the" motor (*safely*) $5]]>`)
	changed := strings.Replace(string(doc), m, rewrite, 1)

	p := mustImport(t, []byte(changed))
	out, diags, err := writer.Write(string(p.Files[program+".ld"]), writer.Options{Controller: "C", Libs: libsOf(p)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	got := head.FindString(string(out))
	for _, want := range []string{`CreatedBy="CORP\\ann"`, `CreatedDate="2011-02-03T04:05:06.789Z"`, `EditedBy="CORP\\bob"`, `EditedDate="2014-05-06T07:08:09.001Z"`, `SoftwareRevision="v20.01"`, `Starts "the" motor (*safely*) $5`} {
		if !strings.Contains(strings.ReplaceAll(got, "&quot;", `"`), want) {
			t.Errorf("write-back lacks %s in\n%s", want, got)
		}
	}
	if strings.Contains(got, "Class=") {
		t.Errorf("the export had no Class; the write-back states one:\n%s", got)
	}
	if strings.Contains(got, "generated") || strings.Contains(got, `"nautilus"`) {
		t.Errorf("the writer stamped its own header on an imported block:\n%s", got)
	}
}

// A block authored in nautilus (no header pragma) still gets the writer's
// own header.
func TestAOIHeaderUnstatedIsGenerated(t *testing.T) {
	src, libs, _ := conformance(t, "aoi")
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	for _, want := range []string{`CreatedBy="nautilus"`, `Class="Standard"`, "generated"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("a nautilus-authored block lacks %s", want)
		}
	}
}

// A header attribute the export did not have stays absent through the
// write: nothing is invented for an imported definition.
func TestAOIHeaderAbsentAttributesStayAbsent(t *testing.T) {
	src, libs, program := conformance(t, "aoi")
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	head := regexp.MustCompile(`<AddOnInstructionDefinition [^>]*>`)
	m := head.FindString(string(doc))
	stripped := m
	for _, a := range []string{"CreatedBy", "EditedBy", "CreatedDate", "EditedDate", "SoftwareRevision"} {
		stripped = regexp.MustCompile(` `+a+`="[^"]*"`).ReplaceAllString(stripped, "")
	}
	p := mustImport(t, []byte(strings.Replace(string(doc), m, stripped, 1)))
	out, diags, err := writer.Write(string(p.Files[program+".ld"]), writer.Options{Controller: "C", Libs: libsOf(p)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	got := head.FindString(string(out))
	for _, a := range []string{"CreatedBy=", "EditedBy=", "CreatedDate=", "EditedDate=", "SoftwareRevision="} {
		if strings.Contains(got, a) {
			t.Errorf("%s invented for a definition that had none:\n%s", a, got)
		}
	}
}
