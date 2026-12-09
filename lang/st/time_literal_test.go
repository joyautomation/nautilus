package st

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// TestTimeLiteralsRunAsWritten (#1807): every spelling of a time literal
// nautilus accepts runs as the milliseconds it means, the same as the
// manifest's reader (ir.ParseDuration) reads it, in an expression and in
// a start value, under each prefix. The old reader ran T#1.5s as 5001 ms,
// T#1_000ms as 1 ms and T#2000us as 2000 ms.
func TestTimeLiteralsRunAsWritten(t *testing.T) {
	for _, c := range []struct {
		raw string
		ms  int64
	}{
		{"5s", 5000},
		{"100ms", 100},
		{"1h30m", 5_400_000},
		{"2d4h", 187_200_000},
		{"1s500ms", 1500},
		{"5S", 5000},
		{"1H30M", 5_400_000},
		{"1.5s", 1500},
		{"0.5m", 30_000},
		{"1.25h", 4_500_000},
		{"1_000ms", 1000},
		{"1d_2h", 93_600_000},
		{"1m_30s", 90_000},
		{"2000us", 2},
		{"3000000ns", 3},
		{"0ms", 0},
		{"24d20h31m23s647ms", math.MaxInt32},
		{"106751991167d7h12m55s807ms", math.MaxInt64},
	} {
		if want, err := ir.ParseDuration("T#" + c.raw); err != nil || want != c.ms {
			t.Fatalf("table: ir.ParseDuration(T#%s) = %d, %v; the table says %d", c.raw, want, err, c.ms)
		}
		for _, prefix := range []string{"T#", "TIME#", "LT#", "LTIME#", "t#", "ltime#"} {
			lit := prefix + c.raw
			src := fmt.Sprintf("PROGRAM P\nVAR_EXTERNAL e : TIME; s : TIME; END_VAR\nVAR c : TIME := %s; END_VAR\ne := %s;\ns := c;\nEND_PROGRAM\n", lit, lit)
			h, _, _ := scanN(t, src, 1, nil)
			if got := h.globals["e"].I; got != c.ms {
				t.Errorf("e := %s ran as %d ms, want %d", lit, got, c.ms)
			}
			if got := h.globals["s"].I; got != c.ms {
				t.Errorf("c : TIME := %s started at %d ms, want %d", lit, got, c.ms)
			}
		}
	}
}

// TestTimeLiteralsFinerThanAMillisecond (#1807): a literal nautilus's TIME
// cannot hold exactly, or that is not a duration, is refused where it is
// written, in an expression and in a start value, never run as some
// other value.
func TestTimeLiteralsFinerThanAMillisecond(t *testing.T) {
	for raw, want := range map[string]string{
		"1500us":                "finer than the millisecond a TIME holds",
		"1.5ms":                 "finer than the millisecond a TIME holds",
		"3ns":                   "finer than the millisecond a TIME holds",
		"1.0005s":               "finer than the millisecond a TIME holds",
		"5sec":                  "not a duration",
		"5x":                    "not a duration",
		"1s2":                   "not a duration",
		"500":                   "a duration needs a unit; write T#500ms", // the old reader ran it as 500 ms
		"106751991168d":         "longer than a TIME holds",
		"9223372036854775808ms": "longer than a TIME holds",
	} {
		for _, src := range []string{
			"PROGRAM P\nVAR_EXTERNAL e : TIME; END_VAR\n\ne := T#" + raw + ";\nEND_PROGRAM\n",
			"PROGRAM P\nVAR_EXTERNAL e : TIME; END_VAR\nVAR c : TIME :=\nT#" + raw + "; END_VAR\ne := c;\nEND_PROGRAM\n",
		} {
			ast, err := Parse(src)
			if err != nil {
				t.Fatalf("T#%s: parse: %v", raw, err)
			}
			_, err = Lower(ast)
			if err == nil {
				t.Errorf("T#%s ran; want it refused (%s)", raw, want)
				continue
			}
			if !strings.Contains(err.Error(), "T#"+raw) || !strings.Contains(err.Error(), want) {
				t.Errorf("T#%s: %v; want it named, with %q", raw, err, want)
			}
			if le, ok := AsLowerError(err); !ok || le.Pos.Line != 4 {
				t.Errorf("T#%s: %v; want it pinned to line 4", raw, err)
			}
		}
	}
}

// TestTimeLiteralRefusedInEveryStartValue (#1807): a start value of every
// kind refuses a literal finer than a millisecond; none falls back to 0.
func TestTimeLiteralRefusedInEveryStartValue(t *testing.T) {
	for name, src := range map[string]string{
		"VAR CONSTANT": "PROGRAM P\nVAR_EXTERNAL e : TIME; END_VAR\nVAR CONSTANT C : TIME := T#1500us; END_VAR\ne := C;\nEND_PROGRAM\n",
		"VAR_INPUT default": "FUNCTION_BLOCK F\nVAR_INPUT d : TIME := T#1500us; END_VAR\nEND_FUNCTION_BLOCK\n" +
			"PROGRAM P\nVAR f : F; END_VAR\nf();\nEND_PROGRAM\n",
		"STRUCT member default": "TYPE S : STRUCT d : TIME := T#1500us; END_STRUCT; END_TYPE\n" +
			"PROGRAM P\nVAR s : S; END_VAR\nEND_PROGRAM\n",
		"VAR_GLOBAL CONSTANT": "VAR_GLOBAL CONSTANT G : TIME := T#1500us; END_VAR\n" +
			"PROGRAM P\nVAR_EXTERNAL e : TIME; END_VAR\ne := G;\nEND_PROGRAM\n",
		"typed initialiser": "PROGRAM P\nVAR c : LTIME := LTIME#1500us; END_VAR\nEND_PROGRAM\n",
	} {
		ast, err := Parse(src)
		if err != nil {
			t.Fatalf("%s: parse: %v", name, err)
		}
		if _, err := Lower(ast); err == nil || !strings.Contains(err.Error(), "finer than the millisecond a TIME holds") {
			t.Errorf("%s: %v; want T#1500us refused", name, err)
		}
	}
}
