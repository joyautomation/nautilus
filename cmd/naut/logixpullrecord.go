package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/importer"
)

// pullRecordName is the file beside nautilus.yaml that says what the
// controller held, and what the project held, when the two last agreed: at
// an import, a pull or a deploy. With it a file that differs from the
// controller's now can be told apart: the controller changed it, the project
// did, or both. It is committed with the project, like logix-base.json.
const pullRecordName = "logix-pulled.json"

// pullRecord is by project file name. Files is the SHA-256 of the file an
// import makes of the controller. An import and a pull leave the project
// that very file, and need no more. After a deploy the project's file is its
// own (written by hand, or edited), so for each file a deploy recorded,
// Project has the SHA-256 of the project's, noProjectFile when it has none
// (its tags are in nautilus.yaml, say), and Shapes that of the import's
// without its values (pullShape): a running controller's have moved by the
// next upload, which is nobody's change.
type pullRecord struct {
	About      string            `json:"about"`
	Controller string            `json:"controller"`
	Files      map[string]string `json:"files"`
	Project    map[string]string `json:"project,omitempty"`
	Shapes     map[string]string `json:"shapes,omitempty"`
	// Presets are the controller's timer and counter presets at the last
	// deploy of the whole project, by "Program.Tag.PRE": the only record of
	// one no project file states.
	Presets map[string]string `json:"presets,omitempty"`
}

// noProjectFile is pullRecord.Project's value for a file the project does
// not have.
const noProjectFile = "none"

const pullRecordAbout = "naut logix import, pull and deploy note here what the controller held of each project file, so a later pull can tell who changed a file. Commit it."

func readPullRecord(dir string) (*pullRecord, error) {
	raw, err := os.ReadFile(filepath.Join(dir, pullRecordName))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var r pullRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", pullRecordName, err)
	}
	return &r, nil
}

func newPullRecord(controller string) *pullRecord {
	return &pullRecord{About: pullRecordAbout, Controller: controller, Files: map[string]string{}, Project: map[string]string{}, Shapes: map[string]string{}}
}

func (r *pullRecord) write(dir string) error {
	raw, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	return writeUnder(filepath.Join(dir, pullRecordName), append(raw, '\n'))
}

// deployed says a deploy recorded the file, so Project and Shapes have it.
func (r *pullRecord) deployed(name string) bool {
	return r != nil && r.Project[name] != ""
}

// settle records a file the two sides agree on: the import's text of it and
// the project's own, "" for none.
func (r *pullRecord) settle(name string, controller []byte, projectSum string) {
	if projectSum == "" {
		projectSum = noProjectFile
	}
	if r.Files == nil {
		r.Files = map[string]string{}
	}
	if r.Project == nil {
		r.Project = map[string]string{}
	}
	if r.Shapes == nil {
		r.Shapes = map[string]string{}
	}
	r.Files[name], r.Project[name], r.Shapes[name] = sumOf(controller), projectSum, pullShape(name, controller)
}

// carry copies what old says of a file.
func (r *pullRecord) carry(old *pullRecord, name string) {
	r.Files[name] = old.Files[name]
	if old.deployed(name) {
		r.Project[name], r.Shapes[name] = old.Project[name], old.Shapes[name]
	}
}

// writePullRecord notes the controller's side of the project's files, those
// an import just made (manifest excluded: it is the user's).
func writePullRecord(dir, controller string, files map[string][]byte) error {
	r := newPullRecord(controller)
	for name, b := range files {
		if name != project.ManifestName {
			r.Files[name] = sumOf(b)
		}
	}
	return r.write(dir)
}

