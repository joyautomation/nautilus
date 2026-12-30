package importer

import (
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The writer's NT_PID imports as nautilus's PID, with no block of the
// project's, and writes back as the same export.
func TestPIDTwinImportsAsPID(t *testing.T) {
	for _, c := range []struct {
		name, src string
		write     func(string, writer.Options) ([]byte, []writer.Diag, error)
		ext, decl string
	}{
		{"ST", "PROGRAM Main\nVAR c : PID; Run : BOOL; PV : REAL; CV : REAL; END_VAR\nc(AUTO := Run AND PV < 90.0, PV := PV, SP := 50.0, KP := 2.0);\nCV := c.CV;\nEND_PROGRAM\n", writer.WriteST, ".st", `\bc\s*:\s*PID;`},
		{"ladder", "PROGRAM Main\nVAR Run : BOOL; c : PID; PV : REAL; Full : BOOL; END_VAR\nLD\n  RUNG r Run c:PID(PV := PV, SP := 50.0, KP := 2.0) ( Full )\nEND_LD\nEND_PROGRAM\n", writer.Write, ".ld", `\bc\s*:\s*PID;`},
	} {
		t.Run(c.name, func(t *testing.T) {
			write := func(src string, libs []string) string {
				doc, diags, err := c.write(src, writer.Options{Libs: libs})
				if err != nil || len(diags) > 0 {
					t.Fatal(err, diags, src)
				}
				return string(doc)
			}
			first := write(c.src, nil)
			f, err := l5x.Parse([]byte(first))
			if err != nil {
				t.Fatal(err)
			}
			p, err := Import(f, Options{})
			if err != nil {
				t.Fatal(err)
			}
			var main string
			var libs []string
			for name, src := range p.Files {
				if strings.Contains(name, "NT_PID") || strings.Contains(string(src), "NT_PID") {
					t.Errorf("%s still names the twin:\n%s", name, src)
				}
				if strings.HasSuffix(name, c.ext) && !strings.HasPrefix(name, "lib/") {
					main = string(src)
				}
				if strings.HasPrefix(name, "lib/") {
					libs = append(libs, string(src))
				}
			}
			if !regexp.MustCompile(c.decl).MatchString(main) {
				t.Fatalf("no %q in:\n%s", c.decl, main)
			}
			if again := write(main, libs); again != first {
				a, b := strings.Split(first, "\n"), strings.Split(again, "\n")
				for i := range min(len(a), len(b)) {
					if a[i] != b[i] {
						t.Fatalf("line %d: %q, written back %q\n%s", i+1, a[i], b[i], main)
					}
				}
				t.Fatalf("%d lines, written back %d", len(a), len(b))
			}
		})
	}
}
