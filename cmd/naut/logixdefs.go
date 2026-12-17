package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/writer"
)

// The definitions no program uses (target.logix.definitions): which of them
// go back as the controller had them, decided once for the whole project
// from what the writer writes itself, and handed to every write and
// comparison. Two programs of one project never get two answers.
//
//	not used, its source as imported   the file's element, unchanged
//	used by a program now              the project's source, if it comes out
//	                                   as the controller's or was edited;
//	                                   refused when it was not edited and
//	                                   still comes out different
//	not used, its source edited        refused: neither copy is the answer
//	built on one that changed shape    refused: its stored data may not fit
//
// Refused is always by name, and only of a write of the whole project: an
// online edit and `naut logix write --onto` leave the controller's own
// definitions where they are.

// definitionsError is a definitions file that is not the one the import
// wrote: missing, edited, cut short, or not the manifest's.
type definitionsError struct{ err error }

func (e *definitionsError) Error() string {
	return "target.logix.definitions: " + e.err.Error()
}
func (e *definitionsError) Unwrap() error { return e.err }

// logixDefs is the decision.
type logixDefs struct {
	carried *writer.Carried
	// refused is the reason by definition, keyed "aoi Name" or "udt Name"
	// as logix/diff names its items.
	refused map[string]string
	names   []string // the keys of refused, in the file's order
	// tagNotes says, by folded label, why a tag of
	// target.logix.definitions.tags starts at the project's value;
	// tagNames are its keys in order.
	tagNotes map[string]string
	tagNames []string
}

// readDefinitions reads and checks the file the manifest names. An error is
// a *definitionsError.
func readDefinitions(dir string, d *project.LogixDefinitions) ([]byte, []writer.Definition, error) {
	fail := func(format string, a ...any) ([]byte, []writer.Definition, error) {
		return nil, nil, &definitionsError{fmt.Errorf(format, a...)}
	}
	raw, err := readNamed(dir, d.File)
	if err != nil {
		return fail("%w; run naut logix import again, or restore the file", err)
	}
	if got := writer.DefinitionsSum(raw); !strings.EqualFold(got, strings.TrimSpace(d.SHA256)) {
		return fail("%s is not the file naut logix import wrote (its sha256 is %s, the manifest says %s): it was edited or cut short. Restore it, or run the import again; to change a definition, change it in Logix Designer", d.File, got, d.SHA256)
	}
	defs, err := writer.ParseDefinitions(d.File, raw)
	if err != nil {
		return fail("%w", err)
	}
	have := map[string]bool{}
	for _, def := range defs {
		have[strings.ToLower(def.Name)] = true
	}
	names := make([]string, 0, len(d.Sources))
	for n := range d.Sources {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if !have[strings.ToLower(n)] {
			return fail("sources: names %s, and %s has no definition of that name", n, d.File)
		}
	}
	return raw, defs, nil
}

// projectDefinitions decides for the project in dir, nil when the manifest
// names no definitions file.
func projectDefinitions(dir string, m *project.Manifest) (*logixDefs, error) {
	if m.Target == nil || m.Target.Logix == nil || m.Target.Logix.Definitions == nil {
		return nil, nil
	}
	tgt := m.Target.Logix
	raw, defs, err := readDefinitions(dir, tgt.Definitions)
	if err != nil {
		return nil, err
	}
	kept, err := readKeptTags(tgt.Definitions.File, raw, tgt.Definitions)
	if err != nil {
		return nil, &definitionsError{err}
	}
	prints := map[string]string{}
	pieces, libs, why := renderForDefinitions(dir, m, prints)
	if why != "" {
		// Part of the project that does not render leaves what its programs
		// use unknown: nothing is carried, and a write is refused.
		return &logixDefs{carried: &writer.Carried{File: tgt.Definitions.File, Undecided: why}}, nil
	}
	out, err := decideDefinitions(tgt.Definitions, raw, defs, libs, pieces)
	if err != nil {
		return nil, &definitionsError{err}
	}
	decideTags(tgt.Definitions, kept, pieces, prints, defs, libs, out)
	if f, err := l5x.Parse(raw); err == nil && len(out.carried.Tags) > 0 {
		out.carried.TagsFrom = f.ExportDate
	}
	return out, nil
}

