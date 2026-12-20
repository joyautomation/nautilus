package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
)

// recordedProject reads the manifest of a project that records its Logix
// programs (target.logix.programs).
func recordedProject(dir string) (*project.Manifest, error) {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, err
	}
	if m.Target == nil || m.Target.Logix == nil || len(m.Target.Logix.Programs) == 0 {
		return nil, fmt.Errorf("%s records no Logix programs (target.logix.programs): a project of one routine is written whole, naut logix write <program>", filepath.Join(dir, project.ManifestName))
	}
	if probs := logixRecordProblems(dir, m); len(probs) > 0 {
		return nil, fmt.Errorf("%s: %s", filepath.Join(dir, project.ManifestName), probs[0])
	}
	return m, nil
}

// readUpload reads a controller's whole export.
func readUpload(path string) ([]byte, *l5x.File, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	f, err := l5x.Parse(raw)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Controller == nil || f.Partial() {
		return nil, nil, fmt.Errorf("%s is an export of a part (%s), not of the whole controller", path, f.TargetType)
	}
	return raw, f, nil
}

// readBase is the project's base; a file that says nothing to this naut is
// reported and reads as none, but for an online edit (strict): nobody looks
// at that one in between, and the file may say that the controller changed
// the very routine.
func readBase(who, dir string, strict bool) (*deploy.Base, error) {
	b, err := deploy.ReadBase(dir)
	var bad *deploy.BaseUnreadableError
	if errors.As(err, &bad) && strict && bad.OlderWriter {
		return nil, fmt.Errorf("%s: %s: an online edit needs to know what it says, so nothing is sent (the one way out is the command above, once per structured text routine)", bad.Path, bad.Why)
	}
	if errors.As(err, &bad) && strict {
		return nil, fmt.Errorf("%s: %s: an online edit needs to know what it says, so nothing is sent: repair it, or take it back from version control", bad.Path, bad.Why)
	}
	if errors.As(err, &bad) {
		fmt.Fprintf(os.Stderr, "%s: warning: %v\n", who, err)
		return nil, nil
	}
	return b, err
}

// baseWayOut is what a base of another controller can be put right with.
const baseWayOut = "if the controller was renamed, `naut logix base --controller CONTROLLER --from UPLOAD.L5X` takes this one as the base's own, only if it is the same controller under a new name: everything else in the file is still believed; if it is another controller, `naut logix import` again from its export, which writes the project's source files again"

// onlineNewTags are the types, by "TYPE/LANGUAGE" of the routine, an online
// edit makes a new program tag of: each had its value on the first scan of
// the new code on Echo (2026-12-20). No other goes in without such a run.
var onlineNewTags = map[string]bool{"DINT/RLL": true, "TIMER/RLL": true, "COUNTER/RLL": true, "BOOL/RLL": true, "SINT/RLL": true, "INT/RLL": true, "REAL/RLL": true, "LREAL/RLL": true,
	"DINT/ST": true, "BOOL/ST": true, "REAL/ST": true,
	"BOOL/FBD": true, "REAL/FBD": true, "FBD_TIMER/FBD": true, "FBD_MATH/FBD": true, "FBD_COMPARE/FBD": true, "SELECT/FBD": true, "FBD_ONESHOT/FBD": true,
	"FBD_BOOLEAN_AND/FBD": true, "FBD_BOOLEAN_OR/FBD": true, "FBD_BOOLEAN_XOR/FBD": true, "FBD_BOOLEAN_NOT/FBD": true,
	"DOMINANT_SET/FBD": true, "DOMINANT_RESET/FBD": true}

// planLogixOnto compares a recorded project with an upload of its
// controller: what would go, what stays and why.
// online says it is an online edit's plan, and only then names the one
// routine it sends, "" for all of them.
func planLogixOnto(who, dir string, upload []byte, uf *l5x.File, overwrite []string, online bool, only string) (*deploy.OntoPlan, error) {
	return planLogixProject(who, dir, upload, uf, overwrite, online, only, false)
}

