package docs

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/reqs"
)

// A cell holding a pipe or a newline must not break the table row.
func TestCellsAreEscaped(t *testing.T) {
	f := &iolist.File{Signals: []iolist.Signal{{Signal: "A.B", Tag: "T", At: "M.0", Desc: "a | b\nc", Module: -1, Channel: -1}}}
	got := IOList(Project{Name: "p", IOList: f})
	if !strings.Contains(got, `a \| b c`) {
		t.Errorf("pipe/newline not escaped:\n%s", got)
	}
}

// Spares are listed and counted, and a row with no tag of its own takes the
// tag the resolved list gives it.
func TestSparesAndDerivedTags(t *testing.T) {
	f := &iolist.File{Signals: []iolist.Signal{
		{Signal: "P.Run", At: "M.0", Kind: "DI", Module: -1, Channel: -1},
		{At: "M.1", Spare: true, Kind: "DI", Module: -1, Channel: -1},
	}}
	got := IOList(Project{Name: "p", IOList: f, SignalTags: []string{"P_Run", ""}})
	for _, want := range []string{"| P.Run | P_Run |", "| (spare) |", "2 signals, 1 of them spare."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
}

// A dropped requirement is not in the spec; a child inherits its parent's
// kind and equipment; its tags and alarms are read from their own sources.
func TestSpecRequirements(t *testing.T) {
	rf, probs := reqs.Decode("r.yaml", []byte(`requirements:
  - { id: R1, title: Pumps, kind: sequence, equipment: [P1], text: Parent. }
  - { id: R1.1, title: Start, text: Starts at the level., tags: [Lvl], alarms: [HiAlm] }
  - { id: R2, title: Gone, text: Dropped one., dropped: "not wanted" }
`))
	if len(probs) > 0 {
		t.Fatal(probs)
	}
	got := Spec(Project{Name: "p", Reqs: rf,
		Tags:   []Tag{{Name: "Lvl", Role: "setpoint", Init: 60, Unit: "%"}},
		Alarms: []Alarm{{ID: "HiAlm", Name: "High level", Priority: "High", OnDelay: "5s"}}})
	for _, want := range []string{"### R1 Pumps", "#### R1.1 Start", "Kind: sequence. Equipment: P1.",
		"| Lvl | setpoint | 60 | % |", "| HiAlm | High level | High | 5s |"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "R2") || strings.Contains(got, "Dropped one") {
		t.Errorf("a dropped requirement is rendered:\n%s", got)
	}
}

// Alarms a rule generates are not silently dropped: the spec says how many
// rules there are, with or without listed alarms.
func TestSpecSaysRulesGenerateMoreAlarms(t *testing.T) {
	one := Spec(Project{Name: "p", AlarmRules: 1, Alarms: []Alarm{{ID: "A"}}})
	if !strings.Contains(one, "1 alarm rule generates further alarms that are not listed here.") {
		t.Errorf("no note for one rule:\n%s", one)
	}
	two := Spec(Project{Name: "p", AlarmRules: 2})
	if !strings.Contains(two, "2 alarm rules generate further alarms") {
		t.Errorf("no note for two rules, no listed alarms:\n%s", two)
	}
	if strings.Contains(Spec(Project{Name: "p"}), "not listed here") {
		t.Error("a note with no rules")
	}
}
