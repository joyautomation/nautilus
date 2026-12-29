package writer

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

var benchGlobals = []Global{
	{Name: "Heartbeat", Type: "UINT"},
	{Name: "Echo", Type: "UINT"},
	{Name: "Command", Type: "UINT"},
	{Name: "Start", Type: "BOOL"},
	{Name: "Running", Type: "BOOL"},
	{Name: "Fault", Type: "BOOL"},
	{Name: "Reset", Type: "BOOL"},
	{Name: "Done", Type: "BOOL"},
	{Name: "Level", Type: "REAL", Init: "12.5", Retain: true},
}

var coverageGlobals = []Global{
	{Name: "Start", Type: "BOOL"},
	{Name: "Reset", Type: "BOOL"},
	{Name: "Running", Type: "BOOL"},
}

// golden writes testdata/<fixture>/Main.st with globals and one 100 ms
// task, and compares every generated file with testdata/<fixture>/golden/.
func golden(t *testing.T, fixture string, globals []Global) Output {
	t.Helper()
	src, err := os.ReadFile("testdata/" + fixture + "/Main.st")
	if err != nil {
		t.Fatal(err)
	}
	return goldenInput(t, fixture, Input{
		Programs: []Program{{Path: "Main.st", Source: string(src)}},
		Globals:  globals,
		Tasks:    []Task{{Name: "main", Program: "Main", Interval: 100 * time.Millisecond}},
		// The default the CLI passes: the FB "Main" would otherwise
		// collide with TIA's own "Main" [OB1] (#789).
		BlockPrefix: "naut_",
	})
}

// goldenInput writes in and compares every generated file with
// testdata/<fixture>/golden/.
func goldenInput(t *testing.T, fixture string, in Input) Output {
	t.Helper()
	out, diags, err := Write(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		t.Fatalf("diagnostics: %v", diags)
	}
	dir := "testdata/" + fixture + "/golden"
	if *update {
		os.RemoveAll(dir)
		os.MkdirAll(dir, 0o755)
		for _, f := range out.Files {
			os.WriteFile(filepath.Join(dir, f.Path), f.Data, 0o644)
		}
	}
	got := map[string]string{}
	for _, f := range out.Files {
		got[f.Path] = string(f.Data)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("no goldens (run go test ./siemens/writer/ -update): %v", err)
	}
	if len(entries) != len(out.Files) {
		t.Errorf("golden files = %d, generated = %d", len(entries), len(out.Files))
	}
	for _, e := range entries {
		want, _ := os.ReadFile(filepath.Join(dir, e.Name()))
		if got[e.Name()] != string(want) {
			t.Errorf("%s differs from its golden (go test ./siemens/writer/ -update, then review the diff):\n%s", e.Name(), got[e.Name()])
		}
	}
	if !*update {
		pullSweep(t, fixture, in, out)
	}
	return out
}

// TestGolden writes the bench fixture and compares every generated file
// with testdata/bench/golden/, compiled 0/0 on TIA V21 (README).
func TestGolden(t *testing.T) {
	out := golden(t, "bench", benchGlobals)

	if len(out.OBs) != 1 || out.OBs[0].Number != 30 || out.OBs[0].Cycle != 100*time.Millisecond {
		t.Errorf("OBs: %+v", out.OBs)
	}
	for path, want := range map[string]string{
		"Level":         `"naut_Tags".Level`,
		"Main.count":    `"naut_Main_DB".count`,
		"main.dwell.Q":  `"naut_Main_DB".dwell.Q`,
		"main.dwell.IN": `"naut_Main_DB".dwell.IN`,
	} {
		if got, ok := out.Symbol(path); !ok || got != want {
			t.Errorf("Symbol(%q) = %q, want %q", path, got, want)
		}
	}
}

// TestInstancesGolden: every IEC function block the writer knows, called
// every way the writer writes it, as compiled 0/0 on TIA V21
// (testdata/instances/README.md, #1338). A type added to the writer's
// maps must join main.st, and the golden a new TIA compile.
func TestInstancesGolden(t *testing.T) {
	src, err := os.ReadFile("testdata/instances/main.st")
	if err != nil {
		t.Fatal(err)
	}
	goldenInput(t, "instances", Input{
		Programs:    []Program{{Path: "main.st", Source: string(src)}},
		Globals:     []Global{{Name: "Go", Type: "BOOL"}, {Name: "Out", Type: "BOOL"}, {Name: "N", Type: "DINT"}},
		Tasks:       []Task{{Name: "main", Program: "main", Interval: 100 * time.Millisecond}},
		BlockPrefix: "naut_",
	})
	for typ := range instMembers {
		if !regexp.MustCompile(`(?i):\s*` + typ + `\s*;`).MatchString(string(src)) {
			t.Errorf("testdata/instances/main.st declares no %s: add one, and compile the golden on TIA again", typ)
		}
	}
}

