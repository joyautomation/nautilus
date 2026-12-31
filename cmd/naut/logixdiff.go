package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
	"github.com/joyautomation/nautilus/runtime"
)

// runLogixDiff is `naut logix diff <upload.L5X> [--project dir]`: does the
// L5X nautilus's writer would send for the project say what the upload
// (a controller's export) says? It reads files only. The comparison is on
// the Logix side (logix/diff); the writer runs here, and whatever it
// refuses comes back as REFUSED, never as a guess.
//
// Exit 0 nothing changed (EQUIVALENT-TEXT is listed and still 0), 1 something
// CHANGED, 3 something is REFUSED or NOT-CARRIED (the comparison is not
// complete), 2 usage or a file that does not parse.
func runLogixDiff(args []string) int {
	fs := flag.NewFlagSet("logix diff", flag.ContinueOnError)
	dir := fs.String("project", ".", "the nautilus project whose Logix output is compared")
	all := fs.Bool("v", false, "also list the items that are the SAME")
	asJSON := fs.Bool("json", false, "print one JSON object (every item, SAME included) instead of text")
	noValues := fs.Bool("ignore-values", false, "leave the tags' values out of the comparison (a running controller's have moved) and list the block settings that differ: enough before an online edit, not before a download")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() >= 1 { // flags may follow the file
		first := fs.Arg(0)
		if err := fs.Parse(fs.Args()[1:]); err != nil {
			return 2
		}
		args = append([]string{first}, fs.Args()...)
	} else {
		args = nil
	}
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut logix diff [--project dir] [-v] [--json] [--ignore-values] <upload.L5X>")
		return 2
	}
	upRaw, err := os.ReadFile(args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix diff:", err)
		return 2
	}
	if _, err := os.Stat(filepath.Join(*dir, project.ManifestName)); err != nil {
		fmt.Fprintf(os.Stderr, "naut logix diff: %s has no %s: %v\n", *dir, project.ManifestName, err)
		return 2
	}
	rep, cause, err := logixDiffReport(*dir, upRaw, false)
	if err == nil && *noValues {
		with := rep
		if rep, cause, err = logixDiffReport(*dir, upRaw, true); err == nil {
			rep.WithoutValues(with)
			rep.Settings, rep.SettingsUnread = logixSettingDiffs(*dir, upRaw)
		}
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix diff:", err)
		return 2
	}
	if *asJSON {
		if err := rep.WriteJSON(os.Stdout, cause); err != nil {
			fmt.Fprintln(os.Stderr, "naut logix diff:", err)
			return 2
		}
		return rep.ExitCode()
	}
	if cause != "" {
		fmt.Fprintf(os.Stderr, "naut logix diff: not everything could be rendered, so what could not is REFUSED (%s)\n", cause)
	}
	rep.Write(os.Stdout, *all)
	return rep.ExitCode()
}

// logixDiffReport renders the project the way the writer would send it and
// compares that with the upload. A project with one task is one render; one
// with several is rendered task by task (each task's program file is the
// routine of the upload it was imported from), and what no render carries
// is REFUSED with the project-wide cause, named by the caller once.
// ignoreValues leaves the tags' values out (diff.Options.IgnoreValues).
func logixDiffReport(dir string, upRaw []byte, ignoreValues bool) (*diff.Report, string, error) {
	rep, cause, err := logixDiffProject(dir, upRaw, ignoreValues)
	if err != nil {
		return rep, cause, err
	}
	// How a definition no program uses gets carried: a project imported
	// before definitions.L5X has none, and a line taken out of
	// target.logix.definitions.sources leaves one off on purpose.
	m, merr := project.ReadManifest(os.DirFS(dir), "")
	if merr != nil {
		return rep, cause, err
	}
	how := "a write of the whole project would leave it off the controller; naut logix import of a fresh upload keeps it as it is (definitions.L5X)"
	if m.Target != nil && m.Target.Logix != nil && m.Target.Logix.Definitions != nil {
		how = "a write of the whole project would leave it off the controller: target.logix.definitions.sources does not list it"
	}
	uf, perr := l5x.Parse(upRaw)
	if perr != nil || uf.Controller == nil {
		return rep, cause, nil
	}
	own := map[string]bool{} // not a type a module or Logix itself defines
	for _, d := range writer.DefinitionsOf(uf.Controller) {
		own[strings.ToLower(d.Name)] = true
	}
	for i, it := range rep.Items {
		left := it.Verdict == diff.NotCarried || it.Verdict == diff.Changed && it.InUpload && !it.InProject
		if left && (it.Kind == "aoi" || it.Kind == "udt") && own[strings.ToLower(it.Name)] {
			rep.Items[i].Details = append(it.Details, how)
		}
	}
	return rep, cause, nil
}

