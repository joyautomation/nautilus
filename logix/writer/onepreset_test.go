package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/dialect"
)

// Logix keeps one preset for a timer or counter, so two ladder calls of it
// that state different presets are refused: the data's literal stays and a
// MOVE ahead of a rung sticks, so one call would run on the other's. One
// preset said twice, two MOVEs, or two elements go as before.
func TestOnePresetPerBlock(t *testing.T) {
	libs, err := dialect.Sources("logix")
	if err != nil {
		t.Fatal(err)
	}
	var libSrc []string
	for _, l := range libs {
		libSrc = append(libSrc, l.ST)
	}
	const both = "Logix keeps one preset for both calls, so one of them would run on the other's. Give both calls one preset, or use a block for each"
	const two = " (a literal and a tag count as two presets, even when the tag holds the literal's value). Give both"
	for name, c := range map[string]struct{ a, b, want, more string }{
		"two literals":                     {"Go T:TON(PT := T#60S) ( Y )", "Y T:TON(PT := T#5S) ( Z )", "T:TON: rung r0 (line 5) gives T preset T#60S, and this rung gives it preset T#5S: " + both, ""},
		"two literals, TOF":                {"Go F:TOF(PT := T#60S)", "Y F:TOF(PT := T#5S)", "F:TOF: rung r0 (line 5) gives F preset T#60S, and this rung gives it preset T#5S", ""},
		"two literals, TONR":               {"Go R:TONR(PT := T#2S, Reset := Z)", "Y R:TONR(PT := T#3S, Reset := Z)", "R:TONR: rung r0 (line 5) gives R preset T#2S, and this rung gives it preset T#3S", ""},
		"two literals, CTU":                {"Go K:CTU(PV := 5)", "Y K:CTU(PV := 7)", "K:CTU: rung r0 (line 5) gives K preset 5, and this rung gives it preset 7", ""},
		"a literal, then a tag":            {"Go T:TON(PT := T#60S) ( Y )", "Y T:TON(PT := Dly) ( Z )", "T:TON: rung r0 (line 5) gives T preset T#60S, and this rung gives it preset Dly: Logix keeps one preset for both calls, so one of them would run on the other's" + two, ""},
		"a tag, then a literal":            {"Go T:TON(PT := Dly) ( Y )", "Y T:TON(PT := T#5S) ( Z )", "T:TON: rung r0 (line 5) gives T preset Dly, and this rung gives it preset T#5S: Logix keeps one preset for both calls, so one of them would run on the other's" + two, ""},
		"one block, its name in two cases": {"Go T:TON(PT := T#60S) ( Y )", "Y t:TON(PT := T#5S) ( Z )", "t:TON: rung r0 (line 5) gives T preset T#60S, and this rung gives it preset T#5S: " + both, ""},
		"one element twice":                {"Go A[1]:TON(PT := T#2S) ( Y )", "Y A[1]:TON(PT := T#3S) ( Z )", "A[1]:TON: rung r0 (line 5) gives A[1] preset T#2S, and this rung gives it preset T#3S", ""},
		"one preset, two ways":             {"Go T:TON(PT := T#5S) ( Y )", "Y T:TON(PT := T#5000MS) ( Z )", "", ""},
		"two tags":                         {"Go T:TON(PT := Dly) ( Y )", "Y T:TON(PT := Dly2) ( Z )", "", ""},
		"two elements":                     {"Go A[1]:TON(PT := T#2S) ( Y )", "Y A[2]:TON(PT := T#3S) ( Z )", "", ""},
		"an element and a index":           {"Go A[1]:TON(PT := T#2S) ( Y )", "Y A[I]:TON(PT := Dly) ( Z )", "", ""},
		// A[I] makes each literal call of an element re-assert its own
		// preset with a MOVE ahead of its rung: right as it is.
		"one element twice, beside an index": {"Go A[1]:TON(PT := T#2S) ( Y )", "Y A[1]:TON(PT := T#3S) ( Z )", "", "\n  RUNG r2\n    Go A[I]:TON(PT := Dly)"},
		"two blocks":                         {"Go T:TON(PT := T#60S) ( Y )", "Y U:TON(PT := T#5S) ( Z )", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			ext := "Go : BOOL; Y : BOOL; Z : BOOL; I : DINT;"
			for _, v := range []string{"Dly", "Dly2"} {
				if strings.Contains(c.a+c.b+c.more, v+")") {
					ext += " " + v + " : TIME;"
				}
			}
			src := "PROGRAM Main\nVAR_EXTERNAL " + ext + " END_VAR\n" +
				"VAR T : TON; U : TON; F : TOF; R : TONR; K : CTU; A : ARRAY [0..2] OF TON; END_VAR\nLD\n  RUNG r0\n    " + c.a + "\n  RUNG r1\n    " + c.b + c.more + "\nEND_LD\nEND_PROGRAM\n"
			_, diags, err := WriteProgram("main.ld", src, Options{Controller: "C", Libs: libSrc})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range diags {
				if d.Rule == rulePreset {
					got = append(got, d.Message)
				}
			}
			if c.want == "" && len(diags) > 0 || c.want != "" && (len(got) != 1 || !strings.Contains(got[0], c.want)) {
				t.Errorf("diagnostics %v, want %q", diags, c.want)
			}
		})
	}
}