// planLogixProject is planLogixOnto; definitions adds the definitions no
// program uses (target.logix.definitions) to the comparison, as a download
// judges them: kept and equal is the same, and what a write of the whole
// project would refuse of them refuses.
func planLogixProject(who, dir string, upload []byte, uf *l5x.File, overwrite []string, online bool, only string, definitions bool) (*deploy.OntoPlan, error) {
	m, err := recordedProject(dir)
	if err != nil {
		return nil, err
	}
	base, err := readBase(who, dir, online)
	if err != nil {
		return nil, err
	}
	if err := base.CheckController(uf); err != nil {
		return nil, fmt.Errorf("%w: %s", err, baseWayOut)
	}
	var defs *logixDefs
	if definitions {
		defs, err = projectDefinitions(dir, m)
		if err != nil {
			defs = unreadDefinitions(m.Target.Logix.Definitions, err)
		}
	}
	// A download's new tag starts at the value of the import's upload where
	// the import kept it (target.logix.definitions.tags); write --onto and
	// an online edit give it the project's.
	r := logixRenderRecordedWith(dir, m, uf, diff.Options{NotCarried: logixNotCarriedIn(uf)}, defs.send().TagsOnly())
	// A guard: the settings are read by the lowering the render has passed by
	// now, so none is here today. If the two ever part, the routine must not be
	// written with a setting nobody compared.
	for name, why := range r.unsettled {
		r.unrendered[name] = why
	}
	for name := range r.incomplete {
		delete(r.unrendered, name)
	}
	if definitions {
		defs.refuseIn(&r.opts)
		r.pieces = append(r.pieces, defs.piece(m.Target.Logix.Controller)...)
	}
	p, err := deploy.PlanOnto(deploy.OntoInput{
		Upload: upload, Pieces: r.pieces, Options: r.opts, Unrendered: r.unrendered, Incomplete: r.incomplete,
		Settings: r.settings, Base: base, Overwrite: overwrite, Online: online, Only: only, OnlineNew: onlineNewTags,
	})
	if err != nil || defs == nil {
		return p, err
	}
	keptNewTags(p, defs, r.pieces)
	// A download refuses what a write of the whole project refuses of the
	// definitions no program uses (#1962), by name; an online edit or a
	// write --onto keeps the controller's own.
	p.Kept = slices.DeleteFunc(p.Kept, func(it deploy.OntoItem) bool {
		why := defs.refused[it.Name]
		if why != "" {
			p.Refusals = append(p.Refusals, it.Name+": "+why)
		}
		return why != ""
	})
	return p, nil
}

// runLogixWriteOnto is `naut logix write --project DIR --onto UPLOAD.L5X`:
// the controller's own export with what the project changed in it.
//
// Exit 0 written (a plan that changes nothing writes the upload as it is),
// 1 refused and nothing written, 2 usage or a file that does not read. A
// run that writes nothing leaves an older OUT alone and says so.
func runLogixWriteOnto(dir, onto, out string, overwrite []string) int {
	const who = "naut logix write"
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 2
	}
	older := false // OUT is there before this run
	if out != "" {
		var err error
		if older, err = outputMayGo(out, onto); err != nil {
			return fail(err)
		}
	}
	code := writeLogixOnto(who, dir, onto, out, overwrite)
	if code != 0 && older {
		fmt.Fprintf(os.Stderr, "%s: %s is from an earlier run, not this one\n", who, out)
	}
	return code
}

// outputMayGo says whether a file is in OUT's place already, and refuses one
// that is the upload, by any name, or no L5X export.
func outputMayGo(out, onto string) (older bool, err error) {
	fi, err := os.Stat(out)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if up, err := os.Stat(onto); err == nil && os.SameFile(fi, up) {
		return false, fmt.Errorf("-o is the upload itself; write the result beside it")
	}
	if fi.IsDir() {
		return false, fmt.Errorf("-o %s is a directory; name a file", out)
	}
	if !fi.Mode().IsRegular() {
		return false, nil // a device or a pipe
	}
	if _, err := l5x.ParseFile(out); err != nil {
		return false, fmt.Errorf("-o %s is there and is not an L5X export, so it is not written over; name another file", out)
	}
	return true, nil
}