// logixSettingDiffs are the block settings the project's source states that
// the upload has at another value, and where they do not read. What else
// stands in the way of the project is the comparison's to say.
func logixSettingDiffs(dir string, upRaw []byte) ([]diff.SettingDiff, []string) {
	uf, err := l5x.Parse(upRaw)
	if err != nil {
		return nil, nil
	}
	settings, unread := logixSettingsOf(dir, uf)
	return deploy.SettingDiffs(uf, settings), unread
}

// logixSettingsOf are the block settings the project's source states, each
// with its routine, and where they do not read.
func logixSettingsOf(dir string, uf *l5x.File) ([]deploy.Setting, []string) {
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil || m.Target == nil || m.Target.Logix == nil {
		return nil, nil
	}
	var settings []deploy.Setting
	var unread []string
	read := func(file, program, routine string, scan project.Duration) {
		p, err := loadLogixProjectFile(dir, m, file, scan)
		// Names the manifest leaves out are the writer's own choice.
		prog, rout := program, routine
		if prog == "" && err == nil {
			prog = runtime.POUOf(p.source)
		}
		if rout == "" {
			rout = "MainRoutine"
		}
		name := prog + "/" + rout
		if err != nil {
			unread = append(unread, name+": "+err.Error())
			return
		}
		vals, bad := logixSettings(p, program, routine, uf)
		if bad != "" {
			unread = append(unread, name+": "+bad)
		}
		for _, v := range vals {
			settings = append(settings, deploy.Setting{Routine: name, CodeValue: v})
		}
	}
	scan := project.Duration(0)
	if len(m.Tasks) > 0 {
		scan = m.Tasks[0].Scan
	}
	for _, rp := range m.Target.Logix.Programs {
		for _, rr := range rp.Routines {
			read(rr.File, rp.Name, rr.Name, scan)
		}
	}
	if len(m.Target.Logix.Programs) == 0 {
		for _, t := range m.Tasks {
			if tgt := m.Target.Logix; len(m.Tasks) == 1 {
				read(t.Program, tgt.Program, tgt.Routine, t.Scan)
				continue
			}
			prog, rout := uploadRoutineByFile(uf, strings.TrimSuffix(filepath.Base(t.Program), filepath.Ext(t.Program)))
			if prog == "" {
				unread = append(unread, t.Program+": the upload has no routine of that name")
				continue
			}
			read(t.Program, prog, rout, t.Scan)
		}
	}
	return settings, unread
}