var (
	varBlockRe = regexp.MustCompile(`(?s)\bVAR(_[A-Z_]+)?\b.*?\bEND_VAR\b`)
	// scalarInitRe is a declaration's plain start value. A block's settings
	// (T1 : TONR := (PT := T#2S)) are the program's, and stay.
	scalarInitRe = regexp.MustCompile(`\s*:=\s*(?:-?[0-9][0-9A-Fa-f_#.]*(?:[eE][-+]?[0-9]+)?|TRUE|FALSE|'(?:[^'$\n]|\$.)*')\s*;`)
	l5xDataRe    = regexp.MustCompile(`(?s)<Data\b.*?</Data>`)
)

// pullShape is the SHA-256 of an imported file without the values a running
// controller moves: a tag's init:, a program variable's plain start value, a
// kept tag's data. What is configuration in it stays: a block's settings, an
// Add-On Instruction's defaults, a tag's type, alias and attributes.
func pullShape(name string, b []byte) string {
	switch ext := strings.ToLower(filepath.Ext(name)); {
	case ext == ".yaml":
		var tags []map[string]any
		if yaml.Unmarshal(b, &tags) != nil {
			return sumOf(b)
		}
		for _, t := range tags {
			if t["type"] == nil {
				t["type"] = fmt.Sprintf("as %T", t["init"])
			}
			delete(t, "init")
		}
		out, err := json.Marshal(tags)
		if err != nil {
			return sumOf(b)
		}
		return sumOf(out)
	case ext == ".l5x":
		return sumOf(l5xDataRe.ReplaceAll(b, nil))
	case strings.HasPrefix(name, "lib/"):
		return sumOf(b) // a block's defaults are its definition
	}
	return sumOf(varBlockRe.ReplaceAllFunc(b, func(v []byte) []byte {
		if head, _, _ := bytes.Cut(v, []byte("\n")); bytes.Contains(head, []byte("CONSTANT")) {
			return v
		}
		return scalarInitRe.ReplaceAll(v, []byte(";"))
	}))
}

// pullImport is the project an import makes of the controller, its routine
// files under the names the project in dir has for them. A pull and the
// record of a deploy both come from here, so the two compare alike. raw is
// the export f was read from; nil (a warm session's) keeps no tag data in
// definitions.L5X, which no routine's file shows.
func pullImport(f *l5x.File, raw []byte, local *project.Manifest, opts importer.Options) (*importer.Project, *project.Manifest, error) {
	opts.Source = "pull from " + f.Controller.Name
	opts.Written = writtenByImport
	if raw != nil {
		opts.KeptTags = keptTagsByImport(raw)
	}
	p, err := importer.Import(f, opts)
	if err != nil {
		return nil, nil, err
	}
	m, err := project.ReadManifest(fsOf(p.Files), "")
	if err != nil {
		m = nil
	}
	if local == nil {
		return p, m, nil
	}
	names := map[string]string{}
	for _, rr := range p.RoutineResults {
		if own := localRoutineFile(local, f, rr.Program, rr.Routine); rr.File != "" && own != "" && own != rr.File {
			names[rr.File] = own
		}
	}
	if len(names) == 0 {
		return p, m, nil
	}
	files := map[string][]byte{}
	for name, b := range p.Files {
		if names[name] == "" {
			files[name] = b
		}
	}
	for from, to := range names {
		if files[to] != nil {
			return nil, nil, fmt.Errorf("the project's %s would hold both a routine and what an import calls %s", to, to)
		}
		files[to] = p.Files[from]
	}
	p.Files = files
	for i, rr := range p.RoutineResults {
		if to := names[rr.File]; to != "" {
			p.RoutineResults[i].File = to
		}
	}
	if m != nil {
		for i, t := range m.Tasks {
			if to := names[t.Program]; to != "" {
				m.Tasks[i].Program = to
			}
		}
	}
	return p, m, nil
}

