package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/codesys/importer"
	"github.com/joyautomation/nautilus/lang/plcopen"
)

const codesysUsage = `naut codesys — read a CODESYS project exported as PLCopen XML

  naut codesys info <export.xml>   what the export holds: types, POUs by
                                   language, tasks, and the vendor content
                                   (addData) nautilus keeps but does not read

  naut codesys import [--project dir] [--name n] <export.xml>
                                   convert the export: data types, global
                                   variables, tasks and ST, LD, FBD and SFC programs,
                                   function blocks and functions become a nautilus
                                   project in dir (without --project, only the
                                   report is printed). Object-oriented ST
                                   is not imported yet (#713); the report names
                                   each POU it leaves out.

In CODESYS: Project > Export PLCopenXML.
`

func runCodesys(args []string) int {
	if len(args) < 1 {
		fmt.Fprint(os.Stderr, codesysUsage)
		return 2
	}
	switch args[0] {
	case "-h", "--help", "help":
		fmt.Print(codesysUsage)
		return 0
	case "info":
		return runCodesysInfo(args[1:])
	case "import":
		return runCodesysImport(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "naut codesys: unknown subcommand %q\n\n%s", args[0], codesysUsage)
		return 2
	}
}

func runCodesysInfo(args []string) int {
	fs := flag.NewFlagSet("codesys info", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut codesys info <export.xml>")
		return 2
	}
	f, err := plcopen.ParseFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut codesys info:", err)
		return 1
	}
	name := f.Content.Name
	if name == "" {
		name = fs.Arg(0)
	}
	fmt.Printf("%s: written by %s %s, %s\n", name, orDash(f.Header.ProductName), f.Header.ProductVersion, orDash(f.Header.CreationDateTime))
	fmt.Printf("%d data types, %d POUs\n", len(f.DataTypes), len(f.POUs))

	byKind := map[string]int{}
	byLang := map[string]int{}
	addData := f.CountAddData()
	for _, p := range f.POUs {
		byKind[p.Kind]++
		if p.Body != nil {
			byLang[p.Body.Lang]++
		}
	}
	fmt.Printf("POUs by kind: %s\n", counts(byKind))
	fmt.Printf("POUs by language: %s\n", counts(byLang))
	for _, c := range f.Configurations {
		for _, r := range c.Resources {
			for _, t := range r.Tasks {
				names := make([]string, 0, len(t.Instances))
				for _, i := range t.Instances {
					names = append(names, i.Name)
				}
				fmt.Printf("task %s/%s: interval %s, priority %s, runs %s\n",
					r.Name, t.Name, orDash(t.Interval), orDash(t.Priority), orDash(strings.Join(names, ", ")))
			}
		}
	}
	if addData > 0 {
		fmt.Printf("%d vendor addData blocks, kept verbatim and not read yet\n", addData)
	}
	return 0
}

// counts renders "2 a, 1 b" with the kinds sorted.
func counts(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	out := make([]string, len(ks))
	for i, k := range ks {
		out[i] = fmt.Sprintf("%d %s", m[k], k)
	}
	return strings.Join(out, ", ")
}

func runCodesysImport(args []string) int {
	fs := flag.NewFlagSet("codesys import", flag.ContinueOnError)
	project := fs.String("project", "", "write the converted project into this directory (default: print the report only)")
	name := fs.String("name", "", "the project name in nautilus.yaml (default: the export's)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: naut codesys import [--project dir] [--name n] <export.xml>")
		return 2
	}
	f, err := plcopen.ParseFile(fs.Arg(0))
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut codesys import:", err)
		return 1
	}
	p, err := importer.Import(f, importer.Options{Name: *name, Source: filepath.Base(fs.Arg(0))})
	if err != nil {
		fmt.Fprintln(os.Stderr, "naut codesys import:", err)
		return 1
	}
	if *project != "" {
		names := make([]string, 0, len(p.Files))
		for n := range p.Files {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			path := filepath.Join(*project, filepath.FromSlash(n))
			if err := writeUnder(path, p.Files[n]); err != nil {
				fmt.Fprintln(os.Stderr, "naut codesys import:", err)
				return 1
			}
			fmt.Println("wrote", path)
		}
	}
	fmt.Printf("%d of %d POUs, %d data types, %d tags, %d constants, %d tasks\n",
		p.Imported, p.POUs, p.Types, p.Tags, p.Constants, len(p.Tasks))
	if rs := p.Reasons(); len(rs) > 0 {
		fmt.Println("needs a person, by reason:", strings.Join(rs, ", "))
	}
	for _, n := range p.Notes {
		fmt.Println("  note:", n)
	}
	if *project == "" {
		fmt.Println("nothing written: add --project <dir> to write the project")
	}
	return 0
}
