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
	const src = "PROGRAM Main\nVAR c : PID; Run : BOOL; PV : REAL; CV : REAL; END_VAR\n" +
		"c(AUTO := Run AND PV < 90.0, PV := PV, SP := 50.0, KP := 2.0);\nCV := c.CV;\nEND_PROGRAM\n"
	write := func(src string, libs []string) string {
		doc, diags, err := writer.WriteST(src, writer.Options{Libs: libs})
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags, src)
		}
		return string(doc)
	}
	first := write(src, nil)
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
	for name, body := range p.Files {
		if strings.Contains(name, "NT_PID") || strings.Contains(string(body), "NT_PID") {
			t.Errorf("%s still names the twin:\n%s", name, body)
		}
		if strings.HasPrefix(name, "lib/") {
			libs = append(libs, string(body))
		} else if strings.HasSuffix(name, ".st") {
			main = string(body)
		}
	}
	if !regexp.MustCompile(`\bc\s*:\s*PID;`).MatchString(main) {
		t.Fatalf("no c : PID in:\n%s", main)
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
}
