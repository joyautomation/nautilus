package deploy

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// testdata/aoilocals.L5X is a real upload from an Echo controller (v38) of
// aoiLocalsLD with T#5S and PV 1000, in Run: the parameter Lim is 7 in dly
// and 9 in o.inner, the running timer t2 has accumulated 43200 in both.
// The Decorated form of an instance lists its parameters only; the locals
// are in the packed L5K form alone (#1699).
const aoiLocalsLD = `FUNCTION_BLOCK Delay
VAR_INPUT Go : BOOL; Lim : DINT; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
VAR t1 : TON; t2 : TON; c1 : CTU; END_VAR
LD
  RUNG r0
    Go t1:TON(PT := @PT@) ( Q )
  RUNG r1
    /Go t2:TON(PT := T#1H)
  RUNG r2
    Go c1:CTU(PV := @PV@)
END_LD
END_FUNCTION_BLOCK

FUNCTION_BLOCK Outer
VAR_INPUT Go : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
VAR inner : Delay; END_VAR
LD
  RUNG r0
    inner:Delay(Go := Go, Lim := 9, Q => Q)
END_LD
END_FUNCTION_BLOCK

PROGRAM MainProgram
VAR_EXTERNAL A : BOOL; B : BOOL; END_VAR
VAR dly : Delay; o : Outer; END_VAR
LD
  RUNG r0
    dly:Delay(Go := A, Lim := 7, Q => B)
  RUNG r1
    o:Outer(Go := A)
END_LD
END_PROGRAM
`

func aoiLocalsSource(pt, pv string) string {
	return strings.NewReplacer("@PT@", pt, "@PV@", pv).Replace(aoiLocalsLD)
}

func aoiLocalsRunning(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "aoilocals.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// planAOI writes src, plans running's values into it and returns the plan
// and the project with them applied (raw).
func planAOI(t *testing.T, src string, running []byte) (*ValuePlan, []byte) {
	t.Helper()
	full, diags, err := writer.Write(src, writer.Options{
		Controller: "P1699Lab", PeriodMs: 100,
		Tags: map[string]string{"A": "BOOL", "B": "BOOL"},
	})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write: %v %v", err, diags)
	}
	gen, err := l5x.Parse(full)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PlanValues(gen, running)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := p.Apply(full)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l5x.Parse(merged); err != nil {
		t.Fatalf("the merged project does not parse: %v", err)
	}
	return p, merged
}

// tagData is the <Data> elements the document carries for a tag.
func tagData(t *testing.T, doc []byte, scope, name string) string {
	t.Helper()
	spans, err := tagSpans(doc)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range spans {
		if s.key == tagKey(scope, name) {
			return string(joinData(s.data))
		}
	}
	t.Fatalf("no tag %s/%s", scope, name)
	return ""
}

