// Package importer turns a Logix L5X export into a nautilus project —
// the brownfield direction of docs/design/logix-authoring.md: the plant
// already has the code, and "ditch the IDE" has to start from it.
//
// The import is the writer's mapping run backwards. A rung of neutral
// text becomes a nautilus rung; a TIMER tag driven by TON becomes a TON
// instance with its preset from the tag's value; the one-shot and reset
// idioms the writer emits fold back into the +Name / R := forms they came
// from; an Add-On Instruction becomes a FUNCTION_BLOCK in lib/; the data
// operations (MOVE, ADD, CMP, CPT, COP …) become assignments and
// comparisons. What has no nautilus form yet — a JSR, a BSL — is NOT
// guessed at: the rung is left out of the program, its text kept in a
// comment where it stood, and the report says so. A program with a rung
// left out is not deployable as it is, and the file's header says that
// too.
//
// Nothing here is byte-exact: Logix has no rung names, nautilus has no
// rung numbers, and the generated edge tags are renamed by the trip. The
// test of a good import is `writer.Write(import(doc))` producing the same
// rung text as doc, modulo those names — which is what the tests check.
package importer

import (
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/joyautomation/nautilus/internal/tagfile"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/stmap"
	"github.com/joyautomation/nautilus/logix/writer"
)

// Options steer an import.
type Options struct {
	// Programs limits the import to these Logix programs; empty imports
	// every program in the export.
	Programs []string
	// Name is the project name in the manifest; default the controller's.
	Name string
	// CommPath and Host go into the manifest's target: logix section,
	// so an imported project can deploy back where it came from.
	CommPath string
	Host     string
	// Source names the export in the @allow pragma each ladder file gets
	// ("Line.L5X"); default "the <controller> export".
	Source string
	// Written names, in lower case, the types and Add-On Instructions a
	// write of the project in files would write from source: the others go
	// to DefinitionsFile. files is the whole project but for that file and
	// the manifest's part about it. nil, or a nil result (the project does
	// not render whole), leaves it to what the export's tags are of.
	Written func(files map[string][]byte) map[string]bool
	// KeptTags names the tags whose data a write of the project in files
	// (the definitions file and the manifest included) does not give back
	// as the export has it, though the tag itself it does: their data goes
	// to DefinitionsFile, as the export has it. nil keeps none.
	KeptTags func(files map[string][]byte) []KeptTag
}

// Note is one thing the import could not carry, or changed.
type Note struct {
	// Owner is "Program/Routine", "AOI:Name", or "" for the project.
	Owner string
	// Rung is the Logix rung number, or -1 when the note is not about one.
	Rung int
	// Reason is a short, stable key: the instruction mnemonic for a rung
	// with no nautilus form, or a word for a structural change.
	Reason string
	// Text is the detail: the rung text, the tag, the explanation.
	Text string
	// Why says what in the rung had no form, for a rung-level note.
	Why string
	// Kept is a rung kept as its Logix text (a @logix verbatim rung the
	// Logix writer sends back unchanged) rather than as a comment: carried
	// for the round trip, never run by nautilus.
	Kept bool
}

func (n Note) String() string {
	where := n.Owner
	if n.Rung >= 0 {
		where = fmt.Sprintf("%s rung %d", n.Owner, n.Rung)
	}
	why := ""
	if n.Why != "" {
		why = " (" + n.Why + ")"
	}
	if where == "" {
		return n.Reason + why + ": " + n.Text
	}
	return where + ": " + n.Reason + why + ": " + n.Text
}

// Project is the import's result: the files to write, relative to the
// project root, and what the report says.
type Project struct {
	Files map[string][]byte
	Notes []Note
	// Routines counts the ladder routines imported, Complete the ones
	// with every rung carried; Rungs and Imported count rungs, Verbatim
	// the imported ones kept as Logix text (@logix verbatim).
	Routines, Complete        int
	Rungs, Imported, Verbatim int
	// ProtectedRoutines and ProtectedPrograms count the source-protected
	// routines and programs the export has, which nothing but Logix reads:
	// not carried, and a write onto an upload keeps them as the controller
	// has them. They are not in Routines.
	ProtectedRoutines, ProtectedPrograms int
	// RoutineResults is one entry per program routine, in import order:
	// what an online edit of it may do (logix/deploy).
	RoutineResults []RoutineResult
	// CarriedTypes and CarriedAOIs count the types and Add-On Instructions
	// no program here uses, kept in DefinitionsFile as the export has them.
	CarriedTypes, CarriedAOIs int
	// KeptTags counts the tags whose data the definitions file keeps as
	// the export has it (Options.KeptTags).
	KeptTags int
	// UnkeptTags are the tags whose data would be kept but for a preset
	// in it, "Label: why" (KeptTag.Unkept).
	UnkeptTags []string
	// libReads counts the times the import read its library files for its
	// rungs' checks, libTexts the library texts it compiled for them: once
	// each, however many rungs ask (librarySet).
	libReads, libTexts int
}

// RoutineResult is one Logix program routine's import. Complete means
// every rung or element was carried, so writing the file back gives the
// routine's logic: a ladder routine goes back rung by rung, any other
// complete one as a whole routine, an incomplete one not at all.
type RoutineResult struct {
	Program, Routine string
	// File is the nautilus file it became, "" for a dispatcher (a main
	// routine of JSRs alone, which became the task order instead).
	File string
	// Language is "ld", "st" or "fbd".
	Language string
	Complete bool
	// Reasons says why a routine is incomplete, one line per gap.
	Reasons []string
	// LatchReads counts an FBD routine's reads of a tag it writes earlier
	// in the routine: Logix reads those at the routine's start, a nautilus
	// simulation at the point of use.
	LatchReads int
	// LayoutMerged counts an FBD routine's wires the file draws on another
	// element than Studio did and cannot keep: two ORefs of one tag are
	// one coil, an IRef read by nothing has no box, a read whose place the
	// import cannot find. (A second IRef of a tag, or a read drawn on the
	// coil's wire, keeps its box in the file's @own-boxes block and is not
	// counted.) The logic is the same, the drawing is not: writing the
	// file back would give one element where Studio had two, so an online
	// edit of an unedited routine must refuse when this is not 0. The
	// report names each (reason "layout-merged").
	LayoutMerged int
	// kinds is Reasons by kind, naming nothing (the corpus check's).
	kinds []string
}

// Import converts the export.
func Import(f *l5x.File, opts Options) (*Project, error) {
	if f == nil || f.Controller == nil {
		return nil, fmt.Errorf("importer: no controller in the export")
	}
	// Lowered again while a rung it carried turns out not to compile
	// (net.go), and while the Logix writer would not give a rung back as
	// the controller has it, for at most selfCheckPasses checks
	// (selfcheck.go).
	refused := map[rungAt]*refusal{}
	forced := map[*l5x.Routine]*finding{}
	checks := 0
	for {
		im, err := lowerExport(f, opts, refused, forced)
		if err != nil {
			return nil, err
		}
		bad, broken := im.notCompiling()
		for r, why := range im.misplaced {
			if refused[r] == nil && bad[r] == nil {
				bad[r] = why
			}
		}
		marked := false
		if len(bad) == 0 {
			// every lowering the import keeps is checked; from the last of the
			// passes on, what a check finds is kept as Logix text or a comment
			// and marks its routine, so none is left unchecked and unmarked
			checks++
			found, routines := im.selfCheck()
			maps.Copy(bad, found)
			if checks >= selfCheckPasses {
				still := map[*l5x.Routine][]int{}
				for r := range found {
					still[r.routine] = append(still[r.routine], r.index)
				}
				for r, ats := range still {
					if f := routines[r]; f == nil || f.quiet {
						sort.Ints(ats)
						whys := make([]string, len(ats))
						for i, at := range ats {
							whys[i] = found[rungAt{r, at}].text
						}
						routines[r] = &finding{why: fmt.Sprintf("still after %d checks: %s", selfCheckPasses, strings.Join(whys, "; ")), final: true}
					}
				}
			}
			// a marking stays; a note is the last check's, but for one the
			// checks no longer look at (final)
			for r, f := range forced {
				if f.quiet && !f.final && (routines[r] == nil || *routines[r] != *f) {
					delete(forced, r)
					marked = true
				}
			}
			for r, why := range routines {
				if forced[r] == nil {
					forced[r], marked = why, true
				}
			}
		}
		if len(bad) == 0 && !marked {
			im.noteBroken(broken)
			return im.finish()
		}
		maps.Copy(refused, bad)
	}
}

