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
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/eqtemplate"
	"github.com/joyautomation/nautilus/internal/plant"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
)

const equipmentUsage = `Usage: naut equipment add <template> [project-dir] [--id P101] [--kind K]

Copy an equipment template into a project: its data type and control block,
asset type, bench simulator and test, and write its tag, tasks and plant row
into nautilus.yaml and the plant file. The copies are the project's own; no
file is replaced.

A Loop is FIC101 (a flow loop) unless --id names another measured variable:
--id LIC101 for level, PIC101 for pressure, TIC101 for temperature.

Templates: %s
Kinds (--kind): %s
`

func runEquipment(args []string) int {
	usage := func() { fmt.Fprint(os.Stderr, equipmentHelp()) }
	if len(args) > 0 {
		switch args[0] {
		case "add":
			return runEquipmentAdd(args[1:], os.Stdout)
		case "help", "-h", "--help":
			fmt.Print(equipmentHelp())
			return 0
		}
	}
	usage()
	return 2
}

func equipmentHelp() string {
	var kinds []string
	for _, n := range eqtemplate.Names() {
		if k := eqtemplate.Kinds(n); len(k) > 0 {
			kinds = append(kinds, n+" "+strings.Join(k, ", "))
		}
	}
	return fmt.Sprintf(equipmentUsage, strings.Join(eqtemplate.Names(), ", "), strings.Join(kinds, "; "))
}

func runEquipmentAdd(args []string, w io.Writer) int {
	fl := flag.NewFlagSet("equipment add", flag.ContinueOnError)
	id := fl.String("id", "", "the equipment's id (default: the first free one, P101, M101, CV101, TK101, XV101 or FIC101)")
	kind := fl.String("kind", "", "a kind of the template: Motor has dol, a contactor-started motor; Pump has peristaltic, grinder, pd, and vfd, a centrifugal pump on a drive")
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
		fmt.Fprint(os.Stderr, equipmentHelp())
		return 2
	}
	dir := "."
	if len(pos) == 2 {
		dir = pos[1]
	}
	follow := agentsFollow(dir)
	if err := addEquipment(dir, pos[0], *kind, *id, w); err != nil {
		fmt.Fprintln(os.Stderr, "naut equipment add:", err)
		return 1
	}
	follow(w)
	return 0
}

var equipmentID = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