// recordSent notes in logix-base.json what the file just written holds, so
// that the next write knows this one when the controller has it. A base
// that does not read stays as it is.
func recordSent(who, dir string, p *deploy.OntoPlan) {
	b, err := deploy.ReadBase(dir)
	if err != nil && p.Empty() {
		return
	}
	if err == nil {
		if b == nil {
			if len(p.Replace)+len(p.Add)+len(p.Settings) == 0 {
				return // new tags alone: without a base, the next plan warns of them anyway
			}
			b = p.NewBase()
		}
		if !p.RecordSent(b) {
			return
		}
		err = b.Write(dir)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: warning: %s does not say what was written, so once the controller has it, it reads as a change made there: %v\n", who, deploy.BaseName, err)
		return
	}
	what := "what was sent"
	if p.Empty() {
		what = "the controller holds the last write"
	}
	fmt.Fprintf(os.Stderr, "wrote %s: %s; commit it\n", filepath.Join(dir, deploy.BaseName), what)
}

func writeLogixOnto(who, dir, onto, out string, overwrite []string) int {
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 2
	}
	upload, uf, err := readUpload(onto)
	if err != nil {
		return fail(err)
	}
	if code := checkBeforeWrite(who, dir, "logix", "nothing written"); code != 0 {
		return code
	}
	p, err := planLogixOnto(who, dir, upload, uf, overwrite, false, "")
	if err != nil {
		var other *deploy.ControllerMismatch
		if errors.As(err, &other) {
			fmt.Fprintf(os.Stderr, "%s: refused: %v; nothing written\n", who, err)
			return 1
		}
		return fail(err)
	}
	printOntoPlan(os.Stderr, p)
	if len(p.Refusals) > 0 {
		fmt.Fprintf(os.Stderr, "%s: refused; nothing written\n", who)
		return 1
	}
	doc, err := p.Document()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 1
	}
	if out == "" {
		if _, err := os.Stdout.Write(doc); err != nil {
			return fail(err)
		}
		return 0
	}
	if err := deploy.WriteWhole(out, doc); err != nil {
		return fail(err)
	}
	fmt.Fprintf(os.Stderr, "wrote %s\n", out)
	recordSent(who, dir, p)
	return 0
}

// printOntoPlan lists a plan: what goes, what stays, what refuses it.
func printOntoPlan(w io.Writer, p *deploy.OntoPlan) {
	list := func(head string, items []deploy.OntoItem) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintln(w, head)
		for _, it := range items {
			fmt.Fprintf(w, "  %s\n", it.Name)
			for _, d := range it.Details {
				fmt.Fprintf(w, "      %s\n", d)
			}
		}
	}
	if p.Empty() && len(p.Refusals) == 0 {
		if len(p.NotSent) == 0 {
			fmt.Fprintln(w, "nothing to send: the project changes nothing on the controller")
		} else {
			fmt.Fprintln(w, "no change of the project's goes; what differs stays as the controller has it, see below")
		}
	}
	list("routines to replace:", p.Replace)
	list("routines to add:", p.Add)
	list("tags to add:", p.Tags)
	list("settings to change:", p.Settings)
	list("NOT sent, the controller's stays:", p.NotSent)
	list("kept as the controller has them (they differed at the import, and neither side has changed them since):", p.Differing)
	list("kept, not compared (only on the controller, or not comparable):", groupSameReason(p.Kept))
	fmt.Fprintln(w, "the values of tags the controller has are not compared: the controller's stay, and a changed init: is not written")
	for _, r := range p.Refusals {
		fmt.Fprintln(w, "refused:", r)
	}
}

// recordsPrograms says the project in dir records its Logix programs, so
// its online edit is one routine's (logixProjectEdit). A manifest that does
// not read says no: the caller reads it again and reports it.
func recordsPrograms(dir string) bool {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	return err == nil && m.Target != nil && m.Target.Logix != nil && len(m.Target.Logix.Programs) > 0
}

// loadLogixRecord is a recorded project as far as an online edit needs it
// before it knows its routine: the controller, the gates, the journal.
func loadLogixRecord(dir string) (*logixProject, error) {
	m, err := recordedProject(dir)
	if err != nil {
		return nil, err
	}
	for _, rp := range m.Target.Logix.Programs {
		for _, rr := range rp.Routines {
			return loadLogixProjectFile(dir, m, rr.File, m.Tasks[0].Scan)
		}
	}
	return nil, fmt.Errorf("%s: target.logix.programs names no routine with a file", project.ManifestName)
}