// lowerExport lowers the export's types, Add-On Instructions and programs.
// The rungs in refused keep their Logix text, each for its reason. A
// routine in forced carries the self-check's finding: a note, and unless
// the finding is quiet, the routine is not complete and its header says so.
func lowerExport(f *l5x.File, opts Options, refused map[rungAt]*refusal, forced map[*l5x.Routine]*finding) (*importer, error) {
	c := f.Controller
	p := &Project{Files: map[string][]byte{}}
	im := &importer{file: f, opts: opts, proj: p, refused: refused, forced: forced, aois: map[string]*l5x.AddOnInstruction{}, ctrl: map[string]*l5x.Tag{},
		moved: map[string]bool{}, external: map[string]bool{}, aoiDeclared: map[string]bool{},
		msgs: map[*l5x.Tag]*msgInfo{}, chanByKey: map[string]string{}, msgExtras: map[string]msgExtra{},
		extraOwner: map[string]*l5x.Tag{}, timerRun: timersRun(f)}
	for _, a := range c.AOIs {
		if hasENOBody(a) && enoClash(a) != "" {
			continue // not imported (importAOI says why), so nothing calls it
		}
		im.aois[strings.ToLower(a.Name)] = a
	}
	for _, t := range c.Tags {
		im.ctrl[strings.ToLower(t.Name)] = t
	}

	// Types first: the tags and the declarations refer to them by name.
	typesSrc, unresolved, err := l5x.Types(f, l5x.TypesOptions{})
	if err != nil {
		return nil, err
	}
	for _, u := range unresolved {
		p.note("", -1, "type", u+": no public shape; members of it are omitted")
	}
	im.types = declaredTypes(typesSrc)
	for _, dt := range c.DataTypes {
		if n, ok := l5x.StringLength(dt); ok {
			p.note("", -1, "string-type", fmt.Sprintf("%s: a string type of length %d, declared as a STRING. On %s; %s", dt.Name, n, stmap.StringUnmeasured, stmap.NotMeasured))
		}
	}
	for _, dt := range c.DataTypes {
		if !dt.User() {
			continue
		}
		if _, why := l5x.BitHosts(dt); why != "" {
			p.note("", -1, "bit-host", fmt.Sprintf("%s: %s, so its bits come across as BOOLs of their own, and a write of the type sends plain BOOLs", dt.Name, why))
		}
	}
	if strings.TrimSpace(typesSrc) != "" {
		im.addLib("logix_types.st", []byte("(* Generated by `naut logix import` from the "+c.Name+" export: the\n   project's user-defined types. Do not edit; re-run the import. *)\n\n"+typesSrc))
	}

	// Add-On Instructions: a FUNCTION_BLOCK each, in lib/. The writer's
	// twin of nautilus's PID is that PID, not a block of the project's
	// (nautilusPID below).
	for _, a := range c.AOIs {
		if writer.IsPIDTwin(a) {
			im.pidTwin = a
			continue
		}
		im.importAOI(a)
	}

	// Which program sends each MESSAGE, before any program lowers (msg.go).
	im.msgSenders = msgSenders(c)

	// Programs: a PROGRAM per routine.
	selected := map[string]bool{}
	im.selected = selected
	for _, n := range opts.Programs {
		selected[strings.ToLower(n)] = true
	}
	scheduled := map[string]*l5x.Task{}
	for _, t := range c.Tasks {
		for _, n := range t.Programs {
			scheduled[strings.ToLower(n)] = t
		}
	}
	// The programs in the order their tasks run them (each task's
	// ScheduledPrograms, tasks as the export lists them), then the
	// unscheduled ones in export order: the manifest's tasks: order is the
	// run order, so it follows the schedule, not <Programs>.
	ordered := make([]*l5x.Program, 0, len(c.Programs))
	taken := map[*l5x.Program]bool{}
	for _, t := range c.Tasks {
		for _, n := range t.Programs {
			for _, prog := range c.Programs {
				if strings.EqualFold(prog.Name, n) && !taken[prog] {
					ordered = append(ordered, prog)
					taken[prog] = true
				}
			}
		}
	}
	for _, prog := range c.Programs {
		if !taken[prog] {
			ordered = append(ordered, prog)
		}
	}
	for _, prog := range ordered {
		if len(selected) > 0 && !selected[strings.ToLower(prog.Name)] {
			continue
		}
		task := scheduled[strings.ToLower(prog.Name)]
		if task == nil {
			p.note(prog.Name, -1, "unscheduled", "the program is in no task; imported with the default scan")
		}
		for _, e := range prog.EncodedRoutines {
			p.ProtectedRoutines++
			if e.Name == "" {
				e = &l5x.EncodedRoutine{Name: "(no name)"}
			}
			p.note(prog.Name+"/"+e.Name, -1, "protected", "the routine is source-protected: naut cannot read it, so it is not carried, and a write onto an upload keeps it as the controller has it. It may name any tag of the program or of the controller, so none of them is taken for unused or for the writer's")
		}
		files, rec := im.importProgram(prog)
		for _, pf := range files {
			if !pf.Unscheduled {
				im.tasks = append(im.tasks, manifestTask{progFile: pf, Task: task})
			}
		}
		im.records = append(im.records, recordTask{rec, task})
	}
	for _, e := range c.EncodedPrograms {
		if len(selected) > 0 && !selected[strings.ToLower(e.Name)] {
			continue
		}
		p.ProtectedPrograms++
		p.note(e.Name, -1, "protected", "the program is source-protected: naut cannot read its tags or routines, so it is not carried, and a write onto an upload keeps it as the controller has it. It may name any controller tag, so none of them is taken for unused or for the writer's")
	}
	im.decideRecord()
	if !im.record {
		for _, rt := range im.records {
			if rt.unused != nil {
				rt.unused()
			}
		}
	}
	im.noteLostPresets()
	if im.pidTwin != nil {
		nautilusPID(p.Files)
	}
	return im, nil
}

