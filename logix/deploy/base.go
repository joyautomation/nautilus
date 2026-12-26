package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/joyautomation/nautilus/internal/walkroot"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
)

// BaseName is the file beside nautilus.yaml that says what the controller
// and the project held when they were last known to belong together: at
// `naut logix import`, or at an upload the user accepted. With it a routine
// that differs can be told apart: the project changed it, the controller
// did, or both. It is committed with the project.
const BaseName = "logix-base.json"

// baseFormat is the file's format. It changes with the fingerprint's form
// too: a file of another format says nothing here, and reads as no base.
//
// The ".st2" says which writer made the project's side of it. Until
// logix-st-comments a structured text routine was written from the parse
// tree (no comments, every operation in parentheses), and the project
// fingerprints in a base of that time are of that text. Since then the
// writer sends the routine's own text, so every ST routine's project
// fingerprint differs from the old base's with nobody having touched it.
// Read as it stands, an old base would name those routines "changed in the
// project" and send them; so it is read as no base (olderWriterFormat) and
// says why.
var baseFormat = fmt.Sprintf("1.%d.st2", diff.FingerprintVersion)

// olderWriterFormat is the format of a base written before baseFormat's
// ".st2".
var olderWriterFormat = fmt.Sprintf("1.%d", diff.FingerprintVersion)

// BaseRoutine is one routine's entry: its fingerprint (logix/diff) as the
// controller had it and as the project rendered it. Project is "" when the
// project's was not known (an older project, a routine that did not
// render): it then counts as changed in the project. Controller is "" for a
// routine only a write has sent.
type BaseRoutine struct {
	Controller string       `json:"controller,omitempty"`
	Project    string       `json:"project,omitempty"`
	Sent       *SentRoutine `json:"sent,omitempty"`
}

// SentRoutine is what the last write put in its file for a routine, and the
// project's fingerprint then. It says one thing only: a controller that
// holds exactly this holds the project's own write, not somebody's change.
type SentRoutine struct {
	Controller string `json:"controller"`
	Project    string `json:"project"`
}

// Base is logix-base.json: routines by "Program/Routine", and the
// controller's value of each block setting the source states, by
// "Program.Tag.PRE".
type Base struct {
	// Controller and Processor are the controller's name and processor
	// type the base was made from (an import, an accepted upload), "" for a
	// base from before they were recorded: it cannot be checked.
	Controller, Processor string
	Routines              map[string]BaseRoutine
	// older holds the routines ReadOlderBase left out: an Accept of one of
	// them has no project fingerprint to keep, and takes the project's
	// present one (the routine nobody has edited since stays untouched).
	older    map[string]bool // written as awaitingAccept
	Settings map[string]string
	// SentSettings is the value of each setting the last write sent
	// (SentRoutine).
	SentSettings map[string]string
	// SentTags are the tags writes have added, as BaseNames spells them.
	SentTags []string
	// Differing are the items besides routines that already differed at the
	// import ("tag Line.T1", "task Main"), each with the fingerprints of its
	// two sides then. nil when the import did not look.
	Differing map[string]BaseItem
	// Had names what the controller held at the import, nil when that is not
	// known. What it names and an upload lacks was deleted on the controller.
	Had *BaseNames
}

// BaseNames are routines ("Program/Routine") and tags ("Program.Tag", or
// "Tag" for a controller tag).
type BaseNames struct{ Routines, Tags []string }

// BaseItem is one item's fingerprints on the two sides (diff.Item).
type BaseItem struct {
	Controller string `json:"controller"`
	Project    string `json:"project"`
}

// NewBase is an empty base.
func NewBase() *Base {
	return &Base{Routines: map[string]BaseRoutine{}, Settings: map[string]string{}, SentSettings: map[string]string{}}
}

// baseFile is the file's layout.
type baseFile struct {
	About      string                 `json:"about"`
	Format     string                 `json:"format"`
	Controller string                 `json:"controller"`
	Processor  string                 `json:"processorType"`
	Routines   map[string]BaseRoutine `json:"routines"`
	Settings   map[string]string      `json:"settings"`

	SentSettings       map[string]string   `json:"sentSettings"`
	SentTags           []string            `json:"sentTags"`
	Differing          map[string]BaseItem `json:"differing"`
	ControllerRoutines *[]string           `json:"controllerRoutines"`
	ControllerTags     *[]string           `json:"controllerTags"`
	AwaitingAccept     []string            `json:"awaitingAccept,omitempty"`
}