// localRoutineFile is the project's file for a routine of the controller, ""
// when it has none.
func localRoutineFile(m *project.Manifest, f *l5x.File, program, routine string) string {
	if m == nil || m.Target == nil || m.Target.Logix == nil {
		return ""
	}
	tgt := m.Target.Logix
	for _, rp := range tgt.Programs {
		for _, rr := range rp.Routines {
			if strings.EqualFold(rp.Name, program) && strings.EqualFold(rr.Name, routine) {
				return filepath.ToSlash(filepath.Clean(rr.File))
			}
		}
	}
	// A one-routine project is the whole controller's logic.
	n := 0
	for _, p := range f.Controller.Programs {
		n += len(p.Routines)
	}
	if len(tgt.Programs) > 0 || len(m.Tasks) != 1 || n != 1 {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(m.Tasks[0].Program))
}

// agreement is where the project and an upload hold the same, by a
// comparison without the tags' values.
type agreement struct {
	routines map[string]bool     // "program/routine", folded: same logic, same block settings
	differs  map[string][]string // by class (agreeTags, ...): what differs, one line each
	unsure   map[string][]string // by class: what is not compared
	// aside are, by routine as routines has them, the tags of its program
	// that one side alone has: nothing the other side holds uses them, or
	// the routine would differ. Said, never in the way.
	aside map[string][]string
}

const (
	agreeTags    = "tags"
	agreeTypes   = "types"
	agreeModules = "modules"
)

// pullClass is the class of items an imported file that is no routine holds.
func pullClass(name string) string {
	switch {
	case name == importer.HardwareFile:
		return agreeModules
	case strings.HasSuffix(name, ".yaml"):
		return agreeTags
	}
	return agreeTypes
}

// agreementOf compares the project in dir with an upload. textToo says a
// difference in text alone (a comment, a spelling) is one: right after a
// deploy it is how Logix keeps what was sent, later somebody changed it.
func agreementOf(dir string, raw []byte, textToo bool) (*agreement, error) {
	rep, _, err := logixDiffReport(dir, raw, true)
	if err != nil {
		return nil, err
	}
	uf, err := l5x.Parse(raw)
	if err != nil {
		return nil, err
	}
	// A program's routines. The tags of a program of one are its file's own;
	// those of any other may be in the project's tag file.
	programs := map[string][]string{}
	onController := map[string]string{}
	if uf.Controller != nil {
		for _, p := range uf.Controller.Programs {
			for _, r := range p.Routines {
				programs[strings.ToLower(p.Name)] = append(programs[strings.ToLower(p.Name)], strings.ToLower(p.Name+"/"+r.Name))
			}
		}
		for _, t := range uf.Controller.Tags {
			onController[t.Name] = t.DataType
		}
	}
	// A render leaves out a tag no program uses, which the project has all
	// the same.
	declared := map[string]string{}
	if m, err := project.ReadManifest(os.DirFS(dir), ""); err == nil {
		if types, err := logixTagTypes(m); err == nil {
			declared = types
		}
	}
	a := &agreement{routines: map[string]bool{}, differs: map[string][]string{}, unsure: map[string][]string{}, aside: map[string][]string{}}
	var changed []string // routines whose program's tags are not the same
	for _, it := range rep.Items {
		// Logix Designer writes attributes that are off without them too
		// (OpcUaAccess="None") into every export: nobody's change.
		same := it.Verdict == diff.Same || it.Verdict == diff.EquivalentText && (!textToo || it.OnlyOff)
		class := ""
		switch it.Kind {
		case "routine":
			if !strings.HasPrefix(it.Name, "AOI:") {
				a.routines[strings.ToLower(it.Name)] = same && it.InUpload && it.InProject
				continue
			}
			class = agreeTypes
		case "udt", "udt-member", "aoi", "aoi-param":
			class = agreeTypes
		case "tag":
			class = agreeTags
		case "module":
			class = agreeModules
		default:
			continue
		}
		if same {
			continue
		}
		line := it.Kind + " " + it.Name
		if len(it.Details) > 0 {
			line += ": " + it.Details[0]
		}
		if it.Kind == "tag" && it.InUpload && !it.InProject {
			if ty := declared[it.Name]; ty != "" && strings.EqualFold(ty, onController[it.Name]) {
				continue
			}
		}
		if prog, tag, scoped := strings.Cut(strings.ToLower(it.Name), "."); it.Kind == "tag" && scoped && it.Verdict != diff.Refused && it.Verdict != diff.NotCarried {
			rs := programs[prog]
			if it.InUpload && it.InProject {
				changed = append(changed, rs...)
			} else if len(rs) == 1 {
				name := it.Name[len(it.Name)-len(tag):]
				say := "the controller's program has a tag " + name + " that this file does not declare; none of its rungs uses it"
				if it.InProject {
					say = "this file declares " + name + ", which the controller's program no longer has; none of its rungs uses it"
				}
				a.aside[rs[0]] = append(a.aside[rs[0]], say)
			}
			if len(rs) == 1 {
				continue
			}
		}
		if it.Verdict == diff.Refused || it.Verdict == diff.NotCarried {
			a.unsure[class] = append(a.unsure[class], line)
		} else {
			a.differs[class] = append(a.differs[class], line)
		}
	}
	for _, r := range changed {
		a.routines[r] = false
	}
	settings, unread := logixSettingDiffs(dir, raw)
	for _, s := range settings {
		a.routines[strings.ToLower(s.Routine)] = false
	}
	for _, u := range unread {
		name, _, _ := strings.Cut(u, ": ")
		a.routines[strings.ToLower(name)] = false
	}
	return a, nil
}

