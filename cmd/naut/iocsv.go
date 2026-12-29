package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/xlsxtab"
	"github.com/joyautomation/nautilus/iobind"
)

// ioListFile finds the manifest's io-list file: its project path, its
// path on disk and its text.
func ioListFile(dir, manifest string) (rel, abs string, raw []byte, err error) {
	m, err := project.ReadManifest(os.DirFS(dir), manifest)
	if err != nil {
		return "", "", nil, err
	}
	if m.IOList == nil {
		return "", "", nil, fmt.Errorf("%s has no io-list:", manifestLabel(manifest))
	}
	rel = filepath.ToSlash(filepath.Clean(m.IOList.File))
	abs = filepath.Join(dir, filepath.FromSlash(rel))
	raw, err = os.ReadFile(abs)
	return rel, abs, raw, err
}

// isXLSX says a file is an Excel workbook by its extension.
func isXLSX(name string) bool { return strings.EqualFold(filepath.Ext(name), ".xlsx") }

// tableFile encodes CSV text for a file name: as is, or as an xlsx
// workbook with the table on a sheet called sheet, when name ends .xlsx.
func tableFile(name, sheet string, csvText []byte) ([]byte, error) {
	if !isXLSX(name) {
		return csvText, nil
	}
	rows, err := xlsxtab.FromCSV(csvText)
	if err != nil {
		return nil, err
	}
	return xlsxtab.Write(sheet, rows)
}

// readTable reads an import file as CSV text: a .xlsx file is converted
// (the sheet named "io", else the first), so the merge rules are the CSV's.
func readTable(name string, stderr io.Writer) ([]byte, error) {
	data, err := os.ReadFile(name)
	// a workbook by its extension or by its first bytes: never parse a zip
	// or an old .xls as CSV
	if err != nil || !(isXLSX(name) || xlsxtab.Sniff(data)) {
		return data, err
	}
	sh, err := xlsxtab.Read(data, "io")
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	for _, n := range sh.Notes {
		fmt.Fprintf(stderr, "naut io import: %s\n", n)
	}
	return xlsxtab.ToCSV(sh.Rows)
}