// finish writes what goes with the lowered files: the tags, the hardware,
// the manifest and the definitions.
func (im *importer) finish() (*Project, error) {
	f, p, tasks, selected := im.file, im.proj, im.tasks, im.selected
	c := f.Controller

	// Controller tags: the generated tag file, with roles refined by what
	// the imported logic writes.
	tags, err := l5x.Tags(f, l5x.TagsOptions{Scope: "", KnownTypes: im.types, Constants: true})
	if err != nil {
		return nil, err
	}
	byIdent := map[string]*l5x.Tag{}
	for _, t := range c.Tags {
		byIdent[l5x.Ident(t.Name)] = t
	}
	// A program that became several nautilus programs: its own tags are
	// tags of the project named <Program>_<Tag>, as its files name them,
	// marked with the program they go back to (target.logix.programs).
	// One a file declares itself (a block instance, VAR) is not declared
	// again.
	// A program of one routine does so for its structures that start at
	// values only (promotedStructs).
	{
		for _, rt := range im.records {
			prog := programNamed(c, rt.Name)
			only := im.starts[rt.Name]
			if prog == nil || !im.record && only == nil {
				continue
			}
			ptags, err := l5x.Tags(f, l5x.TagsOptions{Scope: prog.Name, KnownTypes: im.types, Constants: true})
			if err != nil {
				return nil, err
			}
			for _, pt := range prog.Tags {
				// Not a controller tag's own name: that tag keeps its type.
				if n := l5x.Ident(prog.Name) + "_" + l5x.Ident(pt.Name); im.ctrl[strings.ToLower(n)] == nil {
					byIdent[n] = pt
				}
			}
			for _, t := range ptags {
				own, _ := strings.CutPrefix(t.Name, l5x.Ident(prog.Name)+"_")
				if rt.Vars[strings.ToLower(own)] || !im.record && !only[strings.ToLower(own)] {
					continue
				}
				if c := im.ctrl[strings.ToLower(t.Name)]; c != nil {
					// The lookup refused every operand naming it (collision).
					p.note(prog.Name, -1, "tag", own+": program tag "+own+" would be "+t.Name+", which the export already has as a controller tag ("+c.Name+"), so it is not carried; rename one of them in Logix and export again")
					continue
				}
				if t.Alias != "" {
					// Its target is named as the program sees it; a tag of
					// the project would read it as a controller tag's name.
					p.note(prog.Name, -1, "tag", own+": a program-scoped alias tag (of "+t.Alias+") is not carried; nautilus binds an alias on a controller tag")
					continue
				}
				if t.Logix == nil {
					t.Logix = &tagfile.LogixAttrs{}
				}
				t.Logix.Program = prog.Name
				tags = append(tags, t)
			}
		}
	}
	kept := tags[:0]
	var unstarted []string // alias inputs the logic reads (#1579)
	for _, t := range tags {
		k := strings.ToLower(t.Name)
		ck := strings.ToLower(l5x.LogixName(t.Name)) // moved and external go by the controller's name
		if im.moved[ck] && !im.external[ck] {
			continue // a block instance now, declared by its program
		}
		if im.written[k] {
			t.Role = "output"
		}
		// Every controller tag is written back (target.logix.all-tags),
		// named by a routine or not, so each carries the type that
		// writes it (#370); one no write can create is reported.
		if src := byIdent[t.Name]; src != nil {
			if t.Type == "" {
				t.Type = im.tagType(src, t.Init)
			}
			// A string type of the project's own (STRING12) is no
			// structure l5x.Tags seeds: its value is its text.
			if v, isStr := src.Value.(string); isStr && t.Init == nil && im.isStringType(src.DataType) {
				t.Init = v
			}
			// A typed array starts at the export's values. Without an
			// init: it would never be seeded (a typed input no driver
			// delivers is not), so the first rung reading it would fault
			// the scan "undefined tag" on every scan (#774).
			a := im.aois[strings.ToLower(src.DataType)]
			typed := a != nil && t.Type == l5x.Ident(a.Name)
			var held map[string]bool // Required parameters that keep their stored value
			// The twin has no block in lib/ to declare a type of its own
			// name: its tag is typed PID, as its declarations are.
			if tw := im.pidTwin; tw != nil && strings.EqualFold(src.DataType, tw.Name) && strings.HasSuffix(t.Type, tw.Name) {
				t.Type = strings.TrimSuffix(t.Type, tw.Name) + "PID"
				a, typed = tw, t.Type == "PID"
				// No call passes this instance's parameters, so the tag's
				// data is all that holds its gains and limits.
				held = map[string]bool{}
				for _, pr := range tw.Parameters {
					held[strings.ToLower(pr.Name)] = true
				}
			}
			if typed {
				// The instance's configuration: what differs from the
				// parameters' defaults, as the writer's init: reads it.
				// A tag holds a block instance only as role: state.
				t.Role = "state"
				if s := im.shares[ck]; s != nil && s.global {
					held = s.held
				}
				_, _, vals := aoiCarried(a, src.Value, im, held)
				if len(vals) > 0 {
					init := map[string]any{}
					for k, v := range vals {
						init[k] = v
					}
					t.Init = init
				}
			}
			if t.Type == "TON" {
				// A timer no program declares: a global TON, starting
				// as the export holds it.
				init, why := timerInit(src.Value)
				if why != "" {
					t.Type = ""
					p.note("", -1, "tag", t.Name+" (TIMER): "+why+", so the tag file documents it untyped and a write-back does not create it")
				} else {
					t.Role = "state"
					t.Init = init
				}
			}
			if t.Init == nil && strings.HasPrefix(t.Type, "ARRAY") {
				var lost bool
				t.Init, lost = arrayInit(src.Value, src.DataType)
				if lost {
					p.note("", -1, "init", t.Name+": starts at zero in nautilus; the export's values for it ("+logixTypeOf(src)+") are not carried")
				}
			}
			// A STRING's export value is SINTs. A byte above $7F cannot go
			// through the tag file as it is (YAML is Unicode: it would come
			// back as U+FFFD), so that tag starts empty and the note says
			// so, rather than starting at other bytes than the export's.
			if s, isStr := t.Init.(string); isStr && !utf8.ValidString(s) {
				t.Init = ""
				p.note("", -1, "init", t.Name+": starts empty in nautilus; the export's value has bytes above $7F, which a tag file cannot carry byte for byte")
			}
			// A structure starts at the export's values, member arrays
			// included; one the export gives no values for still starts,
			// at zero, so a read of it never faults "undefined tag".
			if t.Init == nil && t.Type != "" && !strings.HasPrefix(t.Type, "ARRAY") && im.types[t.Type] {
				t.Init = map[string]any{}
			}
			// An elementary input the export gives no value for starts at
			// its type's zero, as the export's value would have started
			// it (#1579). The runtime leaves an input no driver delivers
			// unseeded, so that a missing local I/O driver faults loudly,
			// and the imported project has no driver: without a start the
			// first rung reading it faulted "undefined tag" on every
			// scan, and a force on it was refused. Only the import does
			// this, never the runtime. An output keeps #698's typed zero,
			// held from the driver until written (an init: would push it
			// on the first scan), and an alias stays unseeded: it is the
			// physical point, and a start there would mask a missing I/O
			// driver.
			if t.Init == nil && t.Role == "input" && t.Alias == "" {
				if z, ok := elementaryZero(t.Type); ok {
					t.Init = z
				} else if t.Type == "STRING" || (src != nil && t.Type != "" && im.isStringType(src.DataType) && !strings.HasPrefix(t.Type, "ARRAY")) {
					t.Init = "" // a string, empty as the controller holds one
				}
			}
			if t.Init == nil && t.Role == "input" && t.Alias != "" && im.external[ck] {
				unstarted = append(unstarted, t.Name)
			}
			if carried, why := im.carriedMessage(src, t); carried != "" {
				if t.Logix == nil {
					t.Logix = &tagfile.LogixAttrs{}
				}
				t.Logix.Message = carried
			} else if why != "" {
				p.note("", -1, "tag", t.Name+" (MESSAGE): "+why)
			}
			if why := im.notWritten(src, t); why != "" && !im.external[ck] {
				p.note("", -1, "tag", t.Name+" ("+logixTypeOf(src)+"): "+why)
			}
		}
		kept = append(kept, t)
	}
	tags = kept
	// Rack points the logic named directly (Local:1:I.Data.3) become alias
	// tags: the program names the tag, the manifest carries the binding.
	names := make([]string, 0, len(im.ioAliases))
	for n := range im.ioAliases {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		role := "input"
		if im.written[strings.ToLower(n)] {
			role = "output"
		}
		if im.ioClaimed[strings.ToLower(n)] {
			// the export's own alias tag of this point (naut's write adds
			// one): it is the alias, already in the list
			continue
		}
		tags = append(tags, tagfile.Tag{Name: n, Role: role, Alias: im.ioAliases[n], Desc: "I/O point " + im.ioAliases[n] + ", aliased by the import"})
		if role == "input" {
			unstarted = append(unstarted, n)
		}
	}
	if note := unstartedNote(unstarted); note != "" {
		p.note("", -1, "init", note)
	}
	im.unstarted = append([]string(nil), unstarted...)
	sort.Strings(im.unstarted)
	header := []string{
		"Generated by `naut logix import` from the " + c.Name + " export.",
		"Do not edit; re-run the import.",
		"",
		"role: is output for a tag the imported logic writes, input for the",
		"rest. desc: is the offline project's own tag documentation. alias:",
		"is the Logix binding — an alias tag's target, or a rack point the",
		"logic named directly, given a tag by the import. init: is the",
		"export's value; an input the export gives none starts at its type's",
		"zero, a string empty (no driver delivers it here), an alias never does.",
	}
	raw, err := tagfile.Render(header, tags)
	if err != nil {
		return nil, err
	}
	p.Files["tags/logix.yaml"] = raw
	hw, missingEmbedded := hardwareFile(f)
	if hw != nil {
		p.Files[HardwareFile] = hw
		im.hardware = HardwareFile
	}
	if missingEmbedded {
		p.note("", -1, "embedded-io", fmt.Sprintf("the export has no embedded Discrete_IO module, which a %s has: %s keeps the export's modules without it, and Logix Designer adds the module at its default configuration when it imports the project, whatever the controller's own is; export the whole project, its modules included, and re-run the import to carry it",
			f.Controller.ProcessorType, HardwareFile))
	}
	p.Files["nautilus.yaml"] = im.manifest(tasks)
	if im.addDefinitions(selected) {
		p.Files["nautilus.yaml"] = im.manifest(tasks)
	}
	if im.addKeptTags() {
		p.Files["nautilus.yaml"] = im.manifest(tasks)
	}
	sort.SliceStable(p.Notes, func(i, j int) bool {
		if p.Notes[i].Owner != p.Notes[j].Owner {
			return p.Notes[i].Owner < p.Notes[j].Owner
		}
		return p.Notes[i].Rung < p.Notes[j].Rung
	})
	return p, nil
}