// file says whether the two sides agree on an imported file.
func (a *agreement) file(name string, results []importer.RoutineResult) bool {
	for _, rr := range results {
		if rr.File == name {
			return a.routines[strings.ToLower(rr.Program+"/"+rr.Routine)]
		}
	}
	c := pullClass(name)
	return len(a.differs[c]) == 0 && len(a.unsure[c]) == 0
}

// asides are what to say of a routine's file that agrees.
func (a *agreement) asides(name string, results []importer.RoutineResult) []string {
	for _, rr := range results {
		if rr.File == name {
			return a.aside[strings.ToLower(rr.Program+"/"+rr.Routine)]
		}
	}
	return nil
}

// lines are the first few differences in an imported file that is no
// routine, for a person who puts them in by hand.
func (a *agreement) lines(name string) []string {
	c := pullClass(name)
	all := append(append([]string{}, a.differs[c]...), a.unsure[c]...)
	if len(all) > 5 {
		all = append(all[:5:5], fmt.Sprintf("and %d more (naut logix diff lists them)", len(all)-5))
	}
	return all
}

// projectSums is the SHA-256 of each source file of the project in dir, by
// slash path: what a deploy was made from, so that a file saved while it ran
// is not recorded as deployed.
func projectSums(dir string) map[string]string {
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		switch strings.ToLower(filepath.Ext(p)) {
		case ".yaml", ".yml", ".ld", ".st", ".fbd", ".l5x":
		default:
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = sumOf(b)
		return nil
	})
	if err != nil {
		return nil
	}
	return out
}

// deployRecord writes the pull record at the end of a deploy, from what the
// deploy itself read of the controller.
type deployRecord struct {
	dir  string
	sums map[string]string // projectSums before the deploy
}

func newDeployRecord(dir string) *deployRecord {
	return &deployRecord{dir: dir, sums: projectSums(dir)}
}

// source says the program the deploy sends is src, which a file of the
// project may not hold (an editor's unsaved text).
func (d *deployRecord) source(file, src string) *deployRecord {
	if rel, err := filepath.Rel(d.dir, file); err == nil && d.sums != nil {
		d.sums[filepath.ToSlash(rel)] = sumOf([]byte(src))
	}
	return d
}

