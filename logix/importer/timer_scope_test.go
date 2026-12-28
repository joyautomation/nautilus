package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// twoPrograms is miniL5X with a second program, Other: mainLocal and
// otherLocal give either program its own TIMER t.
func twoPrograms(mainLocal, otherLocal bool, otherRung string, mainRungs ...string) []byte {
	const local = `<Tags><Tag Name="t" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"></Tag></Tags>`
	tags := func(own bool) string {
		if own {
			return local
		}
		return "<Tags/>"
	}
	doc := string(miniL5X([]string{"a:BOOL", "t:TIMER=1000"}, mainRungs...))
	doc = strings.Replace(doc, `UseAsFolder="false">`+"\n<Tags/>", `UseAsFolder="false">`+"\n"+tags(mainLocal), 1)
	other := `<Program Name="Other" TestEdits="false" MainRoutineName="MainRoutine" Disabled="false" UseAsFolder="false">` + "\n" + tags(otherLocal) +
		"\n<Routines>\n<Routine Name=\"MainRoutine\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[" + otherRung +
		"]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>\n</Routines>\n</Program>\n"
	doc = strings.Replace(doc, "</Programs>", other+"</Programs>", 1)
	return []byte(strings.Replace(doc, `<ScheduledProgram Name="Main"/>`, `<ScheduledProgram Name="Main"/><ScheduledProgram Name="Other"/>`, 1))
}

// A timer one program runs does not stop another program writing its own
// timer of the same name (#1568).
func TestRunningTimerIsScopedToItsProgram(t *testing.T) {
	const run, write = "XIC(a)TON(t,?,?);", "XIC(a)MOVE(5000,t.PRE);"
	for _, c := range []struct {
		name                  string
		mainLocal, otherLocal bool
		refused               bool
	}{
		{"each its own", true, true, false},
		{"other writes its own, main runs the controller's", false, true, false},
		{"other writes the controller's, main runs its own", true, false, false},
		{"both the controller's", false, false, true},
	} {
		p := mustImport(t, twoPrograms(c.mainLocal, c.otherLocal, write, run))
		got := strings.Contains(fmt.Sprint(p.Notes), "written while a TON/TOF runs t")
		if got != c.refused {
			t.Errorf("%s: refused = %v, want %v: %v", c.name, got, c.refused, p.Notes)
		}
	}
	p := mustImport(t, twoPrograms(true, true, write, run, "XIC(a)MOVE(0,t.ACC);"))
	if s := fmt.Sprint(p.Notes); !strings.Contains(s, "written while a TON/TOF runs t") {
		t.Errorf("a program writing its own timer that it runs: %s", s)
	}
}

// An Add-On Instruction's own timer is its alone; one it runs through a
// parameter is a caller's, so it counts for every timer of that name.
func TestRunningTimerInAnAOI(t *testing.T) {
	ton := []*l5x.Routine{{Name: "Logic", Type: "RLL", Rungs: []l5x.Rung{{Text: "TON(own,?,?)TON(given,?,?);"}}}}
	run := timersRun(&l5x.File{Controller: &l5x.Controller{AOIs: []*l5x.AddOnInstruction{{
		Name: "Delay", Routines: ton,
		LocalTags:  []*l5x.Tag{{Name: "own", DataType: "TIMER"}},
		Parameters: []l5x.Parameter{{Name: "Given", DataType: "TIMER", Usage: "InOut"}},
	}}}})
	im := &importer{timerRun: run}
	in := func(owner string, local ...string) *routine {
		sc := &scope{owner: owner, local: map[string]*l5x.Tag{}}
		for _, n := range local {
			sc.local[n] = &l5x.Tag{Name: n, DataType: "TIMER"}
		}
		return &routine{im: im, sc: sc}
	}
	for _, c := range []struct {
		rt   *routine
		base string
		want bool
	}{
		{in("AOI:Delay", "own"), "own", true},
		{in("Main/R"), "own", false},
		{in("Main/R", "own"), "own", false},
		{in("Main/R"), "given", true},
		{in("Main/R", "given"), "Given", true},
	} {
		if got := c.rt.timerRuns(c.base); got != c.want {
			t.Errorf("%s %s (local %d): %v, want %v", c.rt.sc.owner, c.base, len(c.rt.sc.local), got, c.want)
		}
	}
}