// logixDiffProject is logixDiffReport's comparison.
func logixDiffProject(dir string, upRaw []byte, ignoreValues bool) (*diff.Report, string, error) {
	uf, err := l5x.Parse(upRaw)
	if err != nil {
		return nil, "", fmt.Errorf("upload: %w", err)
	}
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, "", err
	}
	opts := diff.Options{NotCarried: logixNotCarriedIn(uf), Refuse: map[string]string{}, IgnoreValues: ignoreValues}
	var renders []diff.Piece
	cause := ""
	if m.Target != nil && m.Target.Logix != nil && len(m.Target.Logix.Programs) > 0 {
		return logixDiffRecorded(dir, m, uf, upRaw, opts)
	}
	if len(m.Tasks) == 1 {
		p, err := loadLogixProjectTask(dir, 0, true)
		if err != nil {
			opts.RefuseAll = err.Error()
			cause = err.Error()
			rep, err := diff.CompareXML(upRaw, nil, opts)
			return rep, cause, err
		}
		prog, rout := uploadRoutine(uf, p.target.Program, p.target.Routine)
		if p.target.Language == "fbd" {
			opts.Partial = "an FBD program renders as its routine and its own tags offline; the controller-scope declarations are not rendered"
		}
		p.definitions.refuseIn(&opts)
		pieces, why := logixRender(p, p.target.Program, p.target.Routine, uf, &opts)
		if why == "" && p.target.Language == "fbd" {
			// An FBD program's download is built on the controller's own
			// project, which keeps them.
			pieces = append(pieces, p.definitions.piece(p.target.Controller)...)
		}
		if why != "" {
			cause = why
			if prog == "" {
				opts.RefuseAll = why
				rep, err := diff.CompareXML(upRaw, nil, opts)
				return rep, cause, err
			}
			opts.Refuse["routine "+prog+"/"+rout] = why
			opts.Partial = "not rendered: the writer refused the project's routine (" + clip80(why) + ")"
			rep, err := diff.CompareRenders(upRaw, nil, opts)
			return rep, cause, err
		}
		rep, err := diff.CompareRenders(upRaw, pieces, opts)
		p.definitions.noteTags(rep)
		return rep, cause, err
	}
	cause = fmt.Sprintf("the Logix v1 target takes exactly one task; %s declares %d", project.ManifestName, len(m.Tasks))
	opts.Partial = "project-wide: " + cause
	for i, t := range m.Tasks {
		p, err := loadLogixProjectTask(dir, i, false)
		base := strings.TrimSuffix(filepath.Base(t.Program), filepath.Ext(t.Program))
		prog, rout := uploadRoutineByFile(uf, base)
		if prog == "" {
			opts.Extra = append(opts.Extra, diff.Item{Kind: "task-file", Name: t.Program, Verdict: diff.Refused,
				Details: []string{"no routine of the upload is named for this file, so there is nothing to compare it with"}})
			continue
		}
		if err != nil {
			opts.Refuse["routine "+prog+"/"+rout] = err.Error()
			continue
		}
		pieces, why := logixRender(p, prog, rout, uf, &opts)
		if why != "" {
			opts.Refuse["routine "+prog+"/"+rout] = why
			continue
		}
		renders = append(renders, pieces...)
	}
	rep, err := diff.CompareRenders(upRaw, renders, opts)
	return rep, cause, err
}

func clip80(s string) string {
	if len(s) > 80 {
		return s[:77] + "..."
	}
	return s
}

// uploadRoutine finds the upload's program and routine by folded name;
// empty when the target names none that exist.
func uploadRoutine(f *l5x.File, program, routine string) (string, string) {
	if f.Controller == nil || program == "" || routine == "" {
		return "", ""
	}
	for _, p := range f.Controller.Programs {
		if strings.EqualFold(p.Name, program) {
			for _, r := range p.Routines {
				if strings.EqualFold(r.Name, routine) {
					return p.Name, r.Name
				}
			}
		}
	}
	return "", ""
}

// uploadRoutineByFile finds the routine an imported program file stands
// for: the importer names it <Program>_<Routine>.
func uploadRoutineByFile(f *l5x.File, base string) (string, string) {
	if f.Controller == nil {
		return "", ""
	}
	for _, p := range f.Controller.Programs {
		for _, r := range p.Routines {
			if strings.EqualFold(l5x.Ident(p.Name)+"_"+l5x.Ident(r.Name), base) {
				return p.Name, r.Name
			}
		}
	}
	return "", ""
}

// logixNotCarried names what the writer has no way to send for an upload
// item the render lacks. The writer does send an Add-On Instruction, logic
// and all, when a program of the project uses it (that one is compared, not
// listed here); one the project never uses is not in what it would send.
func logixNotCarried(kind, name string) string {
	if kind == "aoi" || kind == "aoi-param" {
		return "the writer sends an Add-On Instruction only when the project's program uses it; this one is not in what it would send"
	}
	return ""
}

// logixNotCarriedIn is logixNotCarried that also knows the upload: a tag of a
// type the Logix target's subset has no atomic for (LINT, USINT, UINT, UDINT,
// ULINT) is one the import said it does not carry, so the diff says the same.
func logixNotCarriedIn(up *l5x.File) func(kind, name string) string {
	types := map[string]string{} // tag key (Scope.Name or Name) -> upper-case data type
	if c := up.Controller; c != nil {
		for _, t := range c.Tags {
			types[strings.ToLower(t.Name)] = strings.ToUpper(t.DataType)
		}
		for _, p := range c.Programs {
			for _, t := range p.Tags {
				types[strings.ToLower(p.Name+"."+t.Name)] = strings.ToUpper(t.DataType)
			}
		}
	}
	return func(kind, name string) string {
		if kind == "tag" {
			switch ty := types[strings.ToLower(name)]; ty {
			case "LINT", "USINT", "UINT", "UDINT", "ULINT":
				return "the Logix target's subset has no " + ty + ", so the import did not carry this tag and a write-back does not create it"
			}
		}
		return logixNotCarried(kind, name)
	}
}