func addEquipment(dir, name, kind, id string, w io.Writer) error {
	tpl, ok := eqtemplate.Get(name)
	if !ok {
		return fmt.Errorf("no equipment template %q (there is %s)", name, strings.Join(eqtemplate.Names(), ", "))
	}
	if kind != "" {
		base := tpl.Name
		if tpl, ok = eqtemplate.GetKind(base, kind); !ok {
			if have := eqtemplate.Kinds(base); len(have) > 0 {
				return fmt.Errorf("the %s template has no kind %q (there is %s)", base, kind, strings.Join(have, ", "))
			}
			return fmt.Errorf("the %s template has no kinds", base)
		}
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
		for _, t := range tpl.Retained {
			if used[strings.ToLower(id+"_"+t.Name)] {
				return false
			}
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
	case st.IsKeyword(id) || slices.ContainsFunc(tpl.Names(), func(n string) bool { return strings.EqualFold(n, id) }):
		return fmt.Errorf("--id %q is a keyword or a name the %s template declares: choose another", id, tpl.Name)
	case !free(id):
		return fmt.Errorf("%s is already in the project (a tag, a piece of equipment or one of its files): choose another --id", id)
	}

	// Everything is worked out and compiled as it would be, and only then
	// written: a refusal leaves the project as it was.
	if _, err := compiles(project.DirFS(dir)); err != nil {
		return fmt.Errorf("%w\n(fix that first)", err)
	}
	assets := tpl.AssetType()
	assetDir := path.Join(path.Dir(plantFile), "asset-types")
	// an asset type of the name in other letters is the project's own
	kept := ""
	if have, err := os.ReadDir(filepath.Join(dir, filepath.FromSlash(assetDir))); err == nil {
		for _, d := range have {
			if strings.EqualFold(d.Name(), assets.Path) && d.Name() != assets.Path {
				kept = path.Join(assetDir, d.Name())
			}
		}
	}
	assets.Path = path.Join(assetDir, assets.Path)
	files := usedLibrary(dir, tpl.Library())
	if kept == "" {
		files = append(files, assets)
	} else {
		fmt.Fprintf(w, "kept your %s (the template's asset type is not added)\n", kept)
	}
	var write []eqtemplate.File
	for _, f := range append(files, tpl.Instance(id)...) {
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

	row := fmt.Sprintf("{ id: %s, type: %s, tag: %s, class: %s }", id, tpl.Name, id, tpl.Class)
	pe, err := planPlantRow(dir, plantFile, row, id)
	if err != nil {
		return fmt.Errorf("%w\nNothing was written. Run the command again once %s can take a row under equipment:\n  - %s", err, plantFile, row)
	}
	me, added, took, err := planManifestRows(dir, tpl, id, plantFile)
	if err != nil {
		return fmt.Errorf("%w\nNothing was written. Run the command again once %s can take these:\n%s", err, project.ManifestName, manifestRowsText(tpl, id, m, plantFile))
	}
	after := map[string][]byte{plantFile: pe.data, me.name: me.raw}
	for _, f := range write {
		after[f.Path] = f.Data
	}
	proj, err := compiles(overlayFS{base: project.DirFS(dir), files: after})
	if err != nil {
		return fmt.Errorf("the project would not compile with %s added, so nothing was written: %w", id, err)
	}
	if !took(proj) {
		return fmt.Errorf("%s: the rows would not say what was meant, so nothing was written; they are:\n%s", project.ManifestName, manifestRowsText(tpl, id, m, plantFile))
	}

	var made []string
	undo := func(err error) error {
		for _, f := range made {
			os.Remove(f)
		}
		return err
	}
	if pe.orig == nil {
		write = append(write, eqtemplate.File{Path: plantFile, Data: pe.data})
	}
	for _, f := range write {
		dst := filepath.Join(dir, filepath.FromSlash(f.Path))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return undo(err)
		}
		if err := createInDir(filepath.Dir(dst), filepath.Base(dst), f.Data); err != nil {
			return undo(err)
		}
		made = append(made, dst)
	}
	plantPath := filepath.Join(dir, filepath.FromSlash(plantFile))
	if pe.orig != nil {
		if err := replaceFile(plantPath, pe.data, pe.orig); err != nil {
			return undo(err)
		}
	}
	if _, err := me.save(took); err != nil {
		if pe.orig != nil {
			err = errors.Join(err, replaceFile(plantPath, pe.orig, pe.data))
		}
		return undo(err)
	}
	for _, f := range write {
		fmt.Fprintf(w, "added %s\n", f.Path)
	}
	if pe.orig != nil {
		fmt.Fprintf(w, "%s: - %s\n", plantFile, row)
	}
	for _, a := range added {
		fmt.Fprintf(w, "%s: %s\n", project.ManifestName, a)
	}
	fmt.Fprintf(w, "%s is in the project: naut test runs it, naut run shows it.\n", id)
	if tpl.Note != "" {
		fmt.Fprintln(w, strings.ReplaceAll(tpl.Note, "{id}", id))
	}
	if len(tpl.Retained) > 0 && m.Retain == nil {
		fmt.Fprintf(w, "%s_%s (%s) resets on restart until you add `retain: {}` to %s and `retain: true` to its tag. The section also keeps every setpoint and online edit across restarts.\n", id, tpl.Retained[0].Name, tpl.Retained[0].What, project.ManifestName)
	}
	return nil
}

// callsSharedStartStop matches a declaration of the shared block's instance,
// not a comment that names its file.
var callsSharedStartStop = regexp.MustCompile(`(?i):\s*EquipmentStartStop\b`)

// usedLibrary is lib without the shared start and stop block where the
// template's block file in the project (kept as it is) does not call it: an
// equipment added before the block was shared keeps its own logic.
func usedLibrary(dir string, lib []eqtemplate.File) []eqtemplate.File {
	if lib[0].Path != eqtemplate.SharedStartStop {
		return lib
	}
	block := lib[1]
	if have, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(block.Path))); err == nil {
		block.Data = have
	}
	if !callsSharedStartStop.Match(block.Data) {
		return lib[1:]
	}
	return lib
}

