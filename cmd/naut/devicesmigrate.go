package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/joyautomation/nautilus/internal/walkroot"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/vcs"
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
sources and its YAML and JSON files (acceptance suites, HMI and mimic files,
alarm files, nautilus.yaml lists). Files in other languages and files git does
not track are only listed. It prints what it changed, and what lives outside
the project.

  -dry-run   print the changes as a diff and the report, and write nothing

It refuses to run unless the project is a git repository with no uncommitted
changes to tracked files, so the change is one commit you can review or revert.
`

// rename is one command tag becoming one Cmd member.
type rename struct {
	old, new string
	// event says the point is an event: command (a press, not a level).
	event bool
}

// commandRenames are the command tags the rows make, and the members they
// become, from the set (in tags mode).
func commandRenames(set *devbind.Set) []rename {
	var out []rename
	for _, d := range set.DevicePoints() {
		for _, pt := range d.Points {
			if pt.Writable {
				out = append(out, rename{old: devbind.CommandTag(d.Device, pt.Name), new: d.Device + "." + devbind.CmdGroup + "." + pt.Name, event: pt.Event})
			}
		}
	}
	return out
}

// portRenames are the names the set's IO-Link port devices make in tags mode
// and the members that replace them.
func portRenames(set *devbind.Set) []rename {
	var out []rename
	for _, r := range set.PortRenames() {
		out = append(out, rename{old: r.Old, new: r.New, event: r.Event})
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

// sfcQualifiers are the action qualifiers of an SFC association
// ("R VALVE_Relay2;"): their target is a name, never a member path.
var sfcQualifiers = map[string]bool{"N": true, "R": true, "S": true, "L": true, "D": true, "P": true, "P0": true, "P1": true, "SD": true, "DS": true, "SL": true}

// rewriteSource renames the uses of the commands in an ST, ladder, FBD or
// SFC source, token by token: an identifier that names a command and is not a
// member of something else (preceded by a dot). What cannot be rewritten is
// returned in manual, with its line, and never guessed at: a name inside a
// VAR..END_VAR or STRUCT..END_STRUCT (a declaration, however it is spaced or
// listed), a name followed by a colon (a declaration or a label), and an SFC
// association target.
func rewriteSource(src string, ren map[string]string, sfc bool) (out string, n int, manual []string) {
	toks, errs := st.LexErrors(src)
	if len(errs) > 0 {
		return src, 0, []string{fmt.Sprintf("line %d: %s (the file cannot be read as tokens)", errs[0].Pos.Line, errs[0].Msg)}
	}
	offs := lineOffsets(src)
	var edits []edit
	region := 0 // inside VAR..END_VAR / STRUCT..END_STRUCT
	for i, t := range toks {
		switch t.Type {
		case st.TokenVar, st.TokenVarInput, st.TokenVarOutput, st.TokenVarInOut, st.TokenVarTemp, st.TokenVarGlobal, st.TokenVarExternal, st.TokenStruct:
			region++
		case st.TokenEndVar, st.TokenEndStruct:
			if region > 0 {
				region--
			}
		}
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
		switch {
		case region > 0:
			manual = append(manual, fmt.Sprintf("line %d: %s is in a declaration (VAR or STRUCT), where a command's name cannot become a member path: remove it, and declare the device (VAR_EXTERNAL <device> : <its type>;) if this program lists its externals", t.Line, t.Literal))
			continue
		case i+1 < len(toks) && toks[i+1].Type == st.TokenColon:
			manual = append(manual, fmt.Sprintf("line %d: %s is followed by a colon (a declaration or a label): change it by hand", t.Line, t.Literal))
			continue
		case sfc && i+1 < len(toks) && toks[i+1].Type == st.TokenLParen && (i == 0 || toks[i-1].Type != st.TokenAssign):
			manual = append(manual, fmt.Sprintf("line %d: %s is the target of an SFC action association (%s(...)), which takes a name, not a member path: wrap the write in an action", t.Line, t.Literal, t.Literal))
			continue
		case i > 0 && i+1 < len(toks) && toks[i-1].Type == st.TokenIdent && sfcQualifiers[strings.ToUpper(toks[i-1].Literal)] && toks[i+1].Type == st.TokenSemicolon:
			manual = append(manual, fmt.Sprintf("line %d: %s is the target of an SFC action association (%s %s;), which takes a name, not a member path: wrap the write in an action", t.Line, t.Literal, toks[i-1].Literal, t.Literal))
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

// textKeys are the keys whose value is words or a name of something else (a
// label, a tag's own declaration), not a use of a tag: a scalar there that
// equals a command's name is listed, never rewritten.
var textKeys = map[string]bool{"name": true, "label": true, "title": true, "desc": true, "description": true, "id": true, "text": true, "caption": true, "unit": true, "note": true, "notes": true, "comment": true, "doc": true}

// rewriteData renames the exact uses of the commands in a YAML or JSON file
// (an acceptance suite, an HMI or mimic file, an alarm file, nautilus.yaml):
// a scalar that is the command's name, as a key or as a value of a key that
// is not words (textKeys), wherever it is, in every document of the file. A
// scalar that only mentions one (inside a longer expression or text), a name
// under a words key and a glob that would have matched one are not rewritten:
// they are returned in notes for a person to look at. A use that cannot be
// placed in the file is returned in unplaced: the migration must refuse it.
// skip names top-level keys not to enter.
func rewriteData(src string, ren map[string]string, skip map[string]bool) (out string, n int, notes, unplaced []string, err error) {
	dec := yaml.NewDecoder(strings.NewReader(src))
	var docs []*yaml.Node
	for {
		var doc yaml.Node
		if err := dec.Decode(&doc); err != nil {
			if err == io.EOF {
				break
			}
			return src, 0, nil, nil, err
		}
		docs = append(docs, &doc)
	}
	offs := lineOffsets(src)
	var edits []edit
	var walk func(nd *yaml.Node, top bool, key string)
	var ancestors []string // the mapping keys above the node
	walk = func(nd *yaml.Node, top bool, key string) {
		switch nd.Kind {
		case yaml.DocumentNode:
			for _, c := range nd.Content {
				walk(c, true, "")
			}
		case yaml.SequenceNode:
			for _, c := range nd.Content {
				walk(c, false, key)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(nd.Content); i += 2 {
				k, v := nd.Content[i], nd.Content[i+1]
				if skipSubtrees[k.Value] || (top && skip[k.Value]) {
					continue
				}
				walk(k, false, "")
				ancestors = append(ancestors, k.Value)
				walk(v, false, k.Value)
				ancestors = ancestors[:len(ancestors)-1]
			}
		case yaml.ScalarNode:
			val := strings.TrimSpace(nd.Value)
			if to, ok := ren[strings.ToLower(val)]; ok {
				if textKeys[strings.ToLower(key)] {
					notes = append(notes, fmt.Sprintf("line %d: %s under %s: is words or a declaration, not a use: change it by hand if it means the command", nd.Line, val, key))
					return
				}
				if strings.EqualFold(key, "tag") && contains(ancestors, "defs") {
					unplaced = append(unplaced, fmt.Sprintf("line %d: an alarm on the command %s: the alarm loader takes a tag or one member of it, not Cmd.<point>; alarm what the device holds (the read-back, %s) and remove this one", nd.Line, val, strings.Replace(to, ".Cmd.", ".", 1)))
					return
				}
				at, ok := migrateScalarOffset(src, offs, nd)
				if !ok || at+len(val) > len(src) || !strings.EqualFold(src[at:at+len(val)], val) {
					unplaced = append(unplaced, fmt.Sprintf("line %d: %s: its place in the file could not be pinned down", nd.Line, val))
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
	for _, d := range docs {
		walk(d, true, "")
	}
	sort.Strings(notes)
	sort.Strings(unplaced)
	return applyEdits(src, edits), len(edits), notes, unplaced, nil
}

// mentionNotes lists the lines of a text file (a program or a page in
// another language, a README) that use a command's name as a word: migrate
// rewrites only the formats it can read as tokens or data, and says where the
// rest names a command.
func mentionNotes(src string, ren map[string]string) []string {
	var out []string
	for i, line := range strings.Split(src, "\n") {
		low := strings.ToLower(line)
		for old := range ren {
			for from := 0; ; {
				at := strings.Index(low[from:], old)
				if at < 0 {
					break
				}
				at += from
				if wordAt(low, at, len(old)) {
					out = append(out, fmt.Sprintf("%d: mentions %s (not a format migrate rewrites): change it by hand if it means the command", i+1, old))
					break
				}
				from = at + len(old)
			}
		}
	}
	return out
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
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

// migrateScalarOffset is the byte offset of a scalar's text in src (past an
// opening quote), from the line and the rune column the YAML parser reports.
func migrateScalarOffset(src string, offs []int, nd *yaml.Node) (int, bool) {
	if nd.Line < 1 || nd.Line >= len(offs) || nd.Column < 1 {
		return 0, false
	}
	at := offs[nd.Line]
	for c := 1; c < nd.Column; c++ {
		if at >= len(src) || src[at] == '\n' {
			return 0, false
		}
		_, w := utf8.DecodeRuneInString(src[at:])
		at += w
	}
	if at >= len(src) {
		return 0, false
	}
	if src[at] == '"' || src[at] == '\'' {
		at++
	}
	return at, true
}

// otherText are the file types migrate does not rewrite but looks in: a
// page, a script or a program in another language that may name a command.
var otherText = map[string]bool{".svelte": true, ".ts": true, ".tsx": true, ".js": true, ".jsx": true, ".mjs": true, ".html": true, ".go": true, ".py": true, ".md": true, ".txt": true, ".sql": true, ".toml": true, ".csv": true, ".sh": true}

// projectFile is one file the migration looks at.
type projectFile struct {
	path    string
	rewrite bool // a format migrate rewrites (else only looked in)
}

// migratable lists the files of the project the migration reads: sources and
// data files under dir, leaving out what is not the controller's: the
// vendored profiles (their simulators run in the virtual device), the
// virtual devices' own file and the sources it compiles, other projects
// nested below (a folder with its own nautilus.yaml), and hidden and
// dependency folders. tracked, when not nil, is the set of git-tracked files:
// an untracked or ignored file is never changed (it would not be in the
// commit, and could not be reverted), and is looked in only.
func migratable(dir string, skipAbs map[string]bool, tracked map[string]bool) ([]projectFile, []string, error) {
	var out []projectFile
	var untracked []string
	err := walkroot.Dir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if p == dir {
				return nil
			}
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "profiles" || name == "iodd" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(p, project.ManifestName)); err == nil {
				return filepath.SkipDir // another project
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
		ext := strings.ToLower(filepath.Ext(name))
		rewrite := false
		switch ext {
		case ".st", ".ld", ".fbd", ".sfc", ".yaml", ".yml", ".json":
			rewrite = true
		default:
			if !otherText[ext] {
				return nil
			}
		}
		if rewrite && tracked != nil {
			rel, _ := filepath.Rel(dir, p)
			if !tracked[filepath.ToSlash(rel)] {
				untracked = append(untracked, rel)
				rewrite = false
			}
		}
		out = append(out, projectFile{path: p, rewrite: rewrite})
		return nil
	})
	return out, untracked, err
}

// gitClean says the project is in a git work tree with no uncommitted change
// to a tracked file.
func gitClean(dir string) error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("git is not installed: migrate needs it, so the change is one commit you can review or revert (-dry-run needs no git)")
	}
	var out string
	g, err := vcs.Open(dir, nil)
	if err == nil {
		out, err = g.Status(false, "")
	}
	if err != nil {
		if strings.Contains(err.Error(), "not a git repository") {
			return fmt.Errorf("%s is not in a git repository: migrate needs one, so the change is one commit you can review or revert; run git init and commit first (-dry-run needs no git)", dir)
		}
		return fmt.Errorf("git status failed in %s: %w", dir, err)
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Errorf("the git work tree has uncommitted changes to tracked files; commit or stash them first, so the migration is one commit you can review or revert:\n%s", strings.TrimRight(out, "\n"))
	}
	return nil
}

// gitTracked is the set of files git tracks under dir (slash paths relative
// to dir), or nil when dir is not in a git work tree.
func gitTracked(dir string) map[string]bool {
	g, err := vcs.Open(dir, nil)
	if err != nil {
		return nil
	}
	out, err := g.Output("ls-files", "-z")
	if err != nil {
		return nil
	}
	set := map[string]bool{}
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			set[f] = true
		}
	}
	return set
}

// fileChange is one file's new text.
type fileChange struct {
	path     string
	old, new string
	n        int
}

// manifestLike says a YAML file is a manifest of this project: a top-level
// devices: whose rows name a profile.
func manifestLike(raw []byte) bool {
	var m struct {
		Devices []struct {
			Profile string `yaml:"profile"`
		} `yaml:"devices"`
	}
	if yaml.Unmarshal(raw, &m) != nil {
		return false
	}
	for _, d := range m.Devices {
		if d.Profile != "" {
			return true
		}
	}
	return false
}

// otherManifests are the YAML files at the project's top level, other than
// nautilus.yaml, that are manifests with devices: rows (a -m field.yaml): they
// share the sources, so they move together.
func otherManifests(dir string) []string {
	var out []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		n := e.Name()
		ext := strings.ToLower(filepath.Ext(n))
		if e.IsDir() || n == project.ManifestName || n == virtdev.FileName || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		if raw, err := os.ReadFile(filepath.Join(dir, n)); err == nil && manifestLike(raw) {
			out = append(out, n)
		}
	}
	sort.Strings(out)
	return out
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
	// The manifests that share the sources: nautilus.yaml and any other with
	// devices: rows at the top level (a -m manifest).
	type manifest struct {
		name string
		set  *devbind.Set
	}
	manifests := []manifest{{project.ManifestName, set}}
	for _, n := range otherManifests(dir) {
		om, err := project.ReadManifest(os.DirFS(dir), n)
		if err != nil {
			return fail("%s: %v", n, err)
		}
		manifests = append(manifests, manifest{n, om.DeviceSet()})
	}
	var renames []rename
	var portOut []devbind.PortOutPath
	var ports []string // the IO-Link port devices
	seen := map[string]bool{}
	todo := 0
	for _, mf := range manifests {
		if mf.set.Len() == 0 || mf.set.Members() {
			continue
		}
		if err := mf.set.MembersRefusal(); err != nil { // what members mode cannot carry yet
			return fail("%s: %v", mf.name, err)
		}
		todo++
		portOut = append(portOut, mf.set.PortOutPaths()...)
		noMember := map[string]bool{}
		for _, p := range mf.set.PortOutPaths() {
			noMember[strings.ToLower(p.Path)] = true
		}
		for _, r := range portRenames(mf.set) {
			if !seen[strings.ToLower(r.old)] {
				seen[strings.ToLower(r.old)] = true
				renames = append(renames, r)
			}
		}
		for _, p := range mf.set.Ports() {
			ports = append(ports, p.Name)
		}
		for _, r := range commandRenames(mf.set) {
			if noMember[strings.ToLower(r.new)] {
				continue // no member in members mode (rulings A and B of #1549): told below if used
			}
			if !seen[strings.ToLower(r.old)] {
				seen[strings.ToLower(r.old)] = true
				renames = append(renames, r)
			}
		}
	}
	if set.Len() == 0 && todo == 0 {
		fmt.Fprintf(w, "%s declares no devices: nothing to migrate\n", project.ManifestName)
		return 0
	}
	if todo == 0 {
		fmt.Fprintf(w, "%s already has device-commands: members: nothing to migrate\n", project.ManifestName)
		return 0
	}
	if !*dry {
		if err := gitClean(dir); err != nil {
			return fail("%v", err)
		}
	}
	// What the project's virtual devices compile is theirs, not the controller's.
	skip := map[string]bool{}
	vs, err := loadVirtualDevices(dir, "")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail("the virtual devices do not load, so what they compile cannot be told from the controller's: %v", err)
	}
	if vs != nil {
		for _, f := range vs.SourceFiles() {
			if abs, err := filepath.Abs(f); err == nil {
				skip[abs] = true
			}
		}
	}
	tracked := gitTracked(dir)
	files, untracked, err := migratable(dir, skip, tracked)
	if err != nil {
		return fail("%v", err)
	}
	// A port's process data out written under its command tag has no member
	// in members mode: said with naut check's words, before anything is
	// written, so nobody loses it silently.
	if found := portOutUses(files, portOut); len(found) > 0 {
		for _, f := range found {
			fmt.Fprintf(os.Stderr, "%s: %s\n", f.at, f.text)
		}
		return fail("%d use(s) of a port's process data out as a master command; nothing was changed", len(found))
	}
	ren := renameIndex(renames)
	isManifest := map[string]bool{}
	for _, mf := range manifests {
		isManifest[mf.name] = true
	}
	var changes []fileChange
	var manual, notes []string
	for _, mf := range manifests {
		if tracked != nil && mf.name != project.ManifestName && !tracked[mf.name] {
			manual = append(manual, mf.name+": a manifest with devices: rows that git does not track: track it (git add) and run migrate again, so it moves with the rest")
		}
	}
	for _, pf := range files {
		raw, err := os.ReadFile(pf.path)
		if err != nil {
			return fail("%v", err)
		}
		src := string(raw)
		rel, _ := filepath.Rel(dir, pf.path)
		if !pf.rewrite {
			for _, l := range mentionNotes(src, ren) {
				notes = append(notes, rel+":"+l)
			}
			continue
		}
		var out string
		var n int
		switch strings.ToLower(filepath.Ext(pf.path)) {
		case ".st", ".ld", ".fbd", ".sfc":
			var man []string
			out, n, man = rewriteSource(src, ren, strings.EqualFold(filepath.Ext(pf.path), ".sfc"))
			for _, l := range man {
				manual = append(manual, rel+": "+l)
			}
		default:
			skipKeys := map[string]bool{}
			if isManifest[filepath.ToSlash(rel)] {
				skipKeys["devices"] = true
			}
			var ns, unplaced []string
			var err error
			out, n, ns, unplaced, err = rewriteData(src, ren, skipKeys)
			if err != nil {
				for _, l := range mentionNotes(src, ren) {
					manual = append(manual, rel+":"+l+" (and the file cannot be read as YAML or JSON)")
				}
				continue
			}
			for _, l := range ns {
				notes = append(notes, rel+":"+strings.TrimPrefix(l, "line "))
			}
			for _, l := range unplaced {
				manual = append(manual, rel+": "+l)
			}
		}
		if n > 0 {
			changes = append(changes, fileChange{path: pf.path, old: src, new: out, n: n})
		}
	}
	for _, rel := range untracked {
		raw, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			continue
		}
		var uses int
		switch strings.ToLower(filepath.Ext(rel)) {
		case ".st", ".ld", ".fbd", ".sfc":
			var man []string
			_, uses, man = rewriteSource(string(raw), ren, strings.EqualFold(filepath.Ext(rel), ".sfc"))
			uses += len(man)
		default:
			_, uses, _, _, _ = rewriteData(string(raw), ren, nil)
		}
		if uses > 0 {
			manual = append(manual, rel+": uses a command tag, and git does not track it (untracked or ignored): track it (git add) and run migrate again, so the change is in the commit")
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
	// The manifest key, in every manifest still on command tags.
	for _, mf := range manifests {
		if mf.set.Len() == 0 || mf.set.Members() {
			continue
		}
		path := filepath.Join(dir, mf.name)
		raw, err := os.ReadFile(path)
		if err != nil {
			return fail("%v", err)
		}
		var pending *fileChange
		for i := range changes {
			if changes[i].path == path {
				pending = &changes[i]
			}
		}
		base := string(raw)
		if pending != nil {
			base = pending.new
		}
		withKey, ok := setDeviceCommands(base)
		if !ok {
			return fail("%s has no top-level devices: line to put device-commands: members before; add the line by hand and run migrate again", mf.name)
		}
		if pending != nil {
			pending.new = withKey
		} else {
			changes = append(changes, fileChange{path: path, old: string(raw), new: withKey})
		}
	}

	sort.Strings(notes)
	fmt.Fprintf(w, "naut devices migrate: %s\n\n", dir)
	sort.Slice(changes, func(i, j int) bool { return changes[i].path < changes[j].path })
	if *dry {
		for _, c := range changes {
			rel, _ := filepath.Rel(dir, c.path)
			fmt.Fprintf(w, "--- %s\n", rel)
			for _, l := range changeLines(c.old, c.new) {
				fmt.Fprintln(w, l)
			}
			fmt.Fprintln(w)
		}
		fmt.Fprintln(w, "(dry run: nothing was written)")
	} else if err := writeChanges(dir, changes, w); err != nil {
		return fail("%v", err)
	}
	printMigrateReport(w, m, renames, ports, notes)
	return 0
}

// changeLines is a file's change as "- old" and "+ new" pairs, line by line
// when the file keeps its line count (a rename), else as a line diff.
func changeLines(old, new string) []string {
	a, b := strings.Split(old, "\n"), strings.Split(new, "\n")
	if len(a) != len(b) {
		return lineDiff(old, new)
	}
	var out []string
	for i := range a {
		if a[i] != b[i] {
			out = append(out, fmt.Sprintf("%d: - %s", i+1, a[i]), fmt.Sprintf("%d: + %s", i+1, b[i]))
		}
	}
	return out
}

// writeChanges writes every new file beside its place first and renames them
// all in at the end, so a failure while writing leaves the project as it was.
func writeChanges(dir string, changes []fileChange, w io.Writer) error {
	var temps []string
	cleanup := func() {
		for _, t := range temps {
			os.Remove(t)
		}
	}
	for _, c := range changes {
		info, err := os.Stat(c.path)
		if err != nil {
			cleanup()
			return err
		}
		tmp := c.path + ".migrate-tmp"
		if err := os.WriteFile(tmp, []byte(c.new), info.Mode().Perm()); err != nil {
			cleanup()
			return err
		}
		temps = append(temps, tmp)
	}
	for i, c := range changes {
		if err := os.Rename(temps[i], c.path); err != nil {
			cleanup()
			return fmt.Errorf("%v (files renamed so far stay migrated: git checkout restores them)", err)
		}
		rel, _ := filepath.Rel(dir, c.path)
		if c.n > 0 {
			fmt.Fprintf(w, "  %s: %d use(s) renamed\n", rel, c.n)
		} else {
			fmt.Fprintf(w, "  %s: device-commands: members\n", rel)
		}
	}
	return nil
}

var deviceCommandsKey = regexp.MustCompile(`^"?device-commands"?\s*:`)

// setDeviceCommands makes the manifest say device-commands: members: it
// replaces an existing top-level device-commands: line, else puts the line
// before the top-level devices: key.
func setDeviceCommands(src string) (string, bool) {
	lines := strings.SplitAfter(src, "\n")
	for i, l := range lines {
		if deviceCommandsKey.MatchString(l) {
			end := "\n"
			if !strings.HasSuffix(l, "\n") {
				end = ""
			} else if strings.HasSuffix(l, "\r\n") {
				end = "\r\n"
			}
			lines[i] = "device-commands: members" + end
			return strings.Join(lines, ""), true
		}
	}
	for i, l := range lines {
		if strings.HasPrefix(l, "devices:") {
			nl := "\n"
			if strings.HasSuffix(l, "\r\n") {
				nl = "\r\n"
			}
			lines[i] = "device-commands: members" + nl + l
			return strings.Join(lines, ""), true
		}
	}
	return src, false
}

// printMigrateReport says what the migration renamed, what a person must
// look at, and what changes outside the project.
func printMigrateReport(w io.Writer, m *project.Manifest, renames []rename, ports []string, notes []string) {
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
	outside := []string{"Anything else that named a command tag from outside the project (a historian series, a client of the HTTP tag API, another controller's logic) now finds nothing under that name; the command is the Cmd member."}
	if m.Sparkplug != nil {
		outside = append(outside,
			"Sparkplug: the metrics named after the command tags (PUMP_ControlWord) disappear, and each device gains a Cmd group; a host that mapped them must be updated.",
			"Sparkplug: a device is published at the edge node's level now, not under its connection's Sparkplug device, so its metrics move; a host that bound them by their old place must be updated.",
			"Sparkplug: each member carries a Quality property, so a host that reads it shows members stale or not connected when the device stops answering. A host that ignores metric properties no longer sees them go stale, only the device's __Online companion.")
	}
	if m.OPCUA != nil {
		outside = append(outside, "OPC UA server: the nodes named after the command tags disappear and the Cmd members' nodes appear under each device's struct; clients that wrote or read the old nodes must be updated.")
	}
	fmt.Fprint(w, "\nOutside this project (the hosts and clients to update):\n")
	for _, l := range outside {
		fmt.Fprintln(w, "  "+l)
	}
	fmt.Fprint(w, `