// logixProjectEdit is the project in dir as deploy.RunProjectEdit asks for
// it. routine is "" or a routine the project records, in any case. The plan
// and what is written into the base are said on say.
func logixProjectEdit(who, dir, routine string, overwrite []string, say io.Writer) (deploy.ProjectEdit, error) {
	m, err := recordedProject(dir)
	if err != nil {
		return deploy.ProjectEdit{}, err
	}
	if _, err := readBase(who, dir, true); err != nil {
		return deploy.ProjectEdit{}, err // before the minute an upload takes
	}
	files, names := map[string]project.LogixRoutine{}, []string{}
	generated := map[string]bool{}
	owner := map[string]string{}
	for _, rp := range m.Target.Logix.Programs {
		if rp.Dispatcher != nil {
			generated[strings.ToLower(rp.Name+"/"+rp.Main)] = true
			names = append(names, rp.Name+"/"+rp.Main)
		}
		for _, rr := range rp.Routines {
			k := strings.ToLower(rp.Name + "/" + rr.Name)
			files[k], owner[k] = rr, rp.Name
			names = append(names, rp.Name+"/"+rr.Name)
		}
	}
	if routine != "" {
		found := ""
		for _, n := range names {
			if strings.EqualFold(n, routine) {
				found = n
			}
		}
		if found == "" {
			return deploy.ProjectEdit{}, fmt.Errorf("--routine %s: the project records no routine of that name (PROGRAM/ROUTINE): %s", routine, strings.Join(names, ", "))
		}
		routine = found
	}
	return deploy.ProjectEdit{
		Routine: routine,
		Plan: func(upload []byte, uf *l5x.File, only string) (*deploy.OntoPlan, error) {
			return planLogixOnto(who, dir, upload, uf, overwrite, true, only)
		},
		Generated: func(n string) bool { return generated[strings.ToLower(n)] },
		Source: func(n string, uf *l5x.File) (string, deploy.Target, error) {
			k := strings.ToLower(n)
			rr, ok := files[k]
			if !ok {
				return "", deploy.Target{}, fmt.Errorf("routine %s: the project has no file for it", n)
			}
			p, err := loadLogixProjectFile(dir, m, rr.File, m.Tasks[0].Scan)
			if err != nil {
				return "", deploy.Target{}, err
			}
			// As the plan's render took them: without the incomplete blocks
			// this routine does not name, and an FBD program's tags by the
			// project's marks.
			o := logixWriterOptions(p, owner[k], rr.Name, uf, &diff.Options{Refuse: map[string]string{}})
			t := p.target
			t.Libs, t.ProgramTags = o.Libs, o.ProgramTags
			// Only what this routine names: another routine's new tag is no
			// reason to refuse it, and must not travel with it.
			t.AllTags = false
			return p.source, t, nil
		},
		Show: func(p *deploy.OntoPlan) { printOntoPlan(say, p) },
		Sending: func(p *deploy.OntoPlan) (func() error, error) {
			b, err := deploy.ReadBase(dir)
			if err != nil {
				return nil, err
			}
			if b == nil {
				return func() error { return nil }, nil // --overwrite without a base: nothing to note it in
			}
			undo := p.NoteSent(b)
			if err := b.Write(dir); err != nil {
				return nil, err
			}
			return func() error {
				b, err := deploy.ReadBase(dir)
				if err != nil || b == nil {
					return err
				}
				undo(b)
				return b.Write(dir)
			}, nil
		},
		Loaded: func(p *deploy.OntoPlan) error {
			b, err := deploy.ReadBase(dir)
			if err != nil || b == nil || !p.TakeLoaded(b) {
				return err
			}
			if err := b.Write(dir); err != nil {
				return err
			}
			fmt.Fprintf(say, "wrote %s: the controller holds what was sent before; commit it\n", filepath.Join(dir, deploy.BaseName))
			return nil
		},
		Settle: func(p *deploy.OntoPlan, n string, r deploy.BaseRoutine) error {
			b, err := deploy.ReadBase(dir)
			if err != nil {
				return err // one this naut cannot read is never written over
			}
			if b == nil {
				b = p.NewBase()
			}
			p.Settle(b, n, r)
			if err := b.Write(dir); err != nil {
				return err
			}
			fmt.Fprintln(say, "wrote", filepath.Join(dir, deploy.BaseName)+":", n, "is settled; commit it")
			return nil
		},
	}, nil
}