func TestTaskRules(t *testing.T) {
	prog := []Program{
		{Path: "p.st", Source: "PROGRAM P\nVAR x : REAL; END_VAR\nx := x + 1.0;\nEND_PROGRAM\n"},
		{Path: "q.st", Source: "PROGRAM Q\nVAR x : REAL; END_VAR\nx := x + 1.0;\nEND_PROGRAM\n"},
	}
	for _, c := range []struct {
		name  string
		tasks []Task
		want  string
	}{
		{"no interval", []Task{{Name: "main", Program: "P"}}, "no interval"},
		{"over 60 s", []Task{{Name: "main", Program: "P", Interval: 61 * time.Second}}, "60 s"},
		{"sub-millisecond", []Task{{Name: "main", Program: "P", Interval: 1500 * time.Microsecond}}, "whole number"},
		{"one program, two tasks", []Task{{Name: "main", Program: "P", Interval: time.Second}, {Name: "slow", Program: "P", Interval: 2 * time.Second}}, "task slow runs program P, which task main runs too"},
		// The rules hold for every task, not the first alone.
		{"second task over 60 s", []Task{{Name: "main", Program: "P", Interval: time.Second}, {Name: "slow", Program: "Q", Interval: 61 * time.Second}}, "task slow: interval 1m1s is over the 60 s"},
		{"second task sub-millisecond", []Task{{Name: "main", Program: "P", Interval: time.Second}, {Name: "fast", Program: "Q", Interval: 1500 * time.Microsecond}}, "task fast: interval 1.5ms is not a whole number"},
		{"second task no interval", []Task{{Name: "main", Program: "P", Interval: time.Second}, {Name: "fast", Program: "Q"}}, "task fast has no interval"},
		{"second task no program", []Task{{Name: "main", Program: "P", Interval: time.Second}, {Name: "fast", Program: "R", Interval: time.Second}}, "task fast runs program R, which the writer could not write"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags, err := Write(Input{Programs: prog, Tasks: c.tasks})
			if err != nil || len(diags) == 0 || !strings.Contains(fmt.Sprint(diags), c.want) {
				t.Fatalf("want %q, got %v %v", c.want, diags, err)
			}
		})
	}
}

func TestBlockNamesDoNotCollide(t *testing.T) {
	_, diags, err := Write(Input{
		Programs: []Program{{Path: "p.st", Source: "PROGRAM Tags\nVAR x : REAL; END_VAR\nx := 1.0;\nEND_PROGRAM\n"}},
		Globals:  []Global{{Name: "Level", Type: "REAL"}},
	})
	if err != nil || len(diags) != 1 || diags[0].Rule != "siemens/name" {
		t.Fatalf("%v %v", diags, err)
	}
}