// timersRun is the set of timers a TON, TOF or RTO runs anywhere in the
// export, in a program's ladder or an Add-On Instruction's, lower-cased.
// A run on a program's or an instruction's own tag is keyed "scope/name"
// (timerScope), so it says nothing of a tag of that name elsewhere. A run
// on an instruction's parameter is keyed "*/name": the parameter is some
// caller's tag, and which is not looked up. Any other run is a controller
// tag's, keyed by name.
func timersRun(f *l5x.File) map[string]bool {
	run := map[string]bool{}
	visit := func(scope string, own map[string]bool, params []l5x.Parameter, r *l5x.Routine) {
		if r.Type != "RLL" {
			return
		}
		for _, rg := range r.Rungs {
			terms, err := l5x.ParseRung(rg.Text)
			if err != nil {
				continue
			}
			walkTerms(terms, func(in *l5x.Instr) {
				switch strings.ToUpper(in.Mnemonic) {
				case "TON", "TOF", "RTO":
					if len(in.Args) == 0 {
						return
					}
					name := strings.ToLower(baseOf(strings.TrimSpace(in.Args[0])))
					switch {
					case slices.ContainsFunc(params, func(p l5x.Parameter) bool { return strings.EqualFold(p.Name, name) }):
						run["*/"+name] = true
					case own[name]:
						run[scope+"/"+name] = true
					default:
						run[name] = true
					}
				}
			})
		}
	}
	// own is the tags that are a scope's alone; an alias is another tag.
	own := func(tags []*l5x.Tag) map[string]bool {
		m := map[string]bool{}
		for _, t := range tags {
			if t.AliasFor == "" {
				m[strings.ToLower(t.Name)] = true
			}
		}
		return m
	}
	if f.Controller == nil {
		return run
	}
	for _, p := range f.Controller.Programs {
		for _, r := range p.Routines {
			visit(strings.ToLower(p.Name), own(p.Tags), nil, r)
		}
	}
	for _, a := range f.Controller.AOIs {
		for _, r := range a.Routines {
			visit(strings.ToLower("AOI:"+a.Name), own(a.LocalTags), a.Parameters, r)
		}
	}
	return run
}

// timerScope is the part of a scope's owner that its own tags are of: the
// program, or the Add-On Instruction.
func timerScope(sc *scope) string {
	s, _, _ := strings.Cut(sc.owner, "/")
	return strings.ToLower(s)
}

// timerRuns reports whether a TON, TOF or RTO runs the timer base names in
// this routine's scope.
func (rt *routine) timerRuns(base string) bool {
	k := strings.ToLower(base)
	if rt.im.timerRun["*/"+k] {
		return true
	}
	if t, ok := rt.sc.local[k]; ok && t.AliasFor == "" {
		return rt.im.timerRun[timerScope(rt.sc)+"/"+k]
	}
	return rt.im.timerRun[k]
}

// tagType is the type: a controller tag's tag-file entry needs so that a
// write-back creates it with its Logix type: "" when its init: already
// implies that type (a BOOL, a REAL, a STRING) or it has no nautilus type
// at all (a firmware structure, a block instance, a multi-dimensional
// array). An alias tag is typed through its target.
func (im *importer) tagType(t *l5x.Tag, init any) string {
	dtype, dims := t.DataType, t.Dimensions
	if t.AliasFor != "" {
		var err *refusal
		if dtype, dims, err = im.aliasType(t); err != nil {
			return ""
		}
	}
	if a := im.aois[strings.ToLower(dtype)]; a != nil {
		// A controller-scoped Add-On Instruction instance no program
		// declares: a global instance. The tag file types it, and its
		// init: (importTags) gives its configuration. One a program
		// declares (a rung calls it) stays as it was: the program's
		// declaration is the instance.
		if t.Dimensions != "" || t.AliasFor != "" || im.aoiDeclared[strings.ToLower(t.Name)] {
			return ""
		}
		return l5x.Ident(a.Name)
	}
	if strings.EqualFold(dtype, "TIMER") && dims == "" && t.AliasFor == "" {
		// The block the ladder import declares a TIMER as (declareFound's
		// default, and TONR only where a RES rung asks for it).
		return "TON"
	}
	typ, ok := im.typeText(dtype, dims)
	if !ok {
		return ""
	}
	switch init.(type) {
	case bool:
		if typ == "BOOL" {
			return ""
		}
	case float64:
		if typ == "REAL" {
			return ""
		}
	}
	// A string tag always says its type (#1877): an init: edited by hand
	// to 007 would otherwise become a number's tag, never refused as text.
	return typ
}

