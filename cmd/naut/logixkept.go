package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The tags whose data goes back as the import's upload had it
// (target.logix.definitions.tags, writer/keptdata.go): which ones the
// import keeps, and which of them a write sends.
//
// Kept, at the import: a tag that a write of the freshly imported project
// gives back the same but for its value, judged by naut logix diff itself:
// REFUSED with values (the value is one the project cannot state, such as
// one only the packed L5K form holds), SAME without. Its value stays the
// upload's, whole, in the definitions file. A value the diff reads as
// CHANGED is not kept: that is the import's to carry, and stays in sight.
//
// Sent, at a write: only while what the project states of the tag (the
// writer's own element of it, its description aside) and the sources of
// its type and of every definition that type is built on are what they
// were at the import. Otherwise the project's value goes, and the
// download's plan, naut check and naut logix diff name the tag.

// tagSums is, by folded label, the hash target.logix.definitions.tags
// records of each tag pieces write: prints (writer.Options.TagPrints), the
// source of every definition its type reaches, and the order each such
// Add-On Instruction declares its members in as written.
func tagSums(pieces []diff.Piece, prints map[string]string, fileDefs []writer.Definition, libs []string) map[string]string {
	byName := map[string]writer.Definition{}
	_, all, err := writtenDefinitions(pieces)
	if err != nil {
		return nil
	}
	for _, d := range append(all, fileDefs...) {
		if k := strings.ToLower(d.Name); byName[k].Name == "" {
			byName[k] = d
		}
	}
	types := renderedTagTypes(pieces)
	sources := writer.NewDefinitionSources(libs)
	order := aoiShapesOf(pieces).order
	out := map[string]string{}
	for label, print := range prints {
		k := strings.ToLower(label)
		var b strings.Builder
		b.WriteString("tag " + print + "\n")
		for _, d := range reach(types[k], byName) {
			fmt.Fprintf(&b, "%s %s\n", strings.ToLower(d.Name), sources.Sum(d))
			// The order the write declares an Add-On Instruction's members
			// in: an instance's packed data is read by it, and the import
			// checked it against the upload's (samePositions).
			if o := order[strings.ToLower(d.Name)]; d.AOI && o != "" {
				b.WriteString("members\n" + o)
			}
		}
		h := sha256.Sum256([]byte(b.String()))
		out[k] = hex.EncodeToString(h[:])
	}
	return out
}