// TestRefusals: what the writer does not translate is a diagnostic on
// the line that wrote it, and no files at all.
func TestRefusals(t *testing.T) {
	cases := []struct {
		name, decls, body, rule string
		line                    int
	}{
		{"string", "s : WSTRING;", "", "siemens/type", 2},
		{"mod of reals", "r, q : REAL;", "r := r MOD q;", "siemens/division", 3},
		{"an sr outside VAR", "", "", "siemens/var", 0},
		{"overloaded conversion of a literal", "r : REAL;", "r := TO_REAL(5);", "siemens/conversion", 3},
		{"min of 33", "a : INT;", "a := MIN(" + strings.Repeat("a, ", 32) + "a);", "siemens/call", 3},
		{"mixed named and positional", "a : INT;", "a := LIMIT(0, IN := a, MX := 9);", "siemens/nautilus", 3},
		{"shift of a literal", "w : WORD; n : INT;", "w := SHL(16#FF, n);", "siemens/function", 3},
		{"bitwise of int and lword", "a : INT; w : LWORD;", "w := w AND a;", "siemens/int-width", 3},
		{"writing .%L0 of a LINT", "l : LINT; v : LWORD;", "l.%L0 := v;", "siemens/partial", 3},
		{"bitwise in an FB input", "c : CTU; a, b : INT; q : BOOL;", "c(CU := q, PV := NOT a);", "siemens/int-width", 3},
		{"array of instances", "a : ARRAY[1..3] OF TON;", "", "siemens/type", 2},
		{"unknown function (nautilus refuses first)", "a : INT;", "a := FOO(a);", "siemens/nautilus", 3},
		{"unknown name (nautilus refuses first)", "a : INT;", "a := Nope;", "siemens/nautilus", 3},
		{"a TIME beyond the CPU's", "a : TIME;", "a := T#30d;", "siemens/time", 3},
		{"int arithmetic into an FB input", "c : CTU; n : INT; b : BOOL;", "c(CU := b, PV := n + 1);", "siemens/int-width", 3},
		{"int arithmetic as a CASE selector", "n : INT;", "CASE n + 1 OF 1: n := 0; END_CASE;", "siemens/int-width", 3},
		{"int arithmetic stored into a REAL", "n : INT; r : REAL;", "r := n + 1;", "siemens/int-width", 3},
		{"a counter's member written outside its call", "c : CTU; b : BOOL;", "c.PV := 5;", "siemens/member", 3},
		{"sqrt of an int", "n : INT; r : REAL;", "r := SQRT(n);", "siemens/function", 3},
		{"instance as an input", "", "", "siemens/var", 0},
		{"positional instance args (nautilus refuses first)", "t : TON; b : BOOL;", "t(b, T#1s);", "siemens/nautilus", 3},
		{"instance in temp", "", "", "siemens/nautilus", 0},
		{"enum literal (nautilus refuses first)", "a : INT;", "a := Mode#Run;", "siemens/nautilus", 3},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := "PROGRAM P\nVAR " + c.decls + " END_VAR\n" + c.body + "\nEND_PROGRAM\n"
			if c.name == "instance in temp" {
				src = "PROGRAM P\nVAR_TEMP t : TON; END_VAR\nEND_PROGRAM\n"
				c.line = 2
			}
			if c.name == "an sr outside VAR" {
				src = "PROGRAM P\nVAR_INPUT f : SR; END_VAR\nEND_PROGRAM\n"
				c.line = 2
			}
			if c.name == "instance as an input" {
				src = "PROGRAM P\nVAR_INPUT t : TON; END_VAR\nEND_PROGRAM\n"
				c.line = 2
			}
			out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: src}}})
			if err != nil {
				t.Fatal(err)
			}
			if len(out.Files) != 0 {
				t.Fatal("a refused program must write no files")
			}
			for _, d := range diags {
				if d.Rule == c.rule && d.Line == c.line {
					return
				}
			}
			t.Fatalf("want %s on line %d, got %v", c.rule, c.line, diags)
		})
	}
}

func TestDivisionByAConstantIsWritten(t *testing.T) {
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR a : INT; r : REAL; END_VAR\na := a / 2;\nr := r / 2.5;\na := a MOD 3;\nEND_PROGRAM\n"}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	fb := string(out.Files[0].Data)
	for _, want := range []string{"((INT_TO_LINT(#a) / 2) + LINT#32768)", "#r := #r / 2.5;", "((INT_TO_LINT(#a) MOD 3) + LINT#32768)"} {
		if !strings.Contains(fb, want) {
			t.Errorf("missing %q in\n%s", want, fb)
		}
	}
}

func TestPrecedenceKeepsMeaning(t *testing.T) {
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR a, b, c : REAL; x, y, z : BOOL; END_VAR\n" +
		"a := (a - b) - c;\na := a - (b - c);\na := (a + b) * c;\nx := (x OR y) AND z;\nx := NOT (x AND y);\na := EXPT(-a, 2.0);\nEND_PROGRAM\n"}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	fb := string(out.Files[0].Data)
	for _, want := range []string{
		"#a := #a - #b - #c;",
		"#a := #a - (#b - #c);",
		"#a := (#a + #b) * #c;",
		"#x := (#x OR #y) AND #z;",
		"#x := NOT (#x AND #y);",
		// SCL binds ** tighter than unary minus: (-a)², not -(a²).
		"#a := ((-#a) ** 2.0);",
	} {
		if !strings.Contains(fb, want) {
			t.Errorf("missing %q in\n%s", want, fb)
		}
	}
}

// TestIntegerArithmeticIsWidenedAndWrapped: nautilus computes integer
// arithmetic at 64 bits and wraps at the store; the SCL does the same.
func TestIntegerArithmeticIsWidenedAndWrapped(t *testing.T) {
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR a, b : INT; u : UINT; l : LINT; c : CTU; ok : BOOL; END_VAR\n" +
		"a := a + b;\nu := u - 1;\nl := l * 2;\nok := a + b > 30000;\na := c.CV;\na := 16#FF;\nEND_PROGRAM\n"}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	fb := string(out.Files[0].Data)
	for _, want := range []string{
		"#a := LINT_TO_INT((((INT_TO_LINT(#a) + INT_TO_LINT(#b)) + LINT#32768) MOD LINT#65536 + LINT#65536) MOD LINT#65536 - LINT#32768);",
		"#u := LINT_TO_UINT(((UINT_TO_LINT(#u) - 1) MOD LINT#65536 + LINT#65536) MOD LINT#65536);",
		"#l := #l * 2;",
		"#ok := INT_TO_LINT(#a) + INT_TO_LINT(#b) > 30000;",
		"#a := LINT_TO_INT((((#c.CV) + LINT#32768) MOD LINT#65536 + LINT#65536) MOD LINT#65536 - LINT#32768);",
		"#a := 16#FF;",
		"c : IEC_LCOUNTER;",
	} {
		if !strings.Contains(fb, want) {
			t.Errorf("missing %q in\n%s", want, fb)
		}
	}
}

