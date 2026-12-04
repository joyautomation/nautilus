package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/modbus/codegen"
	"github.com/joyautomation/nautilus/wirebind"
)

const ioUsage = `naut io — the I/O list (#1706, docs/design/io-list.md)

Usage:
  naut io render [--project dir]
  naut io render [--project dir] -modbus <module> [-o modbus_manifest.yaml]

render prints what the manifest's io-list: derives: the tag each row
declares and its role, each module's driver source and the binding each row
adds to it, and for each row with a fail: whether anything enforces it.
Nothing is written: the tags and bindings are derived at load, every time.

-modbus <module> writes that module's derived bindings as a
modbus_manifest.yaml (stdout, or -o), for naut modbus serve --manifest and
anything else that reads one.

naut check holds the list to its rules (IO001..IO009).
`

func runIO(args []string) int { return ioMain(args, os.Stdout, os.Stderr) }

func ioMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, ioUsage)
		return 0
	}
	if args[0] != "render" {
		fmt.Fprintf(stderr, "naut io: unknown subcommand %q\n\n%s", args[0], ioUsage)
		return 2
	}
	fs := flag.NewFlagSet("naut io render", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("project", ".", "the project directory")
	mod := fs.String("modbus", "", "write this module's bindings as a modbus manifest")
	out := fs.String("o", "", "with -modbus: the file to write (default stdout)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	m, err := project.ReadManifest(os.DirFS(*dir), "")
	if err != nil {
		fmt.Fprintf(stderr, "naut io render: %v\n", err)
		return 1
	}
	set := m.IOListSet()
	if set == nil {
		fmt.Fprintf(stderr, "naut io render: %s has no io-list:\n", project.ManifestName)
		return 1
	}
	all := func(string) bool { return true }
	mm, problems := set.ModbusManifest(all)
	if err := iolist.Err(problems); err != nil {
		fmt.Fprintf(stderr, "naut io render: %v\n", err)
		return 1
	}
	if *mod != "" {
		return renderModbus(set, mm, *mod, *out, stdout, stderr)
	}
	renderIOList(stdout, set, mm)
	return 0
}

// renderModbus writes one module's derived bindings as a modbus manifest.
func renderModbus(set *iobind.Set, mm modbus.Manifest, module, out string, stdout, stderr io.Writer) int {
	if !set.Bind {
		fmt.Fprintf(stderr, "naut io render: io-list: has bind: false, so no module is bound and there is nothing to write\n")
		return 1
	}
	var one modbus.Manifest
	for _, src := range mm.Sources {
		if strings.EqualFold(src.ID, module) {
			one.Sources = append(one.Sources, src)
		}
	}
	if len(one.Sources) == 0 {
		var ids []string
		for _, src := range mm.Sources {
			ids = append(ids, src.ID)
		}
		fmt.Fprintf(stderr, "naut io render: -modbus %s: no Modbus module of that id (the list's are %s)\n", module, strings.Join(ids, ", "))
		return 1
	}
	for _, b := range mm.Tags {
		if strings.EqualFold(b.Source, one.Sources[0].ID) {
			one.Tags = append(one.Tags, b)
		}
	}
	text := codegen.ManifestYAML(one, "naut io render -modbus "+one.Sources[0].ID)
	if out == "" {
		stdout.Write(text)
		return 0
	}
	if err := os.WriteFile(filepath.Clean(out), text, 0o644); err != nil {
		fmt.Fprintf(stderr, "naut io render: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s (%d bindings on %s)\n", out, len(one.Tags), one.Sources[0].ID)
	return 0
}

func renderIOList(w io.Writer, set *iobind.Set, mm modbus.Manifest) {
	f := set.File
	signals := 0
	for _, s := range f.Signals {
		if !s.Spare {
			signals++
		}
	}
	if set.Bind {
		fmt.Fprintf(w, "io list %s: %d signals on %d modules, bound\n", f.Name, signals, len(f.Modules))
	} else {
		fmt.Fprintf(w, "io list %s: bindings off, %d signals declared (inputs as state), none bound\n", f.Name, signals)
	}

	fmt.Fprintf(w, "\ntags:\n")
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, t := range set.Tags {
		fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", t.Name, t.Role, t.Type, t.Signal)
	}
	tw.Flush()

	if set.Bind {
		fmt.Fprintf(w, "\nbindings:\n")
		for i, src := range mm.Sources {
			if i > 0 {
				fmt.Fprintln(w)
			}
			fmt.Fprintf(w, "  module %s (driver %s): %s\n", src.ID, driverOf(set, src.ID), wirebind.Endpoint(src))
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			for _, b := range mm.Tags {
				if b.Source != src.ID {
					continue
				}
				fmt.Fprintf(tw, "    %s\t%s %d\t%s\t%s\n", b.Name, b.Table, b.Address, formatOf(b), bindingNotes(b))
			}
			tw.Flush()
		}
	}

	var fails []string
	for i, s := range f.Signals {
		if s.Fail == nil {
			continue
		}
		by := "bindings off"
		if set.Bind && s.Module >= 0 {
			by = driverOf(set, f.Modules[s.Module].ID)
		}
		// No driver an I/O list binds today enforces a fail: state (§5).
		fails = append(fails, fmt.Sprintf("  %s\t%s\tfail: %v\trecorded, not enforced (%s)", s.Signal, set.TagOf(i), s.Fail, by))
	}
	if len(fails) > 0 {
		fmt.Fprintf(w, "\nfail-state:\n")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, l := range fails {
			fmt.Fprintln(tw, l)
		}
		tw.Flush()
	}
}

func driverOf(set *iobind.Set, module string) string {
	for i, m := range set.File.Modules {
		if strings.EqualFold(m.ID, module) && set.Drivers[i] != "" {
			return set.Drivers[i]
		}
	}
	return "none"
}

func formatOf(b modbus.TagBinding) string {
	if b.Format == "" {
		return "bool"
	}
	return b.Format
}

func bindingNotes(b modbus.TagBinding) string {
	var parts []string
	if b.Scale != 0 || b.Offset != 0 {
		parts = append(parts, fmt.Sprintf("scale %g offset %g", b.Scale, b.Offset))
	}
	if b.Writable {
		parts = append(parts, "writable")
	}
	if b.Rewrite > 0 {
		parts = append(parts, "rewrite "+b.Rewrite.String())
	}
	if b.ScanClass != "" {
		parts = append(parts, "scan-class "+b.ScanClass)
	}
	return strings.Join(parts, ", ")
}

// ioListSummary is naut check's line for the I/O list (design §3.5).
func ioListSummary(set *iobind.Set) string {
	n := len(set.Tags)
	if !set.Bind {
		return fmt.Sprintf("io list: bindings off, %s declared (inputs as state), none bound", plural(n, "signal"))
	}
	mods := 0
	for _, d := range set.Drivers {
		if d != "" {
			mods++
		}
	}
	return fmt.Sprintf("io list: %s declared and bound on %s", plural(n, "signal"), plural(mods, "module"))
}