// timerInit is the init: of a global TON tag from a TIMER's export value:
// PT := PRE, ET := ACC, IN := EN, Q := DN, each only when not zero. why is
// non-empty when the timer's state has no TON form: a PRE or ACC no TIME
// holds, or status bits a TON never shows (TT is EN and not DN).
func timerInit(v any) (init map[string]any, why string) {
	m, _ := v.(map[string]any)
	get := func(k string) any {
		for n, x := range m {
			if strings.EqualFold(n, k) {
				return x
			}
		}
		return nil
	}
	flag := func(k string) bool {
		switch x := get(k).(type) {
		case bool:
			return x
		case int64:
			return x != 0
		}
		return false
	}
	ms := func(k string) (int64, bool) {
		if get(k) == nil {
			return 0, true
		}
		n, ok := get(k).(int64)
		return n, ok && n >= 0 && n <= math.MaxInt32
	}
	pre, ok1 := ms("PRE")
	acc, ok2 := ms("ACC")
	if !ok1 || !ok2 {
		return nil, "its PRE or ACC is outside the 0 to 2147483647 ms a TIME holds"
	}
	en, tt, dn := flag("EN"), flag("TT"), flag("DN")
	if tt != (en && !dn) {
		return nil, fmt.Sprintf("its bits EN=%t TT=%t DN=%t are not a TON's (TT is EN and not DN)", en, tt, dn)
	}
	init = map[string]any{}
	if pre != 0 {
		init["PT"] = pre
	}
	if acc != 0 {
		init["ET"] = acc
	}
	if en {
		init["IN"] = true
	}
	if dn {
		init["Q"] = true
	}
	return init, ""
}

// arrayInit is an array tag's init: its elements as the export holds
// them, trimmed after the last non-zero one (the loader pads a short list
// with zeros, so an all-zero array is the one-word []). Each element must
// be a value of the array's elementary type; when one is not (an array of
// structures, a SINT array the export spells as characters) the array
// starts at zero, and lost reports that the export had values for it.
func arrayInit(v any, dtype string) (init []any, lost bool) {
	list, _ := v.([]any)
	if _, elementary := elemValue(int64(0), strings.ToUpper(dtype)); !elementary && len(list) > 0 {
		// An array of structures: each element's members, as a single
		// structure tag's are.
		if out, ok := l5x.StructListInit(list); ok {
			return out, false
		}
	}
	out := make([]any, len(list))
	last := -1
	for i, e := range list {
		x, ok := elemValue(e, strings.ToUpper(dtype))
		if !ok {
			return []any{}, !allZero(list)
		}
		out[i] = x
		if !isZero(x) {
			last = i
		}
	}
	return out[:last+1], false
}

// elemValue is e as a value of the elementary type dtype, or false.
func elemValue(e any, dtype string) (any, bool) {
	switch dtype {
	case "BOOL":
		switch x := e.(type) {
		case bool:
			return x, true
		case int64:
			return x != 0, true
		}
	case "REAL", "LREAL":
		switch x := e.(type) {
		case float64:
			return x, true
		case int64:
			return float64(x), true
		}
	case "SINT", "INT", "DINT", "LINT", "USINT", "UINT", "UDINT", "ULINT":
		if x, ok := e.(int64); ok {
			return x, true
		}
	}
	return nil, false
}

// unstartedNote says which alias inputs the logic reads have no start,
// or "" for none: an alias is the physical point, so it gets no init:
// (#1579), and until an I/O driver delivers it a read faults the scan.
// One note for all of them, the first few by name.
func unstartedNote(names []string) string {
	if len(names) == 0 {
		return ""
	}
	sort.Strings(names)
	const shown = 5
	list := strings.Join(names[:min(len(names), shown)], ", ")
	if len(names) > shown {
		list += fmt.Sprintf(" and %d more", len(names)-shown)
	}
	return fmt.Sprintf("%d alias input(s) the logic reads have no start value (%s): an alias is the I/O point, so `naut run` faults \"undefined tag\" reading one until an I/O driver delivers it", len(names), list)
}

// elementaryZero is the init: that starts a tag of an elementary type at
// its zero, in the kind l5x.Tags gives the export's own values: false
// for a BOOL, 0.0 for a REAL or LREAL, 0 for an integer. ok is false for
// any other type (a structure, an array, an untyped tag).
func elementaryZero(typ string) (z any, ok bool) {
	switch up := strings.ToUpper(typ); {
	case up == "BOOL":
		return false, true
	case up == "REAL" || up == "LREAL":
		return 0.0, true
	case elementary[up]:
		return int64(0), true
	}
	return nil, false
}

// isPosZero reports +0.0. A REAL's -0.0 compares equal to it but is another
// value: dropping it as a default would change the controller.
func isPosZero(x float64) bool { return x == 0 && !math.Signbit(x) }

func isZero(v any) bool {
	switch x := v.(type) {
	case bool:
		return !x
	case int64:
		return x == 0
	case float64:
		return isPosZero(x)
	case string:
		return x == ""
	case nil:
		return true
	case map[string]any:
		for _, m := range x {
			if !isZero(m) {
				return false
			}
		}
		return true
	case []any:
		return allZero(x)
	}
	return false
}

func allZero(list []any) bool {
	for _, e := range list {
		if !isZero(e) {
			return false
		}
	}
	return true
}

// carriedMessage is the <MessageParameters/> of a MESSAGE tag nautilus has no
// READ/WRITE form for (a CIP Generic message, or any message no MSG sends),
// in the canonical text the tag file's logix: message: holds and the writer
// gives back attribute for attribute. "" and a reason when the tag cannot be carried
// exactly; "" and no reason when it is not such a tag.
func (im *importer) carriedMessage(src *l5x.Tag, t tagfile.Tag) (string, string) {
	if !strings.EqualFold(src.DataType, "MESSAGE") || src.Message == nil || t.Type != "" || t.Init != nil || t.Alias != "" {
		return "", ""
	}
	if src.Dimensions != "" {
		return "", "" // an array of MESSAGE: notWritten says so
	}
	text, err := l5x.MessageParametersXML(src.Message)
	if err != nil {
		return "", "its message parameters cannot be carried exactly (" + err.Error() + "), so the tag file documents it untyped and a write-back does not create it"
	}
	return text, ""
}

// notWritten says why a write-back cannot create a controller tag no
// routine names, or "" when it can: one with no nautilus type stays in
// the tag file untyped, as documentation; one whose type nautilus has
// but the Logix target's v1 subset lacks is skipped by the writer.
func (im *importer) notWritten(src *l5x.Tag, t tagfile.Tag) string {
	if t.Logix != nil && t.Logix.Message != "" {
		return ""
	}
	if t.Type == "" && t.Init == nil {
		if typ := src.MessageParam("MessageType"); strings.EqualFold(src.DataType, "MESSAGE") && typ != "" {
			// A message no MSG sends: READ/WRITE carry only a CIP Data
			// Table Read or Write, and only through the MSG that sends it.
			return "a " + typ + " message no MSG sends, which nautilus has no form for, so the tag file documents it untyped and a write-back does not create it"
		}
		return "no nautilus type, so the tag file documents it untyped and a write-back does not create it"
	}
	dtype := src.DataType
	if src.AliasFor != "" {
		dtype, _, _ = im.aliasType(src)
	}
	switch up := strings.ToUpper(dtype); up {
	case "LINT", "USINT", "UINT", "UDINT", "ULINT":
		return "the Logix target's subset has no " + up + ", so a write-back does not create it"
	}
	// A string tag's value is written (#1842), unless the tag cannot carry
	// it; a structure's string member's is not, and is refused by name.
	if why := im.stringRefused(dtype, src.Value); why != "" {
		return "its value is one `naut logix write` refuses by name: " + why
	}
	if path := im.stringValueIn(dtype, t.Init); path != "" {
		return "the Logix target writes a string empty, so `naut logix write` refuses this tag's " + path + " by name (#1842)"
	}
	return ""
}

