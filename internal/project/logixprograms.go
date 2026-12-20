package project

import (
	"fmt"
	"path"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// One Logix program, several nautilus programs (target.logix.programs).
//
// A Logix program holds several routines that share its tags, and a main
// routine the task runs, which calls the others. A nautilus program is one
// file, so `naut logix import` makes one program file per routine. The
// record says which files are which Logix program's routines, so the
// write-back gives back that one program: its routines, its main routine
// and its own tags, in its one task (target.logix.task).
//
// The call order is the tasks: list. It is the one place the order is
// kept: moving a task entry reorders the routine calls. A routine with a
// file and no task is one the main routine never calls; the record says
// so (unscheduled: true), and a mismatch either way is a problem, never
// inferred.
//
// A main routine that only calls the others (Studio's FBD sheet of JSRs)
// has no file: dispatcher: describes it, and the writer draws it again
// from the record and the task order.

// LogixProgram is one target.logix.programs entry.
type LogixProgram struct {
	// Name is the Logix program's name.
	Name string `yaml:"name"`
	// Main is its main routine: a routine below, or, with Dispatcher, the
	// routine the writer generates.
	Main string `yaml:"main"`
	// Dispatcher is set when the main routine only calls the others.
	Dispatcher *LogixDispatcher `yaml:"dispatcher"`
	// Routines are the program's routines with a file.
	Routines []LogixRoutine `yaml:"routines"`
	// Protected are the program's source-protected routines: nothing but
	// Logix reads them, so they have no file, and a write onto an upload
	// keeps them as the controller has them. The main routine may be one.
	Protected []string `yaml:"protected"`
}

// LogixDispatcher is the FBD main routine that only calls the program's
// routines, one JSR each, as the import found it: how many sheets it had
// and their descriptions, so the writer gives back the same sheets.
type LogixDispatcher struct {
	// Sheets is the routine's sheet count; 0 is 1.
	Sheets int `yaml:"sheets"`
	// SheetDescriptions are the sheets' descriptions, by sheet number.
	SheetDescriptions []LogixSheetText `yaml:"sheet-descriptions"`
	// SheetSize and SheetOrientation are the routine's page setup, as
	// Studio wrote it ("Tabloid - 11 x 17 in", "Landscape"); empty is
	// Studio's default.
	SheetSize        string `yaml:"sheet-size"`
	SheetOrientation string `yaml:"sheet-orientation"`
	// TextBoxes are the comments drawn on its sheets.
	TextBoxes []LogixTextBox `yaml:"text-boxes"`
}

// LogixTextBox is one text box of a dispatcher: its sheet, place and text.
type LogixTextBox struct {
	Sheet int    `yaml:"sheet"`
	X     int    `yaml:"x"`
	Y     int    `yaml:"y"`
	Text  string `yaml:"text"`
}

// LogixSheetText is one sheet's description.
type LogixSheetText struct {
	Sheet int    `yaml:"sheet"`
	Text  string `yaml:"text"`
}

// LogixRoutine is one routine of a LogixProgram and its file.
type LogixRoutine struct {
	Name string `yaml:"name"`
	File string `yaml:"file"`
	// Unscheduled marks a routine the main routine never calls: its file
	// is in no task.
	Unscheduled bool `yaml:"unscheduled"`
	// At is where the dispatcher draws the routine's JSR, as imported.
	At *LogixAt `yaml:"at"`
}

// LogixAt is a place on an FBD sheet.
type LogixAt struct {
	Sheet int `yaml:"sheet"`
	X     int `yaml:"x"`
	Y     int `yaml:"y"`
}

// ProgramOf is the record's program and routine for a task's file, nil
// when the record does not name it.
func (t *LogixTarget) ProgramOf(file string) (*LogixProgram, *LogixRoutine) {
	if t == nil {
		return nil, nil
	}
	f := path.Clean(file)
	for i := range t.Programs {
		p := &t.Programs[i]
		for j := range p.Routines {
			if path.Clean(p.Routines[j].File) == f {
				return p, &p.Routines[j]
			}
		}
	}
	return nil, nil
}

// ProgramProblems is what is wrong with target.logix.programs against the
// manifest's tasks and tags, one sentence each; nil without a record.
// `naut check` reports each as an error, and the Logix commands refuse a
// project with any (loading stays lenient, so an editor keeps the tags
// while the record is being typed).
func (t *LogixTarget) ProgramProblems(tasks []TaskConfig, tags []TagConfig) []string {
	out := t.programTagProblems(tags)
	if t == nil {
		return out
	}
	out = append(out, sameTagProblems(tags)...)
	if len(t.Programs) == 0 {
		return out
	}
	add := func(f string, a ...any) { out = append(out, "target.logix.programs: "+fmt.Sprintf(f, a...)) }
	if t.Program != "" || t.Routine != "" {
		add("give the program's names in programs: only; program: and routine: are for a project of one routine")
	}
	inTask := map[string]int{} // cleaned file -> task index
	for i, tk := range tasks {
		inTask[path.Clean(tk.Program)] = i
	}
	owner := map[string]int{} // cleaned file -> program index
	progNames := map[string]bool{}
	for pi, p := range t.Programs {
		if p.Name == "" {
			add("entry %d has no name", pi+1)
			continue
		}
		if progNames[strings.ToLower(p.Name)] {
			add("program %s is listed twice", p.Name)
		}
		progNames[strings.ToLower(p.Name)] = true
		if p.Main == "" {
			add("program %s names no main routine", p.Name)
		}
		if len(p.Routines) == 0 && len(p.Protected) == 0 {
			add("program %s lists no routines", p.Name)
		}
		names := map[string]bool{}
		protected := map[string]bool{}
		protectedMain := false
		for _, n := range p.Protected {
			k := strings.ToLower(n)
			switch {
			case n == "":
				add("program %s: protected: a routine has no name", p.Name)
			case protected[k]:
				add("program %s: protected: routine %s is listed twice", p.Name, n)
			}
			protected[k] = true
			protectedMain = protectedMain || strings.EqualFold(n, p.Main)
		}
		mainHasFile := false
		for _, r := range p.Routines {
			k := strings.ToLower(r.Name)
			switch {
			case r.Name == "":
				add("program %s: a routine has no name", p.Name)
			case names[k]:
				add("program %s: routine %s is listed twice", p.Name, r.Name)
			}
			if protected[k] {
				add("program %s: routine %s is source-protected (protected:) and has a file too", p.Name, r.Name)
			}
			names[k] = true
			if strings.EqualFold(r.Name, p.Main) {
				mainHasFile = true
			}
			if r.File == "" {
				add("program %s: routine %s names no file", p.Name, r.Name)
				continue
			}
			f := path.Clean(r.File)
			if prev, dup := owner[f]; dup {
				add("%s is routine %s of program %s and also a routine of program %s", r.File, r.Name, p.Name, t.Programs[prev].Name)
			}
			owner[f] = pi
			_, scheduled := inTask[f]
			switch {
			case r.Unscheduled && scheduled:
				add("program %s: routine %s is marked unscheduled, but %s is a task", p.Name, r.Name, r.File)
			case !r.Unscheduled && !scheduled:
				add("program %s: routine %s's file %s is in no task; add the task, or mark the routine unscheduled: true", p.Name, r.Name, r.File)
			}
			if r.At != nil {
				switch {
				case p.Dispatcher == nil:
					add("program %s: routine %s has at:, which places a call on a generated main routine (dispatcher:)", p.Name, r.Name)
				case r.Unscheduled:
					add("program %s: routine %s is unscheduled, so the main routine draws no call to it; remove at:", p.Name, r.Name)
				case r.At.Sheet < 1 || r.At.Sheet > p.Dispatcher.sheets():
					add("program %s: routine %s: at: sheet %d is not a sheet of the main routine (1 to %d)", p.Name, r.Name, r.At.Sheet, p.Dispatcher.sheets())
				}
			}
		}
		if p.Dispatcher != nil {
			if mainHasFile {
				add("program %s: main routine %s has a file, so it is not generated; remove dispatcher:", p.Name, p.Main)
			}
			if p.Dispatcher.Sheets < 0 {
				add("program %s: dispatcher sheets: %d", p.Name, p.Dispatcher.Sheets)
			}
			for _, tb := range p.Dispatcher.TextBoxes {
				if tb.Sheet < 1 || tb.Sheet > p.Dispatcher.sheets() {
					add("program %s: a text box names sheet %d, which the main routine does not have (1 to %d)", p.Name, tb.Sheet, p.Dispatcher.sheets())
				}
			}
			for _, d := range p.Dispatcher.SheetDescriptions {
				if d.Sheet < 1 || d.Sheet > p.Dispatcher.sheets() {
					add("program %s: a sheet description names sheet %d, which the main routine does not have (1 to %d)", p.Name, d.Sheet, p.Dispatcher.sheets())
				}
			}
		} else if p.Main != "" && !mainHasFile && !protectedMain {
			add("program %s: main routine %s is none of its routines; list it with its file, or add dispatcher: if the writer generates it", p.Name, p.Main)
		}
	}
	// One Logix task runs the programs, in the record's order, each
	// program's routines together: the tasks: list must read that way,
	// and at one rate.
	last := -1
	for _, tk := range tasks {
		pi, ok := owner[path.Clean(tk.Program)]
		if !ok {
			add("task %s is no routine of any program; list it under its program's routines", tk.Program)
			continue
		}
		if pi < last {
			add("task %s (program %s) comes after a routine of program %s; one Logix task runs the programs in the record's order, so list each program's tasks together and in that order", tk.Program, t.Programs[pi].Name, t.Programs[last].Name)
		}
		if pi > last {
			last = pi
		}
	}
	for i := 1; i < len(tasks); i++ {
		if tasks[i].Scan != tasks[0].Scan {
			add("task %s scans at %v and task %s at %v; the programs run in one Logix task, at one rate", tasks[0].Program, tasks[0].Scan, tasks[i].Program, tasks[i].Scan)
			break
		}
	}
	return out
}

// sameTagProblems are the tags that are two here and one on the controller:
// retain_, the import's name for a tag retain, beside a retain written by
// hand, at controller scope or inside one Logix program's tags.
func sameTagProblems(tags []TagConfig) []string {
	var out []string
	by := map[string]string{} // program and the controller's name, folded -> tag
	for _, tg := range tags {
		name, program := tg.Name, ""
		if tg.Logix != nil && tg.Logix.Program != "" {
			program = tg.Logix.Program
			own, ok := ProgramTagName(tg.Name, program)
			if !ok {
				continue // reported on its own
			}
			name = own
		}
		logix := l5x.LogixName(name)
		k := strings.ToLower(program + "." + logix)
		prev, dup := by[k]
		if !dup {
			by[k] = tg.Name
			continue
		}
		if strings.EqualFold(prev, tg.Name) {
			continue // one name twice: a duplicate tag anywhere
		}
		if program != "" {
			logix = "program " + program + "'s tag " + logix
		}
		out = append(out, l5x.SameName(prev, tg.Name, logix))
	}
	return out
}

// programTagProblems checks each tag that says it is a Logix program's
// own tag (logix: { program: P }): P is a program of the record, and the
// tag is named <P>_<Tag>, the name the writer gives back as Tag.
func (t *LogixTarget) programTagProblems(tags []TagConfig) []string {
	var out []string
	for _, tg := range tags {
		if tg.Logix == nil || tg.Logix.Program == "" {
			continue
		}
		p := tg.Logix.Program
		var found bool
		if t != nil {
			for _, q := range t.Programs {
				found = found || strings.EqualFold(q.Name, p)
			}
			// A project of one program, which has no record of programs,
			// says its Logix name (program:).
			found = found || len(t.Programs) == 0 && strings.EqualFold(t.Program, p)
		}
		if !found {
			out = append(out, fmt.Sprintf("tag %s: logix.program %s is not a program of target.logix.programs", tg.Name, p))
			continue
		}
		if _, ok := ProgramTagName(tg.Name, p); !ok {
			out = append(out, fmt.Sprintf("tag %s: logix.program %s: a program's tag is named %s_<Tag> in nautilus", tg.Name, p, p))
		}
	}
	return out
}

// ProgramTagName is the Logix program tag a nautilus tag named
// <program>_<Tag> stands for: Tag as the controller has it, and false when
// the name does not start with the program's name and an underscore.
func ProgramTagName(name, program string) (string, bool) {
	return l5x.ProgramTagName(name, program)
}

// LogixProgramTag is a manifest tag that is a Logix program's own: Name is
// its name there.
type LogixProgramTag struct{ Program, Name string }

// LogixProgramTags are the manifest's tags that are a Logix program's own
// (logix: { program: P }, named <P>_<Tag>), by lower-case name; nil for none.
func (m *Manifest) LogixProgramTags() map[string]LogixProgramTag {
	var out map[string]LogixProgramTag
	for _, t := range m.Tags {
		if t.Logix == nil || t.Logix.Program == "" {
			continue
		}
		if own, ok := ProgramTagName(t.Name, t.Logix.Program); ok {
			if out == nil {
				out = map[string]LogixProgramTag{}
			}
			out[strings.ToLower(t.Name)] = LogixProgramTag{Program: t.Logix.Program, Name: own}
		}
	}
	return out
}

func (d *LogixDispatcher) sheets() int {
	if d == nil || d.Sheets <= 0 {
		return 1
	}
	return d.Sheets
}

// SheetCount is the dispatcher's sheet count, at least 1.
func (d *LogixDispatcher) SheetCount() int { return d.sheets() }
