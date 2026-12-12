package writer

import (
	"fmt"
	"strings"
	"testing"
)

func coilBlockProg(rung string) string {
	return "PROGRAM Main\nVAR_EXTERNAL\n  go : BOOL;\n  bad : BOOL;\n  x : ARRAY [0..6] OF DINT;\nEND_VAR\nVAR\n  t : TON;\n  sc : SET_CLOCK;\nEND_VAR\nLD\nRUNG r0\n" + rung + "\nEND_LD\nEND_PROGRAM\n"
}

// A coil ahead of a block passes its rung-in on: OTE(bad) then the block.
// It used to vanish, with no diagnostic (#1844).
func TestCoilAheadOfABlockIsWritten(t *testing.T) {
	setclock := "sc:SET_CLOCK(YEAR := x[0], MONTH := x[1], DAY := x[2], HOUR := x[3], MINUTE := x[4], SECOND := x[5], MICROSECOND := x[6])"
	cases := map[string]string{
		"go ( bad ) t:TON(PT := T#1S)":   "XIC(go)OTE(bad)TON(t,?,?);",
		"go ( S bad ) t:TON(PT := T#1S)": "XIC(go)OTL(bad)TON(t,?,?);",
		"go ( R bad ) t:TON(PT := T#1S)": "XIC(go)OTU(bad)TON(t,?,?);",
		"go ( bad ) " + setclock:         "XIC(go)OTE(bad)SSV(WallClockTime,,LocalDateTime,x[0]);",
	}
	for rung, want := range cases {
		out, diags, err := Write(coilBlockProg(rung), Options{Controller: "Mini"})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: %v %v", rung, err, diags)
			continue
		}
		if _, problems, err := RoundTrip(coilBlockProg(rung), Options{Controller: "Mini"}); err != nil || len(problems) > 0 {
			t.Errorf("%s: round trip: %v %v", rung, err, problems)
		}
		if !strings.Contains(string(out), want) {
			t.Errorf("%s: want %s in\n%s", rung, want, out)
		}
	}
	// An edge coil has no mid-rung spelling: refused, not dropped.
	_, diags, err := Write(coilBlockProg("go ( P bad ) t:TON(PT := T#1S)"), Options{Controller: "Mini"})
	if err == nil && !strings.Contains(fmt.Sprint(diags), "mid-rung") {
		t.Errorf("edge coil ahead of a block: want a refusal, got %v", diags)
	}
}

// The SET_CLOCK fold needs to see its array.
func TestSetClockFoldRefusesAnUndeclaredArray(t *testing.T) {
	src := strings.Replace(coilBlockProg("sc:SET_CLOCK(YEAR := y[0], MONTH := y[1], DAY := y[2], HOUR := y[3], MINUTE := y[4], SECOND := y[5], MICROSECOND := y[6])"), "VAR_EXTERNAL", "VAR_EXTERNAL\n", 1)
	_, diags, err := Write(src, Options{Controller: "Mini"})
	if err == nil && !strings.Contains(fmt.Sprint(diags), "not declared") {
		t.Errorf("want a refusal, got %v", diags)
	}
}
