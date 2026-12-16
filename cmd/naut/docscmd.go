package main

import (
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/joyautomation/nautilus/internal/docs"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/reqs"
)

const docsUsage = `naut docs — documents rendered from the project's files (#1705 part 5)

Usage:
  naut docs [--project dir] [-m manifest] [-o dir] [--format md|html] io|spec|fat|all

  io     the I/O list: modules and signals (io.yaml, plant.yaml)
  spec   the functional specification: the plant, then each requirement
         (requirements.yaml) with the tag values and alarms it names
  fat    the FAT procedure: requirement to test trace, each requirement's
         steps with blank result, initials and date, the I/O checkout, and
         a sign-off page
  all    all three

Markdown (the default), to stdout, or with -o one file per document in that
directory (io-list.md, functional-spec.md, fat-procedure.md). --format html
makes one self-contained printable page per document instead (io-list.html,
functional-spec.html, fat-procedure.html): no script, no external file. Open
it in a browser and print to PDF; paper size and margins come from the
printer dialog. The output holds no date or run
state: the same files give the same bytes. A source the project does not
have (no io-list:, no requirements:) leaves its section saying so. Nothing
here is a source: edit the project's files and render again, and do not
commit the result next to them.
`

func runDocs(args []string) int { return docsMain(args, os.Stdout, os.Stderr) }

