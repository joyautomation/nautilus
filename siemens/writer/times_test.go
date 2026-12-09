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
	// TO_TIME(d + 1); the two PTs; Got => t3; MAX(t1, l1). An LTIME
	// store warns only where it converts a 64-bit integer or a REAL
	// (LINT_TO_LTIME on 47, REAL_TO_LTIME on 51) or multiplies.
	// MUX(1, t1, l1) into a TIME, LINT_TO_TIME(li), PT := li, l1 * l2,
	// REAL_TO_TIME(r) (its REAL_TO_LINT warned too).
	want := []int{22, 23, 24, 25, 26, 27, 41, 47, 49, 51, 51, 52, 58, 59, 60, 61, 63, 65, 66, 67, 68, 68}
	if !slices.Equal(lines, want) {
		t.Errorf("warnings on lines %v, want %v", lines, want)
	}
	for _, w := range out.Warnings {
		if w.Rule == TimeRangeRule && !strings.Contains(w.Message, "the CPU saturates at T#24d20h31m23s647ms") && !strings.Contains(w.Message, "the CPU saturates at LT#106751d23h47m16s854ms") {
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
		"a TIME in-out bound to an LTIME": {"PROGRAM P\nFUNCTION_BLOCK F\nVAR_IN_OUT io : TIME; END_VAR\nio := io + T#1s;\nEND_FUNCTION_BLOCK\nVAR f : F; l : LTIME; END_VAR\nf(io := l);\nEND_PROGRAM\n",
			"F's in-out io is a TIME and is bound to a LTIME: TIA passes an in-out by reference"},
		// #1815 review B2: a whole array is copied bit for bit.
		"an ARRAY OF TIME into an ARRAY OF LTIME": {"PROGRAM P\nVAR a : ARRAY[1..2] OF TIME; b : ARRAY[1..2] OF LTIME; END_VAR\nb := a;\nEND_PROGRAM\n",
			"an ARRAY[1..2] OF TIME is copied into an ARRAY[1..2] OF LTIME: TIA copies an array as it is"},
		"an ARRAY OF LTIME into an ARRAY OF TIME": {"PROGRAM P\nVAR a : ARRAY[1..2] OF TIME; b : ARRAY[1..2] OF LTIME; END_VAR\na := b;\nEND_PROGRAM\n",
			"an ARRAY[1..2] OF LTIME is copied into an ARRAY[1..2] OF TIME"},
		"a struct member array": {"TYPE S : STRUCT a : ARRAY[1..2] OF TIME; END_STRUCT; END_TYPE\nPROGRAM P\nVAR s : S; b : ARRAY[1..2] OF LTIME; END_VAR\nb := s.a;\nEND_PROGRAM\n",
			"is copied into an ARRAY[1..2] OF LTIME"},
		"an array input by value": {"PROGRAM P\nFUNCTION_BLOCK F\nVAR_INPUT x : ARRAY[1..2] OF LTIME; END_VAR\nVAR_OUTPUT q : BOOL; END_VAR\nq := x[1] > T#1s;\nEND_FUNCTION_BLOCK\nVAR f : F; a : ARRAY[1..2] OF TIME; END_VAR\nf(x := a);\nEND_PROGRAM\n",
			"an ARRAY[1..2] OF TIME is copied into an ARRAY[1..2] OF LTIME"},
		"an array in-out": {"PROGRAM P\nFUNCTION_BLOCK F\nVAR_IN_OUT x : ARRAY[1..2] OF TIME; END_VAR\nx[1] := T#1s;\nEND_FUNCTION_BLOCK\nVAR f : F; a : ARRAY[1..2] OF LTIME; END_VAR\nf(x := a);\nEND_PROGRAM\n",
			"F's in-out x is a ARRAY[1..2] OF TIME and is bound to a ARRAY[1..2] OF LTIME"},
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
	for _, want := range []string{"N : LTIME := LT#2s;", "W : LTIME := LT#1m30s;", "a : LTIME := LT#2s;", "b : TIME := T#3s;", "Y.a := LT#1s500ms;"} {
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

// TestTimeReviewCases (#1815 review): a constant beyond the CPU's TIME on
// either side of a comparison, either sign, compares milliseconds; the
// wrapping a TIME store adds counts toward TIA's 7 nested calls; an
// integer wider than a DINT into a TIME is saturated and warned, a
// constant one refused; an LTIME store warns where it multiplies or
// converts a 64-bit integer or a REAL, and not for + or a TIME.
func TestTimeReviewCases(t *testing.T) {
	scl, diags := writeP(t, "t1 : TIME; q : BOOL;", "q := T#30d < t1;\nq := t1 > -T#30d;\nq := t1 > T#1s;")
	if diags != nil {
		t.Fatal(diags)
	}
	wantLines(t, scl, "#q := LINT#2592000000 < TIME_TO_LINT(#t1);", "#q := TIME_TO_LINT(#t1) > -LINT#2592000000;", "#q := #t1 > T#1s;")

	if _, diags := writeP(t, "t1, t2, t3 : TIME;", "t3 := t1 + MAX(t1, MAX(t1, MAX(t1, MAX(t1, t2))));"); diags != nil {
		t.Errorf("7 nested calls with the TIME wrapping: %v", diags)
	}
	if _, diags := writeP(t, "t1, t2, t3 : TIME;", "t3 := t1 + MAX(t1, MAX(t1, MAX(t1, MAX(t1, MAX(t1, t2)))));"); !hasDiag(diags, "nested more than 7 deep") {
		t.Errorf("8 nested calls with the TIME wrapping: %v", diags)
	}

	for _, c := range []struct{ decl, body, want string }{
		{"t : TIME; li : LINT;", "t := TO_TIME(li);", "#t := LINT_TO_TIME(LIMIT(MN := LINT#-2147483648, IN := #li, MX := LINT#2147483647));"},
		{"t : TIME; u : UDINT;", "t := UDINT_TO_TIME(u);", "#t := LINT_TO_TIME(LIMIT(MN := LINT#-2147483648, IN := UDINT_TO_LINT(#u), MX := LINT#2147483647));"},
		{"t : TIME; w : DWORD;", "t := DWORD_TO_TIME(w);", "#t := LINT_TO_TIME(LIMIT(MN := LINT#-2147483648, IN := UDINT_TO_LINT(DWORD_TO_UDINT(#w)), MX := LINT#2147483647));"},
		{"t : TIME; d : DINT;", "t := DINT_TO_TIME(d);", "#t := DINT_TO_TIME(#d);"},
		{"tm : TON; i : INT;", "tm(IN := TRUE, PT := i);", "PT := #i,"},
	} {
		out := writeOut(t, c.decl, c.body)
		wantLines(t, out.scl, c.want)
		if warned := slices.ContainsFunc(out.warnings, func(w Diag) bool { return w.Rule == TimeRangeRule }); warned != (c.want != "#t := DINT_TO_TIME(#d);" && c.want != "PT := #i,") {
			t.Errorf("%s: time-range warned %v: %v", c.body, warned, out.warnings)
		}
	}
	for _, body := range []string{"t := LINT_TO_TIME(3000000000);", "tm(IN := TRUE, PT := 3000000000);"} {
		if _, diags := writeP(t, "t : TIME; tm : TON;", body); !hasDiag(diags, "3000000000 milliseconds") {
			t.Errorf("%s: %v", body, diags)
		}
	}
	for _, c := range []struct {
		body string
		warn bool
	}{
		{"l := l1 * l2;", true}, {"l := LINT_TO_LTIME(li);", true}, {"l := REAL_TO_LTIME(r);", true},
		{"l := TO_LTIME(li - 1);", true}, {"l := TO_LTIME(-li);", true}, {"l := TO_LTIME(d - 1);", false},
		{"l := l1 + l2;", false}, {"l := TIME_TO_LTIME(t1);", false}, {"l := DINT_TO_LTIME(d);", false},
	} {
		out := writeOut(t, "l, l1, l2 : LTIME; li : LINT; r : REAL; t1 : TIME; d : DINT;", c.body)
		warned := slices.ContainsFunc(out.warnings, func(w Diag) bool {
			return w.Rule == TimeRangeRule && strings.Contains(w.Message, "an LTIME stored here")
		})
		if warned != c.warn {
			t.Errorf("%s: LTIME warned %v, want %v", c.body, warned, c.warn)
		}
	}
}

type written struct {
	scl      string
	warnings []Diag
}

// writeOut is writeP with the warnings.
func writeOut(t *testing.T, decl, body string) written {
	t.Helper()
	src := "PROGRAM P\nVAR " + decl + " END_VAR\n" + body + "\nEND_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: src}}, Tasks: []Task{{Name: "main", Program: "P", Interval: time.Second}}, BlockPrefix: "naut_"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%s: %v %v", body, err, diags)
	}
	return written{fileOf(t, out, "naut_P.scl"), out.Warnings}
}