// settle updates logix-pulled.json for a deploy that ended well: verified,
// or with nothing to send against an upload of its own. An online edit
// records its own routine alone; a download, and nothing to send, every file
// the two sides agree on. A file they do not agree on (a change made in
// Studio that the deploy left, a preset tuned on the controller) keeps what
// the record had, so the next pull still shows it. It returns the line to
// print and a warning, "" for none: a record not written does not undo the
// deploy.
func (d *deployRecord) settle(rep *deploy.Report, err error) (line, warning string) {
	if err != nil || rep == nil || !rep.Verified && !rep.Same || rep.Held == nil && rep.HeldFile == nil {
		return "", ""
	}
	n, kept, rerr := d.record(rep)
	if rerr != nil {
		return "", fmt.Sprintf("%s is not updated, so the next naut logix pull may not tell who changed a file: %v", pullRecordName, rerr)
	}
	if len(kept) > 0 {
		warning = fmt.Sprintf("the project and the controller differ in %s, so %s does not take it: naut logix pull will say what to do", strings.Join(kept, ", "), pullRecordName)
	}
	if n == 0 {
		return "", warning
	}
	return fmt.Sprintf("wrote %s: what the controller holds of the project now; commit it", filepath.Join(d.dir, pullRecordName)), warning
}

// record is settle's work: how many files of the record it changed, and the
// routines it left because the two sides differ.
func (d *deployRecord) record(rep *deploy.Report) (changed int, left []string, err error) {
	if d.sums == nil {
		return 0, nil, errors.New("the project's files did not read before the deploy")
	}
	unchanged := func() bool { return maps.Equal(d.sums, projectSums(d.dir)) }
	if !unchanged() {
		return 0, nil, errors.New("the project's files are not the ones deployed (saved since, or not saved in the editor)")
	}
	local, err := project.ReadManifest(os.DirFS(d.dir), "")
	if err != nil {
		return 0, nil, err
	}
	up := rep.HeldFile
	if up == nil {
		if up, err = l5x.Parse(rep.Held); err != nil {
			return 0, nil, err
		}
	}
	if up.Controller == nil {
		return 0, nil, errors.New("the upload holds no controller")
	}
	p, _, err := pullImport(up, rep.Held, local, importer.Options{})
	if err != nil {
		return 0, nil, err
	}
	rec, err := readPullRecord(d.dir)
	if err != nil {
		return 0, nil, err
	}
	if rec != nil && rec.Controller != "" && !strings.EqualFold(rec.Controller, up.Controller.Name) {
		rec = nil // another controller's
	}
	if rec == nil {
		rec = newPullRecord(up.Controller.Name)
	}
	before, _ := json.Marshal(rec)
	rec.About = pullRecordAbout
	online := rep.Applied == deploy.Online
	var agree *agreement
	if rep.Held != nil {
		if agree, err = agreementOf(d.dir, rep.Held, false); err != nil {
			return 0, nil, err
		}
	}
	was := d.before(rep, local)
	for _, name := range pullSortedKeys(p.Files) {
		if name == project.ManifestName {
			continue
		}
		var own *importer.RoutineResult
		for i := range p.RoutineResults {
			if p.RoutineResults[i].File == name {
				own = &p.RoutineResults[i]
			}
		}
		if online && (own == nil || !strings.EqualFold(own.Program, rep.Program) || !strings.EqualFold(own.Routine, rep.Routine)) {
			continue
		}
		ok := false
		switch {
		case agree == nil:
			// A warm session compared the routine it read back with the
			// one sent; its tag data may still hold a tuned preset.
			ok = online && len(rep.KeptPresets) == 0
		case own != nil:
			ok = agree.file(name, p.RoutineResults)
		default:
			// What no comparison judges (a tag only the controller has) is
			// taken as it is the first time. Later, only when it is as the
			// record has it.
			c := pullClass(name)
			ok = len(agree.differs[c]) == 0 &&
				(len(agree.unsure[c]) == 0 || rec.Files[name] == "" || was[name] != nil && pullShape(name, was[name]) == d.shapeOf(rec, name))
		}
		if !ok {
			left = append(left, name)
			continue
		}
		rec.settle(name, p.Files[name], d.sums[name])
	}
	if !online {
		rec.Controller, rec.Presets = up.Controller.Name, controllerPresets(up)
	}
	if !unchanged() {
		return 0, nil, errors.New("a file of the project was saved while the deploy was being recorded")
	}
	if after, _ := json.Marshal(rec); bytes.Equal(before, after) {
		return 0, left, nil
	}
	return 1, left, rec.write(d.dir)
}