// logixTypeOf is a tag's Logix type as a note shows it.
func logixTypeOf(t *l5x.Tag) string {
	typ := t.DataType
	if typ == "" && t.AliasFor != "" {
		typ = "alias of " + t.AliasFor
	}
	if t.Dimensions != "" {
		typ += "[" + t.Dimensions + "]"
	}
	return typ
}

func (p *Project) note(owner string, rung int, reason, text string) {
	p.Notes = append(p.Notes, Note{Owner: owner, Rung: rung, Reason: reason, Text: text})
}

// Reasons is the histogram of rung-level notes: what kept rungs out, by
// instruction or structure, most frequent first.
func (p *Project) Reasons() []string { return p.reasons(false) }

// KeptReasons is Reasons for the rungs kept as Logix text.
func (p *Project) KeptReasons() []string { return p.reasons(true) }

func (p *Project) reasons(kept bool) []string {
	count := map[string]int{}
	for _, n := range p.Notes {
		if n.Rung >= 0 && n.Kept == kept {
			count[n.Reason]++
		}
	}
	keys := make([]string, 0, len(count))
	for k := range count {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if count[keys[i]] != count[keys[j]] {
			return count[keys[i]] > count[keys[j]]
		}
		return keys[i] < keys[j]
	})
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, fmt.Sprintf("%s %d", k, count[k]))
	}
	return out
}

type importer struct {
	// refused are the rungs an earlier lowering carried as ladder that does
	// not compile; ladders the ladder files written, for that check (net.go).
	refused map[rungAt]*refusal
	// forced are the ladder routines the self-check marked not complete,
	// with why (selfcheck.go).
	forced map[*l5x.Routine]*finding
	// misplaced are helper rungs this lowering folded into a call that
	// came out where the writer would not give them back in their place
	// (a continuation that stays a rung of its own): the next lowering
	// refuses them from the start (lower).
	misplaced map[rungAt]*refusal
	ladders   []ladderFile
	// selected are the programs asked for, lower-cased, none for all; tasks
	// the program files a task runs.
	selected map[string]bool
	tasks    []manifestTask
	// records is each imported program's target.logix.programs entry and
	// its Logix task; record is set when the manifest carries them
	// (decideRecord).
	records []recordTask
	record  bool
	// starts are, by program (the project's only one, of one routine), the
	// structure tags that become tags of the project (promotedStructs).
	starts map[string]map[string]bool
	// unstarted: the alias inputs the logic reads, for the manifest's driver stub (#1754).
	unstarted []string
	// pulses are the instances of one-shots declared in each Logix
	// program's files so far, lower-cased: the program has one scope.
	pulses map[scopedTag]bool
	// near caches the names each program's or block's routines have (namesNear).
	near map[string]map[string]bool
	// libs is the library files as the rungs' checks read them (librarySet),
	// nil when a file came since.
	libs *librarySet
	// texts caches each routine's lower-cased logic text (textOf).
	texts map[*l5x.Routine]string
	// aliasIdx caches the export's alias links (aliases).
	aliasIdx *aliasIndex
	// realNoted: the REAL-to-integer store note is given (once).
	realNoted bool
	// litNoted are the names noteLiteralNames has said, by owner.
	litNoted map[string]bool
	// timerRun names every timer a TON, TOF or RTO runs anywhere in the
	// export, lower-cased (#793): a write to its ACC or PRE has no
	// nautilus form.
	timerRun map[string]bool
	// ttBad names the timers whose TT the self-check does not respell,
	// once it asks (ttUnsafe).
	ttBad map[string]bool
	// nameUse counts the names the export's logic names, once the
	// self-check asks (nameUses).
	nameUse *nameCounts
	// unusedBlocks are the Add-On Instructions nothing uses, lower-cased,
	// as the self-check last found them (carriedDefinitions).
	unusedBlocks map[string]bool
	file         *l5x.File
	opts         Options
	proj         *Project
	aois         map[string]*l5x.AddOnInstruction
	ctrl         map[string]*l5x.Tag
	types        map[string]bool
	// written collects controller tags the imported logic drives, for
	// the tag file's roles.
	written map[string]bool
	// aoiDeclared are the controller-scoped Add-On Instruction instances
	// some program declares (a rung calls it, or reads its members): the
	// program owns the instance, so the tag file does not type it too.
	aoiDeclared map[string]bool
	// shares are the global-instance analyses, by tag (sharedaoi.go).
	shares map[string]*aoiShare
	// pidTwin is the export's NT_PID where it is the writer's own
	// (writer.IsPIDTwin): not in aois, and typed PID wherever it is named.
	pidTwin *l5x.AddOnInstruction
	// moved are controller tags declared as block instances in a program
	// (program-scoped in nautilus); external are controller tags some
	// program declares VAR_EXTERNAL. A moved tag nothing names as a tag
	// stays out of the tag file.
	moved, external map[string]bool
	// ioAliases are the alias tags the import made for rack points the
	// logic named directly: tag name → Logix operand.
	ioAliases map[string]string
	// The names of the rack points' aliases are chosen once for the export
	// (planIO): ioNames by the lower-cased operand, ioPoints that operand's
	// spelling, ioProgs the programs whose routines name it, ioGiven the
	// names given out, ioClaimed those that are an alias tag of the export.
	ioNames   map[string]string
	ioPoints  map[string]string
	ioProgs   map[string]map[string]bool
	ioGiven   map[string]bool
	ioClaimed map[string]bool
	// hardware is the project's hardware configuration file, "" for none.
	hardware string
	// definitions is target.logix.definitions, nil when a program uses
	// every definition of the export (definitions.go).
	definitions *definitionsRecord
	// defCarried and defNeeded are what addDefinitions put in the file.
	defCarried, defNeeded []writer.Definition
	// usesDialect is set when a routine needed a dialect block (TONR);
	// the manifest then opts into dialect: logix.
	usesDialect bool
	// used marks file names taken, so two routines never collide.
	used map[string]bool
	// msgs is what the import made of each MESSAGE tag (msg.go); channels
	// the channels: entries their peers became, chanByKey by host/slot;
	// msgExtras the MSG parameters only Logix needs, by instance name, for
	// target.logix.messages.
	msgs      map[*l5x.Tag]*msgInfo
	channels  []msgChannel
	chanByKey map[string]string
	msgExtras map[string]msgExtra
	// msgSenders lists, per MESSAGE tag, the program of each MSG that
	// sends it; extraOwner the tag each msgExtras entry came from.
	msgSenders map[*l5x.Tag][]string
	extraOwner map[string]*l5x.Tag
}

// declaredTypes lists the names a generated ST file declares: the
// `Name : STRUCT` lines inside TYPE … END_TYPE.
func declaredTypes(src string) map[string]bool {
	out := map[string]bool{}
	for _, line := range strings.Split(src, "\n") {
		line = strings.TrimSpace(line)
		if i := strings.Index(line, ":"); i > 0 && strings.Contains(line[i:], "STRUCT") {
			if name := strings.TrimSpace(line[:i]); name != "" && !strings.Contains(name, " ") {
				out[name] = true
			}
		}
	}
	return out
}

