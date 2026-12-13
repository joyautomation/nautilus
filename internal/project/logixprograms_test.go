package project

import (
	"strings"
	"testing"
	"time"
)

// target.logix.programs against the tasks: a file the record names and no
// task runs must be marked unscheduled, a task file must be in the record,
// and anything else the record cannot mean is a problem, never inferred.
func TestLogixProgramsProblems(t *testing.T) {
	ms := Duration(10 * time.Millisecond)
	tasks := []TaskConfig{{Program: "P_A.ld", Scan: ms}, {Program: "P_B.st", Scan: ms}}
	good := func() *LogixTarget {
		return &LogixTarget{Task: "MainTask", Programs: []LogixProgram{{
			Name: "P", Main: "MainRoutine",
			Dispatcher: &LogixDispatcher{Sheets: 2},
			Routines: []LogixRoutine{
				{Name: "A", File: "P_A.ld", At: &LogixAt{Sheet: 1, X: 80, Y: 40}},
				{Name: "B", File: "./P_B.st"},
				{Name: "C", File: "P_C.fbd", Unscheduled: true},
			},
		}}}
	}
	if probs := good().ProgramProblems(tasks, nil); len(probs) != 0 {
		t.Fatalf("a good record has problems: %v", probs)
	}
	cases := map[string]struct {
		edit  func(*LogixTarget, *[]TaskConfig)
		wants string
	}{
		"file in no task": {func(l *LogixTarget, _ *[]TaskConfig) { l.Programs[0].Routines[2].Unscheduled = false }, "is in no task"},
		"unscheduled but a task": {func(l *LogixTarget, ts *[]TaskConfig) {
			*ts = append(*ts, TaskConfig{Program: "P_C.fbd", Scan: ms})
		}, "marked unscheduled"},
		"task not in record": {func(_ *LogixTarget, ts *[]TaskConfig) { *ts = append(*ts, TaskConfig{Program: "X.ld", Scan: ms}) }, "task X.ld is no routine"},
		"two rates":          {func(_ *LogixTarget, ts *[]TaskConfig) { (*ts)[1].Scan = Duration(time.Second) }, "at one rate"},
		"program: as well":   {func(l *LogixTarget, _ *[]TaskConfig) { l.Program = "P" }, "program: and routine:"},
		"main has a file":    {func(l *LogixTarget, _ *[]TaskConfig) { l.Programs[0].Main = "A" }, "remove dispatcher:"},
		"main is nothing": {func(l *LogixTarget, _ *[]TaskConfig) {
			l.Programs[0].Dispatcher = nil
			l.Programs[0].Routines[0].At = nil
		}, "is none of its routines"},
		"at: without dispatch": {func(l *LogixTarget, _ *[]TaskConfig) { l.Programs[0].Main = "A"; l.Programs[0].Dispatcher = nil }, "has at:"},
		"at: off the sheets":   {func(l *LogixTarget, _ *[]TaskConfig) { l.Programs[0].Routines[0].At.Sheet = 3 }, "not a sheet"},
		"routine twice":        {func(l *LogixTarget, _ *[]TaskConfig) { l.Programs[0].Routines[1].Name = "a" }, "listed twice"},
		"file twice": {func(l *LogixTarget, _ *[]TaskConfig) {
			l.Programs = append(l.Programs, LogixProgram{Name: "Q", Main: "Z", Routines: []LogixRoutine{{Name: "Z", File: "P_A.ld"}}})
		}, "also a routine of program P"},
		"programs out of order": {func(l *LogixTarget, ts *[]TaskConfig) {
			l.Programs = append([]LogixProgram{{Name: "Q", Main: "Z", Routines: []LogixRoutine{{Name: "Z", File: "Q_Z.ld"}}}}, l.Programs...)
			*ts = append(*ts, TaskConfig{Program: "Q_Z.ld", Scan: ms})
		}, "in that order"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			l, ts := good(), append([]TaskConfig(nil), tasks...)
			c.edit(l, &ts)
			probs := strings.Join(l.ProgramProblems(ts, nil), "\n")
			if !strings.Contains(probs, c.wants) {
				t.Errorf("want a problem saying %q, got:\n%s", c.wants, probs)
			}
		})
	}
}

// A tag marked as a program's own names a program of the record, and is
// named <Program>_<Tag>.
func TestLogixProgramTagMarks(t *testing.T) {
	l := &LogixTarget{Programs: []LogixProgram{{Name: "Line", Main: "A", Routines: []LogixRoutine{{Name: "A", File: "A.ld"}}}}}
	tasks := []TaskConfig{{Program: "A.ld"}}
	tag := func(name, prog string) TagConfig {
		return TagConfig{Name: name, Logix: &LogixTagConfig{Program: prog}}
	}
	if probs := l.ProgramProblems(tasks, []TagConfig{tag("Line_Shared", "Line"), tag("LINE_x", "line")}); len(probs) != 0 {
		t.Fatalf("good marks have problems: %v", probs)
	}
	for _, c := range []struct {
		tg    TagConfig
		wants string
	}{
		{tag("Line_Shared", "Other"), "not a program of target.logix.programs"},
		{tag("Shared", "Line"), "is named Line_<Tag>"},
		{tag("Line_", "Line"), "is named Line_<Tag>"},
	} {
		probs := strings.Join(l.ProgramProblems(tasks, []TagConfig{c.tg}), "\n")
		if !strings.Contains(probs, c.wants) {
			t.Errorf("%s: want %q, got %q", c.tg.Name, c.wants, probs)
		}
	}
	// Without a record, a mark has nothing to name.
	var none *LogixTarget
	if probs := none.ProgramProblems(tasks, []TagConfig{tag("Line_Shared", "Line")}); len(probs) != 1 {
		t.Errorf("a mark with no record should be one problem, got %v", probs)
	}
}