// shapeOf is the shape rec has of a file. An import's or a pull's record has
// none: it is the project's file's, while that is still theirs. "" when it
// cannot be told.
func (d *deployRecord) shapeOf(rec *pullRecord, name string) string {
	if rec.deployed(name) {
		return rec.Shapes[name]
	}
	b, err := os.ReadFile(filepath.Join(d.dir, filepath.FromSlash(name)))
	if err != nil || sumOf(b) != rec.Files[name] {
		return ""
	}
	return pullShape(name, b)
}

// before is the import of what the controller held when the deploy began,
// nil when that is not known.
func (d *deployRecord) before(rep *deploy.Report, local *project.Manifest) map[string][]byte {
	if rep.Before == nil {
		return nil
	}
	f, err := l5x.Parse(rep.Before)
	if err != nil || f.Controller == nil {
		return nil
	}
	p, _, err := pullImport(f, rep.Before, local, importer.Options{})
	if err != nil {
		return nil
	}
	return p.Files
}

// controllerPresets are the presets of the controller's timers and counters,
// by "Program.Tag.PRE", array elements included.
func controllerPresets(f *l5x.File) map[string]string {
	out := map[string]string{}
	var add func(label string, v any)
	add = func(label string, v any) {
		switch v := v.(type) {
		case map[string]any:
			if n, ok := v["PRE"].(int64); ok {
				out[label+".PRE"] = strconv.FormatInt(n, 10)
			}
		case []any:
			for i, e := range v {
				add(fmt.Sprintf("%s[%d]", label, i), e)
			}
		}
	}
	tags := func(scope string, ts []*l5x.Tag) {
		for _, t := range ts {
			if ty := strings.ToUpper(t.DataType); ty == "TIMER" || ty == "COUNTER" {
				add(scope+t.Name, t.Value)
			}
		}
	}
	tags("", f.Controller.Tags)
	for _, p := range f.Controller.Programs {
		tags(p.Name+".", p.Tags)
	}
	return out
}

// presetChanges are the presets the controller holds at another value than
// at the last deploy, one line each, but for those a project file states
// (its routine's comparison shows them).
func presetChanges(dir string, rec *pullRecord, f *l5x.File) []string {
	if rec == nil || len(rec.Presets) == 0 {
		return nil
	}
	stated := map[string]bool{}
	settings, _ := logixSettingsOf(dir, f)
	for _, s := range settings {
		stated[strings.ToLower(deploy.SettingName(s.CodeValue))] = true
	}
	written := deploy.PresetsWritten(f)
	var out []string
	for name, now := range controllerPresets(f) {
		was, known := rec.Presets[name]
		tag := strings.TrimSuffix(name, ".PRE")
		bare := tag[strings.LastIndex(tag, ".")+1:]
		bare, _, _ = strings.Cut(bare, "[")
		if !known || was == now || stated[strings.ToLower(name)] {
			continue
		}
		why := "no project file states it, so a pull cannot take it: set it in the project, or leave it (a download keeps the controller's)"
		if written[strings.ToLower(bare)] {
			why = "the logic writes it as it runs, so a change made by hand there does not last"
		}
		out = append(out, fmt.Sprintf("%s was %s on the controller at the last deploy and is %s now: %s", name, was, now, why))
	}
	sort.Strings(out)
	return out
}