func docsMain(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help" || args[0] == "help") {
		fmt.Fprint(stdout, docsUsage)
		return 0
	}
	fs_ := flag.NewFlagSet("naut docs", flag.ContinueOnError)
	fs_.SetOutput(stderr)
	dir := fs_.String("project", ".", "the project directory")
	manifest := fs_.String("m", "", manifestFlagUsage)
	out := fs_.String("o", "", "write one file per document into this directory (default: stdout)")
	format := fs_.String("format", "md", "md or html")
	if err := fs_.Parse(args); err != nil {
		return 2
	}
	if *format != "md" && *format != "html" {
		fmt.Fprintf(stderr, "naut docs: unknown format %q (md or html)\n", *format)
		return 2
	}
	if fs_.NArg() != 1 {
		fmt.Fprint(stderr, "naut docs: name a document: io, spec, fat or all\n\n"+docsUsage)
		return 2
	}
	which := fs_.Arg(0)
	if which != "io" && which != "spec" && which != "fat" && which != "all" {
		fmt.Fprintf(stderr, "naut docs: unknown document %q (io, spec, fat or all)\n", which)
		return 2
	}
	p, err := loadDocsProject(os.DirFS(*dir), *manifest, which)
	if err != nil {
		fmt.Fprintf(stderr, "naut docs: %v\n", err)
		return 1
	}
	type doc struct{ file, text string }
	var ds []doc
	add := func(kind, base string, md func(docs.Project) string, html func(docs.Project) (string, error)) bool {
		meta, err := docsMeta(os.DirFS(*dir), *manifest, kind)
		if err != nil {
			fmt.Fprintf(stderr, "naut docs: %v\n", err)
			return false
		}
		p := p
		p.Meta = meta
		if *format == "md" {
			ds = append(ds, doc{base + ".md", md(p)})
			return true
		}
		text, err := html(p)
		if err != nil {
			fmt.Fprintf(stderr, "naut docs: %v\n", err)
			return false
		}
		ds = append(ds, doc{base + ".html", text})
		return true
	}
	if which == "io" || which == "all" {
		if !add("io", "io-list", docs.IOList, docs.IOListHTML) {
			return 1
		}
	}
	if which == "spec" || which == "all" {
		if !add("spec", "functional-spec", docs.Spec, docs.SpecHTML) {
			return 1
		}
	}
	if which == "fat" || which == "all" {
		if !add("fat", "fat-procedure", docs.FAT, docs.FATHTML) {
			return 1
		}
	}
	if *out != "" {
		if err := refuseIntroOverwrite(*dir, *manifest, *out, func(yield func(string)) {
			for _, d := range ds {
				yield(d.file)
			}
		}); err != nil {
			fmt.Fprintf(stderr, "naut docs: %v\n", err)
			return 1
		}
	}
	for i, d := range ds {
		if *out == "" {
			if i > 0 {
				fmt.Fprintln(stdout)
			}
			fmt.Fprint(stdout, d.text)
			continue
		}
		if err := os.MkdirAll(*out, 0o755); err != nil {
			fmt.Fprintf(stderr, "naut docs: %v\n", err)
			return 1
		}
		if err := os.WriteFile(filepath.Join(*out, d.file), []byte(d.text), 0o644); err != nil {
			fmt.Fprintf(stderr, "naut docs: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "wrote %s\n", filepath.Join(*out, d.file))
	}
	return 0
}

// loadDocsProject reads the manifest and hands the pieces a document is made
// from to internal/docs. Alarms are the manifest's own definitions (a rule's
// generated ones are not listed).
func loadDocsProject(fsys fs.FS, manifest, which string) (docs.Project, error) {
	m, err := project.ReadManifest(fsys, manifest)
	if err != nil {
		return docs.Project{}, err
	}
	p := docs.Project{Name: m.Name, Plant: m.PlantModel()}
	if p.Name == "" {
		p.Name = "project"
	}
	if set := m.IOListSet(); set != nil {
		p.IOList = set.File
		for i := range set.File.Signals {
			p.SignalTags = append(p.SignalTags, set.TagOf(i))
		}
	}
	if m.Requirements != "" {
		raw, err := fs.ReadFile(fsys, m.Requirements)
		if err != nil {
			return p, fmt.Errorf("requirements: %w", err)
		}
		f, probs := reqs.Decode(m.Requirements, raw)
		if len(probs) > 0 {
			return p, fmt.Errorf("%s does not parse (naut check says why): %s", m.Requirements, probs[0].Msg)
		}
		p.Reqs = f
	}
	if which == "fat" || which == "all" {
		tests, err := docsTests(fsys, time.Now())
		if err != nil {
			return p, err
		}
		p.Tests = tests
		p.CheckoutTitle, p.Checkout = docsCheckout(m)
	}
	for _, t := range m.Tags {
		p.Tags = append(p.Tags, docs.Tag{Name: t.Name, Role: t.Role, Unit: t.Unit, Desc: t.Desc, Init: t.Init})
	}
	if m.Alarms != nil {
		p.AlarmRules = len(m.Alarms.Rules)
		for _, d := range m.Alarms.Defs {
			id := d.ID
			if id == "" {
				id = d.Tag
			}
			name := d.Name
			if name == "" {
				name = id
			}
			delay := ""
			if d.OnDelay > 0 {
				delay = d.OnDelay.Round(time.Millisecond).String()
			}
			p.Alarms = append(p.Alarms, docs.Alarm{ID: id, Name: name, Tag: d.Tag, Priority: d.Priority.String(), Class: d.Class, Equipment: d.Equipment, OnDelay: delay})
		}
	}
	return p, nil
}

// docsMeta is one document's header and introduction from the manifest's
// docs: key (the zero Meta when it has none).
func docsMeta(fsys fs.FS, manifest, kind string) (docs.Meta, error) {
	m, err := project.ReadManifest(fsys, manifest)
	if err != nil {
		return docs.Meta{}, err
	}
	d, err := m.Docs.Meta(fsys, kind)
	if err != nil {
		return docs.Meta{}, err
	}
	return docs.Meta{Company: d.Company, Customer: d.Customer, Number: d.Number, Revision: d.Revision, Date: d.Date, Title: d.Title, Intro: d.Intro, IntroFile: d.IntroFile}, nil
}

// refuseIntroOverwrite stops, before anything is written, an output that
// would replace one of the project's introduction files (-o pointing into the
// project, an introduction named io-list.md): the next run would read the
// document as its own introduction.
func refuseIntroOverwrite(dir, manifest, out string, files func(yield func(string))) error {
	fsys := os.DirFS(dir)
	m, err := project.ReadManifest(fsys, manifest)
	if err != nil {
		return err
	}
	intros := map[string]string{}
	for _, kind := range []string{"io", "spec", "fat"} {
		d, err := m.Docs.Meta(fsys, kind)
		if err != nil {
			return err
		}
		if d.IntroFile != "" {
			if abs, err := filepath.Abs(filepath.Join(dir, filepath.FromSlash(d.IntroFile))); err == nil {
				intros[abs] = d.IntroFile
			}
		}
	}
	var clash error
	files(func(name string) {
		abs, err := filepath.Abs(filepath.Join(out, name))
		if err == nil && intros[abs] != "" && clash == nil {
			clash = fmt.Errorf("%s would overwrite the introduction %s; keep the introduction out of the output directory (docs.intro)", filepath.Join(out, name), intros[abs])
		}
	})
	return clash
}
