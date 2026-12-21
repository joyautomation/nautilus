package main

import (
	"bytes"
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
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/modbus/codegen"
	"github.com/joyautomation/nautilus/wirebind"
)

const ioUsage = `naut io — the I/O list (#1706, docs/design/io-list.md)

Usage:
  naut io render [--project dir] [-m field.yaml]
  naut io render [--project dir] [-m field.yaml] -modbus <modules> [-o modbus_manifest.yaml]
  naut io export [--project dir] [-m field.yaml] [-o io-list.csv|io-list.xlsx] [-modules modules.csv]
  naut io import [--project dir] [-m field.yaml] [-dry-run] [-prune] <io-list.csv|io-list.xlsx>

render prints what the manifest's io-list: derives: the tag each row
declares and its role, each module's driver source and the binding each row
adds to it, and for each row with a fail: whether anything enforces it.
Nothing is written: the tags and bindings are derived at load, every time.

-modbus writes the derived bindings of the modules it names (RIO, or
RIO,P101, or all) as one modbus_manifest.yaml (stdout, or -o), for naut
modbus serve --manifest and anything else that reads one.

export writes the signals as CSV (stdout, or -o), one column per row key;
-modules also writes the modules, for reading. Comments in io.yaml do not
survive into the CSV, and the YAML stays the source.

import (flags go before the file) merges a CSV into io.yaml by signal (by at for a spare): new rows are
added, changed rows edited in place, so the file's comments stay. A row the
CSV lacks is listed and kept; -prune removes it, and leaves every comment
where it is. A comment the merge cannot keep (a pruned row's own trailing
comment, or one the fallback re-encode drops) is listed as "comment lost". A change that rebinds or
rescales a signal is marked in the summary. -dry-run prints it and writes
nothing. The result is checked as the manifest loads it; naut check then
runs the rules that need the whole project.

naut check holds the list to its rules (IO001..IO021).
`

func runIO(args []string) int { return ioMain(args, os.Stdout, os.Stderr) }