// renderForDefinitions is what the writer writes of the whole project from
// source, and the libraries it read; undecided is why part of it is not
// known.
func renderForDefinitions(dir string, m *project.Manifest, prints map[string]string) (pieces []diff.Piece, libs []string, undecided string) {
	tgt := m.Target.Logix
	var files []string
	for _, rp := range tgt.Programs {
		for _, rr := range rp.Routines {
			files = append(files, rr.File)
		}
	}
	if len(tgt.Programs) == 0 && len(m.Tasks) == 1 {
		files = []string{m.Tasks[0].Program}
	}
	if len(files) == 0 {
		return nil, nil, project.ManifestName + ": " + severalTasks
	}
	scan := project.Duration(0)
	if len(m.Tasks) > 0 {
		scan = m.Tasks[0].Scan
	}
	for _, f := range files {
		p, err := loadLogixProjectFile(dir, m, f, scan)
		if err != nil {
			return nil, nil, f + ": " + err.Error()
		}
		libs = p.target.Libs
		p.prints = prints
		got, why := logixRender(p, p.target.Program, p.target.Routine, nil, &diff.Options{Refuse: map[string]string{}})
		if why == "" && p.target.Language == "fbd" && !hasDecls(got) {
			why = "its declarations do not render, so the types and Add-On Instructions it uses are not known"
		}
		if why != "" {
			return nil, nil, f + ": " + why
		}
		pieces = append(pieces, got...)
	}
	return pieces, libs, ""
}

// severalTasks is why a project that is neither one task nor a recorded
// Logix program (target.logix.programs) has no answer: no command writes it
// whole.
const severalTasks = "no command writes a project of several tasks whole yet"

// writtenByImport is importer.Options.Written: the types and Add-On
// Instructions a write of the freshly imported project has from source. nil
// when the project does not render whole.
func writtenByImport(files map[string][]byte) map[string]bool {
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
	m, err := project.ReadManifest(os.DirFS(dir), "")
	if err != nil || m.Target == nil || m.Target.Logix == nil {
		return nil
	}
	pieces, _, undecided := renderForDefinitions(dir, m, nil)
	if undecided != "" {
		return nil
	}
	written, _, err := writtenDefinitions(pieces)
	if err != nil {
		return nil
	}
	out := map[string]bool{}
	for k := range written {
		out[k] = true
	}
	return out
}

// writtenDefinitions are the definitions the pieces hold, by lower-cased
// name, and in order.
func writtenDefinitions(pieces []diff.Piece) (map[string]writer.Definition, []writer.Definition, error) {
	written := map[string]writer.Definition{}
	var all []writer.Definition
	for _, pc := range pieces {
		if pc.Part != diff.PartAll && pc.Part != diff.PartDecls {
			continue // a routine's types are context, names alone
		}
		f, err := l5x.Parse(pc.XML)
		if err != nil || f.Controller == nil {
			return nil, nil, fmt.Errorf("the writer's own L5X does not parse: %v", err)
		}
		for _, def := range writer.DefinitionsOf(f.Controller) {
			if k := strings.ToLower(def.Name); written[k].Name == "" {
				written[k] = def
				all = append(all, def)
			}
		}
	}
	return written, all, nil
}

