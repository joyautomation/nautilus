package writer_test

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// What the writer sends is what an import gives back as a latch: the rung
// comes back as set and reset coils on the same tags, and no assignment of
// a BOOL.
func TestBoolLatchImportsAsCoils(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : Cell; Fs : ARRAY [0..31] OF BOOL; END_VAR\nLD\n  RUNG r\n    A { B.Flag := TRUE; Fs[3] := FALSE }\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := writer.Write(src, writer.Options{Controller: "T", Libs: []string{"TYPE Cell : STRUCT Flag : BOOL; N : DINT; END_STRUCT END_TYPE\n"}, ExportDate: "(pinned)"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	p, err := importer.Import(f, importer.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var ld string
	for name, b := range p.Files {
		if strings.HasSuffix(name, ".ld") {
			ld += string(b)
		}
	}
	for _, want := range []string{"( S B.Flag )", "( R Fs[3] )"} {
		if !strings.Contains(ld, want) {
			t.Errorf("imported ladder lacks %q:\n%s", want, ld)
		}
	}
	if strings.Contains(ld, ":= TRUE") || strings.Contains(ld, ":= FALSE") {
		t.Errorf("imported ladder assigns a BOOL:\n%s", ld)
	}
}
