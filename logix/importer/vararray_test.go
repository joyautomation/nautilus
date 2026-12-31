package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// arrayTagXML is a program tag holding a one-dimensional array.
func arrayTagXML(name, dtype, l5k string, vals ...string) string {
	radix := "Decimal"
	if dtype == "REAL" {
		radix = "Float"
	}
	s := fmt.Sprintf(`<Tag Name="%s" TagType="Base" DataType="%s" Dimensions="%d" Radix="%s" Constant="false" ExternalAccess="Read/Write">`+"\n"+`<Data Format="L5K"><![CDATA[%s]]></Data><Data Format="Decorated"><Array DataType="%s" Dimensions="%d" Radix="%s">`, name, dtype, len(vals), radix, l5k, dtype, len(vals), radix)
	for i, v := range vals {
		s += fmt.Sprintf(`<Element Index="[%d]" Value="%s"/>`, i, v)
	}
	return s + "</Array></Data></Tag>\n"
}

// A program array that stays its program's VAR keeps the export's values as
// a [...] list, with no note, and the write gives the controller the same
// ones (`naut logix diff`'s comparison finds no difference in them). It
// stays the VAR where <Program>_<Tag> is taken, or the project has two
// programs.
func TestProgramArrayValuesRoundTripAsVarList(t *testing.T) {
	for _, why := range []string{"two programs", "the name is a controller tag's", "the name is the program's own tag's"} {
		t.Run(why, func(t *testing.T) { varArrayRoundTrip(t, why) })
	}
}

func varArrayRoundTrip(t *testing.T, why string) {
	bits := make([]string, 32)
	for i := range bits {
		bits[i] = "0"
	}
	bits[1] = "1"
	tags := arrayTagXML("Steps", "DINT", "[7,7,7,7,7,-3,0,0]", "7", "7", "7", "7", "7", "-3", "0", "0") +
		arrayTagXML("Gains", "REAL", "[1.50000000e+000,0.00000000e+000,2.25000000e+000]", "1.5", "0.0", "2.25") +
		arrayTagXML("Small", "SINT", "[1,-1]", "1", "-1") +
		arrayTagXML("Mask", "BOOL", "[2]", bits...)
	doc := string(miniL5X([]string{"a:BOOL"}, "XIC(a)OTE(a);"))
	doc = strings.Replace(doc, "<Tags/>", "<Tags>\n"+tags+"</Tags>", 1)
	// <Program>_<Tag> of each array, for the collisions.
	taken := ""
	for _, n := range []string{"Steps", "Gains", "Small", "Mask"} {
		taken += `<Tag Name="Main_` + n + `" TagType="Base" DataType="DINT" Constant="false" ExternalAccess="Read/Write">` + "\n</Tag>\n"
	}
	switch why {
	case "the name is a controller tag's":
		doc = strings.Replace(doc, "<Tags>\n", "<Tags>\n"+taken, 1)
	case "the name is the program's own tag's":
		doc = strings.Replace(doc, "<Tags>\n"+tags, "<Tags>\n"+tags+taken, 1)
	default:
		doc = strings.Replace(doc, "</Program>\n</Programs>", "</Program>\n"+
			"<Program Name=\"Other\" TestEdits=\"false\" MainRoutineName=\"MainRoutine\" Disabled=\"false\" UseAsFolder=\"false\">\n<Tags/>\n<Routines>\n<Routine Name=\"MainRoutine\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[XIC(a)OTE(a);]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>\n</Routines>\n</Program>\n</Programs>", 1)
		doc = strings.Replace(doc, `<ScheduledProgram Name="Main"/>`, `<ScheduledProgram Name="Main"/><ScheduledProgram Name="Other"/>`, 1)
	}
	p := mustImport(t, []byte(doc))
	for _, n := range p.Notes {
		t.Errorf("note: %s", n)
	}
	src := string(p.Files["Main.ld"])
	for _, want := range []string{
		"[5(7), -3]", "[1.5, 0.0, 2.25]", "[1, -1]", "[FALSE, TRUE]",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("Main.ld lacks %s:\n%s", want, src)
		}
	}
	out, diags, err := writer.Write(src, writer.Options{Controller: "Mini", Libs: libsOf(p), Program: "Main"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	rep, err := diff.CompareXML([]byte(doc), out, diff.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	rep.Write(&b, false)
	// The hand-written export is not a whole Studio 5000 envelope (and in
	// one case the write is one program of two), so other items differ;
	// none of the arrays may.
	for _, name := range []string{"Steps", "Gains", "Small", "Mask"} {
		if strings.Contains(b.String(), "Main."+name) {
			t.Errorf("diff names %s:\n%s", name, b.String())
		}
	}
}