// reach is the definitions a type is built on, itself included, sorted by
// name; none for an atomic or firmware type.
func reach(typ string, byName map[string]writer.Definition) []writer.Definition {
	seen := map[string]bool{}
	var out []writer.Definition
	var walk func(name string)
	walk = func(name string) {
		k := strings.ToLower(name)
		d, ok := byName[k]
		if !ok || seen[k] {
			return
		}
		seen[k] = true
		out = append(out, d)
		for _, u := range d.Uses {
			walk(u)
		}
	}
	walk(typ)
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// timing says whether a type holds a timer, a counter or a control at any
// depth: its data then holds their presets and state too, and is kept only
// when the presets are the project's (checkPresets).
func timing(typ string, byName map[string]writer.Definition) bool {
	is := func(t string) bool {
		switch strings.ToUpper(t) {
		case "TIMER", "COUNTER", "CONTROL", "FBD_TIMER", "FBD_COUNTER":
			return true
		}
		return false
	}
	if is(typ) {
		return true
	}
	for _, d := range reach(typ, byName) {
		for _, u := range d.Uses {
			if is(u) {
				return true
			}
		}
	}
	return false
}

// keptTagsByImport is importer.Options.KeptTags for an import of upRaw.
func keptTagsByImport(upRaw []byte) func(files map[string][]byte) []importer.KeptTag {
	return func(files map[string][]byte) []importer.KeptTag {
		dir, err := os.MkdirTemp("", "naut-import-")
		if err != nil {
			return nil
		}
		defer os.RemoveAll(dir)
		for name, b := range files {
			if err := writeUnder(filepath.Join(dir, filepath.FromSlash(name)), b); err != nil {
				return nil
			}
		}
		return keptTagsOf(dir, upRaw)
	}
}

// keptTagsOf are the tags of the project in dir, freshly imported from
// upRaw, whose data the definitions file keeps.
func keptTagsOf(dir string, upRaw []byte) []importer.KeptTag {
	withValues, _, err := logixDiffProject(dir, upRaw, false)
	if err != nil {
		return nil
	}
	without, _, err := logixDiffProject(dir, upRaw, true)
	if err != nil {
		return nil
	}
	same := func(v diff.Verdict) bool { return v == diff.Same || v == diff.EquivalentText }
	quiet := map[string]bool{}
	for _, it := range without.Items {
		if it.Kind == "tag" && same(it.Verdict) {
			quiet[strings.ToLower(it.Name)] = true
		}
	}
	want := map[string]bool{}
	for _, it := range withValues.Items {
		// REFUSED alone: a value the diff can read and finds CHANGED is one
		// the import should carry, and stays in sight.
		if it.Kind == "tag" && it.Verdict == diff.Refused && quiet[strings.ToLower(it.Name)] && !strings.HasPrefix(it.Name, "AOI:") {
			want[strings.ToLower(it.Name)] = true
		}
	}
	if len(want) == 0 {
		return nil
	}
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil || m.Target == nil || m.Target.Logix == nil || oneFBDRoutine(m) {
		return nil
	}
	var fileDefs []writer.Definition
	if d := m.Target.Logix.Definitions; d != nil {
		if _, fileDefs, err = readDefinitions(dir, d); err != nil {
			return nil
		}
	}
	prints := map[string]string{}
	pieces, libs, why := renderForDefinitions(dir, m, prints)
	if why != "" {
		return nil
	}
	sums := tagSums(pieces, prints, fileDefs, libs)
	types, byName := renderedTagTypes(pieces), definitionsByName(pieces, fileDefs)
	els, err := writer.TagElements(upRaw)
	if err != nil {
		return nil
	}
	words, _ := projectPresets(dir, m, pieces)
	renderShapes, upShapes := aoiShapesOf(pieces), aoiShapesOf([]diff.Piece{{XML: upRaw}})
	var out []importer.KeptTag
	for _, el := range els {
		k := strings.ToLower(el.Label)
		if !want[k] || sums[k] == "" || el.Data == "" {
			continue
		}
		// A preset in the data must be the project's (logixkeptpresets.go);
		// and every Add-On Instruction the write sends for the tag's type
		// must hold its members where the upload's does, or the packed data
		// would land in other members (and the presets read would not be
		// the ones it holds).
		_, why := checkPresets(el.Label, types[k], el.Data, words, byName)
		if why == "" {
			why = samePositions(types[k], el.Data, byName, renderShapes, upShapes)
		}
		if why != "" {
			out = append(out, importer.KeptTag{Label: el.Label, Unkept: why})
			continue
		}
		out = append(out, importer.KeptTag{Label: el.Label, XML: el.XML, Sum: sums[k]})
	}
	return out
}

// keptTag is one entry of target.logix.definitions.tags as a write sees it.
type keptTag struct {
	label, data string
}

// readKeptTags are the tags the manifest names, with their data from raw.
func readKeptTags(file string, raw []byte, d *project.LogixDefinitions) ([]keptTag, error) {
	if len(d.Tags) == 0 {
		return nil, nil
	}
	els, err := writer.TagElements(raw)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	byLabel := map[string]writer.TagElement{}
	for _, el := range els {
		byLabel[strings.ToLower(el.Label)] = el
	}
	labels := make([]string, 0, len(d.Tags))
	for l := range d.Tags {
		labels = append(labels, l)
	}
	sort.Strings(labels)
	var out []keptTag
	for _, l := range labels {
		el, ok := byLabel[strings.ToLower(l)]
		if !ok || el.Data == "" {
			return nil, fmt.Errorf("tags: names %s, and %s has no data of that tag", l, file)
		}
		out = append(out, keptTag{label: el.Label, data: el.Data})
	}
	return out, nil
}

// decideTags is which kept tags a write sends: the ones whose sum is the
// manifest's. The others are named in out.tagNotes, and start at the
// project's value.
func decideTags(d *project.LogixDefinitions, kept []keptTag, pieces []diff.Piece, prints map[string]string, fileDefs []writer.Definition, libs []string, words *presetWords, out *logixDefs) {
	if len(kept) == 0 {
		return
	}
	sums := tagSums(pieces, prints, fileDefs, libs)
	types, byName := renderedTagTypes(pieces), definitionsByName(pieces, fileDefs)
	folded := map[string]string{}
	for l, p := range prints {
		folded[strings.ToLower(l)] = p
	}
	listed := map[string]string{}
	for l, s := range d.Tags {
		listed[strings.ToLower(l)] = s
	}
	if out.tagNotes == nil {
		out.tagNotes = map[string]string{}
	}
	for _, t := range kept {
		k := strings.ToLower(t.label)
		switch now := sums[k]; {
		case now == "":
			out.tagNotes[k] = fmt.Sprintf("tag %s is kept in %s, and no write of the project has it: take its line out of target.logix.definitions.tags", t.label, d.File)
		case !strings.EqualFold(now, strings.TrimSpace(listed[k])):
			out.tagNotes[k] = fmt.Sprintf("tag %s starts at the project's value, not at the value of the import's upload kept in %s: what the project states of it or of its type changed since the import", t.label, d.File)
		default:
			logic, why := checkPresets(t.label, types[k], t.data, words, byName)
			if why != "" {
				out.tagNotes[k] = fmt.Sprintf("tag %s starts at the project's value, not at the value of the import's upload kept in %s: %s", t.label, d.File, why)
				break
			}
			out.carried.Tags = append(out.carried.Tags, writer.KeptTag{Label: t.label, Data: t.data, Print: folded[k], LogicPresets: logic})
		}
		if why := out.tagNotes[k]; why != "" {
			out.tagNames = append(out.tagNames, k)
			out.carried.Unsent = append(out.carried.Unsent, writer.UnsentTag{Label: t.label, Why: why})
		}
	}
}

// definitionsByName are the definitions the pieces write and the file
// keeps, by folded name: what timing and reach walk.
func definitionsByName(pieces []diff.Piece, fileDefs []writer.Definition) map[string]writer.Definition {
	byName := map[string]writer.Definition{}
	all := fileDefs
	if _, written, err := writtenDefinitions(pieces); err == nil {
		all = append(written, fileDefs...)
	}
	for _, def := range all {
		if k := strings.ToLower(def.Name); byName[k].Name == "" {
			byName[k] = def
		}
	}
	return byName
}

// oneFBDRoutine says the project's only Logix write is one FBD routine: no
// command of it writes a tag's data (the FBD download keeps the
// controller's, and refuses an empty controller and --reset-values), so it
// keeps none.
func oneFBDRoutine(m *project.Manifest) bool {
	t := m.Target.Logix
	return len(t.Programs) == 0 && len(m.Tasks) == 1 && writer.Language(m.Tasks[0].Program) == "fbd"
}

// noteReadable adds, to each kept tag that rep reads SAME, the difference a
// render without the kept data reads in it when that difference is
// readable (an FBD routine's tag, whose data an FBD routine write never
// states): the project's own value is another, and stays in sight.
func noteReadable(rep, bare *diff.Report, c *writer.Carried) {
	if rep == nil || bare == nil || c == nil {
		return
	}
	kept := map[string]bool{}
	for _, t := range c.Tags {
		kept[strings.ToLower(t.Label)] = true
	}
	const would = "a whole-project write WOULD differ: "
	readable := map[string]string{}
	for _, it := range bare.Items {
		if it.Kind != "tag" || !kept[strings.ToLower(it.Name)] {
			continue
		}
		for _, d := range it.Details {
			if _, r, ok := strings.Cut(d, would); ok {
				readable[strings.ToLower(it.Name)] = r
			}
		}
	}
	for i, it := range rep.Items {
		if r := readable[strings.ToLower(it.Name)]; it.Kind == "tag" && r != "" && (it.Verdict == diff.Same || it.Verdict == diff.EquivalentText) {
			rep.Items[i].Details = append(rep.Items[i].Details, "kept as the import's upload had it ("+c.File+"); the project's own value is another: "+r)
		}
	}
}

// renderedTagTypes are the data types of the tags pieces write, by folded label.
func renderedTagTypes(pieces []diff.Piece) map[string]string {
	types := map[string]string{}
	for _, pc := range pieces {
		f, err := l5x.Parse(pc.XML)
		if err != nil || f.Controller == nil {
			continue
		}
		for _, t := range f.Controller.Tags {
			types[strings.ToLower(t.Name)] = t.DataType
		}
		for _, p := range f.Controller.Programs {
			for _, t := range p.Tags {
				types[strings.ToLower(p.Name+"."+t.Name)] = t.DataType
			}
		}
	}
	return types
}

// noteTags names, on the comparison's item of each kept tag that starts at
// the project's value, why: the verdict stays the comparison's own.
func (d *logixDefs) noteTags(rep *diff.Report) {
	if d == nil || rep == nil || len(d.tagNotes) == 0 {
		return
	}
	for i, it := range rep.Items {
		if why := d.tagNotes[strings.ToLower(it.Name)]; it.Kind == "tag" && why != "" {
			rep.Items[i].Details = append(rep.Items[i].Details, why)
		}
	}
}

// keptNewTags says, on each new tag of a recorded project's download plan
// that the import kept the data of, which value it starts at: the
// upload's, as the render carries it, or the project's, and why.
func keptNewTags(p *deploy.OntoPlan, defs *logixDefs, pieces []diff.Piece) {
	c := defs.send()
	if p == nil || c == nil || len(c.Tags)+len(c.Unsent) == 0 {
		return
	}
	sent := map[string]string{}
	for _, pc := range pieces {
		if pc.Part != diff.PartAll && pc.Part != diff.PartDecls {
			continue
		}
		els, err := writer.TagElements(pc.XML)
		if err != nil {
			continue
		}
		for _, el := range els {
			if k := strings.ToLower(el.Label); sent[k] == "" {
				sent[k] = el.Data
			}
		}
	}
	when := ""
	if c.TagsFrom != "" {
		when = " (" + c.TagsFrom + ")"
	}
	for i, it := range p.Tags {
		k := strings.ToLower(it.Name)
		for _, t := range c.Tags {
			if strings.ToLower(t.Label) != k {
				continue
			}
			if strings.TrimSpace(sent[k]) != strings.TrimSpace(t.Data) {
				p.Tags[i].Details = append(p.Tags[i].Details, "starts at the project's value, not at the value of the import's upload: what the project states of it is not what it stated at the import")
				continue
			}
			p.Tags[i].Details = append(p.Tags[i].Details, t.StartsLine(when))
		}
		if why := defs.tagNotes[k]; why != "" {
			p.Tags[i].Details = append(p.Tags[i].Details, why)
		}
	}
}
