package writer

import (
	"github.com/joyautomation/nautilus/internal/dialect"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func demoOpts() Options {
	return Options{Controller: "DemoLine"}
}

func mustWrite(t *testing.T, src string, opts Options) *l5x.File {
	t.Helper()
	doc, diags, err := Write(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range diags {
		t.Error(d)
	}
	if t.Failed() {
		t.FailNow()
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatalf("emitted L5X does not parse: %v\n%s", err, doc)
	}
	return f
}

// Phase A's definition of done: DemoLine's two rungs, written as nautilus
// ladder, come out as the SAME neutral text Studio 5000 exported for the
// same logic — byte for byte, spacing included — with the same tags.
func TestDemoLineMatchesTheRealExport(t *testing.T) {
	got := mustWrite(t, fixture(t, "demoline.ld"), demoOpts())
	want, err := l5x.ParseFile(filepath.Join("..", "..", "lang", "l5x", "testdata", "demoline.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	gp, wp := got.Controller.Programs[0], want.Controller.Programs[0]
	if gp.Name != wp.Name || gp.MainRoutineName != wp.MainRoutineName {
		t.Errorf("program %s/%s, want %s/%s", gp.Name, gp.MainRoutineName, wp.Name, wp.MainRoutineName)
	}
	gr, wr := gp.Routines[0], wp.Routines[0]
	if len(gr.Rungs) != len(wr.Rungs) {
		t.Fatalf("%d rungs, want %d", len(gr.Rungs), len(wr.Rungs))
	}
	for i := range wr.Rungs {
		if gr.Rungs[i].Text != wr.Rungs[i].Text {
			t.Errorf("rung %d text\n got %s\nwant %s", i, gr.Rungs[i].Text, wr.Rungs[i].Text)
		}
		if gr.Rungs[i].Comment != wr.Rungs[i].Comment {
			t.Errorf("rung %d comment\n got %q\nwant %q", i, gr.Rungs[i].Comment, wr.Rungs[i].Comment)
		}
	}
	wantTags := map[string]*l5x.Tag{}
	for _, tg := range wp.Tags {
		wantTags[tg.Name] = tg
	}
	for _, tg := range gp.Tags {
		w := wantTags[tg.Name]
		if w == nil {
			t.Errorf("unexpected program tag %s", tg.Name)
			continue
		}
		if tg.DataType != w.DataType || tg.Radix != w.Radix || tg.Value != w.Value {
			t.Errorf("tag %s = %s/%s/%v, want %s/%s/%v", tg.Name, tg.DataType, tg.Radix, tg.Value, w.DataType, w.Radix, w.Value)
		}
		delete(wantTags, tg.Name)
	}
	for name := range wantTags {
		t.Errorf("missing program tag %s", name)
	}
	if len(got.Controller.Tags) != 0 {
		t.Errorf("controller tags = %d, want none (DemoLine's tags are program-scoped)", len(got.Controller.Tags))
	}
	if got.Controller.Name != "DemoLine" || got.Controller.ProcessorType != want.Controller.ProcessorType || got.Controller.MajorRev != want.Controller.MajorRev {
		t.Errorf("controller %s %s v%s, want %s %s v%s", got.Controller.Name, got.Controller.ProcessorType, got.Controller.MajorRev,
			want.Controller.Name, want.Controller.ProcessorType, want.Controller.MajorRev)
	}
}

// The task and scheduling must be present: an unscheduled program was a
// real defect on DemoLine once (logix-target.md §21).
func TestTaskSchedulesTheProgram(t *testing.T) {
	doc, _, err := Write(fixture(t, "demoline.ld"), Options{PeriodMs: 100})
	if err != nil {
		t.Fatal(err)
	}
	s := string(doc)
	for _, want := range []string{
		`<Task Name="MainTask" Type="PERIODIC" Rate="100"`,
		`<ScheduledProgram Name="MainProgram"/>`,
		`MainRoutineName="MainRoutine"`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s", want)
		}
	}
}

// Every rewrite, read back by the reader and compared with the source.
func TestSubsetRoundTrips(t *testing.T) {
	_, problems, err := RoundTrip(fixture(t, "subset.ld"), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

func TestDemoLineRoundTrips(t *testing.T) {
	_, problems, err := RoundTrip(fixture(t, "demoline.ld"), demoOpts())
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// The comparator has to be able to fail, or the round trip proves nothing:
// a hand-broken export must be caught.
func TestRoundTripCatchesABrokenRung(t *testing.T) {
	src := fixture(t, "demoline.ld")
	doc, _, err := Write(src, demoOpts())
	if err != nil {
		t.Fatal(err)
	}
	broken := strings.Replace(string(doc), "XIO(StopPB)", "XIC(StopPB)", 1)
	f, err := l5x.Parse([]byte(broken))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := l5x.Ladder(f, l5x.LadderOptions{})
	if m.Rungs[0].Elements[1].Neg {
		t.Fatal("the break did not take")
	}
	// Drive the comparator directly over the broken document.
	_, problems, err := roundTripAgainst(src, demoOpts(), []byte(broken))
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) == 0 {
		t.Fatal("comparator accepted a rung with the wrong contact")
	}
}

// Rung text is exactly what the exporter writes for the same shapes
// (variety.L5X and the DemoLine export): the one place the writer's
// spelling is pinned independently of the reader.
func TestNeutralTextSpelling(t *testing.T) {
	src := `PROGRAM P
VAR
  Remote : BOOL; Auto : BOOL; Interlock : BOOL; Local : BOOL;
  Dwelling : BOOL; Ready : BOOL; Maint : BOOL; Fault : BOOL; t : TON;
END_VAR
LD
  RUNG a  [ Remote [ /Auto | Interlock ] | Local ] t:TON(PT := T#30S) ( Dwelling )
  RUNG b  t.Q ( Ready ) ( S Maint ) ( R Fault )
END_LD
END_PROGRAM`
	f := mustWrite(t, src, Options{})
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	want := []string{
		"[XIC(Remote) [XIO(Auto) ,XIC(Interlock) ] ,XIC(Local) ]TON(t,?,?)XIC(t.DN)OTE(Dwelling);",
		"XIC(t.DN)[OTE(Ready) ,OTL(Maint) ,OTU(Fault) ];",
	}
	for i, w := range want {
		if rungs[i].Text != w {
			t.Errorf("rung %d\n got %s\nwant %s", i, rungs[i].Text, w)
		}
	}
}

func TestTimerPresetLandsInTheTag(t *testing.T) {
	f := mustWrite(t, fixture(t, "subset.ld"), Options{})
	var tags []*l5x.Tag
	for _, p := range f.Controller.Programs {
		tags = append(tags, p.Tags...)
	}
	pre := func(name string) int64 {
		for _, tg := range tags {
			if tg.Name == name {
				s, _ := tg.Value.(map[string]any)
				v, _ := s["PRE"].(int64)
				return v
			}
		}
		t.Fatalf("no tag %s", name)
		return 0
	}
	if pre("t1") != 10000 || pre("t3") != 500 || pre("c2") != 3 {
		t.Errorf("presets t1=%d t3=%d c2=%d", pre("t1"), pre("t3"), pre("c2"))
	}
	for _, tg := range tags {
		if tg.Name == "Dwell" {
			if tg.DataType != "DINT" || tg.Value != int64(2000) {
				t.Errorf("Dwell = %s %v, want DINT 2000", tg.DataType, tg.Value)
			}
		}
	}
}

func TestParseTime(t *testing.T) {
	cases := map[string]int64{
		"T#10S": 10000, "t#500ms": 500, "T#1h30m": 5400000, "TIME#1.5s": 1500, "T#2d": 172800000, "T#1_000ms": 1000,
		// #1811: exact, LT# and LTIME# alike, to a DINT's last millisecond.
		"LT#5s": 5000, "LTIME#1.5s": 1500, "T#2000us": 2, "T#1d_2h": 93600000,
		"T#24d20h31m23s647ms": 2147483647,
	}
	for in, want := range cases {
		got, ok := parseTime(in)
		if !ok || got != want {
			t.Errorf("parseTime(%q) = %d,%v want %d", in, got, ok, want)
		}
	}
	for _, bad := range []string{"10S", "T#", "T#10x", "T#1s2"} {
		if _, ok := parseTime(bad); ok {
			t.Errorf("parseTime(%q) accepted", bad)
		}
	}
	// #1811: the old reader wrote these as 2, 1001, 2592000000, MinInt64
	// and 500.
	for bad, why := range map[string]string{
		"T#1.5ms":             "the time literal T#1.5ms is finer than the millisecond a TIME holds",
		"T#1.0005s":           "is finer than the millisecond a TIME holds",
		"T#30d":               "the time literal T#30d is beyond the DINT of milliseconds Logix keeps a TIME in",
		"T#24d20h31m23s648ms": "beyond the DINT",
		"T#106751991168d":     "is longer than a TIME holds",
		"T#500":               "the time literal T#500 is without a unit: write T#500ms",
		"T#1500us":            "finer than the millisecond",
		"T#-5s":               "the time literal T#-5s is negative, which a Logix timer preset cannot be",
		"T#T#5s":              "the time literal T#T#5s is not a duration",
	} {
		if ms, ok := parseTime(bad); ok {
			t.Errorf("parseTime(%q) = %d, want it refused", bad, ms)
		}
		if got := timeWhy(bad); !strings.Contains(got, why) {
			t.Errorf("timeWhy(%q) = %q, want %q", bad, got, why)
		}
	}
}

// TestTimeLiteralsRefusedByLine (#1811): a time literal Logix cannot hold
// exactly is refused where it is written, with the reason, on every path:
// a TIME start value, a timer preset in a rung, an ST assignment and an
// FBD instance's PT. None is written as another value.
func TestTimeLiteralsRefusedByLine(t *testing.T) {
	ld := `PROGRAM P
VAR
  Go : BOOL; Done : BOOL; t : TON; u : TON; v : TON;
  d : TIME := T#1.5ms;
  e : TIME := T#30d;
END_VAR
LD
  RUNG a  Go t:TON(PT := T#30d) ( Done )
  RUNG b  Go u:TON(PT := d) v:TON(PT := e) ( Done )
END_LD
END_PROGRAM`
	_, diags, err := Write(ld, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"d: the time literal T#1.5ms is finer than the millisecond a TIME holds",
		"e: the time literal T#30d is beyond the DINT",
		"t:TON: preset: the time literal T#30d is beyond the DINT",
	}
	for _, w := range want {
		if !slices.ContainsFunc(diags, func(d Diag) bool { return strings.Contains(d.Message, w) }) {
			t.Errorf("no diagnostic %q in %v", w, diags)
		}
	}
	_, diags, _ = WriteProgram("p.st", "PROGRAM P\nVAR x : TIME; END_VAR\nx := T#30d;\nEND_PROGRAM\n", Options{Controller: "C"})
	if !slices.ContainsFunc(diags, func(d Diag) bool { return strings.Contains(d.Message, "T#30d is beyond the DINT") && d.Line == 3 }) {
		t.Errorf("ST x := T#30d: %v", diags)
	}
	_, diags, err = WriteRoutine("P.fbd", `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
VAR
    t : TON := (PT := T#30d);
END_VAR
FBD
  t(IN := Go)
  Done := t.Q
END_FBD
END_PROGRAM`, Options{Controller: "C", Program: "P", Routine: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(diags, func(d Diag) bool {
		return strings.Contains(d.Message, "t.PT: the time literal T#30d is beyond the DINT") && d.Line == 4
	}) {
		t.Errorf("FBD PT := T#30d: %v", diags)
	}
	_, diags, err = WriteRoutine("P.fbd", `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
VAR
    t : TON;
END_VAR
FBD
  t(IN := Go, PT := T#1.5ms)
  Done := t.Q
END_FBD
END_PROGRAM`, Options{Controller: "C", Program: "P", Routine: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(diags, func(d Diag) bool {
		return strings.Contains(d.Message, "the time literal T#1.5ms is finer than the millisecond") && d.Line == 7
	}) {
		t.Errorf("FBD call PT := T#1.5ms: %v", diags)
	}
	_, diags, err = WriteRoutine("P.fbd", `PROGRAM P
VAR_EXTERNAL Go : BOOL; Done : BOOL; END_VAR
VAR
    d : TIME := T#30d;
    t : TON;
END_VAR
FBD
  t(IN := Go, PT := d)
  Done := t.Q
END_FBD
END_PROGRAM`, Options{Controller: "C", Program: "P", Routine: "Main"})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(diags, func(d Diag) bool {
		return strings.Contains(d.Message, "d: the time literal T#30d is beyond the DINT") && d.Line == 4
	}) {
		t.Errorf("FBD d : TIME := T#30d: %v", diags)
	}
	_, diags, _ = Write("PROGRAM P\nVAR x : DINT; END_VAR\nLD\n  RUNG a { x := T#30d + x; }\nEND_LD\nEND_PROGRAM\n", Options{})
	if !slices.ContainsFunc(diags, func(d Diag) bool {
		return strings.Contains(d.Message, "the literal T#30d (beyond the DINT") && d.Line == 4
	}) {
		t.Errorf("LD x := T#30d + x: %v", diags)
	}
}

func TestL5KReal(t *testing.T) {
	if got := l5kReal(85); got != "8.50000000e+001" {
		t.Errorf("l5kReal(85) = %s", got)
	}
	if got := l5kReal(0); got != "0.00000000e+000" {
		t.Errorf("l5kReal(0) = %s", got)
	}
}

// Every rejection names its rule, and the rule it names is the one the
// table documents for the construct. One case per rule.
func TestRejections(t *testing.T) {
	wrap := func(vars, rungs string) string {
		return "PROGRAM P\nVAR\n" + vars + "\nEND_VAR\nLD\n" + rungs + "\nEND_LD\nEND_PROGRAM\n"
	}
	cases := []struct {
		name, src, rule, mention string
	}{
		{"block with an external", "FUNCTION_BLOCK Seq\nVAR_INPUT A : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nVAR_EXTERNAL G : BOOL; END_VAR\nLD\n RUNG r A G ( Q )\nEND_LD\nEND_FUNCTION_BLOCK\n" + wrap("X : BOOL; Y : BOOL; s : Seq;", "RUNG r s:Seq(A := X, Q => Y)"), ruleFunctionBlock, "VAR_EXTERNAL G"},
		{"var section", "PROGRAM P\nVAR_INPUT X : BOOL; END_VAR\nVAR Y : BOOL; END_VAR\nLD\n RUNG r X ( Y )\nEND_LD\nEND_PROGRAM", ruleVarSection, "VAR_INPUT X"},
		{"type", wrap("S : WSTRING; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleType, "WSTRING"},
		{"unsigned", wrap("U : UINT; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleType, "UINT"},
		{"time outside preset", wrap("T : TIME; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleTime, "T:"},
		{"time as operand", wrap("T : TIME; t1 : TON; X : BOOL; Y : BOOL;", "RUNG r GT(T, 5) t1:TON(PT := T) ( Y )"), ruleTime, "T:"},
		{"array lower bound", wrap("A : ARRAY [1..4] OF INT; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleArrayShape, "starts at 1"},
		{"array multi-dim", wrap("A : ARRAY [0..1, 0..1] OF INT; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleArrayShape, "multi-dimensional"},
		{"bool array x32", wrap("A : ARRAY [0..7] OF BOOL; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleArrayShape, "multiple of 32"},
		{"array init", wrap("A : ARRAY [0..1] OF INT := [1, 2]; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleArrayInit, "initializer"},
		{"init", wrap("N : INT := 'x'; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleInit, "'x'"},
		{"name length", wrap("A_very_long_tag_name_that_logix_will_not_take_at_all : BOOL; Y : BOOL;", "RUNG r A_very_long_tag_name_that_logix_will_not_take_at_all ( Y )"), ruleName, "40"},
		{"name underscores", wrap("Bad__Name : BOOL; Y : BOOL;", "RUNG r Bad__Name ( Y )"), ruleName, "consecutive"},
		{"TP block", wrap("tp : TP; X : BOOL; Y : BOOL;", "RUNG r X tp:TP(PT := T#1S) ( Y )"), ruleFB, "tp:TP"},
		{"CTUD block", wrap("c : CTUD; X : BOOL; Y : BOOL;", "RUNG r X c:CTUD(PV := 3) ( Y )"), ruleFB, "CTUD"},
		{"output capture of a member that is not there", wrap("t1 : TON; X : BOOL; Y : BOOL; E : DINT;", "RUNG r X t1:TON(PT := T#1S, TT => E) ( Y )"), ruleFBPin, "TT"},
		{"IN bound", wrap("t1 : TON; X : BOOL; Y : BOOL;", "RUNG r t1:TON(IN := X, PT := T#1S) ( Y )"), ruleFBPin, "IN"},
		{"missing preset", wrap("t1 : TON; X : BOOL; Y : BOOL;", "RUNG r X t1:TON() ( Y )"), rulePreset, "PT"},
		{"preset expression", wrap("t1 : TON; X : BOOL; Y : BOOL; N : INT;", "RUNG r X t1:TON(PT := T#1S + T#2S) ( Y )"), rulePreset, "T#1S + T#2S"},
		{"preset wrong type", wrap("c : CTU; X : BOOL; Y : BOOL; F : REAL;", "RUNG r X c:CTU(PV := F) ( Y )"), rulePreset, "F"},
		{"reset expression", wrap("c : CTU; X : BOOL; Y : BOOL; A : INT;", "RUNG r X c:CTU(PV := 3, R := GT(A, 1)) ( Y )"), ruleReset, "GT(A, 1)"},
		{"TOF in branch", wrap("t : TOF; X : BOOL; Y : BOOL; Z : BOOL;", "RUNG r [ X t:TOF(PT := T#1S) | Z ] ( Y )"), ruleTOFPosition, "t:TOF"},
		{"CTU in branch", wrap("c : CTU; X : BOOL; Y : BOOL; Z : BOOL;", "RUNG r [ X c:CTU(PV := 2) | Z ] ( Y )"), ruleTOFPosition, "c:CTU"},
		{"fn not compare", wrap("X : BOOL; Y : BOOL; N : INT;", "RUNG r X ODD(N) ( Y )"), ruleFn, "ODD"},
		{"operand Logix cannot spell", wrap("X : BOOL; Y : BOOL; N : INT;", "RUNG r GT(MIN(N, 1), 5) ( Y )"), ruleOperand, "MIN"},
		{"assignment of a comparison", wrap("X : BOOL; Y : BOOL; N : INT;", "RUNG r X { Y := N > 1 }"), ruleDataOp, "coil"},
		{"assignment Logix cannot spell", wrap("X : BOOL; N : INT; M : INT;", "RUNG r X { N := MAX(N, M) }"), ruleDataOp, "MAX"},
		{"edge coil beside its own tag", wrap("X : BOOL; Y : BOOL;", "RUNG r X ( P Y ) ( Y )"), ruleCoilEdge, "more than one coil"},
		{"edge coil beside RETURN", wrap("X : BOOL; Y : BOOL;", "RUNG r X ( P Y ) ( RETURN )"), ruleCoilEdge, "RETURN"},
		{"edge coil beside set on its tag", wrap("X : BOOL; Y : BOOL;", "RUNG r X ( N Y ) ( S Y )"), ruleCoilEdge, "more than one coil"},
		{"edge coil, same tag in another case", wrap("X : BOOL; Y : BOOL;", "RUNG r X ( P Y ) ( y )"), ruleCoilEdge, "more than one coil"},
		{"two edge coils, one tag in two cases", wrap("X : BOOL; Y : BOOL;", "RUNG r X ( P Y ) ( P y )"), ruleCoilEdge, "more than one coil"},
		{"edge coil, same element spaced", wrap("X : BOOL; A : ARRAY [0..3] OF BOOL;", "RUNG r X ( P A[ 1 ] ) ( A[1] )"), ruleCoilEdge, "more than one coil"},
		{"edge coil, same element zero-padded", wrap("X : BOOL; A : ARRAY [0..3] OF BOOL;", "RUNG r X ( P A[1] ) ( A[01] )"), ruleCoilEdge, "more than one coil"},
		{"edge coil, element under a variable index", wrap("X : BOOL; I : DINT; A : ARRAY [0..3] OF BOOL;", "RUNG r X ( P A[I] ) ( A[1] )"), ruleCoilEdge, "more than one coil"},
		{"edge coil, bit of the same word", wrap("X : BOOL; W : DINT;", "RUNG r X ( P W.3 ) ( w.03 )"), ruleCoilEdge, "more than one coil"},
		{"edge coil, whole tag and its bit", wrap("X : BOOL; W : DINT;", "RUNG r X ( P W.3 ) ( W )"), ruleCoilEdge, "more than one coil"},
		{"edge coil beside another with no condition", wrap("Y : BOOL; Z : BOOL;", "RUNG r ( P Y ) ( Z )"), ruleCoilEdge, "needs a condition"},
		{"two edge coils on one tag", wrap("X : BOOL; Y : BOOL;", "RUNG r X ( P Y ) ( N Y )"), ruleCoilEdge, "more than one coil"},
		{"member of scalar", wrap("X : BOOL; Y : BOOL; N : INT;", "RUNG r N.Hi ( Y )"), ruleMember, "N.Hi"},
		{"member of timer", wrap("t : TON; X : BOOL; Y : BOOL;", "RUNG r t.TT ( Y )"), ruleMember, "TT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			diags, err := Check(c.src)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if len(diags) == 0 {
				t.Fatalf("no diagnostic; want %s", c.rule)
			}
			found := false
			for _, d := range diags {
				if d.Rule == c.rule && strings.Contains(d.Message, c.mention) {
					found = true
					if d.Line == 0 {
						t.Errorf("%s has no line", d)
					}
				}
			}
			if !found {
				t.Errorf("want rule %s mentioning %q, got:\n%s", c.rule, c.mention, joinDiags(diags))
			}
			if doc, _, _ := Write(c.src, Options{}); doc != nil {
				t.Error("Write emitted a document despite the diagnostic")
			}
		})
	}
}

// Generated edge tags are a pure function of rung and reference, so
// writing the same source twice yields identical bytes — regenerating is
// never drift.
func TestWriteIsDeterministic(t *testing.T) {
	src := fixture(t, "subset.ld")
	a, _, _ := Write(src, Options{})
	b, _, _ := Write(src, Options{})
	if string(a) != string(b) {
		t.Fatal("two writes of the same source differ")
	}
	if !strings.Contains(string(a), `Name="rt_edges_Local"`) || !strings.Contains(string(a), `Name="ft_edges_Remote_Q"`) {
		t.Error("generated edge tags are not named after the rung and reference")
	}
}

func joinDiags(ds []Diag) string {
	var out []string
	for _, d := range ds {
		out = append(out, d.String())
	}
	return strings.Join(out, "\n")
}

// The rungs form is what an online edit sends: a Rung-target partial
// export the reader parses, with every rung a target and the tags as
// context only.
func TestWriteRungsIsAPartialExport(t *testing.T) {
	doc, diags, err := WriteRungs(fixture(t, "demoline.ld"), demoOpts())
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatalf("does not parse: %v\n%s", err, doc)
	}
	if f.TargetType != "Rung" || !f.Partial() || !f.ContainsContext {
		t.Errorf("envelope: TargetType=%q partial=%v context=%v", f.TargetType, f.Partial(), f.ContainsContext)
	}
	s := string(doc)
	for _, want := range []string{
		`TargetCount="2"`,
		`<Controller Use="Context" Name="DemoLine">`,
		`<Tags Use="Context">`,
		`<Rung Use="Target" Number="0" Type="N">`,
		`<Rung Use="Target" Number="1" Type="N">`,
		`<DataType Name="BOOL" Family="NoFamily" Class="ProductDefined"/>`,
		`<DataType Name="REAL" Family="NoFamily" Class="ProductDefined"/>`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Contains(s, "<Tasks>") || strings.Contains(s, "<Modules>") {
		t.Error("a rung export must not carry tasks or modules")
	}
	// The exporter's rung partial carries the routine as context without
	// a Type, so the reader keeps the rungs but does not render them.
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if len(rungs) != 2 || rungs[0].Text != "[XIC(StartPB) ,XIC(RunCmd) ]XIO(StopPB)OTE(RunCmd);" {
		t.Errorf("rungs = %+v", rungs)
	}
}

// A VAR_EXTERNAL tag's seed and description live in nautilus.yaml; the
// Logix controller tag carries both.
func TestManifestInitsAndDescriptionsLandOnControllerTags(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL\n  SP : REAL;\n  Run : BOOL;\n  N : INT;\nEND_VAR\nLD\n  RUNG r GT(SP, 1.0) ( Run )\nEND_LD\nEND_PROGRAM\n"
	f := mustWrite(t, src, Options{
		Inits: map[string]any{"SP": 85, "N": int64(7), "Run": true},
		Descs: map[string]string{"SP": "LAH-101 setpoint", "Run": "P-101 run <cmd>"},
	})
	byName := map[string]*l5x.Tag{}
	for _, tg := range f.Controller.Tags {
		byName[tg.Name] = tg
	}
	if byName["SP"].Value != 85.0 || byName["SP"].Description != "LAH-101 setpoint" {
		t.Errorf("SP = %v %q", byName["SP"].Value, byName["SP"].Description)
	}
	if byName["N"].Value != int64(7) || byName["Run"].Value != true || byName["Run"].Description != "P-101 run <cmd>" {
		t.Errorf("N=%v Run=%v %q", byName["N"].Value, byName["Run"].Value, byName["Run"].Description)
	}
}

// The side code lives in its own program, scheduled after the user's, and
// leaves the user's routine untouched.
func TestSideCodeHeartbeat(t *testing.T) {
	src := fixture(t, "demoline.ld")
	opts := demoOpts()
	opts.Side = Side{Heartbeat: "Nautilus_Scan"}
	f := mustWrite(t, src, opts)
	if len(f.Controller.Programs) != 2 || f.Controller.Programs[1].Name != SideProgram {
		t.Fatalf("programs = %+v", f.Controller.Programs)
	}
	user := f.Controller.Programs[0].Routines[0]
	if len(user.Rungs) != 2 {
		t.Errorf("the user's routine gained rungs: %d", len(user.Rungs))
	}
	side := f.Controller.Programs[1].Routines[0]
	if len(side.Rungs) != 1 || side.Rungs[0].Text != "ADD(Nautilus_Scan,1,Nautilus_Scan);" {
		t.Errorf("side routine = %+v", side.Rungs)
	}
	var hb *l5x.Tag
	for _, tg := range f.Controller.Tags {
		if tg.Name == "Nautilus_Scan" {
			hb = tg
		}
	}
	if hb == nil || hb.DataType != "DINT" {
		t.Fatalf("heartbeat tag = %+v", hb)
	}
	doc, _, _ := Write(src, opts)
	if !strings.Contains(string(doc), `<ScheduledProgram Name="MainProgram"/>`+"\n"+`<ScheduledProgram Name="Nautilus"/>`) {
		t.Error("the side program is not scheduled after the user's")
	}
	_, problems, err := RoundTrip(src, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
	// A clash with the user's variables is refused.
	bad := strings.Replace(src, "    StartPB    : BOOL;", "    StartPB    : BOOL;\n    Nautilus_Scan : DINT;", 1)
	if _, diags, _ := Write(bad, opts); len(diags) != 1 || diags[0].Rule != ruleName {
		t.Errorf("clash: %v", diags)
	}
}

// A counter's done bit outlives its pulse, so power after a CTU reads as
// a new rung — Done = c.DN, not Pulse AND c.DN.
func TestCounterEndsItsRung(t *testing.T) {
	src := "PROGRAM P\nVAR\n  Pulse : BOOL; Done : BOOL; c : CTU;\nEND_VAR\nLD\n  RUNG n Pulse c:CTU(PV := 3) ( Done )\nEND_LD\nEND_PROGRAM\n"
	f := mustWrite(t, src, Options{})
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if len(rungs) != 2 || rungs[0].Text != "XIC(Pulse)CTU(c,?,?);" || rungs[1].Text != "XIC(c.DN)OTE(Done);" {
		t.Errorf("rungs = %+v", rungs)
	}
}

const udtTypes = `TYPE
  LineStatus : STRUCT
    Mode  : DINT;
    Alarm : BOOL;
  END_STRUCT;
  Pump : STRUCT
    Run    : BOOL;
    Speed  : REAL;
    Status : LineStatus;
    Hist   : ARRAY [0..3] OF REAL;
  END_STRUCT;
END_TYPE
`

const udtLadder = `PROGRAM P
VAR_EXTERNAL
    Line_Fault  : BOOL;
    Line_Status : LineStatus;
    P101        : Pump;
    Nested      : BOOL;
END_VAR
LD
  RUNG alarm  Line_Fault ( Line_Status.Alarm )
  RUNG nested P101.Status.Alarm GT(P101.Hist[2], 1.0) ( Nested )
END_LD
END_PROGRAM
`

// A STRUCT declared in a library is a UDT: nested types first, members
// in order, tags as structures with the manifest's seeds, member paths
// checked, and the result readable by the L5X reader as the same type.
func TestUserDefinedTypes(t *testing.T) {
	opts := Options{Libs: []string{udtTypes}, Inits: map[string]any{"Line_Status": map[string]any{"Mode": 1, "Alarm": true}}}
	f := mustWrite(t, udtLadder, opts)
	if len(f.Controller.DataTypes) != 2 || f.Controller.DataTypes[0].Name != "LineStatus" || f.Controller.DataTypes[1].Name != "Pump" {
		t.Fatalf("data types = %+v", f.Controller.DataTypes)
	}
	pump := f.Controller.DataTypes[1]
	if len(pump.Members) != 4 || pump.Members[2].DataType != "LineStatus" || pump.Members[3].Dimension != 4 || pump.Members[3].DataType != "REAL" {
		t.Errorf("Pump members = %+v", pump.Members)
	}
	var ls, p *l5x.Tag
	for _, tg := range f.Controller.Tags {
		switch tg.Name {
		case "Line_Status":
			ls = tg
		case "P101":
			p = tg
		}
	}
	if ls == nil || ls.DataType != "LineStatus" {
		t.Fatalf("Line_Status = %+v", ls)
	}
	if m, _ := ls.Value.(map[string]any); m["Mode"] != int64(1) || m["Alarm"] != true {
		t.Errorf("Line_Status value = %v", ls.Value)
	}
	if m, _ := p.Value.(map[string]any); m["Status"] == nil || m["Hist"] == nil {
		t.Errorf("P101 value = %v", p.Value)
	}
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if rungs[0].Text != "XIC(Line_Fault)OTE(Line_Status.Alarm);" || rungs[1].Text != "XIC(P101.Status.Alarm)GT(P101.Hist[2],1.0)OTE(Nested);" {
		t.Errorf("rungs = %+v", rungs)
	}
	// The reader renders the UDTs back as the ST they came from.
	src, unresolved, err := l5x.Types(f, l5x.TypesOptions{})
	if err != nil || len(unresolved) > 0 || !strings.Contains(src, "LineStatus") || !strings.Contains(src, "Status : LineStatus") {
		t.Errorf("types back: %v %v\n%s", err, unresolved, src)
	}
	_, problems, err := RoundTrip(udtLadder, opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, pr := range problems {
		t.Error(pr)
	}
}

func TestUserDefinedTypeRejections(t *testing.T) {
	cases := []struct{ name, types, ladder, rule, mention string }{
		{"bad member path", udtTypes, strings.Replace(udtLadder, "P101.Status.Alarm", "P101.Status.Alarmed", 1), ruleMember, "no member Alarmed"},
		{"index into a scalar", udtTypes, strings.Replace(udtLadder, "P101.Hist[2]", "P101.Speed[2]", 1), ruleMember, "not an array"},
		{"TIME member", "TYPE\n  T : STRUCT\n    D : TIME;\n  END_STRUCT;\nEND_TYPE\n", "PROGRAM P\nVAR_EXTERNAL\n  X : T;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r Y ( Y )\nEND_LD\nEND_PROGRAM\n", ruleType, "TIME"},
		{"undeclared type", "", "PROGRAM P\nVAR_EXTERNAL\n  X : Mystery;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r Y ( Y )\nEND_LD\nEND_PROGRAM\n", ruleType, "Mystery"},
		{"block inside a type", "TYPE\n  T : STRUCT\n    Tmr : TON;\n  END_STRUCT;\nEND_TYPE\n", "PROGRAM P\nVAR_EXTERNAL\n  X : T;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r Y ( Y )\nEND_LD\nEND_PROGRAM\n", ruleType, "TON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, diags, err := Write(c.ladder, Options{Libs: []string{c.types}})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, d := range diags {
				if d.Rule == c.rule && strings.Contains(d.Message, c.mention) {
					found = true
				}
			}
			if !found {
				t.Errorf("want %s mentioning %q, got %s", c.rule, c.mention, joinDiags(diags))
			}
		})
	}
}

// The §7a yardstick: batch-skid's line/Line.L5X, written as nautilus,
// comes out as the export's own rung text, byte for byte (#372 corrected
// the example's rung 0 from the editor caption LES to the neutral LT).
func TestYardstickMatchesLineL5X(t *testing.T) {
	dir := filepath.Join("testdata", "conformance", "yardstick")
	src, err := os.ReadFile(filepath.Join(dir, "Receive.ld"))
	if err != nil {
		t.Fatal(err)
	}
	types, _ := os.ReadFile(filepath.Join(dir, "lib", "types.st"))
	f := mustWrite(t, string(src), Options{Controller: "LineController", Routine: "Receive", Libs: []string{string(types)}})
	want, err := l5x.ParseFile(filepath.Join("..", "..", "examples", "batch-skid", "line", "Line.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	got := f.Controller.Programs[0].Routines[0].Rungs
	ref := want.Controller.Programs[0].Routines[0].Rungs
	if len(got) != len(ref) {
		t.Fatalf("%d rungs, want %d", len(got), len(ref))
	}
	for i := range ref {
		if got[i].Text != ref[i].Text {
			t.Errorf("rung %d\n got %s\nwant %s", i, got[i].Text, ref[i].Text)
		}
	}
	if len(f.Controller.DataTypes) != 1 || f.Controller.DataTypes[0].Name != "LineStatus" {
		t.Errorf("data types = %+v", f.Controller.DataTypes)
	}
}

const stProgram = `PROGRAM Calc
VAR_EXTERNAL
    Start    : BOOL;
    Level    : REAL;
    Mode     : INT;
    Out      : REAL;
    Alarm    : BOOL;
    Done     : BOOL;
    Elapsed  : TIME;
END_VAR
VAR
    t   : TON;
    c   : CTU;
    i   : INT;
    acc : REAL;
END_VAR
Out := Level * 2.5 + 1.0;
IF Level > 80.0 AND NOT Alarm THEN
    Alarm := TRUE;
ELSIF Level < 70.0 THEN
    Alarm := FALSE;
END_IF;
CASE Mode OF
    0: Out := 0.0;
    1, 2: Out := ABS(Out);
    3..5: Out := SQRT(Out);
ELSE
    Out := EXPT(Out, 2.0);
END_CASE;
acc := 0.0;
FOR i := 1 TO 3 DO
    acc := acc + INT_TO_REAL(i);
END_FOR;
t(IN := Start, PT := T#2S, Q => Done, ET => Elapsed);
c(CU := Done, PV := 3);
IF c.Q THEN
    Alarm := TRUE;
END_IF;
END_PROGRAM
`

// An ST program comes out as a Logix ST routine: the statements as
// written, timers and counters as FBD structures driven by TONR / CTUD,
// TIME as milliseconds, booleans as 1 and 0.
func TestStructuredText(t *testing.T) {
	doc, diags, err := WriteST(stProgram, Options{Controller: "C"})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		t.Fatal(joinDiags(diags))
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	r := f.Controller.Programs[0].Routines[0]
	if r.Type != "ST" {
		t.Fatalf("routine type %s", r.Type)
	}
	for _, want := range []string{
		"Out := Level * 2.5 + 1.0;",
		"IF ((Level > 80.0) AND NOT (Alarm)) THEN",
		"Alarm := 1;",
		"ELSIF (Level < 70.0) THEN",
		"CASE Mode OF",
		"1, 2:",
		"3..5:",
		"Out := (Out ** 2.0);",
		"FOR i := 1 TO 3 DO",
		"acc := (acc + i);",
		"t.PRE := 2000;",
		"t.TimerEnable := Start;",
		"t.Reset := NOT (Start);",
		"TONR(t);",
		"Done := t.DN;",
		"Elapsed := t.ACC;",
		"c.PRE := 3;",
		"c.CUEnable := Done;",
		"CTUD(c);",
		"IF c.DN THEN",
	} {
		if !strings.Contains(r.Text, want) {
			t.Errorf("missing %q in:\n%s", want, r.Text)
		}
	}
	types := map[string]string{}
	for _, tg := range append(f.Controller.Tags, f.Controller.Programs[0].Tags...) {
		types[tg.Name] = tg.DataType
	}
	if types["t"] != "FBD_TIMER" || types["c"] != "FBD_COUNTER" || types["Elapsed"] != "DINT" || types["i"] != "INT" {
		t.Errorf("tag types = %v", types)
	}
}

func TestStructuredTextRejections(t *testing.T) {
	wrap := func(body string) string {
		return "PROGRAM P\nVAR\n  X : REAL; Y : REAL; B : BOOL; S : STRING; t : TON;\nEND_VAR\n" + body + "\nEND_PROGRAM\n"
	}
	cases := []struct{ name, src, rule, mention string }{
		{"MIN", wrap("X := MIN(X, Y);"), ruleST, "MIN()"},
		{"string", wrap("S := 'abc';"), ruleType, "string literal"},
		{"return", wrap("RETURN;"), ruleST, "RETURN"},
		{"continue", wrap("WHILE B DO\n CONTINUE;\nEND_WHILE;"), ruleST, "CONTINUE"},
		{"positional pin", wrap("t(B, T#1S);"), ruleST, "by name"},
		{"unknown pin", wrap("t(IN := B, PV := 3);"), ruleFBPin, "PV"},
		{"bad member", wrap("B := t.TT;"), ruleMember, "TT"},
		{"block with a scalar in-out", "PROGRAM P\nVAR\n  m : Motor2;\nEND_VAR\nm(Run := TRUE);\nEND_PROGRAM\n", ruleType, "VAR_IN_OUT"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			diags, err := CheckST(c.src, "FUNCTION_BLOCK Motor\nVAR_INPUT Run : BOOL; END_VAR\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK Motor2\nVAR_INPUT Run : BOOL; END_VAR\nVAR_IN_OUT Spd : REAL; END_VAR\nEND_FUNCTION_BLOCK\n")
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			found := false
			for _, d := range diags {
				if d.Rule == c.rule && strings.Contains(d.Message, c.mention) {
					found = true
				}
			}
			if !found {
				t.Errorf("want %s mentioning %q, got %s", c.rule, c.mention, joinDiags(diags))
			}
		})
	}
}

// The routine partial carries an ST routine as the online import's
// target, with the tags as context.
func TestWriteRoutineForST(t *testing.T) {
	doc, diags, err := WriteRoutine("calc.st", stProgram, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatalf("does not parse: %v\n%s", err, doc)
	}
	if f.TargetType != "Routine" || !strings.Contains(string(doc), `TargetSubType="ST"`) || !strings.Contains(string(doc), `<Routine Use="Target" Name="MainRoutine" Type="ST">`) {
		t.Errorf("envelope: %s", string(doc)[:300])
	}
	r := f.Controller.Programs[0].Routines[0]
	if r.Type != "ST" || !strings.Contains(r.Text, "TONR(t);") {
		t.Errorf("routine = %+v", r)
	}
	if !strings.Contains(string(doc), `<Tags Use="Context">`) || strings.Contains(string(doc), "<Tasks>") {
		t.Error("context tags missing or tasks present")
	}
}

// Output captures become copy rungs after the block; a counter's reset
// pin takes AND / OR / NOT of tags through the condition text.
func TestOutputCapturesAndResetConditions(t *testing.T) {
	src := "PROGRAM P\nVAR\n  X : BOOL; Y : BOOL; L : BOOL; R1 : BOOL; R2 : BOOL; N : DINT; E : DINT;\n  t : TON; c : CTU;\nEND_VAR\nLD\n  RUNG a X t:TON(PT := T#1S, Q => Y, ET => E)\n  RUNG b +Y c:CTU(PV := 3, R := AND(R1, NOT R2), Q => L, CV => N)\nEND_LD\nEND_PROGRAM\n"
	f := mustWrite(t, src, Options{})
	var texts []string
	for _, r := range f.Controller.Programs[0].Routines[0].Rungs {
		texts = append(texts, r.Text)
	}
	want := []string{
		"XIC(X)TON(t,?,?);",
		"XIC(t.DN)OTE(Y);",
		"MOVE(t.ACC,E);",
		"XIC(Y)ONS(rt_b_Y)CTU(c,?,?);",
		"XIC(R1)XIO(R2)CLR(c.ACC)OTU(c.DN);",
		"XIC(c.DN)OTE(L);",
		"MOVE(c.ACC,N);",
	}
	if strings.Join(texts, "|") != strings.Join(want, "|") {
		t.Errorf("rungs:\n  got  %s\n  want %s", strings.Join(texts, " "), strings.Join(want, " "))
	}
}

// A ladder FUNCTION_BLOCK becomes an Add-On Instruction: inputs as
// Required parameters, outputs read from the instance, locals as local
// tags, the rungs as its Logic routine; the call is the instruction with
// the inputs as operands and the output bindings as copy rungs.
func TestAddOnInstructionFromLadderBlock(t *testing.T) {
	motor, err := os.ReadFile(filepath.Join("..", "..", "examples", "lift-station", "lib", "motor.ld"))
	if err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("testdata", "conformance", "aoi", "Main.ld"))
	if err != nil {
		t.Fatal(err)
	}
	f := mustWrite(t, string(src), Options{Libs: []string{string(motor)}})
	if len(f.Controller.AOIs) != 1 || f.Controller.AOIs[0].Name != "MotorStarter" {
		t.Fatalf("AOIs = %+v", f.Controller.AOIs)
	}
	// The instance tag is a structure: no Radix, no Data. A Radix on it
	// makes the importer drop the tag with a warning, and the build then
	// fails on the undefined tag (found on the SDK, 2026-10-03).
	raw, _, err := Write(string(src), Options{Libs: []string{string(motor)}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `<Tag Name="m101" TagType="Base" DataType="MotorStarter" Constant="false" ExternalAccess="Read/Write">`) {
		t.Errorf("instance tag carries a Radix or other attribute it must not:\n%s", grepLine(string(raw), `Name="m101"`))
	}
	a := f.Controller.AOIs[0]
	var names []string
	for _, p := range a.Parameters {
		names = append(names, p.Name+":"+p.Usage+":"+p.DataType)
	}
	want := "EnableIn:Input:BOOL EnableOut:Output:BOOL Mode:Input:INT AutoReq:Input:BOOL Permissive:Input:BOOL RunFb:Input:BOOL Reset:Input:BOOL Run:Output:BOOL InHand:Output:BOOL FailToRun:Output:BOOL LockedOut:Output:BOOL"
	if strings.Join(names, " ") != want {
		t.Errorf("parameters\n got %s\nwant %s", strings.Join(names, " "), want)
	}
	locals := map[string]string{}
	for _, lt := range a.LocalTags {
		locals[lt.Name] = lt.DataType
	}
	if locals["t1"] != "TIMER" || locals["c1"] != "COUNTER" || locals["rt_lockout_FailToRun"] != "BOOL" {
		t.Errorf("locals = %v", locals)
	}
	if len(a.Routines) != 1 || a.Routines[0].Type != "RLL" || len(a.Routines[0].Rungs) == 0 {
		t.Fatalf("routines = %+v", a.Routines)
	}
	logic := map[string]bool{}
	for _, r := range a.Routines[0].Rungs {
		logic[r.Text] = true
	}
	for _, text := range []string{
		"[EQ(Mode,2) XIC(AutoReq) ,EQ(Mode,1) ]XIC(Permissive)XIO(FailToRun)XIO(LockedOut)OTE(Run);",
		"XIC(Run)XIO(RunFb)TON(t1,?,?)XIC(t1.DN)OTL(FailToRun);",
		"XIC(Reset)OTU(FailToRun);",
		"EQ(Mode,1)OTE(InHand);",
		"XIC(FailToRun)ONS(rt_lockout_FailToRun)CTU(c1,?,?);",
		"XIC(Reset)XIC(LockedOut)CLR(c1.ACC)OTU(c1.DN);",
		"XIC(c1.DN)OTE(LockedOut);",
	} {
		if !logic[text] {
			t.Errorf("Logic lacks %s", text)
		}
	}
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if rungs[0].Text != "MotorStarter(m101,P101_Mode,P101_Req,P101_Permissive,P101_Running,ResetFaults);" {
		t.Errorf("call = %s", rungs[0].Text)
	}
	if rungs[1].Text != "XIC(m101.Run)OTE(P101_RunCmd);" || rungs[4].Text != "XIC(m101.LockedOut)OTE(P101_LockedOut);" {
		t.Errorf("captures = %s / %s", rungs[1].Text, rungs[4].Text)
	}
	var inst *l5x.Tag
	for _, tg := range f.Controller.Programs[0].Tags {
		if tg.Name == "m101" {
			inst = tg
		}
	}
	if inst == nil || inst.DataType != "MotorStarter" {
		t.Errorf("instance tag = %+v", inst)
	}
	// The reader renders the AOI's rungs like any routine's.
	m, err := l5x.Ladder(f, l5x.LadderOptions{Routine: "MotorStarter/Logic", AOIs: true})
	if err != nil || len(m.Rungs) != 7 {
		t.Errorf("ladder of the AOI: %v, %d rungs", err, len(m.Rungs))
	}
}

// A conditioned call takes its power through a generated tag on a helper
// rung, and the ST form of a block is an ST Logic routine.
func TestAddOnInstructionPowerAndST(t *testing.T) {
	ldLib := "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM P\nVAR\n  A : BOOL; B : BOOL; L : REAL; Y : BOOL; g : Gate;\nEND_VAR\nLD\n  RUNG r A B g:Gate(Level := L) ( Y )\nEND_LD\nEND_PROGRAM\n"
	f := mustWrite(t, src, Options{Libs: []string{ldLib}})
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if len(rungs) != 2 || rungs[0].Text != "XIC(A)XIC(B)OTE(en_r_g);" || rungs[1].Text != "Gate(g,en_r_g,L)XIC(g.Pass)OTE(Y);" {
		t.Errorf("rungs = %+v", rungs)
	}
	stLib := "FUNCTION_BLOCK Scale\nVAR_INPUT  Raw : REAL; Gain : REAL; END_VAR\nVAR_OUTPUT Out : REAL; Hi : BOOL; END_VAR\nVAR  last : REAL; END_VAR\nOut := Raw * Gain;\nHi := Out > 100.0;\nlast := Out;\nEND_FUNCTION_BLOCK\n"
	stSrc := "PROGRAM Q\nVAR\n  R : REAL; V : REAL; H : BOOL; s : Scale;\nEND_VAR\ns(Raw := R, Gain := 2.0, Out => V, Hi => H);\nEND_PROGRAM\n"
	doc, diags, err := WriteST(stSrc, Options{Libs: []string{stLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	f2, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	if len(f2.Controller.AOIs) != 1 || f2.Controller.AOIs[0].Routines[0].Type != "ST" || !strings.Contains(f2.Controller.AOIs[0].Routines[0].Text, "Out := Raw * Gain;") {
		t.Errorf("ST AOI = %+v", f2.Controller.AOIs)
	}
	text := f2.Controller.Programs[0].Routines[0].Text
	for _, want := range []string{"Scale(s, R, 2.0);", "V := s.Out;", "H := s.Hi;"} {
		if !strings.Contains(text, want) {
			t.Errorf("ST call lacks %q in:\n%s", want, text)
		}
	}
	// Inside a branch, a block cannot run unconditionally: refused.
	bad := "PROGRAM P\nVAR\n  A : BOOL; L : REAL; Y : BOOL; g : Gate;\nEND_VAR\nLD\n  RUNG r [ A g:Gate(Level := L) | A ] ( Y )\nEND_LD\nEND_PROGRAM\n"
	if _, diags, _ := Write(bad, Options{Libs: []string{ldLib}}); len(diags) == 0 || diags[0].Rule != ruleTOFPosition {
		t.Errorf("branch: %v", diags)
	}
}

// grepLine returns the first line of doc containing needle.
func grepLine(doc, needle string) string {
	for _, line := range strings.Split(doc, "\n") {
		if strings.Contains(line, needle) {
			return line
		}
	}
	return ""
}

// A user block's output read as inst.Out — the way Logix reads an Add-On
// Instruction's parameter, and the way the brownfield import writes it.
func TestAOIOutputReadAsMember(t *testing.T) {
	motor, err := os.ReadFile(filepath.Join("..", "..", "examples", "lift-station", "lib", "motor.ld"))
	if err != nil {
		t.Fatal(err)
	}
	src := `PROGRAM P
VAR_EXTERNAL
    Mode : INT; Req : BOOL; Perm : BOOL; Fb : BOOL; Rst : BOOL; RunCmd : BOOL;
END_VAR
VAR
    m : MotorStarter;
END_VAR
LD
  RUNG call
    m:MotorStarter(Mode := Mode, AutoReq := Req, Permissive := Perm, RunFb := Fb, Reset := Rst)
  RUNG out
    m.Run ( RunCmd )
  RUNG bad
    m.Nope ( RunCmd )
END_LD
END_PROGRAM
`
	_, diags, err := Write(src, Options{Libs: []string{string(motor)}})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || !strings.Contains(diags[0].String(), "no parameter Nope") {
		t.Fatalf("diags = %v", diags)
	}
	src = strings.Replace(src, "  RUNG bad\n    m.Nope ( RunCmd )\n", "", 1)
	f := mustWrite(t, src, Options{Libs: []string{string(motor)}})
	got := f.Controller.Programs[0].Routines[0].Rungs[1].Text
	if got != "XIC(m.Run)OTE(RunCmd);" {
		t.Errorf("rung = %s", got)
	}
}

// Edge coils: ( P x ) is the one-shot of the rung condition, which Logix
// writes <cond>ONS(st)OTE(x); ( N x ) is <cond>OSF(st,x). Alone on the rung.
func TestEdgeCoils(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    a : BOOL; b : BOOL; x : BOOL; y : BOOL; z : BOOL;
END_VAR
LD
  RUNG rise
    a b ( P x )
  RUNG fall
    a ( N y )
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{})
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if got := rungs[0].Text; got != "XIC(a)XIC(b)ONS(rt_rise_x)OTE(x);" {
		t.Errorf("rise = %s", got)
	}
	if got := rungs[1].Text; got != "XIC(a)OSF(ft_fall_y,y);" {
		t.Errorf("fall = %s", got)
	}
	_, diags, err := Write(strings.Replace(src, "a b ( P x )", "a b ( P x ) ( x )", 1), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 1 || !strings.Contains(diags[0].String(), "more than one coil") {
		t.Errorf("diags = %v", diags)
	}
}

// An edge at the head of a leg of the rung's first branch takes power
// from the rail, so it inlines as ONS like an edge at the rung's head;
// one deeper in a leg still takes a helper rung.
func TestEdgeAtBranchLegHead(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    a : BOOL; b : BOOL; c : BOOL; x : BOOL; y : BOOL;
END_VAR
LD
  RUNG head
    [ +a | b ] ( x )
  RUNG deep
    c [ b +a | c ] ( y )
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{})
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if got := rungs[0].Text; got != "[XIC(a)ONS(rt_head_a) ,XIC(b) ]OTE(x);" {
		t.Errorf("head = %s", got)
	}
	if got := rungs[1].Text; got != "XIC(a)OSR(rt_deep_a,rt_deep_a_Q);" {
		t.Errorf("deep helper = %s", got)
	}
	if got := rungs[2].Text; got != "XIC(c)[XIC(b) XIC(rt_deep_a_Q) ,XIC(c) ]OTE(y);" {
		t.Errorf("deep = %s", got)
	}
	_, problems, err := RoundTrip(src, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range problems {
		t.Error(p)
	}
}

// Assignments become the Logix data instruction their shape names, or a
// CPT; an expression operand in a compare becomes a CMP.
func TestAssignmentsAndExpressionCompares(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    a : BOOL; b : BOOL; n : DINT; m : DINT; r : REAL; q : REAL;
END_VAR
LD
  RUNG move
    a { n := m; r := 1.5; n := 16#FF }
  RUNG math
    a { n := n + 1; m := n - m; r := r * 2.0; q := r / q; r := ABS(q) }
  RUNG cpt
    a { n := (n + 3) * m - 7; r := SQRT(q) + ABS(r) ** 2.0; n := -m; n := n MOD 4; r := TRUNC(q); r := EXPT(q, 2.0) }
  RUNG cmp
    GT(n + 1, m) /LE(r * 2.0, q) EQ(n MOD 2, 0) ( b )
  RUNG time
    a { n := T#1500MS }
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{})
	var got []string
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		got = append(got, rg.Text)
	}
	want := []string{
		"XIC(a)MOVE(m,n)MOVE(1.5,r)MOVE(16#FF,n);",
		"XIC(a)ADD(n,1,n)SUB(n,m,m)MUL(r,2.0,r)DIV(r,q,q)ABS(q,r);",
		"XIC(a)CPT(n,((n + 3) * m) - 7)CPT(r,SQR(q) + (ABS(r) ** 2.0))CPT(n,-m)CPT(n,n MOD 4)CPT(r,TRN(q))CPT(r,q ** 2.0);",
		"CMP(n + 1 > m)CMP(r * 2.0 > q)CMP(n MOD 2 = 0)OTE(b);",
		"XIC(a)MOVE(1500,n);",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rungs\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

// Word.3 is Logix's own spelling for a bit of an integer, so it passes
// through: as a contact, a coil, an assignment target, a UDT member's bit.
func TestBitAccessPassesThrough(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    Status : DINT; Cmd : INT; Words : ARRAY [0..3] OF DINT; Run : BOOL; r : REAL;
END_VAR
LD
  RUNG r0
    Status.0 /Words[2].15 ( Cmd.4 )
  RUNG r1
    Run { Cmd := Status.1 } ( S Cmd.5 )
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{})
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if got := rungs[0].Text; got != "XIC(Status.0)XIO(Words[2].15)OTE(Cmd.4);" {
		t.Errorf("r0 = %s", got)
	}
	if got := rungs[1].Text; got != "XIC(Run)MOVE(Status.1,Cmd)OTL(Cmd.5);" {
		t.Errorf("r1 = %s", got)
	}
	_, diags, err := Write(strings.Replace(src, "Status.0 /Words[2].15", "r.3", 1), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) == 0 {
		t.Errorf("a bit of a REAL should be refused")
	}
	// A BOOL has no MOVE in Logix: a bit, or a BOOL variable, as an
	// assignment target is refused with the coil to use instead.
	for _, bad := range []string{"{ Cmd.7 := Status.1 }", "{ Run := Status.1 }"} {
		_, diags, err := Write(strings.Replace(src, "{ Cmd := Status.1 }", bad, 1), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(diags) != 1 || !strings.Contains(diags[0].String(), "coil") {
			t.Errorf("%s: diags = %v", bad, diags)
		}
	}
}

// An array of timers or counters is one Logix tag with Dimensions, each
// element preset from the rung that runs it; a computed index takes a
// MOVE ahead of the rung; members of an element rewrite like any timer's.
func TestArraysOfBlocks(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    a : BOOL; b : BOOL; c : BOOL; d : BOOL; i : DINT;
END_VAR
VAR
    Timers : ARRAY [0..2] OF TON;
    Counts : ARRAY [0..1] OF CTU;
END_VAR
LD
  RUNG r0
    a Timers[0]:TON(PT := T#2S) ( b )
  RUNG r1
    a Timers[2]:TON(PT := T#500MS) ( c )
  RUNG r2
    a Timers[i]:TON(PT := T#1S)
  RUNG r3
    Timers[1].Q GT(Timers[0].ET, 100) ( d )
  RUNG r4
    +a Counts[1]:CTU(PV := 3) ( d )
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{})
	var got []string
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		got = append(got, rg.Text)
	}
	// Timers is indexed by a variable somewhere, so every call on it
	// presets through a MOVE (see lowered.computedIdx); its literal-index
	// elements carry their presets in the tag's data too. Counts is not, so
	// its element's preset lives in the tag's data alone.
	want := []string{
		"MOVE(2000,Timers[0].PRE);",
		"XIC(a)TON(Timers[0],?,?)XIC(Timers[0].DN)OTE(b);",
		"MOVE(500,Timers[2].PRE);",
		"XIC(a)TON(Timers[2],?,?)XIC(Timers[2].DN)OTE(c);",
		"MOVE(1000,Timers[i].PRE);",
		"XIC(a)TON(Timers[i],?,?);",
		"XIC(Timers[1].DN)GT(Timers[0].ACC,100)OTE(d);",
		"XIC(a)ONS(rt_r4_a)CTU(Counts[1],?,?);",
		"XIC(Counts[1].DN)OTE(d);",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rungs\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	var timers, counts *l5x.Tag
	for _, tg := range f.Controller.Programs[0].Tags {
		switch tg.Name {
		case "Timers":
			timers = tg
		case "Counts":
			counts = tg
		}
	}
	if timers == nil || timers.DataType != "TIMER" || timers.Dimensions != "3" {
		t.Fatalf("Timers tag = %+v", timers)
	}
	arr, _ := timers.Value.([]any)
	pre := func(i int) any {
		if i < len(arr) {
			if m, ok := arr[i].(map[string]any); ok {
				return m["PRE"]
			}
		}
		return nil
	}
	// Timers[1] is only read and Timers[i] is no element in particular:
	// neither puts a preset in the data.
	if pre(0) != int64(2000) || pre(1) != int64(0) || pre(2) != int64(500) {
		t.Errorf("presets = %v %v %v, want 2000 0 500 (literal-index elements keep their presets in the data)", pre(0), pre(1), pre(2))
	}
	if counts == nil || counts.DataType != "COUNTER" || counts.Dimensions != "2" {
		t.Fatalf("Counts tag = %+v", counts)
	}
	carr, _ := counts.Value.([]any)
	if len(carr) != 2 {
		t.Fatalf("Counts value = %#v", counts.Value)
	}
	if m, _ := carr[1].(map[string]any); m["PRE"] != int64(3) {
		t.Errorf("Counts[1].PRE = %v, want 3", m["PRE"])
	}
}

// A manifest alias becomes a Logix alias tag: the hardware binding lives
// in the manifest, the program names the tag.
func TestAliasTags(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    StartPB : BOOL; Level : REAL; Run : BOOL;
END_VAR
LD
  RUNG r0
    StartPB GT(Level, 1.0) ( Run )
END_LD
END_PROGRAM
`
	doc, diags, err := Write(src, Options{Aliases: map[string]string{"StartPB": "Local:1:I.Data.3", "Level": "Local:2:I.Ch0Data"}, Descs: map[string]string{"StartPB": "start pushbutton"}, Hardware: iolineHardware(t)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	text := string(doc)
	for _, want := range []string{
		`<Tag Name="StartPB" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.3" ExternalAccess="Read/Write">`,
		`<Tag Name="Level" TagType="Alias" Radix="Float" AliasFor="Local:2:I.Ch0Data" ExternalAccess="Read/Write">`,
		`<Tag Name="Run" TagType="Base" DataType="BOOL"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range f.Controller.Tags {
		if tg.Name == "StartPB" && (tg.TagType != "Alias" || tg.AliasFor != "Local:1:I.Data.3" || tg.Description != "start pushbutton") {
			t.Errorf("StartPB = %+v", tg)
		}
	}
}

// An alias tag's carried DataExchangeId is written on that alias tag, each
// its own, read back by the reader; an alias tag without one, and a base
// tag whatever its attributes say, get none.
func TestAliasTagDataExchangeID(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    StartPB : BOOL; StopPB : BOOL; Spare : BOOL; Run : BOOL;
END_VAR
LD
  RUNG r0
    StartPB /StopPB /Spare ( Run )
END_LD
END_PROGRAM
`
	const (
		startID = "{0A1B2C3D-1111-4222-8333-444455556666}"
		stopID  = "{9F8E7D6C-7777-4888-9999-AAAABBBBCCCC}"
		runID   = "{12345678-ABCD-4EF0-8123-456789ABCDEF}"
	)
	doc, diags, err := Write(src, Options{
		Aliases: map[string]string{"StartPB": "Local:1:I.Data.3", "StopPB": "Local:1:I.Data.4", "Spare": "Local:1:I.Data.5"},
		LogixAttrs: map[string]TagAttrs{
			"StartPB": {DataExchangeID: startID}, "StopPB": {DataExchangeID: stopID, ExternalAccess: "Read Only"},
			"Run": {DataExchangeID: runID},
		},
		Hardware: iolineHardware(t),
	})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	text := string(doc)
	for _, want := range []string{
		`<Tag Name="StartPB" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.3" ExternalAccess="Read/Write" DataExchangeId="` + startID + `">`,
		`<Tag Name="StopPB" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.4" ExternalAccess="Read Only" DataExchangeId="` + stopID + `">`,
		`<Tag Name="Spare" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.5" ExternalAccess="Read/Write">`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(text, runID) {
		t.Errorf("the base tag Run has a DataExchangeId:\n%s", text)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, tg := range f.Controller.Tags {
		got[tg.Name] = tg.DataExchangeID
	}
	if got["StartPB"] != startID || got["StopPB"] != stopID || got["Spare"] != "" || got["Run"] != "" {
		t.Errorf("DataExchangeIds read back: %v", got)
	}
}

// The Logix dialect's TONR: a TON with a RES rung ahead of it, in ladder
// and in ST.
func TestTONR(t *testing.T) {
	libs, err := dialect.Sources("logix")
	if err != nil {
		t.Fatal(err)
	}
	var libSrc []string
	for _, l := range libs {
		libSrc = append(libSrc, l.ST)
	}
	src := `PROGRAM P
VAR_EXTERNAL
    Go : BOOL; Pulse : BOOL; Clear : BOOL;
END_VAR
VAR
    t : TONR;
    u : TONR;
END_VAR
LD
  RUNG pulse (* the free-running pulse: resets itself when done *)
    Go t:TONR(PT := T#1S, Reset := t.Q) ( Pulse )
  RUNG held
    Go u:TONR(PT := T#2S, Reset := AND(Clear, NOT(Go)))
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{Libs: libSrc})
	var got []string
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		got = append(got, rg.Text)
	}
	want := []string{
		"XIC(t.DN)RES(t);",
		"XIC(Go)TON(t,?,?)XIC(t.DN)OTE(Pulse);",
		"XIC(Clear)XIO(Go)RES(u);",
		"XIC(Go)TON(u,?,?);",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rungs\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	if _, problems, err := RoundTrip(src, Options{Libs: libSrc}); err != nil || len(problems) > 0 {
		t.Errorf("round trip: %v %v", err, problems)
	}
	stSrc := `PROGRAM P
VAR_EXTERNAL
    Go : BOOL; Pulse : BOOL;
END_VAR
VAR
    t : TONR;
END_VAR
t(IN := Go, PT := T#1S, Reset := t.Q);
Pulse := t.Q;
END_PROGRAM
`
	doc, diags, err := WriteST(stSrc, Options{Libs: libSrc})
	if err != nil || len(diags) > 0 {
		t.Fatalf("st: %v %v", err, diags)
	}
	if !strings.Contains(string(doc), "t.Reset := NOT (Go) OR (t.DN);") || !strings.Contains(string(doc), "TONR(t);") {
		t.Errorf("st:\n%s", doc)
	}
}

// FIRST_SCAN() is the status flag S:FS: a contact in ladder (negated, the
// XIO), the bit itself in ST.
func TestFirstScan(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    Seeded : DINT; Later : BOOL; Go : BOOL;
END_VAR
LD
  RUNG seed
    FIRST_SCAN() { Seeded := 5 }
  RUNG later
    Go /FIRST_SCAN() ( Later )
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{})
	var got []string
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		got = append(got, rg.Text)
	}
	want := []string{
		"XIC(S:FS)MOVE(5,Seeded);",
		"XIC(Go)XIO(S:FS)OTE(Later);",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rungs\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	if _, problems, err := RoundTrip(src, Options{}); err != nil || len(problems) > 0 {
		t.Errorf("round trip: %v %v", err, problems)
	}
	stSrc := `PROGRAM P
VAR_EXTERNAL
    Seeded : DINT;
END_VAR
IF FIRST_SCAN() THEN
    Seeded := 5;
END_IF;
END_PROGRAM
`
	doc, diags, err := WriteST(stSrc, Options{})
	if err != nil || len(diags) > 0 {
		t.Fatalf("st: %v %v", err, diags)
	}
	if !strings.Contains(string(doc), "IF S:FS THEN") {
		t.Errorf("st:\n%s", doc)
	}
}

// LOCAL_TIME is GSV(WallClockTime,,LocalDateTime,…): the instance a
// DINT[7] whose members are its elements, and the import's copy into an
// array folds into one GSV into that array, with no instance tag left.
func TestLocalTime(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL
    Sec : DINT; Late : BOOL;
END_VAR
VAR
    clk : LOCAL_TIME;
    imp : LOCAL_TIME;
    gettime : ARRAY[0..6] OF DINT;
END_VAR
LD
  RUNG clock
    clk:LOCAL_TIME() { Sec := clk.SECOND }
  RUNG late
    GE(clk.HOUR, 17) ( Late )
  RUNG imported
    imp:LOCAL_TIME() { gettime[0] := imp.YEAR; gettime[1] := imp.MONTH; gettime[2] := imp.DAY; gettime[3] := imp.HOUR; gettime[4] := imp.MINUTE; gettime[5] := imp.SECOND; gettime[6] := imp.MILLISECOND * 1000 }
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{})
	prog := f.Controller.Programs[0]
	var got []string
	for _, rg := range prog.Routines[0].Rungs {
		got = append(got, rg.Text)
	}
	want := []string{
		"GSV(WallClockTime,,LocalDateTime,clk[0])MOVE(clk[5],Sec);",
		"GE(clk[3],17)OTE(Late);",
		"GSV(WallClockTime,,LocalDateTime,gettime[0]);",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("rungs\n got %s\nwant %s", strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
	tags := map[string]string{}
	for _, tg := range prog.Tags {
		tags[tg.Name] = tg.DataType + "[" + tg.Dimensions + "]"
	}
	if tags["clk"] != "DINT[7]" {
		t.Errorf("clk tag = %q, want DINT[7]", tags["clk"])
	}
	if _, ok := tags["imp"]; ok {
		t.Errorf("imp folded into gettime; its tag should be gone: %v", tags)
	}
	if _, problems, err := RoundTrip(src, Options{}); err != nil || len(problems) > 0 {
		t.Errorf("round trip: %v %v", err, problems)
	}
	// Read anywhere else, the instance keeps its tag and the call fills it:
	// a fold into gettime would leave imp's elements unwritten.
	shared := strings.Replace(src, "GE(clk.HOUR, 17)", "GE(imp.HOUR, 17)", 1)
	f = mustWrite(t, shared, Options{})
	var texts []string
	for _, rg := range f.Controller.Programs[0].Routines[0].Rungs {
		texts = append(texts, rg.Text)
	}
	if !strings.HasPrefix(texts[2], "GSV(WallClockTime,,LocalDateTime,imp[0])MOVE(imp[0],gettime[0])") {
		t.Errorf("shared clock: %v", texts)
	}
	// Ladder cannot read MILLISECOND (the element is microseconds); ST can.
	bad := strings.Replace(src, "clk.SECOND", "clk.MILLISECOND", 1)
	if _, diags, _ := Write(bad, Options{}); len(diags) == 0 || diags[0].Rule != ruleMember {
		t.Errorf("MILLISECOND in ladder: %v", diags)
	}
	stSrc := `PROGRAM P
VAR_EXTERNAL
    Sec : DINT; Ms : DINT;
END_VAR
VAR
    clk : LOCAL_TIME;
END_VAR
clk();
Sec := clk.SECOND;
Ms := clk.MILLISECOND;
END_PROGRAM
`
	doc, diags, err := WriteST(stSrc, Options{})
	if err != nil || len(diags) > 0 {
		t.Fatalf("st: %v %v", err, diags)
	}
	for _, w := range []string{"GSV(WallClockTime,,LocalDateTime,clk[0]);", "Sec := clk[5];", "Ms := (clk[6] / 1000);"} {
		if !strings.Contains(string(doc), w) {
			t.Errorf("st: missing %q in\n%s", w, doc)
		}
	}
}

// LGA-017: a refusal names the construct and what to write instead. Each
// case pins the alternative, not only the construct.
func TestRefusalsNameTheAlternative(t *testing.T) {
	wrap := func(vars, rungs string) string {
		return "PROGRAM P\nVAR\n" + vars + "\nEND_VAR\nLD\n" + rungs + "\nEND_LD\nEND_PROGRAM\n"
	}
	seq := "FUNCTION_BLOCK Seq\nVAR_INPUT A : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; END_VAR\nLD\n RUNG r A ( Q )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	ladder := []struct{ name, src, rule, want string }{
		{"name underscores", wrap("Bad__Name_ : BOOL; Y : BOOL;", "RUNG r Bad__Name_ ( Y )"), ruleName, "rename it, e.g. Bad_Name"},
		{"name length", wrap("A_very_long_tag_name_that_logix_will_not_take_at_all : BOOL; Y : BOOL;", "RUNG r A_very_long_tag_name_that_logix_will_not_take_at_all ( Y )"), ruleName, "rename it shorter"},
		{"block parameter", seq + wrap("X : BOOL; s : Seq;", "RUNG r X s:Seq(B := X)"), ruleFBPin, "(parameters: A, Q)"},
		{"block input captured", seq + wrap("X : BOOL; Y : BOOL; s : Seq;", "RUNG r X s:Seq(A => Y)"), ruleFBPin, "capture one of Q with =>"},
		{"operand Logix cannot spell", wrap("Y : BOOL; N : INT;", "RUNG r GT(MIN(N, 1), 5) ( Y )"), ruleOperand, "compute it into a tag first"},
		{"time as operand", wrap("T : TIME; t1 : TON; Y : BOOL;", "RUNG r GT(T, 5) t1:TON(PT := T) ( Y )"), ruleTime, "DINT of milliseconds"},
		{"member of timer", wrap("t : TON; Y : BOOL;", "RUNG r t.TT ( Y )"), ruleMember, "the readable members are Q (DN)"},
		{"bool array x32", wrap("A : ARRAY [0..7] OF BOOL; X : BOOL; Y : BOOL;", "RUNG r X ( Y )"), ruleArrayShape, "ARRAY [0..31] OF BOOL"},
	}
	for _, c := range ladder {
		t.Run(c.name, func(t *testing.T) {
			diags, err := Check(c.src)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !hasDiag(diags, c.rule, c.want) {
				t.Errorf("want %s with %q, got:\n%s", c.rule, c.want, joinDiags(diags))
			}
		})
	}
	stWrap := func(body string) string {
		return "PROGRAM P\nVAR\n  X : REAL; B : BOOL; t : TON; m : Motor;\nEND_VAR\n" + body + "\nEND_PROGRAM\n"
	}
	lib := "FUNCTION_BLOCK Motor\nVAR_INPUT Run : BOOL; END_VAR\nVAR_OUTPUT Running : BOOL; END_VAR\nEND_FUNCTION_BLOCK\n"
	st := []struct{ name, src, rule, want string }{
		{"timer member", stWrap("B := t.TT;"), ruleMember, "the readable members are Q (DN), ET (ACC)"},
		{"timer output", stWrap("t(IN := B, PT := T#1S, TT => X);"), ruleFBPin, "the outputs are Q and ET"},
		{"block input", stWrap("m(Go := B);"), ruleFBPin, "(inputs: Run)"},
		{"block output", stWrap("m(Run := B, Done => B);"), ruleFBPin, "(outputs: Running)"},
	}
	for _, c := range st {
		t.Run(c.name, func(t *testing.T) {
			diags, err := CheckST(c.src, lib)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			if !hasDiag(diags, c.rule, c.want) {
				t.Errorf("want %s with %q, got:\n%s", c.rule, c.want, joinDiags(diags))
			}
		})
	}
}

func hasDiag(diags []Diag, rule, want string) bool {
	for _, d := range diags {
		if d.Rule == rule && strings.Contains(d.Message, want) {
			return true
		}
	}
	return false
}

// An ST TOF is TOFR on an FBD_TIMER, with no Reset: TOFR restarts from
// the input's rising edge by itself. A counter's CV reads as ACC.
func TestSTTOFAndCounterValue(t *testing.T) {
	src := "PROGRAM P\nVAR\n  Run : BOOL; Fan : BOOL; t : TOF; c : CTU; N : DINT;\nEND_VAR\n" +
		"t(IN := Run, PT := T#5S, Q => Fan);\nc(CU := Run, PV := 3);\nN := c.CV;\nEND_PROGRAM\n"
	doc, diags, err := WriteST(src, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, joinDiags(diags))
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := f.Controller.Programs[0].Routines[0].Text
	for _, want := range []string{"t.PRE := 5000;", "t.TimerEnable := Run;", "TOFR(t);", "Fan := t.DN;", "N := c.ACC;"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
	if strings.Contains(text, "t.Reset") {
		t.Errorf("a TOF drives no Reset:\n%s", text)
	}
	for _, tg := range append(f.Controller.Tags, f.Controller.Programs[0].Tags...) {
		if tg.Name == "t" && tg.DataType != "FBD_TIMER" {
			t.Errorf("t is %s, want FBD_TIMER", tg.DataType)
		}
	}
}

// A lint pragma is a naut check setting, not rung documentation: neither a
// header pragma nor a pragma line in the note run reaches the rung's
// <Comment>, and the rest of the comment does.
func TestLintPragmaStaysOutOfRungComment(t *testing.T) {
	src := strings.Replace(fixture(t, "demoline.ld"),
		"  RUNG alarm (* LAH-101 high-level alarm when tank level is at or above the setpoint *)",
		"  // LAH-101 high-level alarm\n  RUNG alarm (* @allow LD006: the setpoint is a tag, the limit is fixed *)", 1)
	src = strings.Replace(src,
		"  RUNG seal (* P-101 pump seal-in: Start latches the run command, Stop drops it out *)",
		"  // P-101 pump seal-in\n  // @allow LD004: kept as drawn on the P&ID\n  RUNG seal", 1)
	if !strings.Contains(src, "@allow LD006") || !strings.Contains(src, "@allow LD004") {
		t.Fatal("fixture changed; the replacements did not apply")
	}
	f := mustWrite(t, src, demoOpts())
	rungs := f.Controller.Programs[0].Routines[0].Rungs
	if len(rungs) != 2 {
		t.Fatalf("rungs = %+v", rungs)
	}
	for i, want := range []string{"P-101 pump seal-in", "LAH-101 high-level alarm"} {
		if got := rungs[i].Comment; got != want {
			t.Errorf("rung %d comment = %q, want %q", i, got, want)
		}
	}
}

// STRUCT EXTENDS: a Logix UDT has no inheritance, so the writer gives the
// extension the flat member list, base members first, and the member
// paths a program uses (P101.Speed, through a chain) resolve against it.
func TestStructExtendsIsFlatUDT(t *testing.T) {
	lib := `TYPE
  Motor : STRUCT
    Run   : BOOL;
    Speed : REAL;
  END_STRUCT;
  Pump : STRUCT EXTENDS Motor
    Flow : REAL;
  END_STRUCT;
  Skid : STRUCT EXTENDS Pump
    Level : DINT;
  END_STRUCT;
END_TYPE
`
	ladder := `PROGRAM P
VAR_EXTERNAL
    S1  : Skid;
    Out : BOOL;
END_VAR
LD
  RUNG r S1.Run GT(S1.Speed, 1.0) ( Out )
END_LD
END_PROGRAM
`
	f := mustWrite(t, ladder, Options{Libs: []string{lib}})
	var skid *l5x.DataType
	for _, d := range f.Controller.DataTypes {
		if d.Name == "Skid" {
			skid = d
		}
		if d.Name == "Pump" || d.Name == "Motor" {
			t.Errorf("only the types a tag uses are written, got %s", d.Name)
		}
	}
	if skid == nil {
		t.Fatalf("no Skid UDT in %+v", f.Controller.DataTypes)
	}
	var names []string
	for _, m := range skid.Members {
		names = append(names, m.Name)
	}
	if got := strings.Join(names, ","); got != "Run,Speed,Flow,Level" {
		t.Errorf("Skid members = %s, want Run,Speed,Flow,Level", got)
	}
	if rungs := f.Controller.Programs[0].Routines[0].Rungs; rungs[0].Text != "XIC(S1.Run)GT(S1.Speed,1.0)OTE(Out);" {
		t.Errorf("rung = %q", rungs[0].Text)
	}
}

// A STRUCT EXTENDS chain the writer cannot flatten is refused, never
// written as a UDT with members missing: a member repeating the base's, a
// missing base, a cycle. (The compiler refuses these first; the writer does
// not rely on that.)
func TestStructExtendsUnflattenableIsRefused(t *testing.T) {
	ladder := "PROGRAM P\nVAR_EXTERNAL\n  S1 : Pump;\n  Y : BOOL;\nEND_VAR\nLD\n  RUNG r S1.Run ( Y )\nEND_LD\nEND_PROGRAM\n"
	for name, lib := range map[string]string{
		"repeated member": "TYPE\n Motor : STRUCT\n  Run : BOOL;\n  Speed : REAL;\n END_STRUCT;\n Pump : STRUCT EXTENDS Motor\n  speed : DINT;\n END_STRUCT;\nEND_TYPE\n",
		"missing base":    "TYPE\n Pump : STRUCT EXTENDS Missing\n  Run : BOOL;\n END_STRUCT;\nEND_TYPE\n",
		"cycle":           "TYPE\n Motor : STRUCT EXTENDS Pump\n  Run : BOOL;\n END_STRUCT;\n Pump : STRUCT EXTENDS Motor\n  Flow : REAL;\n END_STRUCT;\nEND_TYPE\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, diags, err := Write(ladder, Options{Libs: []string{lib}})
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, d := range diags {
				if d.Rule == ruleType && strings.Contains(d.Message, "TYPE Pump") {
					found = true
				}
			}
			if !found {
				t.Errorf("want a %s refusal naming TYPE Pump, got %s", ruleType, joinDiags(diags))
			}
		})
	}
}

// #1713: a rung that ends on a call of a block with no VAR_OUTPUT passes
// the writer but fails the Studio 5000 build (RxCMP_E_AUDIT_OUTPUTS).
func TestRungEndingOnABlockWithNoOutputRefused(t *testing.T) {
	blk := func(outs string) string {
		return "FUNCTION_BLOCK Outer\nVAR_INPUT Go : BOOL; END_VAR\n" + outs + "VAR n : DINT; END_VAR\nLD\n RUNG r0 Go { n := 1 }\nEND_LD\nEND_FUNCTION_BLOCK\n"
	}
	prog := func(rung string) string {
		return "PROGRAM P\nVAR_EXTERNAL A : BOOL; B : BOOL; END_VAR\nVAR o : Outer; END_VAR\nLD\n" + rung + "\nEND_LD\nEND_PROGRAM\n"
	}
	cases := []struct {
		name, src string
		refused   bool
	}{
		{"alone", blk("") + prog("RUNG r0 o:Outer(Go := A)"), true},
		{"after a contact", blk("") + prog("RUNG r0 B o:Outer(Go := A)"), true},
		{"with a VAR_OUTPUT", blk("VAR_OUTPUT Q : BOOL; END_VAR\n") + prog("RUNG r0 o:Outer(Go := A)"), false},
		{"with a coil after", blk("") + prog("RUNG r0 o:Outer(Go := A) ( B )"), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			diags, err := Check(c.src)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			got := hasDiag(diags, ruleFBNoOutput, "VAR_OUTPUT")
			if got != c.refused {
				t.Errorf("refused = %v, want %v:\n%s", got, c.refused, joinDiags(diags))
			}
			if c.refused && !hasDiag(diags, ruleFBNoOutput, "or put a coil after") {
				t.Errorf("message lacks the coil fix:\n%s", joinDiags(diags))
			}
		})
	}
}

// A CTU call that leaves R out writes no Reset line: the member keeps what
// an earlier call put there, as nautilus's pin does. A counter nothing
// resets has the member's own 0, which is nautilus's R of FALSE, so no
// line is needed. An explicit R := FALSE is a statement and writes 0.
func TestCTULeftOutResetIsNotWritten(t *testing.T) {
	for _, c := range []struct {
		name, body string
		reset      []string // the Reset lines, in order
	}{
		{"never given", "c(CU := X, PV := 3);", nil},
		{"given FALSE", "c(CU := X, R := FALSE, PV := 3);", []string{"c.Reset := 0;"}},
		{"left out after a TRUE", "IF Z THEN c(CU := X, R := TRUE, PV := 3); ELSE c(CU := X, PV := 3); END_IF;", []string{"c.Reset := 1;"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, diags, err := WriteST("PROGRAM P\nVAR\n  X : BOOL; Z : BOOL; c : CTU;\nEND_VAR\n"+c.body+"\nEND_PROGRAM\n", Options{Controller: "C"})
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, joinDiags(diags))
			}
			f, err := l5x.Parse(doc)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, ln := range strings.Split(f.Controller.Programs[0].Routines[0].Text, "\n") {
				if ln = strings.TrimSpace(ln); strings.HasPrefix(ln, "c.Reset") {
					got = append(got, ln)
				}
			}
			if strings.Join(got, "|") != strings.Join(c.reset, "|") {
				t.Errorf("Reset lines %v, want %v\n%s", got, c.reset, f.Controller.Programs[0].Routines[0].Text)
			}
		})
	}
}
