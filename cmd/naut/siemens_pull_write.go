package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/siemens/importer"
	"github.com/joyautomation/nautilus/siemens/scl"
	swriter "github.com/joyautomation/nautilus/siemens/writer"
)

// siemensPulledName is the file beside nautilus.yaml that says what the CPU
// and the project each held when a pull last made them agree. A deploy's own
// archive says the same for the time after a deploy; this file is for the
// time after a pull, until the next deploy. Committed, like logix-pulled.json.
const siemensPulledName = "siemens-pulled.json"

const siemensPulledAbout = "naut siemens pull notes here what the CPU and the project each held of a block it took, so the next pull can tell who changed it. Commit it."

type siemensPulled struct {
	About string `json:"about"`
	// Deploy is the deploy the CPU's side was compared with. After another
	// one the notes say nothing.
	Deploy string                       `json:"deploy"`
	Blocks map[string]siemensPulledPair `json:"blocks"`
}

// siemensPulledPair is the hash of a block's export from the CPU, and of
// what the writer makes of the project's ST (importer.Sum).
type siemensPulledPair struct {
	CPU     string `json:"cpu"`
	Project string `json:"project"`
}

func readSiemensPulled(dir, deploy string) (siemensPulled, error) {
	r := siemensPulled{About: siemensPulledAbout, Deploy: deploy, Blocks: map[string]siemensPulledPair{}}
	raw, err := os.ReadFile(filepath.Join(dir, siemensPulledName))
	if errors.Is(err, fs.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	var had siemensPulled
	if err := json.Unmarshal(raw, &had); err != nil {
		return r, fmt.Errorf("%s: %w", siemensPulledName, err)
	}
	if had.Deploy == deploy && had.Blocks != nil {
		r.Blocks = had.Blocks
	}
	return r, nil
}

func siemensExportSum(xml []byte) string { return sumOf(exportStamp.ReplaceAll(xml, nil)) }

func (k siemensObject) record() string {
	if k.isType {
		return "types/" + k.name
	}
	return k.name
}

func (k siemensObject) key() importer.Key { return importer.Key{Type: k.isType, Name: k.name} }

// siemensPullProject is the project in dir as a pull changes it: its
// programs' .st files, named as the manifest names them. A library file is
// not among them: the writer does not say which line of it a block is from.
func siemensPullProject(dir string) (importer.Project, error) {
	in, err := siemensWriterInput(dir, "")
	if err != nil {
		return importer.Project{}, err
	}
	p := importer.Project{Prefix: in.BlockPrefix, Tags: "Tags", Files: map[string]string{}}
	for i := range in.Programs {
		q := &in.Programs[i]
		rel, err := filepath.Rel(dir, q.Path)
		if err != nil {
			return p, err
		}
		q.Path = filepath.ToSlash(rel)
		if strings.EqualFold(filepath.Ext(q.Path), ".st") {
			p.Files[q.Path] = q.Source
		}
	}
	p.Write = func(files map[string]string) (*importer.Written, error) {
		in := in
		in.Programs = slices.Clone(in.Programs)
		for i, q := range in.Programs {
			if s, ok := files[q.Path]; ok {
				in.Programs[i].Source = s
			}
		}
		out, diags, err := swriter.Write(in)
		if err != nil {
			return nil, err
		}
		if len(diags) > 0 {
			return nil, errors.New(diags[0].String())
		}
		blocks, from := map[string][]byte{}, map[string]importer.Source{}
		for _, f := range out.Files {
			blocks[f.Path], from[f.Path] = f.Data, importer.Source(out.Sources[f.Path])
		}
		return importer.Read(blocks, from)
	}
	return p, nil
}

// siemensPullPlan is what a pull that writes would do.
type siemensPullPlan struct {
	items []pullItem
	// files are the project files that change, with their new text.
	files map[string]string
	// pulled is what the two sides now hold; noted, that it is news.
	pulled siemensPulled
	noted  bool
}

func (p siemensPullPlan) stopped() bool {
	return slices.ContainsFunc(p.items, func(i pullItem) bool { return i.Verdict == siemensStopped })
}

// planSiemensPull decides, for each block, who changed it since the two
// sides last agreed (the last pull's note, else the last deploy), and makes
// the project's new ST for what only the CPU changed. All or nothing: with
// one block STOPPED no file changes. Nothing is written here.
func planSiemensPull(proj importer.Project, deployed, cpu map[string][]byte, had siemensPulled) (siemensPullPlan, error) {
	plan := siemensPullPlan{files: map[string]string{}, pulled: had}
	written, err := proj.Write(proj.Files)
	if err != nil {
		return plan, err
	}
	was, _ := siemensObjects(deployed)
	now, _ := siemensObjects(cpu)
	at := map[importer.Key]int{} // the item of a block
	var take []importer.Key
	theirs := map[importer.Key]*scl.Block{}
	seen := map[importer.Key]bool{}
	agreed := map[string]siemensPulledPair{}
	for _, it := range compareSiemensExports(proj.Prefix, deployed, cpu) {
		k := siemensObject{it.Kind == siemensTypeKind || it.Kind == "type", it.Name}
		at[k.key()] = len(plan.items)
		seen[k.key()] = true
		if it.Verdict == siemensOutside || it.Verdict == siemensStopped {
			plan.items = append(plan.items, it)
			continue
		}
		var d, c *scl.Block // both read, or the verdict were STOPPED
		if x := was[k]; x != nil {
			if d, err = scl.ReadXML(x); err != nil {
				return plan, err
			}
		}
		if x := now[k]; x != nil {
			if c, err = scl.ReadXML(x); err != nil {
				return plan, err
			}
		}
		w := written.Blocks[k.key()]
		note, noted := had.Blocks[k.record()]
		cpuSame := it.Verdict == siemensSame
		ours := d == nil && w == nil || d != nil && w != nil && sameSiemensBlock(d, w, proj.Prefix)
		if noted {
			cpuSame = c != nil && siemensExportSum(now[k]) == note.CPU
			ours = w != nil && importer.Sum(w, proj.Prefix) == note.Project
		}
		agree := c == nil && w == nil
		var forms []importer.Note
		if c != nil && w != nil {
			n, stop := importer.Same(c, w, proj.Prefix)
			agree, forms = stop == nil, n
		}
		change := it.Details
		it.Details = []string{}
		stop := func(why string) {
			it.Verdict, it.Details = siemensStopped, append([]string{why}, change...)
		}
		switch {
		case cpuSame && (ours || agree):
			it.Verdict = siemensSame
		case cpuSame:
			it.Verdict, it.Details = siemensKept, []string{"changed in the project only; the CPU has what the last deploy or pull left"}
			if noted {
				it.Details = append(it.Details, "a pull has found or made both sides agree before: to take the CPU's side after all, remove this block from "+siemensPulledName)
			}
		case c != nil && d != nil && !sameExport(was[k], now[k]) && beyondSCL(c, d):
			stop("changed on the CPU in what the project's ST does not say: compare in TIA Portal")
		case agree && (c == nil || len(sclComments(c)) == 0):
			it.Verdict, it.Details = siemensSame, []string{"changed on the CPU, and the project says the same"}
			for _, n := range forms {
				it.Details = append(it.Details, "taken for the same, "+n.String())
			}
			if c != nil { // from here on, who changes it is told from this
				agreed[k.record()] = siemensPulledPair{siemensExportSum(now[k]), importer.Sum(w, proj.Prefix)}
			}
		case !ours && !agree:
			stop("changed on the CPU and in the project since the last deploy or pull: make one of them as it was, or bring the CPU's change in by hand")
		default:
			it.Verdict, it.Details = siemensChanged, change // until it is taken
			take = append(take, k.key())
			theirs[k.key()] = c
		}
		plan.items = append(plan.items, it)
	}
	for k, w := range written.Blocks {
		if !seen[k] {
			plan.items = append(plan.items, pullItem{strings.ToLower(string(w.Kind)), k.Name, siemensKept, []string{"new in the project; the CPU does not have it"}})
		}
	}
	slices.SortStableFunc(plan.items, func(a, b pullItem) int { return strings.Compare(a.Name, b.Name) })
	for i, it := range plan.items {
		at[importer.Key{Type: it.Kind == siemensTypeKind || it.Kind == "type", Name: it.Name}] = i
	}
	if plan.stopped() {
		return plan, nil
	}
	pulled := maps.Clone(had.Blocks)
	maps.Copy(pulled, agreed)
	if len(take) == 0 {
		plan.pulled.Blocks, plan.noted = pulled, len(agreed) > 0
		return plan, nil
	}

	got, err := importer.Pull(proj, take, theirs)
	if err != nil {
		var s *importer.Stop
		if !errors.As(err, &s) {
			return plan, err
		}
		i := at[take[0]]
		for k, j := range at {
			if s.Block != "" && k.Name == s.Block {
				i = j
			}
		}
		it := &plan.items[i]
		if it.Verdict != siemensChanged {
			it.Details = nil
		}
		why := []string{s.Error()}
		if s.Block == proj.Prefix+proj.Tags {
			d, _ := scl.ReadXML(was[siemensObject{false, s.Block}])
			why = append(why, siemensTagLines(theirs[importer.Key{Name: s.Block}], d)...)
		}
		it.Verdict, it.Details = siemensStopped, append(why, it.Details...)
		return plan, nil
	}
	plan.files = got.Files
	plan.pulled.Blocks, plan.noted = pulled, true
	for _, k := range take {
		it := &plan.items[at[k]]
		it.Verdict, it.Details = siemensTaken, append([]string{}, got.Did[k]...)
		if len(it.Details) == 0 {
			it.Verdict, it.Details = siemensSame, append(it.Details, "changed on the CPU, and the project says the same")
		}
		for _, n := range got.Notes[k] {
			it.Details = append(it.Details, "taken for the same, "+n.String())
		}
		it.Details = append(it.Details, got.Lost[k]...)
		o := siemensObject{k.Type, k.Name}
		plan.pulled.Blocks[o.record()] = siemensPulledPair{siemensExportSum(now[o]), importer.Sum(got.Written.Blocks[k], proj.Prefix)}
	}
	return plan, nil
}

// siemensTypeKind is a PLC data type's pullItem.Kind.
var siemensTypeKind = strings.ToLower(string(scl.DataType))

func sameSiemensBlock(a, w *scl.Block, prefix string) bool {
	_, stop := importer.Same(a, w, prefix)
	return stop == nil
}

func sclComments(b *scl.Block) []string {
	var out []string
	for _, t := range b.Body {
		if t.Kind == scl.Comment {
			out = append(out, t.Text)
		}
	}
	return out
}

// beyondSCL reports a change in what SCL source cannot say, an OB's cycle
// for one: the writer's block has no such thing to compare with.
func beyondSCL(cpu, deployed *scl.Block) bool {
	if len(scl.Diff(cpu, deployed)) == 0 {
		return true // the exports differ and the blocks do not
	}
	return cpu.Kind == scl.Organization && slices.ContainsFunc(cycleInfo, func(k string) bool { return cpu.Info[k] != deployed.Info[k] })
}

// siemensTagLines are the nautilus.yaml lines for the tags the CPU has new
// or with another start value: a pull never writes that file.
func siemensTagLines(cpu, deployed *scl.Block) []string {
	if cpu == nil || deployed == nil {
		return nil
	}
	starts := func(b *scl.Block) map[string]string {
		m := map[string]string{}
		for _, s := range b.Starts {
			m[s.Path] = s.Value
		}
		return m
	}
	had, start := map[string]bool{}, starts(cpu)
	was := starts(deployed)
	for _, s := range deployed.Sections {
		for _, m := range s.Members {
			had[m.Name] = true
		}
	}
	var out []string
	for _, s := range cpu.Sections {
		for _, m := range s.Members {
			v, now := start[m.Name]
			if had[m.Name] && v == was[m.Name] || len(m.Members) > 0 || strings.ContainsAny(m.Type, `"[`) {
				continue
			}
			line := "for nautilus.yaml, under tags: - {name: " + m.Name + ", type: " + m.Type
			if now {
				line += ", init: " + yamlInit(v)
			}
			if m.Retain {
				line += ", retain: true"
			}
			out = append(out, line+"}")
		}
	}
	return out
}

var sclDuration = regexp.MustCompile(`^(?:L?T|L?TIME)#`)

// yamlInit is a start value as nautilus.yaml writes it: 30s, true, 12.5.
func yamlInit(v string) string {
	if p := sclDuration.FindString(v); p != "" {
		return strings.ToLower(strings.ReplaceAll(v[len(p):], "_", ""))
	}
	if v == "TRUE" || v == "FALSE" {
		return strings.ToLower(v)
	}
	return v
}

// apply writes the plan's files and the note of what was pulled. Should one
// fail, those before it are put back.
func (p siemensPullPlan) apply(dir string, read map[string]string) (err error) {
	if !p.noted {
		return nil
	}
	note, err := json.MarshalIndent(p.pulled, "", "  ")
	if err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(p.files))
	for _, f := range names {
		raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(f)))
		if err != nil {
			return err
		}
		if string(raw) != read[f] {
			return fmt.Errorf("%s changed while the pull ran: nothing was written, pull again", f)
		}
	}
	var done []string
	defer func() {
		if err != nil {
			for _, f := range done {
				err = errors.Join(err, writeUnder(filepath.Join(dir, filepath.FromSlash(f)), []byte(read[f])))
			}
		}
	}()
	for _, f := range names {
		done = append(done, f)
		if err := writeUnder(filepath.Join(dir, filepath.FromSlash(f)), []byte(p.files[f])); err != nil {
			return err
		}
	}
	return writeUnder(filepath.Join(dir, siemensPulledName), append(note, '\n'))
}