// logixWriterOptions are the writer's options for one program file of the
// project, under the upload's program and routine names.
func logixWriterOptions(p *logixProject, program, routine string, up *l5x.File, opts *diff.Options) writer.Options {
	t := p.target
	major, minor, _ := strings.Cut(t.Revision, ".")
	wopts := writer.Options{
		Controller: t.Controller, Program: program, Routine: routine, Task: t.Task,
		PeriodMs: t.PeriodMs, ProcessorType: t.Processor, MajorRev: major, MinorRev: minor, Libs: logixDiffLibs(p.source, t.Libs, t.Tags, up, opts), LibNames: t.LibNames,
		Inits: t.Inits, Descs: t.Descs, Aliases: t.Aliases, LogixAttrs: t.LogixAttrs, ProgramTags: t.ProgramTags, Tags: t.Tags, Side: t.Side,
		AllTags: t.AllTags, ControllerScoped: t.ControllerScoped, Hardware: t.Hardware, ControllerAttrs: t.ControllerAttrs,
		Channels: t.Channels, Messages: t.Messages, Quiet: t.Quiet,
	}
	wopts.Definitions = p.definitions.send().Settled()
	if wopts.Definitions == nil {
		wopts.Definitions = p.tags
	}
	wopts.TagPrints = p.prints
	wopts.NeverSentWhole = true // a render: to compare, and to plan one routine's edit from
	if t.Language == "fbd" && wopts.ProgramTags == nil {
		wopts.ProgramTags = map[string]writer.ProgramTag{}
	}
	return wopts
}

// logixRender runs the writer on one task's program, under the upload's
// program and routine names, and returns what it wrote (the XML). why is the
// reason it wrote nothing, "" when it did.
//
// An incomplete library block nothing in this render names is left out of
// it (logixDiffLibs) and reported REFUSED in opts, so the diff judges the rest; the
// writer itself still refuses any incomplete library, so write, deploy and
// serve never see this.
func logixRender(p *logixProject, program, routine string, up *l5x.File, opts *diff.Options) ([]diff.Piece, string) {
	t := p.target
	wopts := logixWriterOptions(p, program, routine, up, opts)
	// one writes one document and returns its XML, or the reason it did not.
	one := func(raw []byte, diags []writer.Diag, err error) ([]byte, string) {
		if err != nil {
			return nil, err.Error()
		}
		if len(diags) > 0 {
			var parts []string
			for _, d := range diags {
				parts = append(parts, d.String())
			}
			return nil, fmt.Sprintf("%d construct(s) outside the Logix subset: %s", len(diags), strings.Join(parts, "; "))
		}
		if _, err := l5x.Parse(raw); err != nil {
			return nil, "the writer's own L5X does not parse: " + err.Error()
		}
		return raw, ""
	}
	pieces, why := logixRenderPieces(p, t.Language, wopts, one)
	// An ST block the project sends as its own text reads EQUIVALENT-TEXT
	// where the controller holds what an older naut wrote of it: its tree
	// render, which is a second render only a project with such a block makes.
	if why == "" && hasSTBlock(pieces) {
		tree := wopts
		tree.TreeSTBlocks, tree.Warn = true, nil
		if older, owhy := logixRenderPieces(p, t.Language, tree, one); owhy == "" && len(older) == len(pieces) {
			for i := range pieces {
				if hasSTBlock(pieces[i:i+1]) && !bytes.Equal(older[i].XML, pieces[i].XML) {
					pieces[i].Older = older[i].XML
				}
			}
		}
	}
	return pieces, why
}

// hasSTBlock says whether a piece holds an Add-On Instruction written in ST.
func hasSTBlock(pieces []diff.Piece) bool {
	for _, pc := range pieces {
		if bytes.Contains(pc.XML, []byte("<AddOnInstructionDefinition ")) && bytes.Contains(pc.XML, []byte(`Type="ST"`)) {
			return true
		}
	}
	return false
}

