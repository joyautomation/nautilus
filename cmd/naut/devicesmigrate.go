package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/virtdev"
	"gopkg.in/yaml.v3"
)

// `naut devices migrate` switches a project from command tags to Cmd
// members (docs/design/one-struct-model.md §12.1): it sets
// `device-commands: members` and rewrites every use of a command tag it
// can find, by token and never by substring, so PUMP_ControlWord2, a field of
// another struct with the same name, and text in comments or strings are
// left alone. It prints what it changed and what it cannot rewrite (the
// hosts and clients outside the project), refuses a dirty git tree, can run
// as a dry run, and a second run changes nothing.

const migrateUsage = `usage: naut devices migrate [-dry-run] [dir]

Switch nautilus.yaml's devices: rows from command tags (PUMP_ControlWord) to
Cmd members (PUMP.Cmd.ControlWord): sets device-commands: members and
rewrites every use of a command in the project's ST, ladder, FBD and SFC
sources, acceptance suites, HMI and mimic files, alarm files and nautilus.yaml
lists. It prints what it changed, and what lives outside the project.

  -dry-run   print the changes as a diff and the report, and write nothing

It refuses to run unless the project is a git repository with no uncommitted
changes to tracked files, so the change is one commit you can review or revert.
`

// rename is one command tag becoming one Cmd member.
type rename struct{ old, new string }

// commandRenames are the command tags the rows make, and the members they
// become, from the set (in tags mode).
func commandRenames(set *devbind.Set) []rename {
	var out []rename
	for _, d := range set.DevicePoints() {
		for _, pt := range d.Points {
			if pt.Writable {
				out = append(out, rename{old: devbind.CommandTag(d.Device, pt.Name), new: d.Device + "." + devbind.CmdGroup + "." + pt.Name})
			}
		}
	}
	return out
}

func renameIndex(rs []rename) map[string]string {
	m := make(map[string]string, len(rs))
	for _, r := range rs {
		m[strings.ToLower(r.old)] = r.new
	}
	return m
}

// edit replaces src[at:at+n] with text.
type edit struct {
	at, n int
	text  string
}

func applyEdits(src string, edits []edit) string {
	sort.Slice(edits, func(i, j int) bool { return edits[i].at < edits[j].at })
	var b strings.Builder
	last := 0
	for _, e := range edits {
		b.WriteString(src[last:e.at])
		b.WriteString(e.text)
		last = e.at + e.n
	}
	b.WriteString(src[last:])
	return b.String()
}

// lineOffsets are the byte offsets at which each line (1-based, index 0
// unused) of src starts.
func lineOffsets(src string) []int {
	offs := []int{0, 0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			offs = append(offs, i+1)
		}
	}
	return offs
}

// rewriteSource renames the uses of the commands in an ST, ladder, FBD or
// SFC source, token by token: an identifier that names a command and is not a
// member of something else (preceded by a dot). A declaration of a command's
// name (a VAR_EXTERNAL, a local) cannot be rewritten: it is returned in
// manual, with its line.
func rewriteSource(src string, ren map[string]string) (out string, n int, manual []string) {
	toks, errs := st.LexErrors(src)
	if len(errs) > 0 {
		return src, 0, []string{fmt.Sprintf("line %d: %s (the file cannot be read as tokens)", errs[0].Pos.Line, errs[0].Msg)}
	}
	offs := lineOffsets(src)
	var edits []edit
	for i, t := range toks {
		if t.Type != st.TokenIdent {
			continue
		}
		to, ok := ren[strings.ToLower(t.Literal)]
		if !ok {
			continue
		}
		if i > 0 && toks[i-1].Type == st.TokenDot {
			continue // a member of something else that happens to share the name
		}
		if i+1 < len(toks) && toks[i+1].Type == st.TokenColon {
			manual = append(manual, fmt.Sprintf("line %d: declares %s, which stops being a tag: remove the declaration, and declare the device (VAR_EXTERNAL <device> : <its type>;) if this program lists its externals", t.Line, t.Literal))
			continue
		}
		if t.Line >= len(offs) {
			continue
		}
		at := offs[t.Line] + t.Col - 1
		if at < 0 || at+len(t.Literal) > len(src) || !strings.EqualFold(src[at:at+len(t.Literal)], t.Literal) {
			manual = append(manual, fmt.Sprintf("line %d: %s: its place in the file could not be pinned down", t.Line, t.Literal))
			continue
		}
		edits = append(edits, edit{at: at, n: len(t.Literal), text: to})
	}
	return applyEdits(src, edits), len(edits), manual
}