const baseAbout = "Written by naut logix import, naut logix base, naut logix write and naut logix deploy: what the controller held at the import or at the last write it was seen to hold, and what was sent since. Commit it; do not edit it."

// BaseUnreadableError is a logix-base.json that is there and says nothing
// this naut can use.
type BaseUnreadableError struct {
	Path, Why string
	// OlderWriter: the file is of the format before ST routines were
	// written as their own text; `naut logix base --accept` reads it.
	OlderWriter bool
}

func (e *BaseUnreadableError) Error() string {
	return fmt.Sprintf("%s: %s; the project counts as one without a base", e.Path, e.Why)
}

// ReadBase reads a project's base. No file is (nil, nil). A file that does
// not read (a merge conflict left in it), or of a format this naut does not
// know, is (nil, *BaseUnreadableError): no base, never a guess.
func ReadBase(dir string) (*Base, error) {
	path := filepath.Join(dir, BaseName)
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var f baseFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, &BaseUnreadableError{Path: path, Why: "it does not read (" + err.Error() + ")"}
	}
	if f.Format == olderWriterFormat && !projectHasST(dir) {
		// Nothing in the project is written from its own text: every
		// fingerprint in the base is as the writer makes it now.
		f.Format = baseFormat
	}
	if f.Format == olderWriterFormat {
		return nil, &BaseUnreadableError{Path: path, OlderWriter: true, Why: fmt.Sprintf("it was written by an older naut, before structured text routines were written with their own comments and parentheses; the project fingerprints of those routines in it are of the old text, so it cannot say who changed one since. Run `naut logix base --accept PROGRAM/ROUTINE --from <a fresh upload>` for each (it keeps this file's other entries, and drops only the old ones of structured text routines; one accept brings back the entries of the ladder routines too, which are refused until then), or import the project again, which replaces the file (deleting it by hand also drops the recorded settings and the lists of the controller's routines and tags); until then a routine that differs is refused, never sent (its format is %q, and this naut knows %q)", f.Format, baseFormat)}
	}
	if f.Format != baseFormat {
		return nil, &BaseUnreadableError{Path: path, Why: fmt.Sprintf("its format is %q, and this naut knows %q", f.Format, baseFormat)}
	}
	return f.base(), nil
}

// ReadOlderBase reads a base written before baseFormat's ".st2" for
// `naut logix base --accept`: every entry of a routine isST names is
// dropped (its project fingerprint is of text the writer no longer sends),
// and the rest of the file stays. It is written back in the current format.
// dropped is the number of entries it left out.
func ReadOlderBase(dir string, isST func(key string) bool) (b *Base, dropped int, err error) {
	raw, err := os.ReadFile(filepath.Join(dir, BaseName))
	if err != nil {
		return nil, 0, err
	}
	var f baseFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, 0, err
	}
	if f.Format != olderWriterFormat {
		return nil, 0, fmt.Errorf("%s: its format is %q, not the older %q", BaseName, f.Format, olderWriterFormat)
	}
	b = f.base()
	for k := range b.Routines {
		if isST(k) {
			delete(b.Routines, k)
			if b.older == nil {
				b.older = map[string]bool{}
			}
			b.older[strings.ToLower(k)] = true
			dropped++
		}
	}
	return b, dropped, nil
}

func (f *baseFile) base() *Base {
	b := NewBase()
	b.Controller, b.Processor = f.Controller, f.Processor
	for k, v := range f.Routines {
		b.Routines[k] = v
	}
	for k, v := range f.Settings {
		b.Settings[k] = v
	}
	for k, v := range f.SentSettings {
		b.SentSettings[k] = v
	}
	b.SentTags = f.SentTags
	for _, k := range f.AwaitingAccept {
		if b.older == nil {
			b.older = map[string]bool{}
		}
		b.older[strings.ToLower(k)] = true
	}
	b.Differing = f.Differing
	if f.ControllerRoutines != nil && f.ControllerTags != nil {
		b.Had = &BaseNames{Routines: *f.ControllerRoutines, Tags: *f.ControllerTags}
	}
	return b
}

