package main

// naut equipment add: an equipment template's files copied into a project and
// its rows written into the manifest and the plant file, so one piece of
// equipment works from the first run (internal/eqtemplate).

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/eqtemplate"
	"github.com/joyautomation/nautilus/internal/plant"
	"github.com/joyautomation/nautilus/internal/project"
)

const equipmentUsage = `Usage: naut equipment add <template> [project-dir] [--id P101]

Copy an equipment template into a project: its data type and control block,
asset type, bench simulator and test, and write its tag, tasks and plant row
into nautilus.yaml and the plant file. The copies are the project's own; no
file is replaced.

Templates: %s
`

func runEquipment(args []string) int {
	usage := func() { fmt.Fprintf(os.Stderr, equipmentUsage, strings.Join(eqtemplate.Names(), ", ")) }
	if len(args) > 0 {
		switch args[0] {
		case "add":
			return runEquipmentAdd(args[1:], os.Stdout)
		case "help", "-h", "--help":
			fmt.Printf(equipmentUsage, strings.Join(eqtemplate.Names(), ", "))
			return 0
		}
	}
	usage()
	return 2
}

func runEquipmentAdd(args []string, w io.Writer) int {
	fl := flag.NewFlagSet("equipment add", flag.ContinueOnError)
	id := fl.String("id", "", "the equipment's id (default: the first free one, P101)")
	var pos []string
	for rest := args; ; {
		if err := fl.Parse(rest); err != nil {
			return 2
		}
		if fl.NArg() == 0 {
			break
		}
		pos = append(pos, fl.Arg(0))
		rest = fl.Args()[1:]
	}
	if len(pos) < 1 || len(pos) > 2 {
		fmt.Fprintf(os.Stderr, equipmentUsage, strings.Join(eqtemplate.Names(), ", "))
		return 2
	}
	dir := "."
	if len(pos) == 2 {
		dir = pos[1]
	}
	if err := addEquipment(dir, pos[0], *id, w); err != nil {
		fmt.Fprintln(os.Stderr, "naut equipment add:", err)
		return 1
	}
	return 0
}

var equipmentID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func addEquipment(dir, name, id string, w io.Writer) error {
	tpl, ok := eqtemplate.Get(name)
	if !ok {
		return fmt.Errorf("no equipment template %q (there is %s)", name, strings.Join(eqtemplate.Names(), ", "))
	}
	m, err := project.ReadManifest(project.DirFS(dir), project.ManifestName)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not a project (no %s)", dir, project.ManifestName)
	}
	if err != nil {
		return fmt.Errorf("%w\n(fix that first)", err)
	}
	plantFile := "plant.yaml"
	if m.PlantFile != "" {
		plantFile = path.Clean(filepath.ToSlash(m.PlantFile))
	}
	if !fs.ValidPath(plantFile) {
		return fmt.Errorf("plant: %s is not a file in the project", m.PlantFile)
	}

	// the ids in use: a tag's, a plant row's, and the programs'
	used := map[string]bool{}
	for _, t := range m.Tags {
		used[strings.ToLower(t.Name)] = true
	}
	if pl := m.PlantModel(); pl != nil {
		for _, e := range pl.Equipment {
			used[strings.ToLower(e.ID)] = true
		}
	}
	free := func(id string) bool {
		if used[strings.ToLower(id)] {
			return false
		}
		for _, f := range tpl.Instance(id) {
			if _, err := os.Lstat(filepath.Join(dir, f.Path)); !errors.Is(err, fs.ErrNotExist) {
				return false
			}
		}
		return true
	}
	switch {
	case id == "":
		for n := 101; ; n++ {
			if id = fmt.Sprintf("%s%d", tpl.IDPrefix, n); free(id) {
				break
			}
		}
	case !equipmentID.MatchString(id):
		return fmt.Errorf("--id %q: a letter, then letters, digits and underscores", id)
	case !free(id):
		return fmt.Errorf("%s is already in the project (a tag, a piece of equipment or one of its files): choose another --id", id)
	}

	// every destination is looked at before anything is written
	assets := tpl.AssetType()
	assets.Path = path.Join(path.Dir(plantFile), "asset-types", assets.Path)
	var write []eqtemplate.File
	for _, f := range append(append(tpl.Library(), assets), tpl.Instance(id)...) {
		dst := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := ownFolders(dir, path.Dir(f.Path)); err != nil {
			return err
		}
		switch fi, err := os.Lstat(dst); {
		case errors.Is(err, fs.ErrNotExist):
			write = append(write, f)
		case err != nil:
			return err
		case !fi.Mode().IsRegular():
			return fmt.Errorf("%s is a symlink or not a regular file", f.Path)
		default:
			have, err := os.ReadFile(dst)
			if err != nil {
				return err
			}
			if !bytes.Equal(have, f.Data) {
				fmt.Fprintf(w, "kept your %s (it differs from the template's)\n", f.Path)
			}
		}
	}
	for _, f := range write {
		dst := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := createInDir(filepath.Dir(dst), filepath.Base(dst), f.Data); err != nil {
			return err
		}
		fmt.Fprintf(w, "added %s\n", f.Path)
	}

	row := fmt.Sprintf("{ id: %s, type: %s, tag: %s, class: %s }", id, tpl.Name, id, tpl.Class)
	if err := addPlantRow(dir, plantFile, row, id, w); err != nil {
		return fmt.Errorf("%w\nAdd this under equipment: in %s yourself:\n  - %s\nand these to %s:\n%s", err, plantFile, row, project.ManifestName, manifestRowsText(tpl, id, m, plantFile))
	}
	if err := addManifestRows(dir, tpl, id, plantFile, w); err != nil {
		return fmt.Errorf("%w\nAdd these to %s yourself:\n%s", err, project.ManifestName, manifestRowsText(tpl, id, m, plantFile))
	}
	fmt.Fprintf(w, "%s is in the project: naut test runs it, naut run shows it.\n", id)
	return nil
}