// logixProjectDownload is the project in dir as deploy.RunProjectDownload
// asks for it: every routine it changed, onto the controller's own project.
// The plan and what is written into the base are said on say.
func logixProjectDownload(who, dir string, overwrite []string, say io.Writer) (deploy.ProjectDownload, error) {
	if _, err := recordedProject(dir); err != nil {
		return deploy.ProjectDownload{}, err
	}
	if _, err := readBase(who, dir, true); err != nil {
		return deploy.ProjectDownload{}, err // before the minute an upload takes
	}
	return deploy.ProjectDownload{
		Plan: func(upload []byte, uf *l5x.File) (*deploy.OntoPlan, error) {
			return planLogixProject(who, dir, upload, uf, overwrite, true, "", true)
		},
		Show: func(p *deploy.OntoPlan) { printOntoPlan(say, p) },
		Settled: func(p *deploy.OntoPlan, after []byte) error {
			b, err := deploy.ReadBase(dir)
			if err != nil {
				return err // one this naut cannot read is never written over
			}
			if b == nil {
				b = p.NewBase()
			}
			if err := p.SettleDownload(b, after); err != nil {
				return err
			}
			if err := b.Write(dir); err != nil {
				return err
			}
			fmt.Fprintln(say, "wrote", filepath.Join(dir, deploy.BaseName)+": what the download sent is settled; commit it")
			return nil
		},
	}, nil
}

// writeImportBase records what the import found, routine by routine
// (logix-base.json), for a project that records its Logix programs. An
// import without a base is still an import: what stands in the way is
// printed, and no older base is left beside the new files.
func writeImportBase(dir string, uf *l5x.File, upload []byte) {
	path := filepath.Join(dir, deploy.BaseName)
	b, err := importBase(dir, uf, upload)
	if err == nil && b != nil {
		if err = b.Write(dir); err == nil {
			fmt.Println("wrote", path)
			return
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "naut logix import: warning: %s is not written, so a write of a changed routine will ask for it by name: %v\n", deploy.BaseName, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(os.Stderr, "naut logix import: warning: an older %s is left: %v\n", path, err)
	}
}

// importBase is the base of a project as just imported, nil when it records
// no Logix programs.
func importBase(dir string, uf *l5x.File, upload []byte) (*deploy.Base, error) {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, err
	}
	if m.Target == nil || m.Target.Logix == nil || len(m.Target.Logix.Programs) == 0 || uf.Partial() {
		return nil, nil
	}
	if probs := logixRecordProblems(dir, m); len(probs) > 0 {
		return nil, errors.New(probs[0])
	}
	r := logixRenderRecorded(dir, m, uf, diff.Options{})
	up, err := diff.Fingerprints(upload)
	if err != nil {
		return nil, err
	}
	pr, err := deploy.PieceFingerprints(r.pieces)
	if err != nil {
		return nil, err
	}
	b := deploy.NewBase()
	b.MadeFrom(uf)
	b.SetHad(uf)
	if err := b.SetDiffering(upload, r.pieces, r.opts); err != nil {
		return nil, err
	}
	for _, rp := range m.Target.Logix.Programs {
		names := []string{}
		if rp.Dispatcher != nil {
			names = append(names, rp.Main)
		}
		for _, rr := range rp.Routines {
			names = append(names, rr.Name)
		}
		for _, n := range names {
			name := rp.Name + "/" + n
			if s := up[strings.ToLower(name)]; s.Sum != "" {
				b.Routines[name] = deploy.BaseRoutine{Controller: s.Sum, Project: pr[strings.ToLower(name)].Sum}
			}
		}
	}
	for _, s := range r.settings {
		if !deploy.Stated(s.CodeValue) {
			continue
		}
		if v, ok := deploy.ControllerSetting(uf, s.CodeValue); ok {
			b.Settings[deploy.SettingName(s.CodeValue)] = v
		}
	}
	return b, nil
}