// logixRenderPieces writes the project's pieces with wopts.
func logixRenderPieces(p *logixProject, language string, wopts writer.Options, one func([]byte, []writer.Diag, error) ([]byte, string)) ([]diff.Piece, string) {
	switch language {
	case "st":
		raw, why := one(writer.WriteST(p.source, wopts))
		return []diff.Piece{{XML: raw}}, why
	case "fbd":
		// There is no whole-project document for FBD offline: the routine
		// partial deploy sends. It holds the program's own tags in full and
		// the routine, so both are compared (PartProgram); the controller
		// tags in it are context stubs, and the controller-scope
		// declarations are not rendered (the caller marks them REFUSED).
		// The import named a program's own tags <Program>_<Tag>; the
		// project's marks (logix: { program: P }) say which they are, with
		// their values and attributes. The upload is never an input to the
		// rendered side: a name the project does not record is refused.
		raw, why := one(writer.WriteRoutine("program.fbd", p.source, wopts))
		pieces := []diff.Piece{{XML: raw, Part: diff.PartProgram}}
		if why != "" {
			return pieces, why
		}
		// The partial holds no Add-On Instruction, type or controller tag
		// definition (the controller has them). Those come from the
		// whole-project export (writer.WriteSkeleton, the function deploy
		// uses for them) of the routine's declarations alone: a program
		// with no logic. Diff only; no write or deploy takes this source.
		// A declaration the export cannot write leaves the piece out, and
		// the caller keeps the types REFUSED.
		if decl, ok := fbdDeclarations(p.source); ok {
			if d, dwhy := one(writer.WriteSkeleton("decls.st", decl, wopts)); dwhy == "" {
				pieces = append(pieces, diff.Piece{XML: d, Part: diff.PartDecls, FBDDecls: true})
			}
		}
		return pieces, ""
	}
	raw, why := one(writer.Write(p.source, wopts))
	return []diff.Piece{{XML: raw}}, why
}

// libDeclRe finds what a library source declares: its blocks and functions
// by name, and TYPE and VAR_GLOBAL blocks (whose names it does not read).
var libDeclRe = regexp.MustCompile(`(?mi)^\s*(FUNCTION_BLOCK|FUNCTION|PROGRAM|TYPE|VAR_GLOBAL)\b[ \t]*([A-Za-z_][A-Za-z0-9_]*)?`)

// logixDiffLibs is the libraries one diff render takes: all of them, less
// each library an import left incomplete (writer.IncompleteImport) that
// declares one block which nothing in the render names: not the routine,
// not another library, not a tag's type. The writer emits an Add-On
// Instruction only when it is used, so leaving such a block out changes
// nothing else in the render. Each one left out reads REFUSED with the
// import's reason, never NOT-CARRIED, CHANGED or nothing at all: the
// upload's Add-On Instruction of that name (matched as the import names
// it, l5x.Ident, in any case) through opts.Refuse, or, when the upload has
// none, an item of its own in opts.Extra. So the diff never exits 0 while
// a block is left out.
//
// Anything else stays in, and the writer refuses as it always does: an
// incomplete block something names (a call, or a tag of its type, even in
// a comment: the check errs toward refusing), a library declaring several
// things, a TYPE or a VAR_GLOBAL, one whose block has no name. Only the
// diff calls this.
func logixDiffLibs(src string, libs []string, tags map[string]string, up *l5x.File, opts *diff.Options) []string {
	var kept []string
	for i, lib := range libs {
		e := writer.IncompleteImport(lib)
		name := ""
		if e != nil {
			name = soleBlock(lib)
		}
		if name == "" || logixDiffNamed(name, i, src, libs, tags) {
			kept = append(kept, lib)
			continue
		}
		if a := uploadAOI(up, name); a != "" {
			opts.Refuse["aoi "+a] = e.Error()
			continue
		}
		dup := false
		for _, it := range opts.Extra {
			dup = dup || it.Kind == "aoi" && it.Name == name
		}
		if !dup {
			opts.Extra = append(opts.Extra, diff.Item{Kind: "aoi", Name: name, Verdict: diff.Refused,
				Details: []string{e.Error(), "the upload holds no Add-On Instruction of this name"}})
		}
	}
	return kept
}

// uploadAOI is the name of the upload's Add-On Instruction the import names
// name (l5x.Ident, case folded), "" when it has none.
func uploadAOI(up *l5x.File, name string) string {
	if up == nil || up.Controller == nil {
		return ""
	}
	for _, a := range up.Controller.AOIs {
		if strings.EqualFold(l5x.Ident(a.Name), name) {
			return a.Name
		}
	}
	return ""
}

// soleBlock is the name of the one block or function lib declares, "" when
// it declares a TYPE, several things or none.
func soleBlock(lib string) string {
	ms := libDeclRe.FindAllStringSubmatch(lib, -1)
	if len(ms) != 1 || strings.EqualFold(ms[0][1], "TYPE") {
		return ""
	}
	return ms[0][2]
}

