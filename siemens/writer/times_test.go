package writer

import (
	"slices"
	"strings"
	"testing"
	"time"
)

var timesGlobals = []Global{{Name: "Long", Type: "LTIME", Init: "T#100d"}, {Name: "Run", Type: "BOOL"}}

// TestTimesGolden (#1304): TIME and LTIME as times.go writes them, compared
// with testdata/times/golden/ (offline: not compiled on TIA yet, #1802).
// Every store into a TIME that is not a constant is warned, and only
// those: the CPU saturates where nautilus keeps counting.
func TestTimesGolden(t *testing.T) {
	out := golden(t, "times", timesGlobals)
	var lines []int
	for _, w := range out.Warnings {
		switch {
		case w.Rule == TimeRangeRule && strings.Contains(w.Message, "nautilus keeps counting"):
		case w.Rule == ConversionRangeRule && strings.Contains(w.Message, "REAL_TO_LINT sets ENO FALSE"):
		default:
			t.Errorf("unexpected warning (a saturated TIME is %s, a REAL conversion %s): %v", TimeRangeRule, ConversionRangeRule, w)
			continue
		}
		lines = append(lines, w.Line)
	}
	// t3 := t1 + t2 … -t1; t3 := l1; LTIME_TO_TIME; REAL_TO_LTIME;
	// TO_TIME(d + 1); the two PTs; Got => t3; MAX(t1, l1).
	want := []int{22, 23, 24, 25, 26, 27, 41, 49, 51, 52, 58, 59, 60, 61}
	if !slices.Equal(lines, want) {
		t.Errorf("warnings on lines %v, want %v", lines, want)
	}
	for _, w := range out.Warnings {
		if w.Line != 51 && !strings.Contains(w.Message, "the CPU saturates at T#24d20h31m23s647ms") {
			t.Errorf("line %d: %s", w.Line, w.Message)
		}
	}
}

// TestTimeRefusals (#1304): what the CPU cannot hold is refused as a limit
// of the CPU, not a writer gap, and nothing is written.
func TestTimeRefusals(t *testing.T) {
	for name, c := range map[string]struct{ src, want string }{
		"a constant beyond the CPU's TIME": {"PROGRAM P\nVAR a : TIME; END_VAR\na := T#30d;\nEND_PROGRAM\n",
			"the time literal 30d is beyond the CPU's TIME (32-bit milliseconds, about 24.8 days either way; an LTIME holds it)"},
		"a start value beyond it": {"PROGRAM P\nVAR a : TIME := T#25d; END_VAR\nEND_PROGRAM\n",
			"a: the time literal 25d is beyond the CPU's TIME"},
		"a PT beyond it": {"PROGRAM P\nVAR t : TON; END_VAR\nt(IN := TRUE, PT := T#25d);\nEND_PROGRAM\n",
			"the time literal 25d is beyond the CPU's TIME"},
		"a constant beyond the CPU's LTIME": {"PROGRAM P\nVAR a : LTIME; END_VAR\na := T#110000d;\nEND_PROGRAM\n",
			"the time literal 110000d is beyond the CPU's LTIME (64-bit nanoseconds, about 292 years either way)"},
		"an LTIME in-out bound to a TIME": {"PROGRAM P\nFUNCTION_BLOCK F\nVAR_IN_OUT io : LTIME; END_VAR\nio := io + T#1s;\nEND_FUNCTION_BLOCK\nVAR f : F; t : TIME; END_VAR\nf(io := t);\nEND_PROGRAM\n",
			"F's in-out io is a LTIME and is bound to a TIME: TIA passes an in-out by reference"},
	} {
		out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: c.src}}, BlockPrefix: "naut_",
			Tasks: []Task{{Name: "main", Program: "P", Interval: time.Second}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(diags) == 0 || !strings.Contains(diags[0].Message, c.want) || diags[0].Rule != "siemens/time" {
			t.Errorf("%s: %v; want %q", name, diags, c.want)
			continue
		}
		if strings.Contains(diags[0].Message, "doesn't translate") || strings.Contains(diags[0].Message, "#1304") {
			t.Errorf("%s: worded as a writer gap: %v", name, diags[0])
		}
		if len(out.Files) > 0 {
			t.Errorf("%s: a refused program must write no files", name)
		}
	}
}

// TestLTimeStartValues (#1304): an LTIME starts at an LT# literal of the
// milliseconds nautilus starts it at, from a manifest init (a number is
// milliseconds), a struct member's default and a manifest struct start.
func TestLTimeStartValues(t *testing.T) {
	src := "TYPE S : STRUCT a : LTIME := T#2s; b : TIME := T#3s; END_STRUCT; END_TYPE\nPROGRAM P\nVAR_EXTERNAL N : LTIME; W : LTIME; X : S; Y : S; END_VAR\nEND_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: src}}, BlockPrefix: "naut_",
		Globals: []Global{
			{Name: "N", Type: "LTIME", Init: mustInit(t, 2000.0, "LTIME")},
			{Name: "W", Type: "LTIME", Init: mustInit(t, "90s", "LTIME")},
			{Name: "X", Type: "S"},
			{Name: "Y", Type: "S", Start: map[string]any{"a": 1500.0}},
		},
		Tasks: []Task{{Name: "main", Program: "P", Interval: time.Second}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	var all string
	for _, f := range out.Files {
		all += string(f.Data)
	}
	for _, want := range []string{"N : LTIME := LT#2000ms;", "W : LTIME := LT#90s;", "a : LTIME := LT#2s;", "b : TIME := T#3s;", "Y.a := LT#1500ms;"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
}

func mustInit(t *testing.T, v any, typ string) string {
	t.Helper()
	s, err := InitLiteral(v, typ)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