// ownFolders refuses a folder on the way to a file that is not a plain
// directory: a symlink would send the copy wherever it points.
func ownFolders(dir, rel string) error {
	if rel == "." {
		return nil
	}
	at := dir
	for _, part := range strings.Split(rel, "/") {
		at = filepath.Join(at, part)
		fi, err := os.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !fi.IsDir() {
			return fmt.Errorf("%s is not a folder (a symlink?)", at)
		}
	}
	return nil
}

// manifestRows are the manifest's new rows, by section.
func manifestRows(tpl eqtemplate.Template, id string) (tasks []string, tag string) {
	low := strings.ToLower(id)
	return []string{
			fmt.Sprintf("{ program: %s.st, scan: 100ms }", low),
			fmt.Sprintf("{ name: %s_sim, program: %s_sim.st, scan: 100ms }", id, low),
		},
		fmt.Sprintf("{ name: %s, role: state, type: %s }", id, tpl.Name)
}

// manifestRowsText is the rows as a person would paste them.
func manifestRowsText(tpl eqtemplate.Template, id string, m *project.Manifest, plantFile string) string {
	tasks, tag := manifestRows(tpl, id)
	out := "tasks:\n  - " + strings.Join(tasks, "\n  - ") + "\ntags:\n  - " + tag + "\n"
	if m.PlantFile == "" {
		out += "plant: " + plantFile + "\n"
	}
	if m.Alarms == nil {
		out += "alarms: {}\n"
	}
	return out
}

// appendItems adds items to the end of the block list under key in the
// top mapping of e, making the list when the key is absent or empty.
func (e *manifestEdit) appendItems(key string, items []string) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(e.raw, &doc); err != nil {
		return err
	}
	var root *yaml.Node
	if len(doc.Content) > 0 {
		root = doc.Content[0]
	}
	k, v := child(root, key)
	lines := func(indent string) string {
		var b strings.Builder
		for _, it := range items {
			b.WriteString(indent + "- " + it + e.nl)
		}
		return b.String()
	}
	switch {
	case k == nil:
		e.appendBlock(key + ":\n" + strings.ReplaceAll(lines("  "), e.nl, "\n"))
		return nil
	case v.Kind == yaml.ScalarNode && v.Tag == "!!null" && v.Value == "":
		return e.insertAfterLine(k.Line, lines("  "))
	case v.Kind != yaml.SequenceNode || v.Style&yaml.FlowStyle != 0 || len(v.Content) == 0:
		return fmt.Errorf("%s: %s (line %d) is not a block list a command can add to", e.name, key, k.Line)
	}
	first := strings.Split(string(e.raw), "\n")[v.Content[0].Line-1]
	indent := first[:len(first)-len(strings.TrimLeft(first, " "))]
	return e.insertAfterLine(lastLine(v), lines(indent))
}