// compiles loads the project in fsys and compiles its programs.
func compiles(fsys fs.FS) (*project.Manifest, error) {
	proj, err := project.Load(fsys, "")
	if err != nil {
		return nil, err
	}
	if _, err := runtime.New(proj.Runtime); err != nil {
		return nil, err
	}
	return project.ReadManifest(fsys, project.ManifestName)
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
// A tag is marked retain: true only where the project has a retain: section:
// without one naut check refuses the mark, and add does not write the section
// (it would also keep every setpoint and online edit).
func manifestRows(tpl eqtemplate.Template, id string, store bool) (tasks, tags []string) {
	low := strings.ToLower(id)
	return []string{
			fmt.Sprintf("{ program: %s.st, scan: 100ms }", low),
			fmt.Sprintf("{ name: %s_sim, program: %s_sim.st, scan: 100ms }", id, low),
		},
		equipmentTags(tpl, id, store)
}

func equipmentTags(tpl eqtemplate.Template, id string, store bool) []string {
	tags := []string{fmt.Sprintf("{ name: %s, role: state, type: %s }", id, tpl.Name)}
	for _, t := range tpl.Retained {
		mark := ""
		if store {
			mark = ", retain: true"
		}
		tags = append(tags, fmt.Sprintf("{ name: %s_%s, role: state, type: %s%s }", id, t.Name, t.Type, mark))
	}
	return tags
}

// manifestRowsText is the rows as a person would paste them.
func manifestRowsText(tpl eqtemplate.Template, id string, m *project.Manifest, plantFile string) string {
	tasks, tags := manifestRows(tpl, id, m.Retain != nil)
	out := "tasks:\n  - " + strings.Join(tasks, "\n  - ") + "\ntags:\n  - " + strings.Join(tags, "\n  - ") + "\n"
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

// planManifestRows is nautilus.yaml with the equipment's rows, every other
// byte as it was, not yet written. added says what it gained; took reports
// whether a manifest loaded from it holds that and nothing else.
func planManifestRows(dir string, tpl eqtemplate.Template, id, plantFile string) (e *manifestEdit, added []string, took func(*project.Manifest) bool, err error) {
	if e, err = openManifestEdit(dir, ""); err != nil {
		return nil, nil, nil, err
	}
	// alarms: and plant: with nothing after them take a value on their line
	// (appending a second key would not load)
	var doc yaml.Node
	if err := yaml.Unmarshal(e.raw, &doc); err != nil {
		return nil, nil, nil, err
	}
	bare := map[string]bool{}
	for key, value := range map[string]string{"plant": plantFile, "alarms": "{}"} {
		k, v := child(doc.Content[0], key)
		unset := key == "plant" && e.m.PlantFile == "" || key == "alarms" && e.m.Alarms == nil
		if k == nil || !unset {
			continue
		}
		if v.Kind != yaml.ScalarNode || v.Tag != "!!null" || v.Value != "" {
			return nil, nil, nil, fmt.Errorf("%s: %s (line %d) has a value a command cannot fill: remove the line", e.name, key, k.Line)
		}
		if err := e.setAfterKey(k, value); err != nil {
			return nil, nil, nil, err
		}
		bare[key] = true
		added = append(added, key+": "+value)
	}
	tasks, tags := manifestRows(tpl, id, e.m.Retain != nil)
	if err := e.appendItems("tasks", tasks); err != nil {
		return nil, nil, nil, err
	}
	if err := e.appendItems("tags", tags); err != nil {
		return nil, nil, nil, err
	}
	added = append(append(added, tasks...), tags...)
	if e.m.PlantFile == "" && !bare["plant"] {
		e.appendBlock("plant: " + plantFile + "\n")
		added = append(added, "plant: "+plantFile)
	}
	if e.m.Alarms == nil && !bare["alarms"] {
		e.appendBlock("alarms: {}\n")
		added = append(added, "alarms: {}")
	}
	took = func(m *project.Manifest) bool {
		return len(m.Tasks) == len(e.m.Tasks)+len(tasks) &&
			len(m.Tags) == len(e.m.Tags)+len(tags) &&
			m.PlantFile != "" && m.Alarms != nil &&
			sameBut(e.m, m, func(x *project.Manifest) { x.Tasks, x.Tags, x.PlantFile, x.Alarms = nil, nil, "", nil })
	}
	return e, added, took, nil
}

// setAfterKey writes value after the colon of the key k, whose line holds no
// value (a comment there stays after it).
func (e *manifestEdit) setAfterKey(k *yaml.Node, value string) error {
	off := 0
	for i := 1; i < k.Line; i++ {
		off += bytes.IndexByte(e.raw[off:], '\n') + 1
	}
	line, _, _ := bytes.Cut(e.raw[off:], []byte("\n"))
	colon := bytes.IndexByte(line, ':')
	if colon < 0 {
		return fmt.Errorf("%s: %s (line %d) is not a key a command can give a value", e.name, k.Value, k.Line)
	}
	at := off + colon + 1
	e.raw = append(e.raw[:at:at], append([]byte(" "+value), e.raw[at:]...)...)
	return nil
}

// plantEdit is the plant file with the equipment's row, not yet written.
type plantEdit struct {
	data []byte
	orig []byte // nil: there is no plant file yet
}

// planPlantRow is the plant file with the equipment's row.
func planPlantRow(dir, plantFile, row, id string) (plantEdit, error) {
	var none plantEdit
	if err := ownFolders(dir, path.Dir(plantFile)); err != nil {
		return none, err
	}
	full := filepath.Join(dir, filepath.FromSlash(plantFile))
	fi, err := os.Lstat(full)
	if errors.Is(err, fs.ErrNotExist) {
		return plantEdit{data: []byte("# The plant model: what is in the plant (docs/design/plant-model.md).\nequipment:\n  - " + row + "\n")}, nil
	}
	if err != nil {
		return none, err
	}
	if !fi.Mode().IsRegular() {
		return none, fmt.Errorf("%s is a symlink or not a regular file", plantFile)
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return none, err
	}
	if err := oddBreaks(raw); err != nil {
		return none, fmt.Errorf("%s: %w", plantFile, err)
	}
	old, err := plant.Parse(raw, plantFile)
	if err != nil {
		return none, err
	}
	e := &manifestEdit{name: plantFile, raw: bytes.Clone(raw), nl: "\n"}
	if bytes.Contains(raw, []byte("\r\n")) {
		e.nl = "\r\n"
	}
	if err := e.appendItems("equipment", []string{row}); err != nil {
		return none, err
	}
	now, err := plant.Parse(e.raw, plantFile)
	if err != nil || len(now.Equipment) != len(old.Equipment)+1 || now.Equipment[len(old.Equipment)].ID != id {
		return none, fmt.Errorf("%s: the row could not be added where the file would read it", plantFile)
	}
	return plantEdit{data: e.raw, orig: raw}, nil
}