// projectHasST says whether the project holds a structured text program
// file: only then does an older base have fingerprints of text the writer
// now sends differently.
func projectHasST(dir string) bool {
	found := false
	_ = walkroot.Dir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if n := d.Name(); path != dir && (strings.HasPrefix(n, ".") || n == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".st") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// SetHad records the names of every program routine and tag an upload holds.
func (b *Base) SetHad(uf *l5x.File) {
	b.Had = &BaseNames{}
	if uf.Controller == nil {
		return
	}
	for _, t := range uf.Controller.Tags {
		b.Had.Tags = append(b.Had.Tags, t.Name)
	}
	for _, pg := range uf.Controller.Programs {
		for _, t := range pg.Tags {
			b.Had.Tags = append(b.Had.Tags, pg.Name+"."+t.Name)
		}
		for _, r := range pg.Routines {
			b.Had.Routines = append(b.Had.Routines, pg.Name+"/"+r.Name)
		}
	}
}

// SetDiffering records which items besides routines a fresh import differs
// in, for PlanOnto to tell them from a later change.
func (b *Base) SetDiffering(upload []byte, pieces []diff.Piece, opts diff.Options) error {
	opts.IgnoreValues = true
	rep, err := diff.CompareRenders(upload, pieces, opts)
	if err != nil {
		return err
	}
	b.Differing = map[string]BaseItem{}
	for _, it := range rep.Items {
		if it.Verdict != diff.Same && it.Verdict != diff.EquivalentText && it.UploadSum != "" && it.ProjectSum != "" {
			b.Differing[it.Kind+" "+it.Name] = BaseItem{Controller: it.UploadSum, Project: it.ProjectSum}
		}
	}
	return nil
}

// Write writes the base to the project: one routine or setting a line, in
// order, so a version control merge of two people's routines is clean.
func (b *Base) Write(dir string) error {
	var out bytes.Buffer
	str := func(s string) string {
		var e bytes.Buffer
		enc := json.NewEncoder(&e)
		enc.SetEscapeHTML(false)
		_ = enc.Encode(s)
		return strings.TrimSpace(e.String())
	}
	fmt.Fprintf(&out, "{\n  \"about\": %s,\n  \"format\": %s,\n", str(baseAbout), str(baseFormat))
	if b.Controller != "" {
		fmt.Fprintf(&out, "  \"controller\": %s,\n", str(b.Controller))
		if b.Processor != "" {
			fmt.Fprintf(&out, "  \"processorType\": %s,\n", str(b.Processor))
		}
	}
	block := func(name string, lines []string, last string) {
		fmt.Fprintf(&out, "  %s: {", str(name))
		if len(lines) > 0 {
			out.WriteString("\n    " + strings.Join(lines, ",\n    ") + "\n  ")
		}
		out.WriteString("}" + last + "\n")
	}
	var rs []string
	for _, k := range sortedNames(b.Routines) {
		r := b.Routines[k]
		var l []string
		if r.Controller != "" {
			l = append(l, "\"controller\": "+str(r.Controller))
		}
		if r.Project != "" {
			l = append(l, "\"project\": "+str(r.Project))
		}
		if r.Sent != nil {
			l = append(l, "\"sent\": { \"controller\": "+str(r.Sent.Controller)+", \"project\": "+str(r.Sent.Project)+" }")
		}
		rs = append(rs, str(k)+": { "+strings.Join(l, ", ")+" }")
	}
	values := func(m map[string]string) (out []string) {
		for _, k := range sortedNames(m) {
			out = append(out, str(k)+": "+str(m[k]))
		}
		return out
	}
	comma := func(more bool) string {
		if more {
			return ","
		}
		return ""
	}
	list := func(name string, names []string, last string) {
		lines := []string{}
		for _, n := range slices.Sorted(slices.Values(names)) {
			lines = append(lines, str(n))
		}
		fmt.Fprintf(&out, "  %s: [", str(name))
		if len(lines) > 0 {
			out.WriteString("\n    " + strings.Join(lines, ",\n    ") + "\n  ")
		}
		out.WriteString("]" + last + "\n")
	}
	settings, tags := len(b.SentSettings) > 0, len(b.SentTags) > 0
	await := len(b.older) > 0
	block("routines", rs, ",")
	differing := b.Differing != nil
	block("settings", values(b.Settings), comma(settings || tags || differing || await || b.Had != nil))
	if settings {
		block("sentSettings", values(b.SentSettings), comma(tags || differing || await || b.Had != nil))
	}
	if tags {
		list("sentTags", b.SentTags, comma(differing || await || b.Had != nil))
	}
	if differing {
		var ds []string
		for _, k := range sortedNames(b.Differing) {
			ds = append(ds, str(k)+": { \"controller\": "+str(b.Differing[k].Controller)+", \"project\": "+str(b.Differing[k].Project)+" }")
		}
		block("differing", ds, comma(await || b.Had != nil))
	}
	if await {
		list("awaitingAccept", slices.Sorted(maps.Keys(b.older)), comma(b.Had != nil))
	}
	if b.Had != nil {
		list("controllerRoutines", b.Had.Routines, ",")
		list("controllerTags", b.Had.Tags, "")
	}
	out.WriteString("}\n")
	return WriteWhole(filepath.Join(dir, BaseName), out.Bytes())
}

// WriteWhole puts raw in path at once: a reader finds the old file or the
// new one, never a part. A path that is no regular file is written to.
func WriteWhole(path string, raw []byte) error {
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		if !fi.Mode().IsRegular() {
			return os.WriteFile(path, raw, mode)
		}
		mode = fi.Mode().Perm()
		if real, err := filepath.EvalSymlinks(path); err == nil {
			path = real
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	// On disk before the rename, so a crash or a kill of naut finds the old
	// file or the whole new one; no claim is made about a power cut.
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	// The rename too, where the system lets a folder be synced; a folder
	// that cannot be is not an error.
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

func sortedNames[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// find is the entry for a name in any case: the one spelled so, or the only
// one that differs in case. Two of those say nothing.
func find[V any](m map[string]V, name string) (key string, v V, ok bool) {
	if v, ok := m[name]; ok {
		return name, v, true
	}
	n := 0
	for k := range m {
		if strings.EqualFold(k, name) {
			key, n = k, n+1
		}
	}
	if n != 1 {
		return "", v, false
	}
	return key, m[key], true
}

func (b *Base) routine(name string) (key string, e BaseRoutine, ok bool) {
	if b == nil {
		return "", BaseRoutine{}, false
	}
	return find(b.Routines, name)
}

// SetRoutine replaces one routine's entry, under the name it has, for one
// the controller is known to hold now. What an earlier write sent of it says
// nothing any more.
func (b *Base) SetRoutine(name string, e BaseRoutine) {
	if k, _, ok := b.routine(name); ok {
		name = k
	}
	b.Routines[name] = e
	if b.Had != nil && !hasName(b.Had.Routines, name) {
		b.Had.Routines = append(b.Had.Routines, name)
	}
}

func (b *Base) setting(name string) (key, value string, ok bool) {
	if b == nil {
		return "", "", false
	}
	return find(b.Settings, name)
}

// since is the pair to judge a routine by, now that the controller holds
// the fingerprint up: what the last write sent, when that is what the
// controller holds, else the import's. ok is false when the base cannot say.
func (b *Base) since(name, up string) (SentRoutine, bool) {
	_, e, ok := b.routine(name)
	if ok && e.Sent != nil && up != "" && e.Sent.Controller == up {
		return *e.Sent, true
	}
	return SentRoutine{Controller: e.Controller, Project: e.Project}, ok && e.Controller != ""
}

// settingSince is since, for a block setting's value.
func (b *Base) settingSince(name, got string, same func(a, b string) bool) (string, bool) {
	if v, ok := b.sentSetting(name); ok && same(v, got) {
		return v, true
	}
	_, v, ok := b.setting(name)
	return v, ok
}

// SettingHeld are the values the base says the controller held of a block
// setting: what the last write sent, and what the import, an accept or a
// pull found. A controller at one of them is where settingSince finds it
// unchanged since, so a difference with the project is the project's.
func (b *Base) SettingHeld(name string) []string {
	var out []string
	if v, ok := b.sentSetting(name); ok {
		out = append(out, v)
	}
	if _, v, ok := b.setting(name); ok {
		out = append(out, v)
	}
	return out
}

// HoldPresets makes a one-routine project's presets what a verified
// download or online edit says they are (Report.HeldPresets): Settings
// becomes held, as a whole. It says whether the base changed.
func (b *Base) HoldPresets(held map[string]string) bool {
	if len(b.Settings) == 0 && len(held) == 0 || maps.Equal(b.Settings, held) {
		return false
	}
	b.Settings = maps.Clone(held)
	if b.Settings == nil {
		b.Settings = map[string]string{}
	}
	return true
}

// sentSetting is the value the last write sent for a setting.
func (b *Base) sentSetting(name string) (string, bool) {
	if b == nil {
		return "", false
	}
	_, v, ok := find(b.SentSettings, name)
	return v, ok
}

// sentTag says a write has added the tag.
func (b *Base) sentTag(name string) bool { return b != nil && hasName(b.SentTags, name) }

func hasName(names []string, name string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) })
}

// neverHad says the controller had no such routine at the import; false
// when that is not known.
func (b *Base) neverHad(routine string) bool {
	return b != nil && b.Had != nil && !hasName(b.Had.Routines, routine)
}

// hadTag says whether the controller had a tag at the import; known is
// false when the base does not say.
func (b *Base) hadTag(name string) (had, known bool) {
	if b == nil || b.Had == nil {
		return false, false
	}
	return hasName(b.Had.Tags, name), true
}

func dropName(names []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(names), func(n string) bool { return strings.EqualFold(n, name) })
}

