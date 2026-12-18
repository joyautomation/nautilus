package l5x

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A setpoint change is not logic drift; a rung change is.
func TestLogicIgnoresValues(t *testing.T) {
	a, b := LogicOf(load(t, "demoline.L5X")), LogicOf(load(t, "demoline.v80.L5X"))
	if d := LogicDiff(a, b); len(d) != 0 {
		t.Errorf("a setpoint change reported as logic drift: %v", d)
	}
}

func TestLogicDiffNamesTheChange(t *testing.T) {
	src := string(mustRead(t, "demoline.L5X"))
	edited := strings.Replace(src, "XIO(StopPB)OTE(RunCmd);", "XIO(StopPB)XIO(HiLevelAlm)OTE(RunCmd);", 1)
	edited = strings.Replace(edited, `<Tag Name="StartPB" TagType="Base" DataType="BOOL"`, `<Tag Name="StartPB" TagType="Base" DataType="DINT"`, 1)
	f, err := Parse([]byte(edited))
	if err != nil {
		t.Fatal(err)
	}
	d := LogicDiff(LogicOf(load(t, "demoline.L5X")), LogicOf(f))
	joined := strings.Join(d, "\n")
	for _, want := range []string{"tag MainProgram.StartPB: BOOL vs DINT", "routine MainProgram/MainRoutine rung 0:", "XIO(HiLevelAlm)"} {
		if !strings.Contains(joined, want) {
			t.Errorf("diff lacks %q:\n%s", want, joined)
		}
	}
	if len(d) != 2 {
		t.Errorf("%d differences, want 2:\n%s", len(d), joined)
	}
}

func mustRead(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An alias is its target (#1700). Every form here was exported by a
// controller: the I/O points by the project in ioline.L5X (a ControlLogix
// rack and a POINT I/O adapter), the tag, bit, member and element forms
// by an Echo 5380 (v38) on 2026-12-03, each spelled as the writer wrote
// it. A retarget, and an alias turned base tag or back, are differences;
// the same target spaced or cased otherwise is not.
func TestLogicDiffSeesAnAliasRetarget(t *testing.T) {
	src := string(mustRead(t, "ioline.L5X"))
	base := LogicOf(load(t, "ioline.L5X"))
	alias := func(name, target string) string {
		return `<Tag Name="` + name + `" TagType="Alias" Radix="Decimal" AliasFor="` + target + `" ExternalAccess="Read/Write" OpcUaAccess="None"/>` + "\n"
	}
	// Echo's forms, added to the export's controller tags.
	echo := alias("A_Tag", "SrcBool") + alias("A_Bit", "SrcDint.5") + alias("A_Member", "Status.Mode") + alias("A_Elem", "Levels[2]")
	with := func(t *testing.T, s string) *Logic {
		t.Helper()
		i := strings.Index(s, `<Tag Name="FlowSw"`)
		f, err := Parse([]byte(s[:i] + echo + s[i:]))
		if err != nil {
			t.Fatal(err)
		}
		return LogicOf(f)
	}
	ref := with(t, src)
	if got := ref.Tags["/StartPB"]; got != "alias of Local:1:I.Data.0" {
		t.Fatalf("StartPB's shape = %q", got)
	}
	for _, c := range []struct {
		name, from, to string
		diff           string // "" for none
	}{
		{"unchanged", "", "", ""},
		{"an I/O point retargeted", `AliasFor="Local:1:I.Data.0"`, `AliasFor="Local:1:I.Data.2"`, "tag StartPB: alias of Local:1:I.Data.0 vs alias of Local:1:I.Data.2"},
		{"an adapter point retargeted", `AliasFor="Remote1:1:I.Data.0"`, `AliasFor="Remote1:1:I.Data.1"`, "tag FlowSw: alias of Remote1:1:I.Data.0 vs alias of Remote1:1:I.Data.1"},
		{"an I/O point cased and spaced otherwise", `AliasFor="Local:1:I.Data.0"`, `AliasFor="local:1: i.data.0 "`, ""},
		{"an alias turned base tag", `<Tag Name="StopPB" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.1"`, `<Tag Name="StopPB" TagType="Base" DataType="BOOL" Radix="Decimal"`, "tag StopPB: alias of Local:1:I.Data.1 vs BOOL"},
	} {
		d := LogicDiff(ref, with(t, strings.Replace(src, c.from, c.to, 1)))
		switch {
		case c.diff == "" && len(d) != 0:
			t.Errorf("%s: %v, want no difference", c.name, d)
		case c.diff != "" && (len(d) != 1 || d[0] != c.diff):
			t.Errorf("%s: %v, want %q", c.name, d, c.diff)
		}
	}
	// Echo's forms: a retarget of each is a difference, the same text not.
	for _, target := range []string{"SrcBool", "SrcDint.5", "Status.Mode", "Levels[2]"} {
		moved := strings.Replace(echo, `"`+target+`"`, `"`+target+`X"`, 1)
		i := strings.Index(src, `<Tag Name="FlowSw"`)
		f, err := Parse([]byte(src[:i] + moved + src[i:]))
		if err != nil {
			t.Fatal(err)
		}
		if d := LogicDiff(ref, LogicOf(f)); len(d) != 1 || !strings.Contains(d[0], "alias of "+target+" vs alias of "+target+"X") {
			t.Errorf("%s retargeted: %v", target, d)
		}
	}
	// A base tag turned alias, the other way round.
	wasBase := with(t, strings.Replace(src, `<Tag Name="StopPB" TagType="Alias" Radix="Decimal" AliasFor="Local:1:I.Data.1"`, `<Tag Name="StopPB" TagType="Base" DataType="BOOL" Radix="Decimal"`, 1))
	if d := LogicDiff(wasBase, ref); len(d) != 1 || d[0] != "tag StopPB: BOOL vs alias of Local:1:I.Data.1" {
		t.Errorf("a base tag turned alias: %v", d)
	}
	if d := LogicDiff(ref, base); len(d) != 4 {
		t.Errorf("Echo's four aliases removed: %v, want 4 differences", d)
	}
}

// A routine with one rung on one side says "1 rung", never "1 rungs".
func TestLogicDiffRungCountPlural(t *testing.T) {
	mk := func(n int) *Logic {
		r := &RoutineLogic{Type: "RLL"}
		for i := 0; i < n; i++ {
			r.Rungs = append(r.Rungs, Rung{Text: "XIC(a)OTE(b);"})
		}
		return &Logic{Routines: map[string]*RoutineLogic{"P/R": r}}
	}
	d := strings.Join(LogicDiff(mk(1), mk(2)), "\n")
	if !strings.Contains(d, "routine P/R: 1 rung vs 2") || strings.Contains(d, "1 rungs") {
		t.Errorf("want \"1 rung vs 2\", got:\n%s", d)
	}
	if d := strings.Join(LogicDiff(mk(3), mk(2)), "\n"); !strings.Contains(d, "3 rungs vs 2") {
		t.Errorf("got:\n%s", d)
	}
}