What else moves, though the struct, the alarms and the connections do not:
  - a device's struct tag is a state tag (it holds its commands), not an input;
  - quality is reported per member as well as for the device;
  - the comms-loss alarm keeps its id, name and priority; its internal tag and notes are the wiring's wording.
`)
	for _, r := range renames {
		if r.event {
			fmt.Fprint(w, "  - Releasing a force on an event command: tags mode sends event commands as levels, so a release restores a held press; members mode applies the event rules.\n")
			break
		}
	}
	if len(ports) > 0 {
		fmt.Fprintf(w, "  - IO-Link ports (%s): the port's struct and its fields keep their names; <Port>_<item> is <Port>.Cmd.<item>, <Port>__Rearm is <Port>.Cmd.Rearm, <Port>__Identity and __IdentityFault are <Port>.Identity and <Port>.IdentityFault;\n", strings.Join(ports, ", "))
		fmt.Fprint(w, "    the identity-fault alarm's id changes (it was the <Port>__IdentityFault tag; it is now the wiring rule on <Port>.IdentityFault), so a history series, an acknowledgement or a page that named the old id must be updated;\n")
		fmt.Fprint(w, "    Rearm is an event now: a program that holds it TRUE presses once, and its release sends FALSE;\n")
		fmt.Fprint(w, "    the port's quality moves to per-member keys;\n")
		if m.Sparkplug != nil {
			fmt.Fprint(w, "    Sparkplug: a port's instance is published at the node level, like any device.\n")
		}
	}
	fmt.Fprint(w, "Run naut check and naut test, then commit the migration as one change.\n")
}