// Accept takes the controller's version of one routine, or of one block
// setting, as the new base, from an upload. It says what it accepted: what
// the next write then replaces with the project's. The project's own
// fingerprint stays as it was, so a routine the project changed still reads
// as changed.
func (b *Base) Accept(name string, upload []byte, pieces []diff.Piece, opts diff.Options, settings []Setting) ([]string, error) {
	if !strings.Contains(name, "/") {
		return b.acceptSetting(name, upload, settings)
	}
	up, err := diff.Fingerprints(upload)
	if err != nil {
		return nil, err
	}
	pr, err := PieceFingerprints(pieces)
	if err != nil {
		return nil, err
	}
	fold := strings.ToLower(name)
	key, old, known := b.routine(name)
	s, there := up[fold]
	if !there {
		if !known && (b.Had == nil || b.neverHad(name)) {
			return nil, fmt.Errorf("%s is neither in the upload nor in %s", name, BaseName)
		}
		if !known {
			key = name
		}
		delete(b.Routines, key)
		delete(b.older, strings.ToLower(key))
		next := "The next write adds it again while the project has it."
		if b.Had != nil {
			b.Had.Routines = dropName(b.Had.Routines, name)
		} else {
			next = "A write adds it again when it is named (--overwrite " + key + ")."
		}
		return []string{fmt.Sprintf("%s is gone from the controller: accepted. %s", key, next)}, nil
	}
	if s.Sum == "" {
		return nil, fmt.Errorf("%s: the upload's routine cannot be accepted: %s", s.Name, s.Why)
	}
	if !known {
		key = s.Name
	}
	fromOlder := b.older[strings.ToLower(key)] && old.Project == ""
	b.Routines[key] = BaseRoutine{Controller: s.Sum, Project: old.Project}
	delete(b.older, strings.ToLower(key))
	if b.Had != nil && !hasName(b.Had.Routines, key) {
		b.Had.Routines = append(b.Had.Routines, key)
	}
	out := []string{}
	switch {
	case known && old.Controller == s.Sum:
		out = append(out, fmt.Sprintf("%s: the upload holds what %s already had; nothing changed", key, BaseName))
	default:
		out = append(out, fmt.Sprintf("%s: accepted the controller's routine as the upload has it", key))
	}
	ours, ok := pr[fold]
	if !ok {
		return append(out, "the project holds no such routine, or it does not render: nothing to compare it with"), nil
	}
	if fromOlder {
		// The older naut's entry is gone, and so is its fingerprint of the
		// project's routine. Without one the routine would count as changed
		// in the project and the next write would replace what nobody
		// edited: the project's present text is taken as it was.
		old.Project = ours.Sum
		b.Routines[key] = BaseRoutine{Controller: s.Sum, Project: ours.Sum}
		out = append(out, "the older naut's record of the project's routine is gone: the project's present text is taken as unchanged, so a write leaves the routine alone unless it is named (--overwrite "+key+"); a project edit made before the upgrade is not seen, and needs --overwrite")
	}
	opts.IgnoreValues = true
	rep, err := diff.CompareRenders(upload, pieces, opts)
	if err != nil {
		return nil, err
	}
	for _, it := range rep.Items {
		if it.Kind != "routine" || !strings.EqualFold(it.Name, name) {
			continue
		}
		if it.Verdict == diff.Same {
			return append(out, "the project holds the same routine"), nil
		}
		if old.Project != "" && old.Project == ours.Sum {
			out = append(out, "the project has not changed it since the import, so a write leaves it alone, unless it is named (--overwrite "+key+"). They differ:")
		} else {
			out = append(out, "the next write replaces it with the project's, which differs:")
		}
		for _, d := range it.Details {
			out = append(out, "    "+d)
		}
	}
	return out, nil
}

