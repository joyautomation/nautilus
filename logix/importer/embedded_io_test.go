package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A CompactLogix 5370 L1's embedded Discrete_IO module is carried as the
// controller has it: an import keeps it, its configuration included, in
// hardware.L5X, and the writer emits that and not its own default one. A
// controller whose input filters were changed (here point 0's off-on
// filter, 1000 -> 2000 us) writes back with them changed, once.
func TestImportCarriesEmbeddedDiscreteIO(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "writer", "testdata", "local", "1769-L16ER-BB1B.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		edit func(string) string
		want []string
	}{
		{"defaults", func(s string) string { return s }, []string{"[84,113,1,1000,1000,", `Name="Pt00FilterOffOn" DataType="INT" Radix="Decimal" Value="1000"`}},
		{"custom filter", func(s string) string {
			s = strings.Replace(s, "[84,113,1,1000,1000,", "[84,113,1,2000,1000,", 1)
			return strings.Replace(s, `Name="Pt00FilterOffOn" DataType="INT" Radix="Decimal" Value="1000"`, `Name="Pt00FilterOffOn" DataType="INT" Radix="Decimal" Value="2000"`, 1)
		}, []string{"[84,113,1,2000,1000,", `Name="Pt00FilterOffOn" DataType="INT" Radix="Decimal" Value="2000"`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			up := c.edit(string(raw))
			if c.name != "defaults" && up == string(raw) {
				t.Fatal("the edit changed nothing")
			}
			f, err := l5x.Parse([]byte(up))
			if err != nil {
				t.Fatal(err)
			}
			p, err := Import(f, Options{})
			if err != nil {
				t.Fatal(err)
			}
			hw := p.Files[HardwareFile]
			if hw == nil {
				t.Fatalf("no %s: the embedded module is not carried", HardwareFile)
			}
			h, err := writer.ParseHardware(HardwareFile, hw)
			if err != nil {
				t.Fatal(err)
			}
			var warns []string
			out, diags, err := writer.Write(embeddedSrc, writer.Options{Controller: "Probe", ProcessorType: "1769-L16ER-BB1B", Hardware: h,
				Warn: func(w string) { warns = append(warns, w) }})
			if err != nil || len(diags) > 0 {
				t.Fatalf("writer: %v %v", err, diags)
			}
			doc := string(out)
			if n := strings.Count(doc, `<Module Name="Discrete_IO"`); n != 1 {
				t.Errorf("%d Discrete_IO modules written, want 1", n)
			}
			for _, w := range c.want {
				if !strings.Contains(doc, w) {
					t.Errorf("written back without %s", w)
				}
			}
			if len(warns) > 0 {
				t.Errorf("warnings: %v", warns)
			}
			back, err := l5x.Parse(out)
			if err != nil {
				t.Fatal(err)
			}
			if back.Controller.ModulesXML != strings.ReplaceAll(f.Controller.ModulesXML, "\r\n", "\n") {
				t.Errorf("written back, <Modules> differs from the upload's")
			}
		})
	}
}

const embeddedSrc = `PROGRAM MainProgram
VAR
    Run  : BOOL;
    Lamp : BOOL;
END_VAR
LD
  RUNG r
    Run ( Lamp )
END_LD
END_PROGRAM
`