func ioMain(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(stdout, ioUsage)
		return 0
	}
	switch args[0] {
	case "export":
		return ioExport(args[1:], stdout, stderr)
	case "import":
		return ioImport(args[1:], stdout, stderr)
	case "render":
	default:
		fmt.Fprintf(stderr, "naut io: unknown subcommand %q\n\n%s", args[0], ioUsage)
		return 2
	}
	fs := flag.NewFlagSet("naut io render", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("project", ".", "the project directory")
	manifest := fs.String("m", "", manifestFlagUsage)
	mod := fs.String("modbus", "", "write these modules' bindings (RIO, RIO,P101, or all) as a modbus manifest")
	out := fs.String("o", "", "with -modbus: the file to write (default stdout)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	m, err := project.ReadManifest(os.DirFS(*dir), *manifest)
	if err != nil {
		fmt.Fprintf(stderr, "naut io render: %v\n", err)
		return 1
	}
	set := m.IOListSet()
	if set == nil {
		fmt.Fprintf(stderr, "naut io render: %s has no io-list:\n", manifestLabel(*manifest))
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
	var hold map[string]any
	if m.Redundancy != nil && m.Redundancy.TakeoverHold != nil {
		hold = m.Redundancy.TakeoverHold.Safe
	}
	renderIOList(stdout, set, mm, hold)
	return 0
}

// renderModbus writes the named modules' derived bindings as one modbus
// manifest: a comma-separated list of module ids, or all.
func renderModbus(set *iobind.Set, mm modbus.Manifest, modules, out string, stdout, stderr io.Writer) int {
	if !set.Bind {
		fmt.Fprintf(stderr, "naut io render: io-list: has bind: false, so no module is bound and there is nothing to write\n")
		return 1
	}
	var ids []string
	for _, src := range mm.Sources {
		ids = append(ids, src.ID)
	}
	want := map[string]bool{}
	if strings.EqualFold(strings.TrimSpace(modules), "all") {
		for _, id := range ids {
			want[strings.ToLower(id)] = true
		}
	} else {
		for _, name := range strings.Split(modules, ",") {
			name = strings.TrimSpace(name)
			found := false
			for _, id := range ids {
				found = found || strings.EqualFold(id, name)
			}
			if !found {
				fmt.Fprintf(stderr, "naut io render: -modbus %s: no Modbus module of that id (the list's are %s, or all)\n", name, strings.Join(ids, ", "))
				return 1
			}
			want[strings.ToLower(name)] = true
		}
	}
	var one modbus.Manifest
	var names []string
	for _, src := range mm.Sources {
		if want[strings.ToLower(src.ID)] {
			one.Sources = append(one.Sources, src)
			names = append(names, src.ID)
		}
	}
	for _, b := range mm.Tags {
		if want[strings.ToLower(b.Source)] {
			if b.Format == "" {
				b.Format = "bool" // a coil or discrete: spelled out, not left empty
			}
			one.Tags = append(one.Tags, b)
		}
	}
	label := strings.Join(names, ",")
	text := codegen.ManifestYAML(one, "")
	// The generator's header speaks of a device map; this one is the list's.
	if i := bytes.Index(text, []byte("sources:\n")); i >= 0 {
		text = append([]byte("# Written by `naut io render -modbus "+label+"` from the I/O list's\n"+
			"# derived bindings. Do not edit: the list is the source, and nautilus\n"+
			"# derives these bindings from it at load.\n"), text[i:]...)
	}
	if out == "" {
		stdout.Write(text)
		return 0
	}
	if err := os.WriteFile(filepath.Clean(out), text, 0o644); err != nil {
		fmt.Fprintf(stderr, "naut io render: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s (%d bindings on %s)\n", out, len(one.Tags), label)
	return 0
}

// renderIOList prints what the list derives. hold is
// redundancy.takeover-hold.safe, by tag: an output's takeover value,
// printed beside its fail: since neither implies the other (§5).
func renderIOList(w io.Writer, set *iobind.Set, mm modbus.Manifest, hold map[string]any) {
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

	if set.Bind && len(mm.Sources) > 0 {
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
	if set.Bind {
		var aliases []string
		for _, t := range set.Tags {
			if t.Alias != "" {
				aliases = append(aliases, fmt.Sprintf("  %s\t%s\t%s", t.Name, t.Alias, t.Signal))
			}
		}
		if len(aliases) > 0 {
			fmt.Fprintf(w, "\naliases (rack cards: the Logix target writes each tag as an alias of the card's channel):\n")
			tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
			for _, l := range aliases {
				fmt.Fprintln(tw, l)
			}
			tw.Flush()
		}
	}

	var elsewhere []string
	for i, s := range f.Signals {
		if b := set.BoundBy(i); b != nil {
			elsewhere = append(elsewhere, fmt.Sprintf("  %s\t%s\t%s\tbound by the %s", s.Signal, set.TagOf(i), set.Kind(i), b.What))
		}
	}
	if len(elsewhere) > 0 {
		fmt.Fprintf(w, "\nbound elsewhere (listed and checked, no binding added):\n")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, l := range elsewhere {
			fmt.Fprintln(tw, l)
		}
		tw.Flush()
	}

	var fails []string
	for i, s := range f.Signals {
		tag := set.TagOf(i)
		safe, held := takeoverSafe(hold, tag)
		held = held && (set.Kind(i) == iolist.DO || set.Kind(i) == iolist.AO)
		if (s.Fail == nil && !held) || tag == "" {
			continue
		}
		fail := "fail: none\t"
		if s.Fail != nil {
			c := set.FailCase(i)
			by := "bindings off"
			switch {
			case c.Rack != "":
				by = "rack card " + c.Rack + "'s module configuration"
			case set.BoundBy(i) != nil && c.Driver != "":
				by = c.Driver + ", " + set.BoundBy(i).What
			case set.BoundBy(i) != nil:
				by = set.BoundBy(i).What
			case c.Driver != "":
				by = driverOf(set, f.Modules[s.Module].ID)
			}
			verdict := "recorded, not enforced (" + by + ")"
			switch v, why := iobind.FailVerdict(c); v {
			case iobind.Enforced:
				verdict = "enforced by " + c.Driver
			case iobind.Contradicted:
				verdict = "contradicted: " + why
			}
			if where := s.Allow["IO020"]; where != "" {
				verdict += "; where: " + where
			}
			fail = fmt.Sprintf("fail: %v\t%s", s.Fail, verdict)
		}
		line := fmt.Sprintf("  %s\t%s\t%s\t", s.Signal, tag, fail)
		if held {
			line += fmt.Sprintf("takeover hold: %v", safe)
		}
		fails = append(fails, line)
	}
	if len(fails) > 0 {
		fmt.Fprintf(w, "\nfail-state (fail: is on loss of the I/O, takeover hold on a redundancy takeover; neither implies the other):\n")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		for _, l := range fails {
			fmt.Fprintln(tw, l)
		}
		tw.Flush()
	}
}

// takeoverSafe is tag's redundancy.takeover-hold.safe value, matched as
// the tag store matches names.
func takeoverSafe(hold map[string]any, tag string) (any, bool) {
	for k, v := range hold {
		if ir.SameName(k, tag) {
			return v, true
		}
	}
	return nil, false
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
	elsewhere := ""
	if k := set.BoundElsewhere(); k > 0 {
		elsewhere = fmt.Sprintf("; %s bound elsewhere, checked", plural(k, "signal"))
	}
	if !set.Bind {
		return fmt.Sprintf("io list: bindings off, %s declared (inputs as state), none bound%s", plural(n, "signal"), elsewhere)
	}
	mods := 0
	for _, d := range set.Drivers {
		if d != "" {
			mods++
		}
	}
	on := plural(mods, "module")
	switch cards := set.RackCards(); {
	case cards > 0 && mods == 0:
		on = plural(cards, "rack card") + " (aliases)"
	case cards > 0:
		on += fmt.Sprintf(" and %s (aliases)", plural(cards, "rack card"))
	}
	return fmt.Sprintf("io list: %s declared and bound on %s%s", plural(n, "signal"), on, elsewhere)
}

// ioDiag is one I/O list problem as naut check prints it: at its io.yaml
// row (file:line:1) when it has one, else at the manifest, with its rule ID
// last, so --json gets the file, the line and the id.
func ioDiag(loc manifestLoc, severity string, p iolist.Problem) string {
	return ioDiagOf(loc, severity, p).Text()
}

// ioDiagOf is an I/O list problem as a diagnostic, at its io.yaml row,
// with its own IOnnn.
func ioDiagOf(loc manifestLoc, severity string, p iolist.Problem) Diag {
	d := Diag{File: loc.file, Sev: severity, ID: p.ID, Msg: p.Msg, ShowID: true}
	if p.ID == "" {
		d.ID, d.ShowID = "io-list/problem", false
	}
	if p.Line > 0 && p.File != "" {
		d.File, d.Line, d.Col = filepath.Join(loc.dir, filepath.FromSlash(p.File)), p.Line, 1
	}
	return d
}