func TestTempsAreSetEveryScan(t *testing.T) {
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR x : INT; END_VAR\nVAR_TEMP k : INT := 5; f : BOOL; END_VAR\nx := k;\nEND_PROGRAM\n"}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	fb := string(out.Files[0].Data)
	for _, want := range []string{"      k : INT;\n", "\t#k := 5;\n\t#f := FALSE;\n\t#x := #k;"} {
		if !strings.Contains(fb, want) {
			t.Errorf("missing %q in\n%s", want, fb)
		}
	}
	if strings.Contains(fb, "k : INT := 5") {
		t.Error("a temp has no start value in TIA")
	}
	if _, ok := out.Symbol("P.k"); ok {
		t.Error("a temp is not readable over the Web API")
	}
	if _, ok := out.Symbol("P.x"); !ok {
		t.Error("a static is")
	}
}

func TestStringLiteralsAreEscaped(t *testing.T) {
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR c : CHAR; END_VAR\nc := '$'';\nEND_PROGRAM\n"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		t.Skipf("CHAR is not runnable by nautilus here: %v", diags)
	}
	if fb := string(out.Files[0].Data); !strings.Contains(fb, "'$''") {
		t.Errorf("quote not escaped:\n%s", fb)
	}
}

func TestSymbolAnswersOnlyForWhatExists(t *testing.T) {
	out, diags, err := Write(Input{
		Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR x : REAL; t : TON; END_VAR\nx := Level;\nEND_PROGRAM\n"}},
		Globals:  []Global{{Name: "Level", Type: "REAL"}},
		Tasks:    []Task{{Name: "main", Program: "P", Interval: time.Second}},
	})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	for _, p := range []string{"Level", "P.x", "p.t.Q"} {
		if _, ok := out.Symbol(p); !ok {
			t.Errorf("Symbol(%q) should resolve", p)
		}
	}
	for _, p := range []string{"Nope", "P.nope", "Q.x"} {
		if s, ok := out.Symbol(p); ok {
			t.Errorf("Symbol(%q) = %q, want no answer", p, s)
		}
	}
}