// skipSubtrees are the YAML/JSON keys whose subtree is not the controller's
// tags: a test step's plant: sets the virtual devices' plant (whose command
// tag names are the virtual device's own).
var skipSubtrees = map[string]bool{"plant": true}

// rewriteData renames the exact uses of the commands in a YAML or JSON file
// (an acceptance suite, an HMI or mimic file, an alarm file, nautilus.yaml):
// a scalar that is the command's name, as a key or a value, wherever it is.
// A scalar that only mentions one (inside a longer expression or text) or a
// glob that would have matched one is not rewritten: it is returned in notes
// for a person to look at. skip names top-level keys not to enter.
func rewriteData(src string, ren map[string]string, skip map[string]bool) (out string, n int, notes []string, err error) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(src), &doc); err != nil {
		return src, 0, nil, err
	}
	offs := lineOffsets(src)
	var edits []edit
	var walk func(nd *yaml.Node, top bool)
	walk = func(nd *yaml.Node, top bool) {
		switch nd.Kind {
		case yaml.DocumentNode, yaml.SequenceNode:
			for _, c := range nd.Content {
				walk(c, nd.Kind == yaml.DocumentNode)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(nd.Content); i += 2 {
				k, v := nd.Content[i], nd.Content[i+1]
				if skipSubtrees[k.Value] || (top && skip[k.Value]) {
					continue
				}
				walk(k, false)
				walk(v, false)
			}
		case yaml.ScalarNode:
			val := strings.TrimSpace(nd.Value)
			if to, ok := ren[strings.ToLower(val)]; ok {
				at, ok := migrateScalarOffset(src, offs, nd)
				if !ok || !strings.EqualFold(src[at:at+len(val)], val) {
					notes = append(notes, fmt.Sprintf("line %d: %s: its place in the file could not be pinned down", nd.Line, val))
					return
				}
				edits = append(edits, edit{at: at, n: len(val), text: to})
				return
			}
			low := strings.ToLower(nd.Value)
			for old := range ren {
				if i := strings.Index(low, old); i >= 0 && wordAt(low, i, len(old)) {
					notes = append(notes, fmt.Sprintf("line %d: %q mentions %s inside a longer text or expression: change it by hand if it means the command", nd.Line, abbreviate(nd.Value), old))
				}
			}
			if strings.ContainsAny(nd.Value, "*?") {
				for old := range ren {
					if ok, _ := path.Match(low, old); ok && low != old {
						notes = append(notes, fmt.Sprintf("line %d: the pattern %q matched the command tag %s; it now stays a member of its device (%s): extend the pattern if it should still cover it", nd.Line, nd.Value, old, ren[old]))
					}
				}
			}
		}
	}
	walk(&doc, true)
	sort.Strings(notes)
	return applyEdits(src, edits), len(edits), notes, nil
}

func abbreviate(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 60 {
		return s[:57] + "..."
	}
	return s
}

// wordAt says the match at s[i:i+n] is a whole word: not part of a longer
// identifier and not a member of something (preceded by a dot).
func wordAt(s string, i, n int) bool {
	isID := func(b byte) bool {
		return b == '_' || b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
	}
	if i > 0 && (isID(s[i-1]) || s[i-1] == '.') {
		return false
	}
	return i+n >= len(s) || !isID(s[i+n])
}

// migrateScalarOffset is the byte offset of a scalar's text in src (past an opening
// quote), as the YAML parser reports its line and column.
func migrateScalarOffset(src string, offs []int, nd *yaml.Node) (int, bool) {
	if nd.Line < 1 || nd.Line >= len(offs) {
		return 0, false
	}
	at := offs[nd.Line] + nd.Column - 1
	if at < 0 || at >= len(src) {
		return 0, false
	}
	if src[at] == '"' || src[at] == '\'' {
		at++
	}
	if at+len(strings.TrimSpace(nd.Value)) > len(src) {
		return 0, false
	}
	return at, true
}

