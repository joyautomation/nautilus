package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/plcopen"
)

const codesysUsage = `naut codesys — read a CODESYS project exported as PLCopen XML

  naut codesys info <export.xml>   what the export holds: types, POUs by
                                   language, tasks, and the vendor content
                                   (addData) nautilus keeps but does not read

In CODESYS: Project > Export PLCopenXML. Import into a nautilus project is
tracked in #713.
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
	addData := len(f.Content.AddData) + len(f.AddData)
	for _, p := range f.POUs {
		byKind[p.Kind]++
		if p.Body != nil {
			byLang[p.Body.Lang]++
		}
		addData += len(p.AddData) + len(p.Interface.AddData)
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
			addData += len(r.AddData)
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
