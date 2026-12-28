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

// A literal with no value is refused, not written as its bare digits
// (#1568).
func TestSTUnreadableNumberIsRefused(t *testing.T) {
	const bits = "past the 63 bits"
	for lit, why := range map[string]string{
		"REAL#16#FFFFFFFFFFFFFFFFF": bits,
		"DINT#16#FFFFFFFFFFFFFFFFF": bits,
		"16#FFFFFFFFFFFFFFFFF":      bits,
		"99999999999999999999":      bits,
		"1e400":                     "past what a REAL holds",
	} {
		src := "PROGRAM Main\nVAR_EXTERNAL\n    r : REAL;\nEND_VAR\nr := " + lit + ";\nEND_PROGRAM\n"
		_, diags, err := WriteST(src, Options{Controller: "C"})
		if err != nil {
			t.Fatalf("%s: %v", lit, err)
		}
		if len(diags) != 1 || diags[0].Rule != ruleST || !strings.Contains(diags[0].Message, why) {
			t.Errorf("%s: %v", lit, joinDiags(diags))
		}
	}
}

// A signed or unknown base prefix does not parse, in code or in an initial
// value: -16#10 read as the decimal 10.
func TestSTSignedBasedLiteralDoesNotParse(t *testing.T) {
	for _, lit := range []string{"INT#-16#FF", "INT#-16#10", "INT#-2#101", "INT#-8#17", "INT#-16#1_0", "INT#-16#1E5", "REAL#+16#10", "3#12"} {
		for _, src := range []string{
			"PROGRAM Main\nVAR_EXTERNAL\n    d : DINT;\nEND_VAR\nd := " + lit + ";\nEND_PROGRAM\n",
			"PROGRAM Main\nVAR\n    d : DINT := " + lit + ";\nEND_VAR\nd := d;\nEND_PROGRAM\n",
		} {
			doc, _, err := WriteST(src, Options{Controller: "C"})
			if err == nil || !strings.Contains(err.Error(), "with no sign") {
				t.Errorf("%s: err = %v, wrote %d bytes", lit, err, len(doc))
			}
		}
	}
}