// TestLadderDiagnosticPointsAtTheLadderLine: a refusal inside a rung
// names the ladder's own line, which differs from the line of the ST it
// was lowered to.
func TestLadderDiagnosticPointsAtTheLadderLine(t *testing.T) {
	src := "PROGRAM L\nVAR\n    a : REAL;\n    b : REAL;\n    Run : BOOL;\n    Out : BOOL;\nEND_VAR\nLD\n  RUNG first\n    Run ( Out )\n\n  // a note above the rung\n  RUNG ratio\n    GT(MOD(a, b), 1.0) ( Run )\nEND_LD\nEND_PROGRAM\n"
	_, diags, err := Write(Input{Programs: []Program{{Path: "l.ld", Source: src}}})
	if err != nil {
		t.Fatal(err)
	}
	stSrc, _, err := toST(Program{Path: "l.ld", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	stLine := 0
	for i, l := range strings.Split(stSrc, "\n") {
		if strings.Contains(l, "MOD b") || strings.Contains(l, "MOD(") {
			stLine = i + 1
		}
	}
	for _, d := range diags {
		if d.Rule != "siemens/division" {
			continue
		}
		if d.Path != "l.ld" || (d.Line != 13 && d.Line != 14) {
			t.Fatalf("want the refusal on rung ratio (l.ld:13-14), got %v", d)
		}
		if stLine == d.Line {
			t.Fatalf("the ST division is also on line %d, so this test cannot tell a mapped line from an unmapped one", stLine)
		}
		return
	}
	t.Fatalf("want siemens/division, got %v", diags)
}

func TestGlobalTypeRefusedInTheTagsDB(t *testing.T) {
	_, diags, err := Write(Input{Globals: []Global{{Name: "Name", Type: "WSTRING"}}})
	if err != nil || len(diags) != 1 || diags[0].Rule != "siemens/type" {
		t.Fatalf("%v %v", err, diags)
	}
}

// TestLadderIsWrittenThroughST: a ladder file goes through nautilus's own
// LD → FBD → ST lowering, and a refusal points at the ladder's line.
func TestLadderIsWrittenThroughST(t *testing.T) {
	src, err := os.ReadFile("../../logix/writer/testdata/demoline.ld")
	if err != nil {
		t.Fatal(err)
	}
	out, diags, err := Write(Input{Programs: []Program{{Path: "demoline.ld", Source: string(src)}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	fb := string(out.Files[0].Data)
	for _, want := range []string{
		`FUNCTION_BLOCK "MainProgram"`,
		"#RunCmd := (#StartPB OR #RunCmd) AND NOT #StopPB;",
		"#HiLevelAlm := #LevelPct >= #HiLevelSP;",
		"HiLevelSP : REAL := 85.0;",
	} {
		if !strings.Contains(fb, want) {
			t.Errorf("missing %q in\n%s", want, fb)
		}
	}
}

// TestStoresThatChangeWidthOrSignednessWrap: nautilus wraps an integer
// store into a type that cannot hold it (#800: -1 into a UINT is 65535);
// an exact widening is written plain.
func TestStoresThatChangeWidthOrSignednessWrap(t *testing.T) {
	src := "PROGRAM P\nVAR a : INT; u : UINT; d : DINT; s : SINT; END_VAR\n" +
		"u := INT_TO_UINT(a);\nd := INT_TO_DINT(a);\ns := DINT_TO_SINT(d);\nd := a;\nEND_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: src}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	fb := string(out.Files[0].Data)
	for _, want := range []string{
		"#u := LINT_TO_UINT(((INT_TO_LINT(#a)) MOD LINT#65536 + LINT#65536) MOD LINT#65536);",
		"#d := INT_TO_DINT(#a);",
		"#s := LINT_TO_SINT((((DINT_TO_LINT(#d)) + LINT#128) MOD LINT#256 + LINT#256) MOD LINT#256 - LINT#128);",
		"#d := #a;",
	} {
		if !strings.Contains(fb, want) {
			t.Errorf("missing %q in\n%s", want, fb)
		}
	}
	if strings.Contains(fb, "INT_TO_UINT(#a)") {
		t.Error("an out-of-range INT_TO_UINT is the CPU's guess; the writer must wrap")
	}
}

// TestImplicitNarrowingIsRefusedByNautilus pins #800 as the writer meets
// it: nautilus's own lowering refuses an implicit store that changes width
// or signedness, and an out-of-range literal, before the writer writes
// anything. (A value nautilus types as its 64-bit int, a counter's CV, is
// accepted and wrapped by the writer: TestIntegerArithmeticIsWidenedAndWrapped.)
func TestImplicitNarrowingIsRefusedByNautilus(t *testing.T) {
	for _, body := range []string{"u := a;", "s := d;", "u := 70000;"} {
		src := "PROGRAM P\nVAR a : INT; u : UINT; d : DINT; s : SINT; END_VAR\n" + body + "\nEND_PROGRAM\n"
		out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: src}}})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Files) != 0 || len(diags) != 1 || diags[0].Rule != "siemens/nautilus" || diags[0].Line != 3 {
			t.Errorf("%s: want one siemens/nautilus refusal on line 3, got %v", body, diags)
		}
	}
}