const logixBaseUsage = `usage: naut logix base --accept PROGRAM/ROUTINE --from UPLOAD.L5X [--project DIR]
       naut logix base --accept PROGRAM.TAG.PRE --from UPLOAD.L5X [--project DIR]
       naut logix base --accept PROGRAM.TAG --from UPLOAD.L5X [--project DIR]
       naut logix base --controller CONTROLLER --from UPLOAD.L5X [--project DIR]
       naut logix base --accept ... --from UPLOAD.L5X --controller CONTROLLER [--project DIR]

Takes the controller's version of one routine (or one block setting, or the
deletion of a routine or a tag) as the new base, from a fresh upload. Use it after both sides changed a routine and
you merged the controller's change into the project by hand: the next write
then replaces the controller's routine with the project's. It changes
logix-base.json and nothing else.

The base names the controller it was made from. An upload of another
controller is refused. Without --accept, --controller CONTROLLER (the
upload's own) only restamps the base as this controller's from now on, and
changes nothing else: use it only for the same controller under a new name,
because everything else in the file is still believed. With --accept it
does both.
`

// runLogixBase is `naut logix base --accept NAME --from UPLOAD.L5X`.
func runLogixBase(args []string) int {
	const who = "naut logix base"
	fs := flag.NewFlagSet("logix base", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(os.Stderr, logixBaseUsage) }
	accept := fs.String("accept", "", "the routine (PROGRAM/ROUTINE), block setting (PROGRAM.TAG.PRE) or deleted tag (PROGRAM.TAG)")
	from := fs.String("from", "", "a fresh export of the whole controller")
	controller := fs.String("controller", "", "the controller the base is for from now on, when the upload's is not the one it names (a renamed controller)")
	dir := fs.String("project", ".", "the project")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if (*accept == "" && *controller == "") || *from == "" || fs.NArg() > 0 {
		fmt.Fprint(os.Stderr, logixBaseUsage)
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "%s: %v\n", who, err)
		return 2
	}
	// The plain restamp changes no entry and reads no project record, so a
	// one-routine project (which records no programs) can run it too.
	var m *project.Manifest
	if *accept != "" {
		var err error
		if m, err = recordedProject(*dir); err != nil {
			return fail(err)
		}
	}
	upload, uf, err := readUpload(*from)
	if err != nil {
		return fail(err)
	}
	if *accept == "" {
		return restampBase(*dir, *controller, uf)
	}
	// A file that does not read is not replaced: it may be a newer naut's,
	// or hold a merge to finish.
	b, err := deploy.ReadBase(*dir)
	var bad *deploy.BaseUnreadableError
	if errors.As(err, &bad) && bad.OlderWriter {
		// The one way out the message names: the old file's entries of
		// structured text routines are of text no longer sent, so they go
		// (the controller's upload says which routines those are); the
		// rest of the file stays.
		var dropped int
		b, dropped, err = deploy.ReadOlderBase(*dir, func(key string) bool { return uploadRoutineIsST(uf, key) })
		if err != nil {
			return fail(err)
		}
		fmt.Printf("%s was written by an older naut: its entries for %d structured text routine(s) are dropped, the rest is kept\n", deploy.BaseName, dropped)
	} else if err != nil {
		return fail(fmt.Errorf("%w; nothing accepted (put the file right, or delete it)", err))
	}
	if b == nil {
		b = deploy.NewBase()
		b.MadeFrom(uf)
	}
	var said string // what the stamp changed, said once the file is written
	switch {
	case *controller != "":
		if !strings.EqualFold(*controller, uf.Controller.Name) {
			return fail(fmt.Errorf("--controller %s: the upload is of controller %q", *controller, uf.Controller.Name))
		}
		if b.Controller != "" && !strings.EqualFold(b.Controller, uf.Controller.Name) {
			said = fmt.Sprintf("%s was made from controller %q: it is now for controller %q\n", deploy.BaseName, b.Controller, uf.Controller.Name)
		}
		b.MadeFrom(uf)
	case b.Controller == "":
		b.MadeFrom(uf)
		said = fmt.Sprintf("%s named no controller, so it could not be checked against this upload: it is now for controller %q\n", deploy.BaseName, uf.Controller.Name)
	default:
		if err := b.CheckController(uf); err != nil {
			return fail(fmt.Errorf("%w; nothing accepted: %s", err, baseWayOut))
		}
	}
	r := logixRenderRecorded(*dir, m, uf, diff.Options{NotCarried: logixNotCarriedIn(uf)})
	lines, err := b.Accept(*accept, upload, r.pieces, r.opts, r.settings)
	if err != nil {
		return fail(err)
	}
	if err := b.Write(*dir); err != nil {
		return fail(err)
	}
	fmt.Print(said)
	for _, l := range lines {
		fmt.Println(l)
	}
	fmt.Println("wrote", filepath.Join(*dir, deploy.BaseName))
	return 0
}

