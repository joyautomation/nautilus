package writer

import (
	"bytes"
	"strings"
	"testing"
)

// An empty RUNG (nautilus's comment rung) does nothing, and the S7 target
// writes SCL, which carries no networks and none of the source's comments
// (see the package doc): the program's blocks come out byte for byte as
// they do without the comment rungs. Nothing is malformed, nothing is
// refused.
func TestEmptyRungWritesNothing(t *testing.T) {
	const with = `PROGRAM P
VAR x : BOOL; y : BOOL; END_VAR
LD
  // a section heading
  RUNG head

  RUNG drive (* y follows x *)
    x ( y )

  RUNG spare (* kept for later *)
END_LD
END_PROGRAM
`
	without := strings.Replace(strings.Replace(with, "  // a section heading\n  RUNG head\n", "", 1), "  RUNG spare (* kept for later *)\n", "", 1)
	if without == with {
		t.Fatal("fixture: nothing removed")
	}
	write := func(src string) Output {
		t.Helper()
		out, diags, err := Write(Input{Programs: []Program{{Path: "P.ld", Source: src}}, BlockPrefix: "naut_"})
		if err != nil || len(diags) > 0 {
			t.Fatalf("write: %v %v", err, diags)
		}
		return out
	}
	a, b := write(with), write(without)
	if len(a.Files) != len(b.Files) || len(a.Files) == 0 {
		t.Fatalf("files: %d with the comment rungs, %d without", len(a.Files), len(b.Files))
	}
	for i := range a.Files {
		if a.Files[i].Path != b.Files[i].Path || !bytes.Equal(a.Files[i].Data, b.Files[i].Data) {
			t.Errorf("%s differs with the comment rungs:\n%s\nwithout:\n%s", a.Files[i].Path, a.Files[i].Data, b.Files[i].Data)
		}
	}
	if !bytes.Contains(a.Files[0].Data, []byte("#y := #x;")) {
		t.Errorf("the rung between the comment rungs is not written:\n%s", a.Files[0].Data)
	}
}
