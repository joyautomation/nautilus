package deploy

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A task that differs is blamed on a source-protected program only when the
// upload schedules exactly that program and the project does not; any other
// difference of the task is still said.
func TestProtectedProgramBlamedOnlyForItsOwnTaskDifference(t *testing.T) {
	uf := func(progs []string, hidden ...string) *l5x.File {
		c := &l5x.Controller{Tasks: []*l5x.Task{{Name: "MainTask", Programs: progs}}}
		for _, h := range hidden {
			c.EncodedPrograms = append(c.EncodedPrograms, &l5x.EncodedProgram{Name: h})
		}
		return &l5x.File{Controller: c}
	}
	item := func(extra ...string) OntoItem {
		return OntoItem{Name: "task MainTask", Details: extra}
	}
	for name, c := range map[string]struct {
		f         *l5x.File
		it        OntoItem
		hid, rest []string
	}{
		"a longer name differs": {uf([]string{"Line", "Pump2"}, "Pump"), item("scheduled programs, in order: upload [Line Pump2], project [Line]"),
			nil, []string{"scheduled programs, in order: upload [Line Pump2], project [Line]"}},
		"only the program": {uf([]string{"Line", "Pump"}, "pump"), item("scheduled programs, in order: upload [Line Pump], project [Line]"), []string{"Pump"}, nil},
		"and a rate": {uf([]string{"Line", "Pump"}, "Pump"), item("rate: upload 10ms, project 20ms", "scheduled programs, in order: upload [Line Pump], project [Line]"),
			[]string{"Pump"}, []string{"rate: upload 10ms, project 20ms"}},
		"and a program the project added": {uf([]string{"Line", "Pump"}, "Pump"), item("scheduled programs, in order: upload [Line Pump], project [Line Extra]"),
			[]string{"Pump"}, []string{"scheduled programs, in order: upload [Line], project [Line Extra]"}},
		"in both, another order": {uf([]string{"Line", "Pump"}, "Pump"), item("scheduled programs, in order: upload [Line Pump], project [Pump Line]"),
			nil, []string{"scheduled programs, in order: upload [Line Pump], project [Pump Line]"}},
		"two": {uf([]string{"Line", "Pump", "Fan"}, "Pump", "Fan"), item("scheduled programs, in order: upload [Line Pump Fan], project [Line]"), []string{"Pump", "Fan"}, nil},
	} {
		hid, rest := protectedIn(c.f, c.it)
		if !reflect.DeepEqual(hid, c.hid) || !reflect.DeepEqual(rest, c.rest) {
			t.Errorf("%s: blamed %v, left %v; want %v, %v", name, hid, rest, c.hid, c.rest)
		}
	}
	out := downloadRefusals(&OntoPlan{Differing: []OntoItem{item("rate: upload 10ms, project 20ms", "scheduled programs, in order: upload [Line Pump], project [Line]")}}, uf([]string{"Line", "Pump"}, "Pump"), nil)
	if len(out) < 2 || !strings.Contains(out[0], "source-protected program Pump") || !strings.Contains(out[1], "rate: upload 10ms") {
		t.Errorf("both are said: %v", out)
	}
}
