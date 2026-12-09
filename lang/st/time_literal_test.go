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
		"_5s":                   "not a duration",
		"5s_":                   "not a duration",
		"1__0s":                 "not a duration",
		"5m_s":                  "not a duration",
		".5s":                   "not a duration",
		"1.s":                   "not a duration",
		"1s1h":                  "each unit appears once",
		"1s1s":                  "each unit appears once",
		"1.5m30s":               "only on the last unit",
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
			if !strings.Contains(err.Error(), "the time literal "+raw) || !strings.Contains(err.Error(), want) {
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

// TestTimeLiteralsInEveryPlace (#1807): a time literal reads exactly
// wherever nautilus takes one: negated, a struct initialiser, an FB
// instance's initialiser, an FB call's PT, a CASE label. ParseTimeMs is an
// int64 on every platform (an int wraps T#25d on the 32-bit ARM build).
func TestTimeLiteralsInEveryPlace(t *testing.T) {
	var ms int64 = ParseTimeMs("50d")
	if ms != 4_320_000_000 {
		t.Errorf("ParseTimeMs(50d) = %d", ms)
	}
	src := `TYPE S : STRUCT d : TIME; END_STRUCT; END_TYPE
PROGRAM P
VAR_EXTERNAL neg : TIME; st : TIME; inst : TIME; call : TIME; lbl : INT; END_VAR
VAR s : S := (d := T#1.5s); a : TON := (PT := T#2.5s); b : TON; x : TIME := T#1_500ms; END_VAR
neg := -T#1.5s;
st := s.d;
inst := a.PT;
b(IN := FALSE, PT := T#3.5s);
call := b.PT;
CASE x OF
  T#1.5s: lbl := 1;
  T#2s: lbl := 2;
ELSE
  lbl := 3;
END_CASE;
END_PROGRAM
`
	ast, err := Parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Lower(ast); err != nil {
		t.Fatal(err)
	}
	h, _, _ := scanN(t, src, 1, nil)
	for name, want := range map[string]int64{"neg": -1500, "st": 1500, "inst": 2500, "call": 3500, "lbl": 1} {
		if got := h.globals[name].I; got != want {
			t.Errorf("%s = %d, want %d", name, got, want)
		}
	}
}

// TestTimeCaseLabelsCompareExactly (#1807): T#1.5s and T#1500ms are one
// CASE label, as they are one value; the old reader ran them as 5001 and
// 1500 ms, two labels.
func TestTimeCaseLabelsCompareExactly(t *testing.T) {
	lowerExpectErr(t, "PROGRAM P\nVAR x : TIME; n : INT; END_VAR\nCASE x OF\n  T#1.5s: n := 1;\n  T#1500ms: n := 2;\nEND_CASE;\nEND_PROGRAM\n",
		"duplicate CASE label: T#1500ms has the same value as T#1.5s")
}

// TestTimeLiteralGoodSpellings (#1810): the spellings the grammar allows
// fold to the right value.
func TestTimeLiteralGoodSpellings(t *testing.T) {
	for raw, want := range map[string]int64{"1h_30m": 5400000, "1_000ms": 1000, "1.5s": 1500, "1d_2h": 93600000} {
		for _, pre := range []string{"T#", "TIME#", "LTIME#"} {
			if got, err := ParseTime(raw); err != nil || got != want {
				t.Errorf("%s%s = %d, %v; want %d", pre, raw, got, err, want)
			}
		}
	}
	if _, err := ParseTime("1500us"); err == nil {
		t.Error("LTIME#1500us: LTIME is milliseconds here; want it refused")
	}
}