// lastLine is the last line a node's parts start on.
func lastLine(n *yaml.Node) int {
	last := n.Line
	for _, c := range n.Content {
		last = max(last, lastLine(c))
	}
	return last
}

// addManifestRows writes the equipment's rows into nautilus.yaml, leaving
// every other byte as it was.
func addManifestRows(dir string, tpl eqtemplate.Template, id, plantFile string, w io.Writer) error {
	e, err := openManifestEdit(dir, "")
	if err != nil {
		return err
	}
	tasks, tag := manifestRows(tpl, id)
	if err := e.appendItems("tasks", tasks); err != nil {
		return err
	}
	if err := e.appendItems("tags", []string{tag}); err != nil {
		return err
	}
	added := append(append([]string{}, tasks...), tag)
	if e.m.PlantFile == "" {
		e.appendBlock("plant: " + plantFile + "\n")
		added = append(added, "plant: "+plantFile)
	}
	if e.m.Alarms == nil {
		e.appendBlock("alarms: {}\n")
		added = append(added, "alarms: {}")
	}
	_, err = e.save(func(m *project.Manifest) bool {
		return len(m.Tasks) == len(e.m.Tasks)+len(tasks) &&
			len(m.Tags) == len(e.m.Tags)+1 &&
			m.PlantFile != "" && m.Alarms != nil &&
			sameBut(e.m, m, func(x *project.Manifest) { x.Tasks, x.Tags, x.PlantFile, x.Alarms = nil, nil, "", nil })
	})
	if err != nil {
		return err
	}
	for _, a := range added {
		fmt.Fprintf(w, "%s: %s\n", project.ManifestName, a)
	}
	return nil
}

// addPlantRow writes the equipment's row into the plant file, making the
// file when there is none.
func addPlantRow(dir, plantFile, row, id string, w io.Writer) error {
	full := filepath.Join(dir, filepath.FromSlash(plantFile))
	raw, err := os.ReadFile(full)
	if errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		body := "# The plant model: what is in the plant (docs/design/plant-model.md).\nequipment:\n  - " + row + "\n"
		if err := createInDir(filepath.Dir(full), filepath.Base(full), []byte(body)); err != nil {
			return err
		}
		fmt.Fprintf(w, "added %s\n", plantFile)
		return nil
	}
	if err != nil {
		return err
	}
	if fi, err := os.Lstat(full); err != nil || !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is a symlink or not a regular file", plantFile)
	}
	if err := oddBreaks(raw); err != nil {
		return fmt.Errorf("%s: %w", plantFile, err)
	}
	old, err := plant.Parse(raw, plantFile)
	if err != nil {
		return err
	}
	e := &manifestEdit{name: plantFile, raw: bytes.Clone(raw), nl: "\n"}
	if bytes.Contains(raw, []byte("\r\n")) {
		e.nl = "\r\n"
	}
	if err := e.appendItems("equipment", []string{row}); err != nil {
		return err
	}
	now, err := plant.Parse(e.raw, plantFile)
	if err != nil || len(now.Equipment) != len(old.Equipment)+1 || now.Equipment[len(old.Equipment)].ID != id {
		return fmt.Errorf("%s: the row could not be added where the file would read it, so it is unchanged", plantFile)
	}
	if err := os.WriteFile(full, e.raw, 0o644); err != nil {
		return err
	}
	fmt.Fprintf(w, "%s: - %s\n", plantFile, row)
	return nil
}