// restampBase is `naut logix base --controller CONTROLLER --from UPLOAD.L5X`
// without --accept: the base is for the upload's controller from now on, and
// nothing else in it changes. A base that is missing or does not read is not
// made or replaced here.
func restampBase(dir, controller string, uf *l5x.File) int {
	fail := func(err error) int {
		fmt.Fprintf(os.Stderr, "naut logix base: %v\n", err)
		return 2
	}
	if !strings.EqualFold(controller, uf.Controller.Name) {
		return fail(fmt.Errorf("--controller %s: the upload is of controller %q", controller, uf.Controller.Name))
	}
	b, err := deploy.ReadBase(dir)
	if err != nil {
		return fail(fmt.Errorf("%w; nothing restamped (put the file right)", err))
	}
	if b == nil {
		return fail(fmt.Errorf("there is no %s to restamp: `naut logix import` makes one", deploy.BaseName))
	}
	was := b.Controller
	b.MadeFrom(uf)
	if err := b.Write(dir); err != nil {
		return fail(err)
	}
	switch {
	case was == "":
		fmt.Printf("%s named no controller: it is now for controller %q; nothing else changed\n", deploy.BaseName, uf.Controller.Name)
	case strings.EqualFold(was, uf.Controller.Name):
		fmt.Printf("%s was already for controller %q; nothing else changed\n", deploy.BaseName, uf.Controller.Name)
	default:
		fmt.Printf("%s was made from controller %q: it is now for controller %q; nothing else changed\n", deploy.BaseName, was, uf.Controller.Name)
	}
	fmt.Printf("%s now vouches for %d preset(s) at controller %q\n", deploy.BaseName, len(b.Settings), uf.Controller.Name)
	fmt.Println("wrote", filepath.Join(dir, deploy.BaseName))
	return 0
}

// uploadRoutineIsST says whether the upload holds the routine PROGRAM/ROUTINE
// as structured text.
func uploadRoutineIsST(uf *l5x.File, key string) bool {
	prog, routine, ok := strings.Cut(key, "/")
	if !ok || uf == nil || uf.Controller == nil {
		return false
	}
	for _, pg := range uf.Controller.Programs {
		if pg.Name != prog {
			continue
		}
		for _, r := range pg.Routines {
			if r.Name == routine {
				return strings.EqualFold(r.Type, "ST")
			}
		}
	}
	return false
}

// groupSameReason folds the items that say the same thing into one: their
// names on one line (in the order they came), the reason once under it. An
// item with a reason of its own stays as it is. Every name is still there.
func groupSameReason(items []deploy.OntoItem) []deploy.OntoItem {
	var out []deploy.OntoItem
	at := map[string]int{} // reasons joined -> index in out
	for _, it := range items {
		if len(it.Details) == 0 {
			out = append(out, it)
			continue
		}
		key := strings.Join(it.Details, "\x00")
		i, ok := at[key]
		if !ok {
			at[key] = len(out)
			out = append(out, deploy.OntoItem{Name: it.Name, Details: it.Details})
			continue
		}
		out[i].Name += ", " + it.Name
	}
	return out
}
