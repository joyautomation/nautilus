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
		fmt.Fprintln(os.Stderr, "usage: naut logix diff [--project dir] [-v] <upload.L5X>")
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
	prRaw, refusal := logixDiffProjectFile(*dir)
	opts := diff.Options{RefuseAll: refusal, NotCarried: logixNotCarried}
	rep, err := diff.CompareXML(upRaw, prRaw, opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut logix diff:", err)
		return 2
	}
	if refusal != "" {
		fmt.Fprintf(os.Stderr, "naut logix diff: nothing the writer would send, so every item of the upload is REFUSED: %s\n", refusal)
	}
	rep.Write(os.Stdout, *all)
	return rep.ExitCode()
}

// logixNotCarried names what the writer has no way to send, whatever the
// project says. Today that is Add-On Instructions (deploy sends them); an
// FBD routine is not named here, because it is a routine and the callback
// does not know a routine's type: it reads CHANGED until PR2 compares FBD.
func logixNotCarried(kind, name string) string {
	if kind == "aoi" || kind == "aoi-param" {
		return "the offline writer does not write Add-On Instructions (deploy does)"
	}
	return ""
}

// logixDiffProjectFile runs the writer on the project and returns what it
// wrote (the XML). refusal is the reason it wrote nothing, "" when it did.
func logixDiffProjectFile(dir string) ([]byte, string) {
	p, err := loadLogixProject(dir)
	if err != nil {
		return nil, err.Error()
	}
	t := p.target
	if t.Language == "fbd" {
		return nil, "an FBD program is written online only; the offline writer sends no L5X for it"
	}
	major, minor, _ := strings.Cut(t.Revision, ".")
	wopts := writer.Options{
		Controller: t.Controller, Program: t.Program, Routine: t.Routine, Task: t.Task,
		PeriodMs: t.PeriodMs, ProcessorType: t.Processor, MajorRev: major, MinorRev: minor, Libs: t.Libs,
		Inits: t.Inits, Descs: t.Descs, Aliases: t.Aliases, Tags: t.Tags, Side: t.Side,
		AllTags: t.AllTags, ControllerScoped: t.ControllerScoped, Hardware: t.Hardware,
		Channels: t.Channels, Messages: t.Messages, Quiet: t.Quiet,
	}
	var raw []byte
	var diags []writer.Diag
	if t.Language == "st" {
		raw, diags, err = writer.WriteST(p.source, wopts)
	} else {
		raw, diags, err = writer.Write(p.source, wopts)
	}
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