// decideDefinitions is the table at the top of this file. pieces are the
// project's writes from source, none of them with a carried definition.
func decideDefinitions(d *project.LogixDefinitions, raw []byte, defs []writer.Definition, libs []string, pieces []diff.Piece) (*logixDefs, error) {
	written, all, err := writtenDefinitions(pieces)
	if err != nil {
		return nil, err
	}
	// What the project writes from source beside what the controller had.
	rep, err := diff.CompareXML(raw, writer.WriteDefinitions("definitions", &writer.Carried{Definitions: all}), diff.Options{})
	if err != nil {
		return nil, err
	}
	changed, reshaped := map[string]string{}, map[string]string{}
	for _, it := range rep.Items {
		name, logic := definitionOf(it)
		if name == "" || it.Verdict == diff.Same || it.Verdict == diff.EquivalentText {
			continue
		}
		k, why := strings.ToLower(name), it.Kind+" "+it.Name
		if len(it.Details) > 0 {
			why += ": " + it.Details[0]
		}
		if changed[k] == "" {
			changed[k] = why
		}
		if !logic && reshaped[k] == "" {
			reshaped[k] = why
		}
	}

	byName := map[string]writer.Definition{}
	for _, def := range defs {
		byName[strings.ToLower(def.Name)] = def
	}
	listed := map[string]string{}
	for n, s := range d.Sources {
		listed[strings.ToLower(n)] = s
	}
	out := &logixDefs{carried: &writer.Carried{File: d.File}, refused: map[string]string{}}
	sources := writer.NewDefinitionSources(libs)
	refuse := func(def writer.Definition, format string, a ...any) {
		key := "udt " + def.Name
		if def.AOI {
			key = "aoi " + def.Name
		}
		why := def.Name + " " + fmt.Sprintf(format, a...)
		out.refused[key] = why
		out.names = append(out.names, key)
		out.carried.Refused = append(out.carried.Refused, why)
		if written[strings.ToLower(def.Name)].Name == "" {
			out.carried.Withheld = append(out.carried.Withheld, def)
		}
	}
	for _, def := range defs {
		k := strings.ToLower(def.Name)
		was, ok := listed[k]
		if !ok {
			if written[k].Name != "" {
				out.carried.Written = append(out.carried.Written, def.Name)
			}
			continue // kept only for what is built on it
		}
		now := sources.Sum(def)
		edited := !strings.EqualFold(now, was)
		if written[k].Name != "" {
			if !edited && changed[k] != "" && def.AOI && onlyL5KDefaults(def, written[k]) {
				if need, why := unfit(def, byName, listed, written, reshaped); need != "" {
					refuse(def, "is used by a program now, and goes as the controller had it (its source differs only in default data the controller keeps in its packed L5K form), and is built on %s, which %s", need, why)
					continue
				}
				out.carried.Instead = append(out.carried.Instead, def)
				out.carried.Written = append(out.carried.Written, def.Name)
				continue
			}
			if !edited && changed[k] != "" {
				refuse(def, "is used by a program now, and its source here does not come out as the controller has it (%s), though nobody edited it. Take its line out of target.logix.definitions.sources to send the project's version all the same", changed[k])
				continue
			}
			out.carried.Written = append(out.carried.Written, def.Name)
			continue
		}
		if as, ok := writtenAs(def, byName, written); ok {
			refuse(def, "is used by a program now, and can only be written as %s, since nautilus does not take its name: the controller would get a second definition under that name. Take its line out of target.logix.definitions.sources to send it as %s all the same", as, as)
			continue
		}
		if edited {
			what := "was edited since the import"
			if now == "" {
				what = "is gone from the project"
			}
			refuse(def, "is used by no program and its source %s, so neither that nor the copy in %s is sent. Use it in a program, undo the change, or take its line out of target.logix.definitions.sources to leave it off the controller", what, d.File)
			continue
		}
		if need, why := unfit(def, byName, listed, written, reshaped); need != "" {
			refuse(def, "goes back as the controller had it, and is built on %s, which %s. Take the line of %s out of target.logix.definitions.sources to leave it off the controller", need, why, def.Name)
			continue
		}
		out.carried.Definitions = append(out.carried.Definitions, def)
	}
	return out, nil
}

