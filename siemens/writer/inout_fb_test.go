package writer

import (
	"strings"
	"testing"
	"time"
)

// A function-block instance passed by reference (a VAR_IN_OUT of a block
// type) is not translated yet: refused by its own rule, naming the pin.
func TestFBInOutInstanceIsAWriterGap(t *testing.T) {
	const lib = `FUNCTION_BLOCK Analog
VAR_INPUT Raw : REAL; END_VAR
VAR_OUTPUT Value : REAL; END_VAR
Value := Raw * 2.0;
END_FUNCTION_BLOCK
FUNCTION_BLOCK Monitor
VAR_IN_OUT AI : Analog; END_VAR
VAR_OUTPUT Seen : REAL; END_VAR
AI(Raw := 5.0);
Seen := AI.Value;
END_FUNCTION_BLOCK
`
	_, diags, err := Write(Input{
		Programs:    []Program{{Path: "Main.st", Source: "PROGRAM Main\nVAR a : Analog; m : Monitor; END_VAR\nm(AI := a);\nEND_PROGRAM\n", Libs: []string{lib}}},
		Tasks:       []Task{{Name: "main", Program: "Main", Interval: 100 * time.Millisecond}},
		BlockPrefix: "naut_",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		if d.Rule == "siemens/fb-inout-instance" && strings.Contains(d.Message, "a function-block instance passed by reference (VAR_IN_OUT AI : Analog)") {
			return
		}
	}
	t.Errorf("diags = %+v, want siemens/fb-inout-instance naming AI", diags)
}