// migratable lists the files of the project the migration reads: sources and
// data files under dir, leaving out what is not the controller's: the
// vendored profiles (their simulators run in the virtual devices), the
// virtual devices' own file and the sources it compiles, and hidden and
// dependency folders.
func migratable(dir string, skipAbs map[string]bool) ([]string, error) {
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(name, ".") || name == "node_modules" || name == "profiles" || name == "iodd") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		abs, _ := filepath.Abs(p)
		if skipAbs[abs] || name == virtdev.FileName {
			return nil
		}
		switch strings.ToLower(filepath.Ext(name)) {
		case ".st", ".ld", ".fbd", ".sfc", ".yaml", ".yml", ".json":
			out = append(out, p)
		}
		return nil
	})
	return out, err
}

// gitClean says the project is in a git work tree with no uncommitted change
// to a tracked file.
func gitClean(dir string) error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git is not installed: migrate needs it, so the change is one commit you can review or revert (-dry-run needs no git)")
	}
	out, err := exec.Command("git", "-C", dir, "status", "--porcelain", "--untracked-files=no").Output()
	if err != nil {
		return fmt.Errorf("%s is not in a git repository: migrate needs one, so the change is one commit you can review or revert; run git init and commit first (-dry-run needs no git)", dir)
	}
	if len(bytes.TrimSpace(out)) > 0 {
		return fmt.Errorf("the git work tree has uncommitted changes to tracked files; commit or stash them first, so the migration is one commit you can review or revert:\n%s", strings.TrimRight(string(out), "\n"))
	}
	return nil
}

// fileChange is one file's new text.
type fileChange struct {
	path     string
	old, new string
	n        int
}

// runDevicesMigrate is `naut devices migrate`.
func runDevicesMigrate(args []string, w io.Writer) int {
	fl := flag.NewFlagSet("devices migrate", flag.ContinueOnError)
	dry := fl.Bool("dry-run", false, "print the diff and the report, write nothing")
	fl.Usage = func() { fmt.Fprint(os.Stderr, migrateUsage) }
	if err := fl.Parse(args); err != nil {
		return 2
	}
	dir := "."
	if fl.NArg() > 0 {
		dir = fl.Arg(0)
	}
	fail := func(format string, a ...any) int {
		fmt.Fprintf(os.Stderr, "naut devices migrate: "+format+"\n", a...)
		return 1
	}
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil {
		return fail("%v", err)
	}
	set := m.DeviceSet()
	if set.Len() == 0 {
		fmt.Fprintf(w, "%s declares no devices: nothing to migrate\n", project.ManifestName)
		return 0
	}
	if set.Members() {
		fmt.Fprintf(w, "%s already has device-commands: members: nothing to migrate\n", project.ManifestName)
		return 0
	}
	if err := set.UseMembers(); err != nil { // refuses what members mode cannot carry yet
		return fail("%v", err)
	}
	renames := commandRenames(set)
	if !*dry {
		if err := gitClean(dir); err != nil {
			return fail("%v", err)
		}
	}
	// What the project's virtual devices compile is theirs, not the controller's.
	skip := map[string]bool{}
	if vs, err := loadVirtualDevices(dir, ""); err == nil && vs != nil {
		for _, f := range vs.SourceFiles() {
			if abs, err := filepath.Abs(f); err == nil {
				skip[abs] = true
			}
		}
	}
	files, err := migratable(dir, skip)
	if err != nil {
		return fail("%v", err)
	}
	ren := renameIndex(renames)
	var changes []fileChange
	var manual, notes []string
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return fail("%v", err)
		}
		src := string(raw)
		rel, _ := filepath.Rel(dir, f)
		var out string
		var n int
		switch strings.ToLower(filepath.Ext(f)) {
		case ".st", ".ld", ".fbd", ".sfc":
			var man []string
			out, n, man = rewriteSource(src, ren)
			for _, l := range man {
				manual = append(manual, rel+": "+l)
			}
		default:
			var ns []string
			var err error
			skipKeys := map[string]bool{}
			if filepath.Base(f) == project.ManifestName {
				skipKeys["devices"] = true
			}
			out, n, ns, err = rewriteData(src, ren, skipKeys)
			if err != nil {
				continue // not a file of ours
			}
			for _, l := range ns {
				notes = append(notes, rel+":"+strings.TrimPrefix(l, "line "))
			}
		}
		if n > 0 {
			changes = append(changes, fileChange{path: f, old: src, new: out, n: n})
		}
	}
	if len(manual) > 0 {
		sort.Strings(manual)
		fmt.Fprintln(os.Stderr, "naut devices migrate: nothing was changed: these need a hand edit first (a half-migrated project would not load):")
		for _, l := range manual {
			fmt.Fprintln(os.Stderr, "  "+l)
		}
		return 1
	}
	// The manifest key.
	manifest := filepath.Join(dir, project.ManifestName)
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return fail("%v", err)
	}
	var pending *fileChange
	for i := range changes {
		if changes[i].path == manifest {
			pending = &changes[i]
		}
	}
	base := string(raw)
	if pending != nil {
		base = pending.new
	}
	withKey, ok := insertDeviceCommands(base)
	if !ok {
		return fail("%s has no top-level devices: line to put device-commands: members before; add the line by hand and run migrate again", project.ManifestName)
	}
	if pending != nil {
		pending.new = withKey
	} else {
		changes = append(changes, fileChange{path: manifest, old: string(raw), new: withKey})
	}

	fmt.Fprintf(w, "naut devices migrate: %s\n\n", dir)
	sort.Slice(changes, func(i, j int) bool { return changes[i].path < changes[j].path })
	for _, c := range changes {
		rel, _ := filepath.Rel(dir, c.path)
		if *dry {
			fmt.Fprintf(w, "--- %s\n", rel)
			for _, l := range lineDiff(c.old, c.new) {
				fmt.Fprintln(w, l)
			}
			fmt.Fprintln(w)
			continue
		}
		if err := os.WriteFile(c.path, []byte(c.new), 0o644); err != nil {
			return fail("%v", err)
		}
		if c.n > 0 {
			fmt.Fprintf(w, "  %s: %d use(s) renamed\n", rel, c.n)
		} else {
			fmt.Fprintf(w, "  %s: device-commands: members\n", rel)
		}
	}
	if *dry {
		fmt.Fprintln(w, "(dry run: nothing was written)")
	}
	printMigrateReport(w, m, renames, notes)
	return 0
}