func has(list []string, prefix string) bool {
	for _, s := range list {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

// The same project as the controller runs: every instance kept whole,
// accumulators included. A preset compared in another spelling must not
// reset every instance on every download.
func TestKeepValuesKeepsAnUnchangedAOIInstanceWhole(t *testing.T) {
	p, merged := planAOI(t, aoiLocalsSource("T#5S", "1000"), aoiLocalsRunning(t))
	if len(p.Fresh) > 0 || len(p.Reset) > 0 || !has(p.Kept, "MainProgram.dly") || !has(p.Kept, "MainProgram.o") {
		t.Fatalf("plan: %s", p.Summary())
	}
	for _, n := range []string{"dly", "o"} {
		if d := tagData(t, merged, "MainProgram", n); !strings.Contains(d, "3600000,43200]") || !strings.Contains(d, `Format="Decorated"`) {
			t.Errorf("%s: the controller's data not kept whole:\n%s", n, d)
		}
	}
}

// #1699: a literal preset in the block's body changed. The instance keeps
// its parameters (Lim 7, not the project's 0), and its locals start at the
// new definition: no L5K copy of the old ones goes into the project. The
// nested instance (o's local inner) the same, through o.
func TestKeepValuesStartsAnAOIInstanceLocalsAtANewPreset(t *testing.T) {
	p, merged := planAOI(t, aoiLocalsSource("T#2S", "1000"), aoiLocalsRunning(t))
	want := []string{
		"MainProgram.dly: parameters kept, locals start at the new definition (Delay's local t1.PRE 5000 → 2000)",
		"MainProgram.o: parameters kept, locals start at the new definition (Delay's local t1.PRE 5000 → 2000)",
	}
	if strings.Join(p.Fresh, "|") != strings.Join(want, "|") || len(p.Reset) > 0 || has(p.Kept, "MainProgram.dly") || has(p.Kept, "MainProgram.o") {
		t.Fatalf("plan: %s\nfresh = %q", p.Summary(), p.Fresh)
	}
	if !strings.Contains(p.Summary(), "2 with their locals at the new definition (MainProgram.dly: parameters kept") {
		t.Errorf("summary = %s", p.Summary())
	}
	d := tagData(t, merged, "MainProgram", "dly")
	if strings.Contains(d, `Format="L5K"`) || strings.Contains(d, "5000") || !strings.Contains(d, `Name="Lim" DataType="DINT" Radix="Decimal" Value="7"`) {
		t.Errorf("dly data:\n%s", d)
	}
	if d := tagData(t, merged, "MainProgram", "o"); strings.Contains(d, `Format="L5K"`) || !strings.Contains(d, `DataType="Outer"`) {
		t.Errorf("o data:\n%s", d)
	}

	// A counter's preset as well, and both named.
	p, _ = planAOI(t, aoiLocalsSource("T#2S", "500"), aoiLocalsRunning(t))
	if !has(p.Fresh, "MainProgram.dly: parameters kept, locals start at the new definition (Delay's local t1.PRE 5000 → 2000; Delay's local c1.PRE 1000 → 500)") {
		t.Errorf("fresh = %q", p.Fresh)
	}
}

// The nested block has another name in the project. Its presets are compared
// with those of the block that stands there on the controller: a changed one
// starts o's locals at the definition, and the rename alone keeps o whole.
func TestKeepValuesOfARenamedNestedBlock(t *testing.T) {
	renamed := func(pt string) string { return strings.ReplaceAll(aoiLocalsSource(pt, "1000"), "Delay", "Slow") }
	p, merged := planAOI(t, renamed("T#2S"), aoiLocalsRunning(t))
	if want := "MainProgram.o: parameters kept, locals start at the new definition (Slow's local t1.PRE 5000 → 2000)"; strings.Join(p.Fresh, "|") != want {
		t.Errorf("fresh = %q, want %q; the plan: %s", p.Fresh, want, p.Summary())
	}
	if d := tagData(t, merged, "MainProgram", "o"); strings.Contains(d, `Format="L5K"`) || !strings.Contains(d, `DataType="Outer"`) {
		t.Errorf("o data:\n%s", d)
	}
	p, merged = planAOI(t, renamed("T#5S"), aoiLocalsRunning(t))
	if len(p.Fresh) > 0 || !has(p.Kept, "MainProgram.o") {
		t.Errorf("the rename alone: %s", p.Summary())
	}
	if d := tagData(t, merged, "MainProgram", "o"); !strings.Contains(d, "3600000,43200]") {
		t.Errorf("the rename alone: o not kept whole:\n%s", d)
	}
}

// A nested block is compared with the one in its place, not with the one of
// its name; a block in two places is said once, and one that holds itself
// through another ends.
func TestLocalPresetChangesOfNestedBlocks(t *testing.T) {
	block := func(name string, locals ...*l5x.Tag) *l5x.AddOnInstruction {
		return &l5x.AddOnInstruction{Name: name, LocalTags: locals}
	}
	tmr := func(pre int64) *l5x.Tag {
		return &l5x.Tag{Name: "t1", DataType: "TIMER", Value: map[string]any{"PRE": pre}}
	}
	in := func(name, typ string) *l5x.Tag { return &l5x.Tag{Name: name, DataType: typ} }
	file := func(a ...*l5x.AddOnInstruction) *l5x.File { return &l5x.File{Controller: &l5x.Controller{AOIs: a}} }
	for name, c := range map[string]struct {
		have, project *l5x.File
		want          string
	}{
		"another block, the controller has both": {
			file(block("Top", in("i", "A")), block("A", tmr(5000)), block("B", tmr(2000))),
			file(block("Top", in("i", "B")), block("B", tmr(2000))), "B's local t1.PRE 5000 → 2000"},
		"another block with the preset that ran": {
			file(block("Top", in("i", "A")), block("A", tmr(5000)), block("B", tmr(2000))),
			file(block("Top", in("i", "B")), block("B", tmr(5000))), ""},
		"two levels down": {
			file(block("Top", in("m", "Mid")), block("Mid", in("i", "A")), block("A", tmr(5000))),
			file(block("Top", in("m", "Mid2")), block("Mid2", in("i", "B")), block("B", tmr(2000))), "B's local t1.PRE 5000 → 2000"},
		"its own preset, then the nested one's": {
			file(block("Top", in("a", "A"), tmr(10)), block("A", tmr(5000))),
			file(block("Top", in("a", "A"), tmr(20)), block("A", tmr(2000))), "Top's local t1.PRE 10 → 20|A's local t1.PRE 5000 → 2000"},
		"twice the same block": {
			file(block("Top", in("i", "A"), in("j", "A")), block("A", tmr(5000))),
			file(block("Top", in("i", "B"), in("j", "B")), block("B", tmr(2000))), "B's local t1.PRE 5000 → 2000"},
		"one block where two stood": {
			file(block("Top", in("i", "B"), in("j", "A")), block("A", tmr(5000)), block("B", tmr(2000))),
			file(block("Top", in("i", "B"), in("j", "B")), block("B", tmr(2000))), "B's local t1.PRE 5000 → 2000"},
		"one changed block where two stood": {
			file(block("Top", in("i", "B"), in("j", "A")), block("A", tmr(5000)), block("B", tmr(5000))),
			file(block("Top", in("i", "B"), in("j", "B")), block("B", tmr(2000))), "B's local t1.PRE 5000 → 2000"},
		"in a circle": {
			file(block("Top", in("i", "A")), block("A", in("k", "Top"), tmr(5000))),
			file(block("Top", in("i", "A")), block("A", in("k", "Top"), tmr(2000))), "A's local t1.PRE 5000 → 2000"},
	} {
		if got := strings.Join(localPresetChanges(c.have, c.project, "Top"), "|"); got != c.want {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

// Without a Decorated form, or with one that lists a local, the locals
// cannot be left out: the instance is reset whole, and says why.
func TestKeepValuesResetsAnAOIInstanceItCannotSplit(t *testing.T) {
	run := aoiLocalsRunning(t)
	i := bytes.Index(run, []byte(`<Tag Name="dly"`))
	j := i + bytes.Index(run[i:], []byte(`</Tag>`))
	tag := string(run[i:j])

	noDecorated := tag[:strings.Index(tag, `<Data Format="Decorated">`)]
	withLocal := strings.Replace(tag, `<DataValueMember Name="Q"`, `<DataValueMember Name="c1" DataType="DINT" Value="0"/>
<DataValueMember Name="Q"`, 1)
	for name, form := range map[string]string{"no Decorated form": noDecorated, "a local in it": withLocal} {
		edited := append(append(append([]byte{}, run[:i]...), form...), run[j:]...)
		p, merged := planAOI(t, aoiLocalsSource("T#2S", "1000"), edited)
		want := "MainProgram.dly: its locals start at the new definition (Delay's local t1.PRE 5000 → 2000) and the controller's export does not carry its parameters apart from them"
		if !has(p.Reset, want) || has(p.Fresh, "MainProgram.dly") {
			t.Errorf("%s: reset = %q, fresh = %q", name, p.Reset, p.Fresh)
		}
		if d := tagData(t, merged, "MainProgram", "dly"); strings.Contains(d, "5000") || strings.Contains(d, "Value=\"7\"") {
			t.Errorf("%s: dly not the project's:\n%s", name, d)
		}
	}
}

// Only the presets are code. A local's other initial value is data, kept
// as any other value is.
func TestLocalPresetChangesIgnoresOtherLocalInits(t *testing.T) {
	file := func(pre int64, n int64) *l5x.File {
		return &l5x.File{Controller: &l5x.Controller{AOIs: []*l5x.AddOnInstruction{{
			Name: "Delay",
			LocalTags: []*l5x.Tag{
				{Name: "t1", DataType: "TIMER", Value: map[string]any{"PRE": pre, "ACC": int64(0)}},
				{Name: "n", DataType: "DINT", Value: n},
			},
		}}}}
	}
	if got := localPresetChanges(file(5000, 1), file(5000, 2), "Delay"); len(got) > 0 {
		t.Errorf("a DINT local's init counted: %q", got)
	}
	if got := localPresetChanges(file(5000, 1), file(2000, 1), "Delay"); strings.Join(got, "|") != "Delay's local t1.PRE 5000 → 2000" {
		t.Errorf("got %q", got)
	}
	if got := localPresetChanges(file(5000, 1), file(5000, 1), "TIMER"); got != nil {
		t.Errorf("not an AOI: %q", got)
	}
}

// The two-step build (a skeleton, then the program over it) gets the
// same data as the whole project: the instance in the program partial is
// Decorated only.
func TestKeepValuesSplitsAnAOIInstanceInTheTwoStepBuild(t *testing.T) {
	src := aoiLocalsSource("T#2S", "1000")
	opts := writer.Options{Controller: "P1699Lab", PeriodMs: 100, Tags: map[string]string{"A": "BOOL", "B": "BOOL"}}
	p, _ := planAOI(t, src, aoiLocalsRunning(t))
	program, _, err := writer.WriteProgramPartial("program.ld", src, opts)
	if err != nil {
		t.Fatal(err)
	}
	program, err = p.Apply(program)
	if err != nil {
		t.Fatal(err)
	}
	if d := tagData(t, program, "MainProgram", "dly"); strings.Contains(d, `Format="L5K"`) || !strings.Contains(d, `Name="Lim" DataType="DINT" Radix="Decimal" Value="7"`) {
		t.Errorf("program partial dly:\n%s", d)
	}
	skeleton, _, err := writer.WriteSkeleton("program.ld", src, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Apply(skeleton); err != nil {
		t.Fatal(err)
	}
}

// testdata/aoilocalarray.L5X is a real Echo upload of aoiLocalArrayLD
// with T#7S, downloaded with --reset-values: the local array's default
// and the instance's copy are [[0,5000,0],[0,7000,0],[0,0,0]], and the
// export spells the default as an Array of TIMER structures.
const aoiLocalArrayLD = `FUNCTION_BLOCK Delay
VAR_INPUT Go : BOOL; Lim : DINT; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
VAR ts : ARRAY [0..2] OF TON; END_VAR
LD
  RUNG r0
    Go ts[0]:TON(PT := T#5S) ( Q )
  RUNG r1
    Go ts[1]:TON(PT := @PT@)
END_LD
END_FUNCTION_BLOCK

PROGRAM MainProgram
VAR_EXTERNAL A : BOOL; B : BOOL; END_VAR
VAR dly : Delay; END_VAR
LD
  RUNG r0
    dly:Delay(Go := A, Lim := 7, Q => B)
END_LD
END_PROGRAM
`

// An array of timers as a block's local: its presets compare element by
// element. The writer once spelled its default as one structure, which
// read as one preset against the controller's three (and which Studio
// refused to import).
func TestKeepValuesComparesALocalTimerArrayByElement(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "aoilocalarray.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := planAOI(t, strings.Replace(aoiLocalArrayLD, "@PT@", "T#7S", 1), b)
	if len(p.Fresh) > 0 || len(p.Reset) > 0 || !has(p.Kept, "MainProgram.dly") {
		t.Errorf("unchanged: %s", p.Summary())
	}
	p, _ = planAOI(t, strings.Replace(aoiLocalArrayLD, "@PT@", "T#9S", 1), b)
	if !has(p.Fresh, "MainProgram.dly: parameters kept, locals start at the new definition (Delay's local ts[1].PRE 7000 → 9000)") {
		t.Errorf("changed: %s", p.Summary())
	}
}