// logixDiffNamed reports whether name (a library block, libs[self]) is
// named, as a whole word in any case, by src, another library or a tag's
// type.
func logixDiffNamed(name string, self int, src string, libs []string, tags map[string]string) bool {
	re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(name) + `\b`)
	if re.MatchString(src) {
		return true
	}
	for i, l := range libs {
		if i != self && re.MatchString(l) {
			return true
		}
	}
	for _, ty := range tags {
		if re.MatchString(ty) {
			return true
		}
	}
	return false
}

// logixDiffRecorded renders a project whose Logix programs are made of
// several program files (target.logix.programs): each routine under its
// program's and its own Logix names, and the schedule (the task, the
// programs' main routines, a generated dispatcher) as one more piece, the
// only one that speaks for the task and the programs' attributes. What a
// refused routine leaves out, or what an FBD routine uses at controller
// scope (its program renders alone offline), is REFUSED with that cause
// rather than CHANGED or NOT-CARRIED.
func logixDiffRecorded(dir string, m *project.Manifest, uf *l5x.File, upRaw []byte, opts diff.Options) (*diff.Report, string, error) {
	if probs := logixRecordProblems(dir, m); len(probs) > 0 {
		opts.RefuseAll = probs[0]
		rep, err := diff.CompareXML(upRaw, nil, opts)
		return rep, probs[0], err
	}
	// The definitions no program uses, as the controller had them. No
	// command writes such a project whole yet (naut logix write --onto
	// leaves the controller's own in place); the comparison says what one
	// would send, and the tags' data the import kept, as a download that
	// starts them at the project's value sends it.
	defs, derr := projectDefinitions(dir, m)
	r := logixRenderRecordedWith(dir, m, uf, opts, defs.send().TagsOnly())
	if derr != nil {
		defs = unreadDefinitions(m.Target.Logix.Definitions, derr)
		r.cause = strings.TrimPrefix(r.cause+"; "+derr.Error(), "; ")
	}
	defs.refuseIn(&r.opts)
	r.pieces = append(r.pieces, defs.piece(m.Target.Logix.Controller)...)
	rep, err := diff.CompareRenders(upRaw, r.pieces, r.opts)
	defs.noteTags(rep)
	if tags := defs.send().TagsOnly(); err == nil && tags != nil && len(tags.Tags) > 0 {
		// What the project itself states of the kept tags, for those whose
		// difference the diff can read.
		bare := logixRenderRecordedWith(dir, m, uf, opts, nil)
		defs.refuseIn(&bare.opts)
		bare.pieces = append(bare.pieces, defs.piece(m.Target.Logix.Controller)...)
		if brep, berr := diff.CompareRenders(upRaw, bare.pieces, bare.opts); berr == nil {
			noteReadable(rep, brep, tags)
		}
	}
	cause := r.cause
	if err == nil && !anyRefused(rep) {
		cause = "" // what was not rendered left nothing out
	}
	return rep, cause, err
}

// recordedRender is a recorded project (target.logix.programs) as the writer
// gives it: what naut logix diff compares and naut logix write --onto
// writes.
type recordedRender struct {
	pieces []diff.Piece
	opts   diff.Options // the caller's, with what was not rendered
	cause  string       // why part of it was not rendered, "" when all was
	// unrendered are the routines the writer refused, with its reason.
	unrendered map[string]string
	// incomplete are those of them the import did not carry whole, or that
	// call a block it did not.
	incomplete map[string]deploy.Incomplete
	settings   []deploy.Setting
	// unsettled are the routines whose block settings do not read. The
	// comparison does not need them; a write does.
	unsettled map[string]string
}

// logixRenderRecorded renders the project. The caller has checked the
// record (logixRecordProblems).
func logixRenderRecorded(dir string, m *project.Manifest, uf *l5x.File, opts diff.Options) recordedRender {
	return logixRenderRecordedWith(dir, m, uf, opts, nil)
}

