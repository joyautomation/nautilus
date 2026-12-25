package writer

import (
	"strings"
	"testing"
)

// REAL#7 is a real in nautilus (7.0), so Logix ST must keep it one: written
// as the bare 7 it would divide as integers there (3) while nautilus gives
// 3.5. A fraction stays as spelled.
func TestSTTypedRealLiteralStaysRealInLogix(t *testing.T) {
	src := `PROGRAM Main
VAR_EXTERNAL
    r : REAL;
    s : REAL;
    d : DINT;
END_VAR
r := REAL#7 / REAL#2;
s := LREAL#-3 + REAL#1.5;
d := DINT#7;
r := REAL#16#FF / LREAL#2#101;
d := DINT#16#FF;
END_PROGRAM
`
	doc, diags, err := WriteST(src, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, joinDiags(diags))
	}
	text := string(doc)
	for _, want := range []string{"7.0 / 2.0", "-3.0 + 1.5", "d := 7;", "255.0 / 5.0", "d := 255;"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in\n%s", want, text)
		}
	}
}