// insertDeviceCommands puts `device-commands: members` on the line before
// the manifest's top-level devices: key.
func insertDeviceCommands(src string) (string, bool) {
	lines := strings.SplitAfter(src, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "devices:") {
			lines[i] = "device-commands: members\n" + l
			return strings.Join(lines, ""), true
		}
	}
	return src, false
}

// printMigrateReport says what the migration renamed, what a person must
// look at, and what changes outside the project.
func printMigrateReport(w io.Writer, m *project.Manifest, renames []rename, notes []string) {
	fmt.Fprintf(w, "\nCommands renamed (%d):\n", len(renames))
	for _, r := range renames {
		fmt.Fprintf(w, "  %s -> %s\n", r.old, r.new)
	}
	if len(notes) > 0 {
		fmt.Fprint(w, "\nLook at these (not rewritten):\n")
		for _, l := range notes {
			fmt.Fprintln(w, "  "+l)
		}
	}
	var outside []string
	if m.Sparkplug != nil {
		outside = append(outside, "Sparkplug: the metrics named after the command tags (PUMP_ControlWord) disappear, and each device's definition gains a Cmd group; a host that mapped them must be updated.")
	}
	if m.OPCUA != nil {
		outside = append(outside, "OPC UA server: the nodes named after the command tags disappear and the Cmd members' nodes appear under each device's struct; clients that wrote or read the old nodes must be updated.")
	}
	if len(outside) > 0 {
		fmt.Fprint(w, "\nOutside this project (the hosts and clients to update):\n")
		for _, l := range outside {
			fmt.Fprintln(w, "  "+l)
		}
	}
	fmt.Fprint(w, `
What else moves, though the struct, the alarms, the writes and the connections do not:
  - a device's struct tag is a state tag (it holds its commands), not an input;
  - quality is reported per member as well as for the device;
  - the comms-loss alarm keeps its id, name and priority; its internal tag and notes are the wiring's wording.
Run naut check and naut test, then commit the migration as one change.
`)
}
