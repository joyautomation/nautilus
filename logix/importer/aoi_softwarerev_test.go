package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An Add-On Instruction's software revision comes across in the shape the
// Logix writer takes, whatever shape the export has it in (the exports
// seen have two: v38.01, and 33.00 without its v), so the block is written
// back, never refused for its header. A revision in no known shape is left
// out, with a note, and the write-back has none.
func TestAOISoftwareRevisionComesAcrossInTheWritersShape(t *testing.T) {
	src, libs, program := conformance(t, "aoi")
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	head := regexp.MustCompile(`<AddOnInstructionDefinition Name="MotorStarter"[^>]*>`)
	if !strings.Contains(head.FindString(string(doc)), ` SoftwareRevision="v`) {
		t.Fatalf("fixture changed: no SoftwareRevision in %s", head.FindString(string(doc)))
	}
	for _, c := range []struct {
		name, rev, pragma, written, note string
	}{
		{"Logix's own shape", "v38.01", `software-revision: v38.01`, `SoftwareRevision="v38.01"`, ""},
		{"no v", "33.00", `software-revision: v33.00`, `SoftwareRevision="v33.00"`, ""},
		{"no known shape", "r33", `software-revision: ""`, ``, `SoftwareRevision "r33" is in no shape the Logix writer reads (v38.01)`},
	} {
		t.Run(c.name, func(t *testing.T) {
			def := head.FindString(string(doc))
			changed := strings.Replace(string(doc), def, regexp.MustCompile(` SoftwareRevision="[^"]*"`).ReplaceAllString(def, ` SoftwareRevision="`+c.rev+`"`), 1)
			p := mustImport(t, []byte(changed))
			lib := string(p.Files["lib/MotorStarter.ld"])
			if !strings.Contains(lib, c.pragma) {
				t.Errorf("want %s in\n%s", c.pragma, lib)
			}
			var notes []string
			for _, n := range p.Notes {
				if n.Reason == "aoi-software-revision" {
					notes = append(notes, n.Text)
				}
			}
			if got := strings.Join(notes, "\n"); c.note == "" && got != "" || !strings.Contains(got, c.note) {
				t.Errorf("notes %q, want %q", got, c.note)
			}
			out, diags, err := writer.Write(string(p.Files[program+".ld"]), writer.Options{Controller: "C", Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write-back refused: %v %v", err, diags)
			}
			got := head.FindString(string(out))
			if c.written == "" && strings.Contains(got, "SoftwareRevision=") || !strings.Contains(got, c.written) {
				t.Errorf("write-back, want %q:\n%s", c.written, got)
			}
		})
	}
}
