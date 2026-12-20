package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An Add-On Instruction's created and edited dates come across in the shape
// the Logix writer takes, whatever shape the export has them in (the
// exports seen have two), so the block is written back, never refused for
// its header. A date in no known shape is left out, with a note, and the write-back
// has none.
func TestAOIDatesComeAcrossInTheWritersShape(t *testing.T) {
	src, libs, program := conformance(t, "aoi")
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	for _, c := range []struct {
		name, date, pragma, written, note string
	}{
		{"Logix's own shape", "2011-02-03T04:05:06.789Z", `created-date: "2011-02-03T04:05:06.789Z"`, `CreatedDate="2011-02-03T04:05:06.789Z"`, ""},
		{"a weekday, month, day, time and year", "Sat Aug 22 00:00:00 2026", `created-date: "2026-08-22T00:00:00.000Z"`, `CreatedDate="2026-08-22T00:00:00.000Z"`, ""},
		{"no known shape", "22/08/2026", `created-date: ""`, `CreatedDate=`, `CreatedDate "22/08/2026" is in no shape the Logix writer reads`},
	} {
		t.Run(c.name, func(t *testing.T) {
			changed := regexp.MustCompile(`(Created|Edited)Date="[^"]*"`).ReplaceAllString(string(doc), `${1}Date="`+c.date+`"`)
			p := mustImport(t, []byte(changed))
			lib := string(p.Files["lib/MotorStarter.ld"])
			for _, want := range []string{c.pragma, strings.Replace(c.pragma, "created", "edited", 1)} {
				if !strings.Contains(lib, want) {
					t.Errorf("want %s in\n%s", want, lib)
				}
			}
			var notes []string
			for _, n := range p.Notes {
				if n.Reason == "aoi-date" {
					notes = append(notes, n.Text)
				}
			}
			edited := strings.Replace(c.note, "CreatedDate", "EditedDate", 1)
			if got := strings.Join(notes, "\n"); c.note == "" && got != "" || !strings.Contains(got, c.note) || !strings.Contains(got, edited) {
				t.Errorf("notes %q, want %q", got, c.note)
			}
			out, diags, err := writer.Write(string(p.Files[program+".ld"]), writer.Options{Controller: "C", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back refused: %v %v", err, diags)
			}
			head := regexp.MustCompile(`<AddOnInstructionDefinition Name="MotorStarter"[^>]*>`).FindString(string(out))
			if strings.Contains(head, c.written) != (c.date != "22/08/2026") {
				t.Errorf("write-back, %s:\n%s", c.written, head)
			}
		})
	}
}