func ioExport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("naut io export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dir := fs.String("project", ".", "the project directory")
	manifest := fs.String("m", "", manifestFlagUsage)
	out := fs.String("o", "", "the file to write: CSV, or an Excel workbook when it ends .xlsx (default CSV on stdout)")
	mods := fs.String("modules", "", "also write the modules to this file (CSV or .xlsx)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, _, raw, err := ioListFile(*dir, *manifest)
	if err != nil {
		fmt.Fprintf(stderr, "naut io export: %v\n", err)
		return 1
	}
	data, err := iolist.ExportCSV(raw, iobind.Vocab())
	if err != nil {
		fmt.Fprintf(stderr, "naut io export: %v\n", err)
		return 1
	}
	if *out == "" {
		stdout.Write(data)
	} else if data, err = tableFile(*out, "io", data); err == nil {
		err = os.WriteFile(*out, data, 0o644)
	}
	if err != nil {
		fmt.Fprintf(stderr, "naut io export: %v\n", err)
		return 1
	}
	if *mods != "" {
		md, err := iolist.ExportModulesCSV(raw)
		if err == nil {
			md, err = tableFile(*mods, "modules", md)
		}
		if err == nil {
			err = os.WriteFile(*mods, md, 0o644)
		}
		if err != nil {
			fmt.Fprintf(stderr, "naut io export: %v\n", err)
			return 1
		}
	}
	fmt.Fprintln(stderr, "naut io export: comments in the YAML do not survive into a CSV or workbook; io.yaml stays the source (naut io import merges edits back)")
	return 0
}

func ioImport(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("naut io import", flag.ContinueOnError)
	fl.SetOutput(stderr)
	dir := fl.String("project", ".", "the project directory")
	manifest := fl.String("m", "", manifestFlagUsage)
	dry := fl.Bool("dry-run", false, "print what would change and write nothing")
	prune := fl.Bool("prune", false, "remove the rows the CSV lacks")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() != 1 {
		fmt.Fprintln(stderr, "naut io import: give one CSV or .xlsx file")
		return 2
	}
	data, err := readTable(fl.Arg(0), stderr)
	if err != nil {
		fmt.Fprintf(stderr, "naut io import: %v\n", err)
		return 1
	}
	rel, abs, raw, err := ioListFile(*dir, *manifest)
	if err != nil {
		fmt.Fprintf(stderr, "naut io import: %v\n", err)
		return 1
	}
	v := iobind.Vocab()
	res, err := iolist.ImportCSV(raw, data, v, *prune)
	if err != nil {
		fmt.Fprintf(stderr, "naut io import: %v (%s is unchanged)\n", err, rel)
		return 1
	}
	printImport(stdout, fl.Arg(0), rel, res, v)
	if res.Out == nil {
		fmt.Fprintf(stdout, "nothing to write: %s is unchanged\n", rel)
		return 0
	}
	// The result must load: the manifest decodes, checks and resolves the
	// list as it does at deploy (IO001..IO009; an at: naming no module is
	// IO002). Nothing is written unless it does.
	if _, err := project.ReadManifest(overlayFS{base: os.DirFS(*dir), files: map[string][]byte{rel: res.Out}}, *manifest); err != nil {
		fmt.Fprintf(stderr, "naut io import: the merged list does not load, so %s is unchanged:\n%v\n", rel, err)
		return 1
	}
	if *dry {
		fmt.Fprintf(stdout, "dry run: nothing written; the merged list loads\n")
		return 0
	}
	if err := writeKeepingMode(abs, res.Out); err != nil {
		fmt.Fprintf(stderr, "naut io import: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "wrote %s. Run naut check next: the rules that need the whole project (IO010, IO012, IO020, IO021) run there\n", rel)
	return 0
}

func printImport(w io.Writer, csvName, rel string, res *iolist.Imported, v iolist.Vocab) {
	fmt.Fprintf(w, "naut io import: %s -> %s\n", csvName, rel)
	added, updated := 0, 0
	for _, rc := range res.Rows {
		if rc.Added {
			added++
			var parts []string
			for _, f := range rc.Fields {
				if f.Key == "at" || f.Key == "kind" || f.Key == "tag" {
					parts = append(parts, f.Key+" "+f.New)
				}
			}
			fmt.Fprintf(w, "  added    %s (%s)\n", rc.Row, strings.Join(parts, ", "))
			continue
		}
		updated++
		fmt.Fprintf(w, "  updated  %s\n", rc.Row)
		for _, f := range rc.Fields {
			old, nw := f.Old, f.New
			if old == "" {
				old = "(not given)"
			}
			if nw == "" {
				nw = "(removed)"
			}
			note := ""
			if f.Binding != "" {
				note = "   <- " + f.Binding
			}
			fmt.Fprintf(w, "             %s: %s -> %s%s\n", f.Key, old, nw, note)
		}
	}
	for _, c := range res.Lost {
		fmt.Fprintf(w, "  comment lost: %s\n", c)
	}
	if len(res.Missing) > 0 {
		verb := "kept (-prune removes them)"
		if res.Pruned {
			verb = "removed (-prune)"
		}
		fmt.Fprintf(w, "  not in the CSV, %s: %s\n", verb, strings.Join(res.Missing, ", "))
	}
	fmt.Fprintf(w, "%d added, %d updated, %d unchanged, %d not in the CSV\n", added, updated, res.Unchanged, len(res.Missing))
	if n := res.Bindings(); n > 0 {
		fmt.Fprintf(w, "%d change(s) rebind or rescale a signal or change its fail state: read them before the next deploy\n", n)
	}
}

// writeKeepingMode replaces path with data: a temporary file in the same
// directory, synced, then renamed over it, with the original's mode, so a
// crash leaves the old file or the new one and never half of either.
func writeKeepingMode(path string, data []byte) error {
	mode := os.FileMode(0o644)
	if st, err := os.Stat(path); err == nil {
		mode = st.Mode().Perm()
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		os.Remove(name)
	}
	return err
}