// logixRenderRecordedWith is logixRenderRecorded with the kept tags' data
// (target.logix.definitions.tags) in each routine's render: what naut
// logix diff and a download take, and write --onto and an online edit do
// not.
func logixRenderRecordedWith(dir string, m *project.Manifest, uf *l5x.File, opts diff.Options, tags *writer.Carried) recordedRender {
	tgt := m.Target.Logix
	out := recordedRender{unrendered: map[string]string{}, incomplete: map[string]deploy.Incomplete{}, unsettled: map[string]string{}}
	if opts.Refuse == nil {
		opts.Refuse = map[string]string{}
	}
	scan := project.Duration(0)
	if len(m.Tasks) > 0 {
		scan = m.Tasks[0].Scan
	}
	var unrendered []string
	decls, side := false, false
	fbdCause := "" // after the refusals: the lesser cause
	for _, rp := range tgt.Programs {
		for _, rr := range rp.Routines {
			name := rp.Name + "/" + rr.Name
			p, err := loadLogixProjectFile(dir, m, rr.File, scan)
			if p != nil {
				p.tags = tags
			}
			why := ""
			var pieces []diff.Piece
			if err != nil {
				why = err.Error()
			} else {
				side = side || p.target.Side.Enabled()
				pieces, why = logixRender(p, rp.Name, rr.Name, uf, &opts)
			}
			if why != "" {
				opts.Refuse["routine "+name] = why
				out.unrendered[name] = why
				if err == nil {
					if blocks, yes := logixIncomplete(p, rp.Name, rr.Name, uf); yes {
						out.incomplete[name] = deploy.Incomplete{Blocks: blocks, Why: why}
					}
				}
				unrendered = append(unrendered, fmt.Sprintf("routine %s was refused (%s)", name, clip80(why)))
				continue
			}
			vals, bad := logixSettings(p, rp.Name, rr.Name, uf)
			if bad != "" {
				out.unsettled[name] = bad
			}
			for _, v := range vals {
				out.settings = append(out.settings, deploy.Setting{Routine: name, CodeValue: v})
			}
			for _, pc := range pieces {
				decls = decls || pc.Part == diff.PartAll
				if pc.Part == diff.PartProgram && fbdCause == "" && !hasDecls(pieces) {
					fbdCause = fmt.Sprintf("FBD routine %s renders as its program only offline, so the Add-On Instructions and types it uses are not rendered", name)
				}
			}
			out.pieces = append(out.pieces, pieces...)
		}
	}
	if fbdCause != "" {
		opts.UnrenderedTypes = "not rendered: " + fbdCause
	}
	if !decls {
		unrendered = append(unrendered, "no ladder or ST routine was rendered, so the controller's declarations are not")
	}
	out.pieces = append(out.pieces, diff.Piece{XML: writer.WriteSchedule(logixSchedule(tgt, m.Tasks, side)), Part: diff.PartSchedule})
	if len(unrendered) > 0 {
		out.cause = strings.Join(unrendered, "; ")
		opts.Unrendered = "not rendered: " + clip80(unrendered[0])
		if len(unrendered) > 1 {
			opts.Unrendered += fmt.Sprintf(" (and %d more)", len(unrendered)-1)
		}
	}
	if fbdCause != "" {
		out.cause = strings.TrimPrefix(out.cause+"; "+fbdCause, "; ")
	}
	opts.NotCarried = logixNotCarriedUDTs(opts.NotCarried, out.pieces)
	out.opts = opts
	return out
}

// logixIncomplete says a routine's source, or a library its render needs,
// still holds what the import could not carry: the names the library
// declares then, none for the routine's own source.
func logixIncomplete(p *logixProject, program, routine string, up *l5x.File) (blocks []string, yes bool) {
	if writer.IncompleteImport(p.source) != nil {
		return nil, true
	}
	for _, lib := range logixWriterOptions(p, program, routine, up, &diff.Options{Refuse: map[string]string{}}).Libs {
		if writer.IncompleteImport(lib) == nil {
			continue
		}
		yes = true
		for _, m := range libDeclRe.FindAllStringSubmatch(lib, -1) {
			if m[2] != "" {
				blocks = append(blocks, m[2])
			}
		}
	}
	return blocks, yes
}

// logixSettings is the block settings one routine's source states, which
// live in tag data and not in its logic.
func logixSettings(p *logixProject, program, routine string, up *l5x.File) ([]writer.CodeValue, string) {
	wopts := logixWriterOptions(p, program, routine, up, &diff.Options{Refuse: map[string]string{}})
	var vals []writer.CodeValue
	var err error
	if p.target.Language == "fbd" {
		var diags []writer.Diag
		_, vals, diags, err = writer.WriteFBDOnline(p.source, wopts)
		if err == nil && len(diags) > 0 {
			err = fmt.Errorf("%s", diags[0])
		}
	} else {
		vals, err = writer.CodeValues(p.program, p.source, wopts)
	}
	if err != nil {
		return nil, "its block settings do not read: " + err.Error()
	}
	return vals, ""
}