// onlyL5KDefaults says whether a definition as the controller has it and
// as the project writes it from source differ in nothing but default data
// in the packed L5K form (an instance default of a local tag that only that
// form holds): compared again with that data taken out of both sides.
func onlyL5KDefaults(kept, written writer.Definition) bool {
	strip := func(d writer.Definition) []byte {
		d.XML = l5kDefaultRe.ReplaceAllString(d.XML, "")
		return writer.WriteDefinitions("definitions", &writer.Carried{Definitions: []writer.Definition{d}})
	}
	rep, err := diff.CompareXML(strip(kept), strip(written), diff.Options{})
	if err != nil {
		return false
	}
	for _, it := range rep.Items {
		if it.Verdict != diff.Same && it.Verdict != diff.EquivalentText {
			return false
		}
	}
	return true
}

// l5kDefaultRe is a <DefaultData Format="L5K"> element.
var l5kDefaultRe = regexp.MustCompile(`(?s)<DefaultData Format="L5K">.*?</DefaultData>\s*`)

// unfit names the first definition def is built on, at any depth, that the
// write would not send in the shape def was made for, and says why.
func unfit(def writer.Definition, byName map[string]writer.Definition, listed map[string]string, written map[string]writer.Definition, reshaped map[string]string) (string, string) {
	seen := map[string]bool{strings.ToLower(def.Name): true}
	var walk func(d writer.Definition) (string, string)
	walk = func(d writer.Definition) (string, string) {
		for _, u := range d.Uses {
			k := strings.ToLower(u)
			need, ok := byName[k]
			if !ok || seen[k] {
				continue // an atomic or firmware type, or looked at already
			}
			seen[k] = true
			_, carried := listed[k]
			switch {
			case written[k].Name != "" && reshaped[k] != "":
				return need.Name, "the project now sends with another shape or default (" + reshaped[k] + ")"
			case written[k].Name == "" && !carried:
				if as, ok := writtenAs(need, byName, written); ok {
					return need.Name, "the project writes as " + as + ", since nautilus does not take its name"
				}
				return need.Name, "is no longer sent: no program here uses it, and target.logix.definitions.sources does not list it"
			}
			if n, why := walk(need); n != "" {
				return n, why
			}
		}
		return "", ""
	}
	return walk(def)
}

// writtenAs is the name the project writes def under from source, when that
// is not its own: nautilus respells a name IEC 61131-3 does not take (Var).
func writtenAs(def writer.Definition, byName, written map[string]writer.Definition) (string, bool) {
	as := strings.ToLower(l5x.Ident(def.Name))
	if as == strings.ToLower(def.Name) || byName[as].Name != "" || written[as].Name == "" {
		return "", false
	}
	return written[as].Name, true
}

// definitionOf is the type or Add-On Instruction an item of a comparison is
// about, "" for any other item; logic says the item is its code alone, which
// what is built on it does not hold.
func definitionOf(it diff.Item) (name string, logic bool) {
	switch it.Kind {
	case "udt", "aoi":
		return it.Name, false
	case "udt-member", "aoi-param":
		name, _, _ = strings.Cut(it.Name, ".")
		return name, false
	case "tag", "routine":
		rest, ok := strings.CutPrefix(it.Name, "AOI:")
		if !ok {
			return "", false
		}
		if i := strings.IndexAny(rest, "./"); i >= 0 {
			rest = rest[:i]
		}
		return rest, it.Kind == "routine"
	}
	return "", false
}

// logixDefinitionDiags is naut check's side: a file that is not the
// import's is an error, as the write has it, and a definition the write of
// the whole project would refuse is a warning with a rule of its own
// (writer.DefinitionsRefusedRule), since an online edit and
// `naut logix write --onto` are not held up by it.
func logixDefinitionDiags(dir string, loc manifestLoc, m *project.Manifest) []Diag {
	defs, err := projectDefinitions(dir, m)
	if err != nil {
		return []Diag{{File: loc.file, Sev: sevError, Implicit: true, Prefix: "logix target: ", ID: writer.DefinitionsRule, Msg: err.Error(), ShowID: true}}
	}
	if defs == nil {
		return nil
	}
	var out []Diag
	warn := func(why string) {
		out = append(out, Diag{File: loc.file, Sev: sevWarning, Prefix: "logix target: ", ID: writer.DefinitionsRefusedRule, Msg: "a write or download of the whole project would be refused: " + why, ShowID: true})
	}
	for _, k := range defs.names {
		warn(defs.refused[k])
	}
	for _, k := range defs.tagNames {
		out = append(out, Diag{File: loc.file, Sev: sevWarning, Prefix: "logix target: ", ID: writer.TagDataUnkeptRule, Msg: defs.tagNotes[k], ShowID: true})
	}
	if c := defs.carried; c != nil && c.Undecided != "" && !strings.HasSuffix(c.Undecided, severalTasks) {
		warn("which definitions of " + c.File + " go back is not known: " + c.Undecided)
	}
	return out
}

