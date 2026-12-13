package writer

import (
	"fmt"
	"sort"
	"strings"
)

// The schedule of a Logix program made of several nautilus programs
// (target.logix.programs): its task, the programs the task runs in order,
// each program's main routine, and the main routine itself when it only
// calls the others (a dispatcher: an FBD sheet of JSRs, no file of its
// own). A routine with a file is written by its own writer; the schedule
// is the rest of the program, which no routine's writer can say.
//
// The calls run in the order the manifest's tasks: list gives. Logix runs
// a sheet's unwired JSRs left to right, by X (measured on Echo; see
// logix/importer dispatchOrder), sheet by sheet. The places the import
// found are kept when they still give that order; otherwise every call is
// drawn again, left to right on sheet 1, and Warn says so.

// Schedule is one Logix task and the programs it runs.
type Schedule struct {
	Controller string
	Task       string
	// PeriodMs makes the task PERIODIC at this rate; 0 is CONTINUOUS.
	PeriodMs int
	Programs []ScheduledProgram
	// Side: the side program (side.go) runs after the programs.
	Side bool
	// Warn takes what the schedule writes differently from the import.
	Warn func(string)
}

// ScheduledProgram is one program of the task.
type ScheduledProgram struct {
	Name, Main string
	// Dispatcher is the generated main routine; nil when the main routine
	// is one with a file.
	Dispatcher *Dispatcher
}

// Dispatcher is a main routine of JSRs alone.
type Dispatcher struct {
	// SheetSize and SheetOrientation are the FBDContent's, as imported;
	// empty is Studio's default (Letter, Landscape).
	SheetSize, SheetOrientation string
	// Sheets is the sheet count (at least the last call's sheet).
	Sheets int
	// Descriptions are sheet descriptions by sheet number.
	Descriptions map[int]string
	// TextBoxes are the comments drawn on the sheets.
	TextBoxes []TextBox
	// Calls are the routines it calls, in run order.
	Calls []DispatchCall
}

// TextBox is a comment on a dispatcher's sheet.
type TextBox struct {
	Sheet, X, Y int
	Text        string
}

// DispatchCall is one JSR: its routine and, when the import recorded it,
// where it was drawn.
type DispatchCall struct {
	Routine string
	// At is nil when the call has no recorded place.
	At *Place
}

// Place is a place on an FBD sheet.
type Place struct{ Sheet, X, Y int }