type manifestTask struct {
	progFile
	Task *l5x.Task
}

func (im *importer) manifest(tasks []manifestTask) []byte {
	c := im.file.Controller
	name := im.opts.Name
	if name == "" {
		name = strings.ToLower(l5x.Ident(c.Name))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Imported from the %s export by `naut logix import`. The programs are\n", c.Name)
	b.WriteString("# nautilus source now: edit them, `naut check --target logix`, and deploy\n")
	b.WriteString("# with `naut logix deploy`. Rungs the import could not carry are kept as\n")
	b.WriteString("# comments in the program files; the import's report lists them.\n")
	fmt.Fprintf(&b, "name: %s\n", name)
	if im.usesDialect {
		b.WriteString("# The logic uses Logix idioms with no IEC form (a timer reset with RES):\n# the logix dialect's blocks carry them, with one definition for the\n# nautilus runtime, the writer and this import.\ndialect: logix\n")
	}
	b.WriteString("tasks:\n")
	if len(tasks) == 0 {
		b.WriteString("  []\n")
	}
	for _, t := range tasks {
		scan := "10ms"
		if t.Task != nil && t.Task.Type == "PERIODIC" && t.Task.RateMs > 0 {
			scan = fmt.Sprintf("%gms", t.Task.RateMs)
		}
		fmt.Fprintf(&b, "  - program: %s\n    scan: %s", t.File, scan)
		if t.Task == nil {
			b.WriteString(" # unscheduled in the export")
		} else if t.Task.Type != "PERIODIC" {
			fmt.Fprintf(&b, " # %s task %s in the export", strings.ToLower(t.Task.Type), t.Task.Name)
		}
		b.WriteString("\n")
	}
	b.WriteString("tag-files: [tags/logix.yaml]\n")
	b.WriteString(driverStub(im.unstarted))
	if len(im.channels) > 0 {
		// The peers the export's MSG instructions reach: what each READ
		// and WRITE block's ID names (msg.go).
		b.WriteString("# The controllers the MSG instructions reach, for the READ and WRITE blocks.\nchannels:\n")
		for _, ch := range im.channels {
			fmt.Fprintf(&b, "  - { name: %s, type: cip, host: %s", ch.name, ch.host)
			if ch.slot >= 0 {
				fmt.Fprintf(&b, ", slot: %d", ch.slot)
			}
			b.WriteString(" }\n")
		}
	}
	b.WriteString("target:\n  logix:\n")
	fmt.Fprintf(&b, "    controller: %s\n", c.Name)
	if c.ProcessorType != "" {
		fmt.Fprintf(&b, "    processor: %s\n", c.ProcessorType)
	}
	if c.MajorRev != "" {
		minor := c.MinorRev
		if minor == "" {
			minor = "11"
		}
		fmt.Fprintf(&b, "    revision: \"%s.%s\"\n", c.MajorRev, minor)
	}
	if im.opts.CommPath != "" {
		fmt.Fprintf(&b, "    comm-path: %s\n", im.opts.CommPath)
	}
	if im.opts.Host != "" {
		fmt.Fprintf(&b, "    host: %s\n", im.opts.Host)
	}
	if im.hardware != "" {
		// The export's I/O modules, which the alias tags land on (#275).
		fmt.Fprintf(&b, "    hardware: %s\n", im.hardware)
	}
	if im.definitions != nil {
		im.definitions.yaml(&b)
	}
	if attrs := controllerAttributes(c); len(attrs) > 0 {
		// The <Controller> attributes the writer cannot know, where the
		// export's differ from the processor family's default.
		b.WriteString("    controller-attributes:\n")
		for _, kv := range attrs {
			fmt.Fprintf(&b, "      %s: %s\n", kv[0], yamlQuote(kv[1]))
		}
	}
	// The tag file is the controller's tag set: write every tag back,
	// named by a routine or not (#370).
	b.WriteString("    all-tags: true\n")
	if len(im.moved) > 0 {
		// Controller-scoped timers, counters and AOI instances are block
		// instances in their program now; written back at controller
		// scope, with their descriptions (#371).
		names := make([]string, 0, len(im.moved))
		for k := range im.moved {
			names = append(names, k)
		}
		sort.Strings(names)
		b.WriteString("    controller-scoped:\n")
		for _, k := range names {
			t := im.ctrl[k]
			fmt.Fprintf(&b, "      - { name: %s", l5x.Ident(t.Name))
			if d := strings.TrimSpace(t.Description); d != "" {
				fmt.Fprintf(&b, ", desc: %s", yamlQuote(d))
			}
			// The tag file does not carry a moved tag, so its attributes
			// ride here (ExternalAccess of a timer a program runs).
			if a := l5x.LogixAttrsOf(t); a != nil {
				var parts []string
				if a.ExternalAccess != "" {
					parts = append(parts, "external-access: "+yamlQuote(a.ExternalAccess))
				}
				if a.Radix != "" {
					parts = append(parts, "radix: "+yamlQuote(a.Radix))
				}
				if a.Constant {
					parts = append(parts, "constant: true")
				}
				fmt.Fprintf(&b, ", logix: { %s }", strings.Join(parts, ", "))
			}
			b.WriteString(" }\n")
		}
	}
	if len(im.msgExtras) > 0 {
		// What a Logix MSG holds that the block and its channel do not, so
		// the write-back gives each MESSAGE tag back as it was.
		names := make([]string, 0, len(im.msgExtras))
		for k := range im.msgExtras {
			names = append(names, k)
		}
		sort.Strings(names)
		b.WriteString("    messages:\n")
		for _, k := range names {
			x := im.msgExtras[k]
			fmt.Fprintf(&b, "      - { name: %s", k)
			if x.connected != "" {
				fmt.Fprintf(&b, ", connected-flag: %s", yamlQuote(x.connected))
			}
			if x.cache != "" {
				fmt.Fprintf(&b, ", cache-connections: %s", yamlQuote(x.cache))
			}
			if x.path != "" {
				fmt.Fprintf(&b, ", connection-path: %s", yamlQuote(x.path))
			}
			b.WriteString(" }\n")
		}
	}
	if im.record {
		im.writeRecord(&b)
	} else if len(tasks) == 1 {
		// One program: tell the writer its Logix names, so a deploy (or
		// `naut logix write`) puts it back where it was.
		t := tasks[0]
		if t.Program != "" && (t.Program != l5x.Ident(t.Program) || len(im.starts[t.Program]) > 0) {
			fmt.Fprintf(&b, "    program: %s\n", t.Program)
		}
		if t.Routine != "" && t.Routine != "MainRoutine" {
			fmt.Fprintf(&b, "    routine: %s\n", t.Routine)
		}
		if t.Task != nil {
			fmt.Fprintf(&b, "    task: %s\n", t.Task.Name)
			if t.Task.Type == "CONTINUOUS" {
				b.WriteString("    continuous: true\n")
			}
		}
	}
	return []byte(b.String())
}

// yamlQuote is s as a YAML double-quoted scalar.
func yamlQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

func (im *importer) fileName(base, ext string) string {
	if im.used == nil {
		im.used = map[string]bool{}
	}
	name := base + ext
	for i := 2; im.used[strings.ToLower(name)]; i++ {
		name = fmt.Sprintf("%s_%d%s", base, i, ext)
	}
	im.used[strings.ToLower(name)] = true
	return name
}

// driverStub is the commented driver: block the manifest carries when the
// logic reads alias inputs (#1754): the points an I/O driver must deliver,
// since an alias gets no start value and `naut check` warns until one does.
// Empty when there are none. It is all comment: the project's behaviour is
// the import's, the stub only says where the driver goes.
func driverStub(names []string) string {
	if len(names) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("# The logic reads these alias points, which are the physical I/O and have no\n")
	b.WriteString("# start value here. Until an I/O driver delivers them `naut run` faults\n")
	b.WriteString("# \"undefined tag\" reading one, and `naut check` warns. Add the driver for\n")
	b.WriteString("# the controller's I/O (or a simulated one for a first run) under driver:\n")
	b.WriteString("# or drivers:, delivering:\n")
	for _, n := range names {
		fmt.Fprintf(&b, "#   %s\n", n)
	}
	b.WriteString("# driver:\n#   type: <your I/O driver>\n")
	return b.String()
}

type recordTask struct {
	*progRecord
	Task *l5x.Task
}

// decideRecord sets record when a program became several nautilus
// programs (or lost its dispatcher main routine to the task order), so
// the manifest must say which files make up which Logix program. The
// record holds one Logix task: programs scheduled in different tasks, or
// in none, get no record, and the Logix target refuses the project as
// before (the note says why).
func (im *importer) decideRecord() {
	split := false
	for _, r := range im.records {
		split = split || r.Split
	}
	if !split {
		return
	}
	var task *l5x.Task
	for _, r := range im.records {
		switch {
		case r.Task == nil:
			im.proj.note(r.Name, -1, "programs", "the program is in no task, so target.logix.programs is not written: the Logix target takes one task")
			return
		case task == nil:
			task = r.Task
		case task != r.Task:
			im.proj.note(r.Name, -1, "programs", fmt.Sprintf("programs run in tasks %s and %s, so target.logix.programs is not written: the Logix target takes one task", task.Name, r.Task.Name))
			return
		}
	}
	im.record = true
}

// hidden is whether a source-protected routine or program may name a tag of
// the program prog ("" for a controller tag; a protected program names
// controller tags only, its own tags are its own): what a count of the
// readable routines' names says about the tag is then not the whole story,
// so the import takes nothing for unused, for the writer's, or for one no
// rung runs.
func (im *importer) hidden(prog string) bool {
	c := im.file.Controller
	if len(c.EncodedPrograms) > 0 && prog == "" {
		return true
	}
	for _, p := range c.Programs {
		if len(p.EncodedRoutines) > 0 && (prog == "" || strings.EqualFold(p.Name, prog)) {
			return true
		}
	}
	return false
}

// programNamed is the export's program of that name, nil when none.
func programNamed(c *l5x.Controller, name string) *l5x.Program {
	for _, p := range c.Programs {
		if strings.EqualFold(p.Name, name) {
			return p
		}
	}
	return nil
}

// writeRecord writes target.logix.task, continuous and programs: which
// files are which Logix program's routines (internal/project
// logixprograms.go). The task order of the manifest is the call order.
func (im *importer) writeRecord(b *strings.Builder) {
	task := im.records[0].Task
	fmt.Fprintf(b, "    task: %s\n", task.Name)
	if task.Type == "CONTINUOUS" {
		b.WriteString("    continuous: true\n")
	}
	b.WriteString("    # One Logix program per entry; its routines run in the order of tasks:.\n    programs:\n")
	for _, r := range im.records {
		fmt.Fprintf(b, "      - name: %s\n        main: %s\n", yamlName(r.Name), yamlName(r.Main))
		if len(r.Protected) > 0 {
			var names []string
			for _, n := range r.Protected {
				names = append(names, yamlName(n))
			}
			fmt.Fprintf(b, "        protected: [%s] # source-protected: no file, kept as the controller has them\n", strings.Join(names, ", "))
		}
		if d := r.Dispatcher; d != nil {
			fmt.Fprintf(b, "        dispatcher: { sheets: %d", d.Sheets)
			if len(d.Descriptions) > 0 {
				nums := make([]int, 0, len(d.Descriptions))
				for n := range d.Descriptions {
					nums = append(nums, n)
				}
				sort.Ints(nums)
				var parts []string
				for _, n := range nums {
					parts = append(parts, fmt.Sprintf("{ sheet: %d, text: %s }", n, yamlQuote(d.Descriptions[n])))
				}
				fmt.Fprintf(b, ", sheet-descriptions: [%s]", strings.Join(parts, ", "))
			}
			if d.Size != "" {
				fmt.Fprintf(b, ", sheet-size: %s", yamlQuote(d.Size))
			}
			if d.Orientation != "" {
				fmt.Fprintf(b, ", sheet-orientation: %s", yamlQuote(d.Orientation))
			}
			if len(d.TextBoxes) > 0 {
				var parts []string
				for _, tb := range d.TextBoxes {
					parts = append(parts, fmt.Sprintf("{ sheet: %d, x: %d, y: %d, text: %s }", tb.Sheet, tb.X, tb.Y, yamlQuote(tb.Text)))
				}
				fmt.Fprintf(b, ", text-boxes: [%s]", strings.Join(parts, ", "))
			}
			b.WriteString(" }\n")
		}
		b.WriteString("        routines:\n")
		for _, f := range r.Files {
			fmt.Fprintf(b, "          - { name: %s, file: %s", yamlName(f.Routine), yamlQuote(f.File))
			if f.Unscheduled {
				b.WriteString(", unscheduled: true")
			} else if f.At != nil {
				fmt.Fprintf(b, ", at: { sheet: %d, x: %d, y: %d }", f.At.Sheet, f.At.X, f.At.Y)
			}
			b.WriteString(" }\n")
		}
	}
}

// yamlName is a Logix name as a YAML scalar: plain when it is an
// identifier, quoted otherwise.
func yamlName(s string) string {
	switch strings.ToLower(s) {
	case "true", "false", "yes", "no", "on", "off", "null", "y", "n":
		return yamlQuote(s)
	}
	if s != "" && s == l5x.Ident(s) {
		return s
	}
	return yamlQuote(s)
}

// controllerAttributes are the controller's attributes of
// target.logix.controller-attributes, in key order, where the export's
// value differs from what the writer gives the processor family
// (writer.ControllerAttributeDefaults): an absent key is that default.
// Logix Designer gives every project a DataExchangeId, so an export's is
// always carried.
func controllerAttributes(c *l5x.Controller) [][2]string {
	def := writer.ControllerAttributeDefaults(c.ProcessorType, c.MajorRev)
	var out [][2]string
	for _, k := range []string{"AutoDiagsEnabled", "DataExchangeId", "InhibitAutomaticFirmwareUpdate", "WebServerEnabled"} {
		v, ok := c.Attrs[k]
		if d, has := def[k]; ok && (!has || v != d) {
			out = append(out, [2]string{k, v})
		}
	}
	return out
}

// pidTwinType finds the twin as a declaration's type (`x : NT_PID;`), and
// nothing else: a comment or a rung kept verbatim names it as the
// controller does.
var pidTwinType = regexp.MustCompile(`(?m)^(\s*\w+\s*:\s*(?:ARRAY\s*\[[^\]\n]*\]\s*OF\s+)?)NT_PID(\s*(?:;|:=))`)

// nautilusPID spells the twin's instances in the imported sources as
// nautilus's PID, which the writer writes as the twin again.
func nautilusPID(files map[string][]byte) {
	for name, src := range files {
		if strings.HasSuffix(name, ".st") || strings.HasSuffix(name, ".ld") {
			files[name] = pidTwinType.ReplaceAll(src, []byte("${1}PID${2}"))
		}
	}
}