func (b *Base) acceptSetting(name string, upload []byte, settings []Setting) ([]string, error) {
	uf, err := l5x.Parse(upload)
	if err != nil {
		return nil, err
	}
	for _, s := range settings {
		n := SettingName(s.CodeValue)
		if !Stated(s.CodeValue) || !strings.EqualFold(n, name) {
			continue
		}
		v, ok := ControllerSetting(uf, s.CodeValue)
		if !ok {
			return nil, fmt.Errorf("%s: the upload carries no value for it", n)
		}
		if key, _, known := b.setting(name); known {
			delete(b.Settings, key)
		}
		if key, _, sent := find(b.SentSettings, name); sent {
			delete(b.SentSettings, key)
		}
		b.Settings[n] = v
		return []string{fmt.Sprintf("%s: accepted the controller's %s (the project's is %s)", n, v, s.Value)}, nil
	}
	if had, _ := b.hadTag(name); had {
		for _, t := range scopedTags(uf) {
			scope, tag, ok := strings.Cut(name, ".")
			if !ok {
				scope, tag = "", name
			}
			if t.key == tagKey(scope, tag) {
				return nil, fmt.Errorf("tag %s is on the controller: there is nothing to accept", name)
			}
		}
		b.Had.Tags = dropName(b.Had.Tags, name)
		return []string{fmt.Sprintf("tag %s is gone from the controller: accepted. The next write adds it again while the project has it.", name)}, nil
	}
	return nil, fmt.Errorf("the project states no block setting %s (a routine is named PROGRAM/ROUTINE)", name)
}

