package writer

import (
	"strings"
	"testing"
)

// A ladder rung whose power is stored across a write (lang/ld's
// <rung>__pN, #1884) writes to SCL with the stored BOOL quoted, as every
// name with a double underscore is, and its value taken before the write.
func TestStoredRungPowerWritesToSCL(t *testing.T) {
	const src = `PROGRAM P
VAR n : DINT; y : BOOL; END_VAR
LD
  RUNG r1 EQ(n, 0) { n := 1 } ( y )
END_LD
END_PROGRAM
`
	out, diags, err := Write(Input{Programs: []Program{{Path: "P.ld", Source: src}}, BlockPrefix: "naut_"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	scl := string(out.Files[0].Data)
	store := strings.Index(scl, `#"r1__p1" := `)
	write := strings.Index(scl, `#n := SEL(G := #"r1__p1"`)
	coil := strings.Index(scl, `#y := #"r1__p1";`)
	if store < 0 || write < 0 || coil < 0 || !(store < write && write < coil) {
		t.Fatalf("want the stored power quoted, stored before the write, read by the coil:\n%s", scl)
	}
}