func TestTimeLiterals(t *testing.T) {
	for raw, want := range map[string]string{"5s": "T#5s", "1h30m": "T#1h30m", "250ms": "T#250ms", "-2s": "T#-2s", "24d": "T#24d",
		// #1304: written in whole units, each below the next (#1815 N4:
		// T#1h90m, which TIA might not read, is T#2h30m).
		"2000ms": "T#2s", "1h90m": "T#2h30m", "90s": "T#1m30s",
		// N3: the sign before the range: a DINT's least value fits.
		"-24d20h31m23s648ms": "T#-24d20h31m23s648ms",
		"1.5s":               "T#1s500ms", "-1.5s": "T#-1s500ms", "1_000ms": "T#1s", "2000us": "T#2ms", "1d_2h": "T#1d2h", "0.5m": "T#30s",
		"24d20h31m23s647ms": "T#24d20h31m23s647ms"} {
		if got, why := timeLit(raw); why != "" || got != want {
			t.Errorf("timeLit(%q) = %q %q, want %q", raw, got, why, want)
		}
	}
	for raw, want := range map[string]string{
		"1500us":             "finer than the millisecond",
		"3ns":                "finer than the millisecond",
		"25d":                "beyond the CPU's TIME",
		"24d20h31m23s648ms":  "beyond the CPU's TIME",
		"-24d20h31m23s649ms": "beyond the CPU's TIME",
		"500":                "write T#500ms",
		"x":                  "the time literal x",
	} {
		if _, why := timeLit(raw); !strings.Contains(why, want) || strings.Contains(why, "#1304") {
			t.Errorf("timeLit(%q) = %q, want %q (a CPU limit or a nautilus refusal, not a gap)", raw, why, want)
		}
	}
	// TIME#5s is a typed literal around a time literal: written once.
	out, diags, err := Write(Input{Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR d : TIME; END_VAR\nd := TIME#5s;\nd := T#30d;\nEND_PROGRAM\n"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || diags[0].Rule != "siemens/time" || diags[0].Line != 4 {
		t.Fatalf("want one siemens/time on line 4 (T#30d), got %v %v", diags, out.Files)
	}
	ok, _, err := Write(Input{Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR d : TIME; END_VAR\nd := TIME#5s;\nEND_PROGRAM\n"}}})
	if err != nil {
		t.Fatal(err)
	}
	if fb := string(ok.Files[0].Data); !strings.Contains(fb, "#d := T#5s;") || strings.Contains(fb, "TIME#T#") {
		t.Errorf("TIME#5s:\n%s", fb)
	}
}

func TestHoldsMatchesGoConversions(t *testing.T) {
	samples := []int64{-1 << 40, -2147483649, -2147483648, -32769, -32768, -129, -128, -1, 0, 1, 127, 128, 255, 256,
		32767, 32768, 65535, 65536, 2147483647, 2147483648, 4294967295, 4294967296, 1 << 40}
	for from := range intWidth {
		for to := range intWidth {
			if from == "ULINT" || to == "ULINT" {
				continue
			}
			lossless := true
			for _, v := range samples {
				if inRange(v, from) && !inRange(v, to) {
					lossless = false
				}
			}
			if holds(to, from) != lossless {
				t.Errorf("holds(%s, %s) = %v, samples say %v", to, from, holds(to, from), lossless)
			}
		}
	}
}

func TestSymbolRefusesMembersOfScalars(t *testing.T) {
	out, diags, err := Write(Input{
		Programs: []Program{{Path: "p.st", Source: "PROGRAM P\nVAR x : REAL; t : TON; END_VAR\nx := Level;\nEND_PROGRAM\n"}},
		Globals:  []Global{{Name: "Level", Type: "REAL"}},
		Tasks:    []Task{{Name: "main", Program: "P", Interval: time.Second}},
	})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	for _, p := range []string{"P.x.y", "Level.x", "P.t.Q.z"} {
		if s, ok := out.Symbol(p); ok {
			t.Errorf("Symbol(%q) = %q, want no answer", p, s)
		}
	}
	if s, ok := out.Symbol("P.t.ET"); !ok || s != `"P_DB".t.ET` {
		t.Errorf("Symbol(P.t.ET) = %q %v", s, ok)
	}
}

// TestBlockPrefixIsEverywhere: the prefix is on every generated block, DB
// and tag table name, in file names, in every reference inside the SCL,
// and in the roots Symbol answers from (#789). No block keeps the bare
// program name, which would collide with TIA's "Main" [OB1].
func TestBlockPrefixIsEverywhere(t *testing.T) {
	src := "PROGRAM Main\nVAR count : INT; END_VAR\ncount := count + 1;\nlevel := 1.0;\nEND_PROGRAM\n"
	out, diags, err := Write(Input{
		Programs:    []Program{{Path: "Main.st", Source: src}},
		Globals:     []Global{{Name: "level", Type: "REAL"}},
		Tasks:       []Task{{Name: "main", Program: "Main", Interval: time.Second}},
		BlockPrefix: "plant_",
	})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	files := map[string]string{}
	for _, f := range out.Files {
		files[f.Path] = string(f.Data)
	}
	for path, want := range map[string]string{
		"plant_Main.scl":    `FUNCTION_BLOCK "plant_Main"`,
		"plant_Main_DB.db":  `DATA_BLOCK "plant_Main_DB"`,
		"plant_Tags.db":     `DATA_BLOCK "plant_Tags"`,
		"plant_OB_main.scl": `ORGANIZATION_BLOCK "plant_OB_main"`,
	} {
		if !strings.Contains(files[path], want) {
			t.Errorf("%s lacks %s:\n%s", path, want, files[path])
		}
	}
	for path, want := range map[string]string{
		"plant_Main.scl":    `"plant_Tags".level`,
		"plant_Main_DB.db":  "\"plant_Main\"\n",
		"plant_OB_main.scl": `"plant_Main_DB"();`,
	} {
		if !strings.Contains(files[path], want) {
			t.Errorf("%s: reference %q missing:\n%s", path, want, files[path])
		}
	}
	if len(files) != 4 {
		t.Errorf("files: %v", files)
	}
	if out.OBs[0].Name != "plant_OB_main" {
		t.Errorf("OB name %q", out.OBs[0].Name)
	}
	for path, want := range map[string]string{"level": `"plant_Tags".level`, "Main.count": `"plant_Main_DB".count`} {
		if got, ok := out.Symbol(path); !ok || got != want {
			t.Errorf("Symbol(%q) = %q, want %q", path, got, want)
		}
	}
	if out.Roots[""] != `"plant_Tags"` || out.Roots["Main"] != `"plant_Main_DB"` {
		t.Errorf("roots %v", out.Roots)
	}
}

// TestPrefixedNamesStillCollide: the collision check works on the
// prefixed names, so two programs differing only by a prefix-visible
// clash (a program named Tags next to the tags DB) still refuse.
func TestPrefixedNamesStillCollide(t *testing.T) {
	_, diags, err := Write(Input{
		Programs:    []Program{{Path: "p.st", Source: "PROGRAM Tags\nVAR x : REAL; END_VAR\nx := 1.0;\nEND_PROGRAM\n"}},
		Globals:     []Global{{Name: "Level", Type: "REAL"}},
		BlockPrefix: "naut_",
	})
	if err != nil || len(diags) != 1 || diags[0].Rule != "siemens/name" {
		t.Fatalf("%v %v", diags, err)
	}
}

// tiaLine is the line TIA's compiler names for the generated line holding
// want in file: 1 is the BEGIN line (measured on TIA V21, #789).
func tiaLine(t *testing.T, out Output, file, want string) int {
	t.Helper()
	for _, f := range out.Files {
		if f.Path != file {
			continue
		}
		begin := 0
		for i, l := range strings.Split(string(f.Data), "\n") {
			if l == "BEGIN" {
				begin = i + 1
			}
			if begin > 0 && strings.Contains(l, want) {
				return i + 1 - begin + 1
			}
		}
	}
	t.Fatalf("%q not after BEGIN in %s", want, file)
	return 0
}

// TestLocateMapsACompileMessageToTheSourceLine: a TIA compile message
// names a block and a line in its body; Locate answers the nautilus file
// and line it came from, through nested statements and temps.
func TestLocateMapsACompileMessageToTheSourceLine(t *testing.T) {
	src := "PROGRAM Main\nVAR\n  n : DINT;\n  on : BOOL;\nEND_VAR\nVAR_TEMP\n  k : DINT := 3;\nEND_VAR\nn := n + 1;\n\nIF on THEN\n  n := 0;\nELSIF n > 10 THEN\n  on := TRUE;\nEND_IF;\nCASE n OF\n  1: on := FALSE;\nEND_CASE;\n"
	src += "END_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "/p/main.st", Source: src}}, BlockPrefix: "naut_"})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	for _, c := range []struct {
		scl  string
		line int
	}{
		{"#k := 3;", 7},
		{"#n := 0;", 12},
		{"ELSIF", 13},
		{"#on := TRUE;", 14},
		{"END_IF;", 11},
		{"#on := FALSE;", 17},
	} {
		l := tiaLine(t, out, "naut_Main.scl", c.scl)
		file, got, ok := out.Locate("naut_Main", l)
		if !ok || file != "/p/main.st" || got != c.line {
			t.Errorf("%s (TIA line %d): got %s:%d ok=%v, want /p/main.st:%d", c.scl, l, file, got, ok, c.line)
		}
	}
	// TIA's names are case-insensitive; the BEGIN line and a line past
	// the body have no source line; other blocks map to their file.
	if f, l, ok := out.Locate("NAUT_MAIN", 1); !ok || f != "/p/main.st" || l != 0 {
		t.Errorf("BEGIN line: %s:%d %v", f, l, ok)
	}
	if _, l, ok := out.Locate("naut_Main", 999); !ok || l != 0 {
		t.Errorf("past the body: %d %v", l, ok)
	}
	if f, _, ok := out.Locate("naut_Main_DB", 2); !ok || f != "/p/main.st" {
		t.Errorf("instance DB: %s %v", f, ok)
	}
	if f, _, ok := out.Locate("naut_OB_main", 2); ok || f != "" {
		t.Errorf("no task: %s %v", f, ok)
	}
	if _, _, ok := out.Locate("Main", 2); ok {
		t.Error("TIA's own Main [OB1] is not a generated block")
	}
}

// TestLocateGoesBackToTheLadderLine: for a ladder program the line is the
// ladder's, through the LD → FBD → ST lowering.
func TestLocateGoesBackToTheLadderLine(t *testing.T) {
	src := "PROGRAM L\nVAR\n    a : REAL;\n    Run : BOOL;\n    Out : BOOL;\nEND_VAR\nLD\n  RUNG first\n    Run ( Out )\n\n  // a note above the rung\n  RUNG second\n    GT(a, 1.0) ( Run )\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "l.ld", Source: src}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	l := tiaLine(t, out, "L.scl", "#Run := #a > 1.0;")
	file, got, ok := out.Locate("L", l)
	if !ok || file != "l.ld" || (got != 12 && got != 13) {
		t.Fatalf("got %s:%d %v, want l.ld:12-13 (rung second)", file, got, ok)
	}
	stSrc, _, _ := toST(Program{Path: "l.ld", Source: src})
	for i, s := range strings.Split(stSrc, "\n") {
		if strings.Contains(s, "> 1.0") && i+1 == got {
			t.Fatalf("the ST line is also %d, so this test cannot tell a mapped line from an unmapped one", got)
		}
	}
}

// TestLineMapCoversTheWholeBody: every line between BEGIN and
// END_FUNCTION_BLOCK has its entry, so no body write slips past the map
// and shifts the lines after it.
func TestLineMapCoversTheWholeBody(t *testing.T) {
	src, err := os.ReadFile("../../logix/writer/testdata/demoline.ld")
	if err != nil {
		t.Fatal(err)
	}
	stSrc := "PROGRAM Main\nVAR\n  n : DINT;\n  on : BOOL;\n  t : TON;\nEND_VAR\nVAR_TEMP\n  k : DINT := 3;\nEND_VAR\nt(IN := on, PT := T#1s);\nFOR n := 1 TO 3 DO\n  k := k + n;\nEND_FOR;\nWHILE n > 0 DO\n  n := n - 1;\nEND_WHILE;\nREPEAT\n  n := n + 1;\nUNTIL n > 2\nEND_REPEAT;\nCASE n OF\n  1: on := TRUE;\n  2, 3: on := FALSE;\nELSE\n  on := t.Q;\nEND_CASE;\nEND_PROGRAM\n"
	for _, p := range []Program{{Path: "demoline.ld", Source: string(src)}, {Path: "main.st", Source: stSrc}} {
		out, diags, err := Write(Input{Programs: []Program{p}})
		if err != nil || len(diags) > 0 {
			t.Fatal(p.Path, err, diags)
		}
		for _, f := range out.Files {
			if !strings.HasSuffix(f.Path, ".scl") || strings.Contains(string(f.Data), "ORGANIZATION_BLOCK") {
				continue
			}
			text := string(f.Data)
			body := text[strings.Index(text, "\nBEGIN\n")+len("\nBEGIN\n") : strings.Index(text, "END_FUNCTION_BLOCK")]
			src := out.Sources[f.Path]
			if n := strings.Count(body, "\n"); n != len(src.Body) {
				t.Fatalf("%s: %d body lines, %d in the map", f.Path, n, len(src.Body))
			}
			for i, l := range src.Body {
				if l <= 0 {
					t.Errorf("%s: body line %d has no source line", f.Path, i+2)
				}
			}
		}
	}
}

// TestMapLineNeverGuesses: a lowered line outside the map has no
// original line (0), never itself, which would name a wrong ladder line.
func TestMapLineNeverGuesses(t *testing.T) {
	m := []int{3, 3, 7}
	for _, c := range [][2]int{{1, 3}, {3, 7}, {0, 0}, {4, 0}, {-1, 0}} {
		if got := mapLine(m, c[0]); got != c[1] {
			t.Errorf("mapLine(%d) = %d, want %d", c[0], got, c[1])
		}
	}
	if mapLine(nil, 5) != 5 {
		t.Error("ST has no map: its line is its own")
	}
}

// A ladder's ( RETURN ) coil reaches TIA as SCL's RETURN, guarded by the
// rung's condition: SCL has the same early exit, so there is no refusal and
// no RET box to write (#1844).
func TestLadderReturnWritesScl(t *testing.T) {
	src := "PROGRAM L\nVAR\n    Stop : BOOL;\n    Out : BOOL;\n    Late : BOOL;\nEND_VAR\nLD\n  RUNG first\n    TRUE ( Out )\n\n  RUNG halt\n    Stop ( RETURN )\n\n  RUNG last\n    TRUE ( Late )\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(Input{Programs: []Program{{Path: "l.ld", Source: src}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	var all strings.Builder
	for _, f := range out.Files {
		all.Write(f.Data)
	}
	got := all.String()
	i, j, k := strings.Index(got, "Out :="), strings.Index(got, "RETURN;"), strings.Index(got, "Late :=")
	if !(i >= 0 && i < j && j < k) {
		t.Errorf("want Out, RETURN, Late in order (%d %d %d):\n%s", i, j, k, got)
	}
}