// MadeFrom records the controller the base is for.
func (b *Base) MadeFrom(uf *l5x.File) {
	if uf != nil && uf.Controller != nil {
		b.Controller, b.Processor = uf.Controller.Name, uf.Controller.ProcessorType
	}
}

// ControllerMismatch is the base's refusal of an upload of another
// controller: a base copied from another project would be believed, and
// "the controller still holds what it held" is another controller's fact.
// The processor type is only said, never judged: the same project on an
// emulator, or on a bigger CPU, is the same controller. nil for a base that
// names no controller (an older one) or the one named.
type ControllerMismatch struct{ Base, BaseProcessor, Upload, UploadProcessor string }

func (e *ControllerMismatch) Error() string {
	of := func(n, p string) string {
		if p == "" {
			return fmt.Sprintf("%q", n)
		}
		return fmt.Sprintf("%q (%s)", n, p)
	}
	return fmt.Sprintf("%s was made from controller %s, and this upload is of controller %s", BaseName, of(e.Base, e.BaseProcessor), of(e.Upload, e.UploadProcessor))
}

// CheckController says whether the base is for the controller of uf.
func (b *Base) CheckController(uf *l5x.File) error {
	if b == nil || b.Controller == "" || uf == nil || uf.Controller == nil || uf.Controller.Name == "" {
		return nil // an upload with no name is "not known": no mismatch
	}
	if strings.EqualFold(b.Controller, uf.Controller.Name) {
		return nil
	}
	return &ControllerMismatch{b.Controller, b.Processor, uf.Controller.Name, uf.Controller.ProcessorType}
}