// WriteSchedule writes the schedule as an L5X document: the controller,
// the task and each program with its main routine name, and a dispatcher
// routine where there is one. It carries no tags and no other routine.
func WriteSchedule(s Schedule) []byte {
	var b strings.Builder
	w := func(format string, a ...any) {
		fmt.Fprintf(&b, format, a...)
		b.WriteByte('\n')
	}
	w(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>`)
	w(`<RSLogix5000Content SchemaRevision="1.0" TargetName="%s" TargetType="Controller" ContainsContext="false" Owner="nautilus" ExportDate="(pinned)">`, attr(s.Controller))
	w(`<Controller Use="Target" Name="%s">`, attr(s.Controller))
	w(`<Programs>`)
	for _, p := range s.Programs {
		w(`<Program Name="%s" TestEdits="false" MainRoutineName="%s" Disabled="false" UseAsFolder="false">`, attr(p.Name), attr(p.Main))
		if d := p.Dispatcher; d != nil {
			w(`<Routines>`)
			w(`<Routine Name="%s" Type="FBD">`, attr(p.Main))
			writeDispatcher(w, d, s.Warn, p.Name)
			w(`</Routine>`)
			w(`</Routines>`)
		}
		w(`</Program>`)
	}
	w(`</Programs>`)
	w(`<Tasks>`)
	if s.PeriodMs > 0 {
		w(`<Task Name="%s" Type="PERIODIC" Rate="%d" Priority="10" Watchdog="500" DisableUpdateOutputs="false" InhibitTask="false">`, attr(s.Task), s.PeriodMs)
	} else {
		w(`<Task Name="%s" Type="CONTINUOUS" Priority="10" Watchdog="500" DisableUpdateOutputs="false" InhibitTask="false">`, attr(s.Task))
	}
	w(`<ScheduledPrograms>`)
	for _, p := range s.Programs {
		w(`<ScheduledProgram Name="%s"/>`, attr(p.Name))
	}
	if s.Side {
		w(`<ScheduledProgram Name="%s"/>`, SideProgram)
	}
	w(`</ScheduledPrograms>`)
	w(`</Task>`)
	w(`</Tasks>`)
	w(`</Controller>`)
	w(`</RSLogix5000Content>`)
	return []byte(b.String())
}

// writeDispatcher writes the FBDContent of a main routine of JSRs.
func writeDispatcher(w func(string, ...any), d *Dispatcher, warn func(string), program string) {
	places := dispatchPlaces(d.Calls)
	if places == nil {
		places = make([]Place, len(d.Calls))
		for i := range d.Calls {
			places[i] = Place{Sheet: 1, X: 100 + 200*i, Y: 100}
		}
		if warn != nil && len(d.Calls) > 0 {
			warn(fmt.Sprintf("program %s: the main routine's calls are drawn again, left to right on sheet 1, in the order of tasks: (the places the import recorded give another order, or some have none)", program))
		}
	}
	sheets := d.Sheets
	for _, p := range places {
		if p.Sheet > sheets {
			sheets = p.Sheet
		}
	}
	if sheets < 1 {
		sheets = 1
	}
	size, orient := d.SheetSize, d.SheetOrientation
	if size == "" {
		size = "Letter - 8.5 x 11 in"
	}
	if orient == "" {
		orient = "Landscape"
	}
	w(`<FBDContent SheetSize="%s" SheetOrientation="%s">`, attr(size), attr(orient))
	id := 0
	for n := 1; n <= sheets; n++ {
		var on []int
		for i, p := range places {
			if p.Sheet == n {
				on = append(on, i)
			}
		}
		desc := d.Descriptions[n]
		var boxes []TextBox
		for _, tb := range d.TextBoxes {
			if tb.Sheet == n {
				boxes = append(boxes, tb)
			}
		}
		if len(on) == 0 && desc == "" && len(boxes) == 0 {
			w(`<Sheet Number="%d"/>`, n)
			continue
		}
		w(`<Sheet Number="%d">`, n)
		if desc != "" {
			w(`<Description>`)
			w(`%s`, cdata(desc))
			w(`</Description>`)
		}
		for _, i := range on {
			w(`<JSR ID="%d" X="%d" Y="%d" Routine="%s"/>`, id, places[i].X, places[i].Y, attr(d.Calls[i].Routine))
			id++
		}
		for _, tb := range boxes {
			w(`<TextBox ID="%d" X="%d" Y="%d" Width="0">`, id, tb.X, tb.Y)
			w(`<Text>`)
			w(`%s`, cdata(tb.Text))
			w(`</Text>`)
			w(`</TextBox>`)
			id++
		}
		w(`</Sheet>`)
	}
	w(`</FBDContent>`)
}

// dispatchPlaces is the recorded places of the calls, when every call has
// one and Logix's order of them (sheet, then X, then Y, as the import
// read it) is the calls' order; nil otherwise.
func dispatchPlaces(calls []DispatchCall) []Place {
	places := make([]Place, len(calls))
	idx := make([]int, len(calls))
	for i, c := range calls {
		if c.At == nil {
			return nil
		}
		places[i], idx[i] = *c.At, i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		p, q := places[idx[a]], places[idx[b]]
		if p.Sheet != q.Sheet {
			return p.Sheet < q.Sheet
		}
		if p.X != q.X {
			return p.X < q.X
		}
		return p.Y < q.Y
	})
	for i, j := range idx {
		if i != j {
			return nil
		}
	}
	return places
}