// logixNotCarriedUDTs adds to a NotCarried rule: a data type the upload has
// and the render lacks is NOT-CARRIED when nothing rendered names it (no
// tag, Add-On Instruction parameter or local, or rendered type's member),
// since the writer sends a type only when something it sends uses it. A
// type something rendered does name stays compared (CHANGED if missing).
func logixNotCarriedUDTs(prev func(kind, name string) string, renders []diff.Piece) func(kind, name string) string {
	used := map[string]bool{}
	use := func(ty string) { used[strings.ToLower(ty)] = true }
	tags := func(ts []*l5x.Tag) {
		for _, t := range ts {
			use(t.DataType)
		}
	}
	for _, r := range renders {
		f, err := l5x.Parse(r.XML)
		if err != nil || f.Controller == nil {
			return prev // cannot tell what is named: say nothing new
		}
		c := f.Controller
		tags(c.Tags)
		for _, p := range c.Programs {
			tags(p.Tags)
		}
		for _, d := range c.DataTypes {
			for _, m := range d.Members {
				use(m.DataType)
			}
		}
		for _, a := range c.AOIs {
			for _, p := range a.Parameters {
				use(p.DataType)
			}
			tags(a.LocalTags)
		}
	}
	return func(kind, name string) string {
		if kind == "udt" && !used[strings.ToLower(name)] {
			return "the writer sends a data type only when something it sends uses it; nothing in what it would send names this one"
		}
		if prev != nil {
			return prev(kind, name)
		}
		return ""
	}
}

func hasDecls(pieces []diff.Piece) bool {
	for _, pc := range pieces {
		if pc.Part == diff.PartDecls {
			return true
		}
	}
	return false
}

// fbdDeclarations is an FBD program's declarations as an ST program with
// no logic: everything before its FBD body. ok is false when there is no
// FBD line.
func fbdDeclarations(src string) (string, bool) {
	lines := strings.Split(src, "\n")
	for i, l := range lines {
		if strings.EqualFold(strings.TrimSpace(l), "FBD") {
			return strings.Join(lines[:i], "\n") + "\nEND_PROGRAM\n", true
		}
	}
	return "", false
}

func anyRefused(rep *diff.Report) bool {
	for _, it := range rep.Items {
		if it.Verdict == diff.Refused {
			return true
		}
	}
	return false
}

// logixSchedule is target.logix.programs as the writer's schedule: one
// task, the programs in the record's order, each dispatcher calling its
// scheduled routines in the order of the manifest's tasks.
func logixSchedule(tgt *project.LogixTarget, tasks []project.TaskConfig, side bool) writer.Schedule {
	s := writer.Schedule{Controller: tgt.Controller, Task: tgt.Task, Side: side}
	if s.Task == "" {
		s.Task = "MainTask"
	}
	if !tgt.Continuous && len(tasks) > 0 {
		s.PeriodMs = int(time.Duration(tasks[0].Scan) / time.Millisecond)
	}
	for _, rp := range tgt.Programs {
		sp := writer.ScheduledProgram{Name: rp.Name, Main: rp.Main}
		if d := rp.Dispatcher; d != nil {
			wd := &writer.Dispatcher{SheetSize: d.SheetSize, SheetOrientation: d.SheetOrientation, Sheets: d.SheetCount(), Descriptions: map[int]string{}}
			for _, t := range d.SheetDescriptions {
				wd.Descriptions[t.Sheet] = t.Text
			}
			for _, tb := range d.TextBoxes {
				wd.TextBoxes = append(wd.TextBoxes, writer.TextBox{Sheet: tb.Sheet, X: tb.X, Y: tb.Y, Text: tb.Text})
			}
			for _, tk := range tasks {
				p, r := tgt.ProgramOf(tk.Program)
				if p == nil || !strings.EqualFold(p.Name, rp.Name) {
					continue
				}
				call := writer.DispatchCall{Routine: r.Name}
				if r.At != nil {
					call.At = &writer.Place{Sheet: r.At.Sheet, X: r.At.X, Y: r.At.Y}
				}
				wd.Calls = append(wd.Calls, call)
			}
			sp.Dispatcher = wd
		}
		s.Programs = append(s.Programs, sp)
	}
	return s
}
