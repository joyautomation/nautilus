package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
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
		fmt.Fprintln(os.Stderr, "usage: naut logix diff [--project dir] [-v] [--json] <upload.L5X>")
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
	rep, cause, err := logixDiffReport(*dir, upRaw)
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
func logixDiffReport(dir string, upRaw []byte) (*diff.Report, string, error) {
	uf, err := l5x.Parse(upRaw)
	if err != nil {
		return nil, "", fmt.Errorf("upload: %w", err)
	}
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return nil, "", err
	}
	opts := diff.Options{NotCarried: logixNotCarriedIn(uf), Refuse: map[string]string{}}
	var renders []diff.Piece
	cause := ""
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
		pieces, why := logixRender(p, p.target.Program, p.target.Routine, uf)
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
		pieces, why := logixRender(p, prog, rout, uf)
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

// logixRender runs the writer on one task's program, under the upload's
// program and routine names, and returns what it wrote (the XML). why is the
// reason it wrote nothing, "" when it did.
func logixRender(p *logixProject, program, routine string, up *l5x.File) ([]diff.Piece, string) {
	t := p.target
	major, minor, _ := strings.Cut(t.Revision, ".")
	wopts := writer.Options{
		Controller: t.Controller, Program: program, Routine: routine, Task: t.Task,
		PeriodMs: t.PeriodMs, ProcessorType: t.Processor, MajorRev: major, MinorRev: minor, Libs: t.Libs,
		Inits: t.Inits, Descs: t.Descs, Aliases: t.Aliases, LogixAttrs: t.LogixAttrs, Tags: t.Tags, Side: t.Side,
		AllTags: t.AllTags, ControllerScoped: t.ControllerScoped, Hardware: t.Hardware,
		Channels: t.Channels, Messages: t.Messages, Quiet: t.Quiet,
	}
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
	switch t.Language {
	case "st":
		raw, why := one(writer.WriteST(p.source, wopts))
		return []diff.Piece{{XML: raw}}, why
	case "fbd":
		// There is no whole-project document for FBD offline: the routine
		// partial deploy sends. It holds the program's own tags in full and
		// the routine, so both are compared (PartProgram); the controller
		// tags in it are context stubs, and the controller-scope
		// declarations are not rendered (the caller marks them REFUSED).
		// The import named a program's own tags <Program>_<Tag>; the upload says
		// which they were, as deploy does.
		wopts.Upload = writer.UploadTagsOf(up)
		raw, why := one(writer.WriteRoutine("program.fbd", p.source, wopts))
		return []diff.Piece{{XML: raw, Part: diff.PartProgram}}, why
	}
	raw, why := one(writer.Write(p.source, wopts))
	return []diff.Piece{{XML: raw}}, why
}