// removeStaleDefinitions takes away the definitions file of an earlier
// import into dir when this one has none, so the project holds no
// definitions its manifest does not name. A file somebody else wrote under
// that name stays.
func removeStaleDefinitions(dir, name, mark string) error {
	path := filepath.Join(dir, name)
	raw, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(raw), mark) {
		return nil
	}
	return os.Remove(path)
}

// definitionsLeftOut refuses a write that would leave the kept definitions
// of the project in dir out without a word: program is not what a write of
// the whole project writes. nil when the project keeps none. A routine of a
// recorded Logix program never gets here: the write refuses it before.
func definitionsLeftOut(dir, program string, m *project.Manifest) error {
	if m.Target == nil || m.Target.Logix == nil || m.Target.Logix.Definitions == nil {
		return nil
	}
	d := m.Target.Logix.Definitions
	if _, _, err := readDefinitions(dir, d); err != nil {
		return err
	}
	// Both ways need the record, which a project of several tasks may not have.
	way := severalTasks + ". `naut logix write --project DIR --onto UPLOAD.L5X -o OUT.L5X` and an online edit (`naut logix deploy --online`) leave the controller's own in place"
	if len(m.Target.Logix.Programs) == 0 {
		way += "; both need the project's programs recorded in target.logix.programs, which " + project.ManifestName + " does not have"
	}
	if len(m.Tasks) == 1 {
		way = "the project's program is " + m.Tasks[0].Program + ", whose write sends them"
	}
	what := plural(len(d.Sources), "definition") + " no program here uses"
	switch {
	case len(d.Tags) > 0 && len(d.Sources) == 0:
		what = "the data of " + plural(len(d.Tags), "tag") + " as the import's upload had it"
	case len(d.Tags) > 0:
		what += ", and the data of " + plural(len(d.Tags), "tag") + " as the import's upload had it"
	}
	return &definitionsError{fmt.Errorf("%s is kept for the controller (%s), and a write of %s alone leaves them out; %s", d.File, what, program, way)}
}

// piece is the carried definitions as one piece of a comparison, none when
// there are none.
func (d *logixDefs) piece(controller string) []diff.Piece {
	if d == nil || d.carried == nil || len(d.carried.Definitions) == 0 {
		return nil
	}
	return []diff.Piece{{XML: writer.WriteDefinitions(controller, d.carried), Part: diff.PartDefinitions}}
}

// refuseIn gives a comparison the definitions a write would refuse.
func (d *logixDefs) refuseIn(o *diff.Options) {
	if d == nil {
		return
	}
	for k, why := range d.refused {
		if o.Refuse[k] == "" {
			o.Refuse[k] = why
		}
	}
}

// send is what a write of the whole project takes, nil for none.
func (d *logixDefs) send() *writer.Carried {
	if d == nil {
		return nil
	}
	return d.carried
}

// unreadDefinitions refuses every definition the manifest lists, for a
// comparison of a project whose definitions file cannot be used.
func unreadDefinitions(d *project.LogixDefinitions, err error) *logixDefs {
	out := &logixDefs{refused: map[string]string{}}
	for n := range d.Sources {
		out.refused["udt "+n], out.refused["aoi "+n] = err.Error(), err.Error()
	}
	return out
}
