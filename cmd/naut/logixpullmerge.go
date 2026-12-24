package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/logix/diff"
	"github.com/joyautomation/nautilus/logix/importer"
	"github.com/joyautomation/nautilus/logix/pragma"
	"github.com/joyautomation/nautilus/logix/writer"
)

// pullMerges puts what changed on the controller into ladder files written
// by hand, rung by rung (mergeLadder): each of names whose merge can be made
// has its new text in files and what was done in did; one that cannot has
// why in failed. Nothing is written, and nothing is claimed: the caller
// compares the merged project with the upload.
type pullMerges struct {
	files  map[string][]byte
	did    map[string][]string
	failed map[string]string
}

func mergePulled(dir string, names []string, p *importer.Project, uf *l5x.File, upRaw []byte, local *project.Manifest) *pullMerges {
	out := &pullMerges{files: map[string][]byte{}, did: map[string][]string{}, failed: map[string]string{}}
	if len(names) == 0 {
		return out
	}
	settings, _ := logixSettingDiffs(dir, upRaw)
	for _, name := range names {
		text, did, err := mergePulledFile(dir, name, p, uf, local, settings)
		if err != nil {
			out.failed[name] = err.Error()
			continue
		}
		out.files[name], out.did[name] = []byte(text), did
	}
	return out
}

func mergePulledFile(dir, name string, p *importer.Project, uf *l5x.File, local *project.Manifest, settings []diff.SettingDiff) (string, []string, error) {
	if filepath.Ext(name) != ".ld" {
		return "", nil, fmt.Errorf("only a ladder file is merged rung by rung")
	}
	var rr *importer.RoutineResult
	for i := range p.RoutineResults {
		if p.RoutineResults[i].File == name {
			rr = &p.RoutineResults[i]
		}
	}
	if rr == nil {
		return "", nil, fmt.Errorf("it is no routine of the controller's")
	}
	if !rr.Complete {
		return "", nil, fmt.Errorf("the import does not carry all of the controller's routine")
	}
	lp, err := loadLogixProjectFile(dir, local, name, 0)
	if err != nil {
		return "", nil, err
	}
	wopts := logixWriterOptions(lp, rr.Program, rr.Routine, uf, &diff.Options{Refuse: map[string]string{}})
	written := func(src string) ([]writer.WrittenRung, error) {
		rungs, diags, err := writer.WrittenRungs(src, "", rr.Program, wopts.ProgramTags, wopts.Libs...)
		if err == nil && len(diags) > 0 {
			err = fmt.Errorf("%s", diags[0])
		}
		return rungs, err
	}
	// The presets the upload has at another value: the text of their rungs
	// is the same on both sides.
	var tuned []string
	for _, s := range settings {
		if strings.EqualFold(s.Routine, rr.Program+"/"+rr.Routine) {
			tuned = append(tuned, strings.ToLower(s.Name))
		}
	}
	return mergeLadder(lp.source, string(p.Files[name]), tuned, written)
}

// ladderRung is one rung of a file being merged.
type ladderRung struct {
	ld.RungSpan
	from    int    // the first line of the notes that are its comment, or Line
	comment string // as the controller has it
	key     string // what the writer makes of it; two rungs with one key are the same rung
}

func ladderRungs(src string, tuned []string, written func(string) ([]writer.WrittenRung, error)) (*ld.Model, []ladderRung, error) {
	m, err := ld.Graph(src)
	if err != nil {
		return nil, nil, err
	}
	made, err := written(src)
	if err != nil {
		return nil, nil, err
	}
	keys, comments := map[int]string{}, map[int]string{}
	for _, w := range made {
		if keys[w.Line] == "" {
			comments[w.Line] = w.Comment
		}
		keys[w.Line] += w.Comment + "\x00" + w.Text + "\x00"
	}
	graph := map[int]ld.Rung{}
	for _, r := range m.Rungs {
		graph[r.Line] = r
	}
	notes := map[int]int{}
	for _, c := range m.Comments {
		notes[c.EndLine+1] = c.Line
	}
	var out []ladderRung
	for _, sp := range ld.Rungs(src) {
		if sp.POU != "" {
			continue
		}
		r := ladderRung{RungSpan: sp, from: sp.Line, comment: comments[sp.Line], key: keys[sp.Line]}
		if r.key == "" {
			return nil, nil, fmt.Errorf("rung %s has no rung of its own on the controller", sp.Name)
		}
		if n := notes[sp.Line]; n > 0 {
			r.from = n
		}
		if tunedIn(graph[sp.Line].Elements, tuned) {
			r.key += "\x00its preset is another"
		}
		out = append(out, r)
	}
	return m, out, nil
}

// tunedIn says whether a block among els has one of the settings tuned
// ("program.tag.pre", in lower case).
func tunedIn(els []ld.Element, tuned []string) bool {
	for _, e := range els {
		if e.Kind == "fb" {
			for _, t := range tuned {
				t = strings.TrimSuffix(t, ".pre")
				if i := strings.ToLower(e.Inst); t == i || strings.HasSuffix(t, "."+i) {
					return true
				}
			}
		}
		for _, leg := range e.Legs {
			if tunedIn(leg, tuned) {
				return true
			}
		}
	}
	return false
}

// pairRungs is the longest run of pairs, in order on both sides, that same
// holds for.
func pairRungs(a, b []ladderRung, same func(x, y ladderRung) bool) [][2]int {
	n := make([][]int, len(a)+1)
	for i := range n {
		n[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			n[i][j] = max(n[i+1][j], n[i][j+1])
			if same(a[i], b[j]) {
				n[i][j] = max(n[i][j], n[i+1][j+1]+1)
			}
		}
	}
	var out [][2]int
	for i, j := 0, 0; i < len(a) && j < len(b); {
		switch {
		case same(a[i], b[j]) && n[i][j] == n[i+1][j+1]+1:
			out = append(out, [2]int{i, j})
			i, j = i+1, j+1
		case n[i+1][j] >= n[i][j+1]:
			i++
		default:
			j++
		}
	}
	return out
}

// lineEdit replaces lines from..to (1-based, inclusive) by text; to is
// from-1 for an insertion ahead of from.
type lineEdit struct {
	from, to int
	text     []string
}

// mergeLadder is mine, a ladder file written by hand, with the rungs that
// theirs, the import of the controller's routine, has otherwise. A rung the
// writer makes the same of on both sides keeps its text byte for byte; one
// that changed keeps its name, and its header when its comment is the same.
// did says what was done, a line a rung. The result is a proposal: the
// caller proves it against the controller.
func mergeLadder(mine, theirs string, tuned []string, written func(string) ([]writer.WrittenRung, error)) (merged string, did []string, err error) {
	mm, a, err := ladderRungs(mine, tuned, written)
	if err != nil {
		return "", nil, fmt.Errorf("the project's rungs do not compare: %w", err)
	}
	tm, b, err := ladderRungs(theirs, nil, written)
	if err != nil {
		return "", nil, fmt.Errorf("the controller's rungs do not compare: %w", err)
	}
	if len(a) == 0 {
		return "", nil, fmt.Errorf("it has no rung to merge into")
	}
	ml, tl := strings.Split(mine, "\n"), strings.Split(theirs, "\n")
	names := map[string]bool{}
	for _, r := range a {
		names[strings.ToLower(r.Name)] = true
	}
	var edits []lineEdit
	var used []string // the controller's text put in: what it names must be declared
	replace := func(m, t ladderRung) error {
		text, err := graftRung(ml, tl, m, t)
		if err != nil {
			return err
		}
		from := m.Line
		if m.comment != t.comment {
			from = m.from
		}
		edits = append(edits, lineEdit{from, m.EndLine, text})
		used = append(used, text...)
		what := "rung " + m.Name + " takes the controller's change"
		if strings.Contains(bodyOf(ml, m), "(*") || strings.Contains(bodyOf(ml, m), "//") {
			what += "; the comment inside it is dropped"
		}
		did = append(did, what)
		return nil
	}
	insert := func(at int, t ladderRung) {
		name := t.Name
		for i := 1; names[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s_%d", t.Name, i)
		}
		names[strings.ToLower(name)] = true
		text := renamedRung(tl, t, name)
		used = append(used, text...)
		if at < len(a) {
			edits = append(edits, lineEdit{a[at].from, a[at].from - 1, append(text, "")})
		} else {
			end := a[len(a)-1].EndLine
			edits = append(edits, lineEdit{end + 1, end, append([]string{""}, text...)})
		}
		did = append(did, "rung "+name+" is new on the controller")
	}
	gap := func(a0, a1, b0, b1 int) error {
		ga, gb := a[a0:a1], b[b0:b1]
		var pairs [][2]int
		if len(ga) == len(gb) {
			for i := range ga {
				pairs = append(pairs, [2]int{i, i})
			}
		} else {
			// Which rung is which: the one that kept its comment.
			pairs = pairRungs(ga, gb, func(x, y ladderRung) bool { return x.comment != "" && x.comment == y.comment })
		}
		i, j := 0, 0
		for _, pr := range append(pairs, [2]int{len(ga), len(gb)}) {
			for ; i < pr[0]; i++ {
				to := ga[i].EndLine
				// Up to the next rung; after the last one comes what is
				// inserted there.
				for a0+i < len(a)-1 && strings.TrimSpace(ml[to]) == "" {
					to++
				}
				edits = append(edits, lineEdit{ga[i].from, to, nil})
				did = append(did, "rung "+ga[i].Name+" is gone from the controller, and from here")
			}
			for ; j < pr[1]; j++ {
				insert(a0+pr[0], gb[j])
			}
			if pr[0] < len(ga) {
				if err := replace(ga[i], gb[j]); err != nil {
					return err
				}
				i, j = i+1, j+1
			}
		}
		return nil
	}
	i, j := 0, 0
	for _, pr := range append(pairRungs(a, b, func(x, y ladderRung) bool { return x.key == y.key }), [2]int{len(a), len(b)}) {
		if err := gap(i, pr[0], j, pr[1]); err != nil {
			return "", nil, err
		}
		i, j = pr[0]+1, pr[1]+1
	}
	if len(edits) == 0 {
		return "", nil, fmt.Errorf("its rungs are the controller's; what changed is elsewhere")
	}
	decls, added, err := mergeDecls(mm, tm, ml, tl, strings.Join(used, "\n"))
	if err != nil {
		return "", nil, err
	}
	return applyLineEdits(ml, append(decls, edits...)), append(did, added...), nil
}

// applyLineEdits makes the edits, which do not overlap. Those at one line go in
// in their order.
func applyLineEdits(lines []string, edits []lineEdit) string {
	sort.SliceStable(edits, func(i, j int) bool { return edits[i].from < edits[j].from })
	cr := strings.HasSuffix(lines[0], "\r")
	var out []string
	at := 1
	for _, e := range edits {
		out = append(out, lines[at-1:e.from-1]...)
		for _, l := range e.text {
			if cr && !strings.HasSuffix(l, "\r") {
				l += "\r"
			}
			out = append(out, l)
		}
		at = e.to + 1
	}
	return strings.Join(append(out, lines[at-1:]...), "\n")
}

// bodyOf is a rung's elements as written, what follows its header.
func bodyOf(lines []string, r ladderRung) string {
	first := lines[r.BodyLine-1]
	body := first[min(r.BodyCol-1, len(first)):]
	return strings.Join(append([]string{body}, lines[r.BodyLine:r.EndLine]...), "\n")
}

// graftRung is the controller's rung t in the place of the project's m.
func graftRung(ml, tl []string, m, t ladderRung) ([]string, error) {
	storage := pragma.EdgeRung(m.Comment)
	if storage == "" {
		storage = m.Name
	}
	edge := pragma.EdgeRung(t.Comment)
	plain := !strings.Contains(strings.ToLower(edgeRungOut.ReplaceAllString(t.Comment, "")), "@logix")
	if m.comment == t.comment && plain && (edge == "" || strings.EqualFold(edge, storage)) {
		head := append([]string{}, ml[m.Line-1:m.BodyLine]...)
		last := head[len(head)-1]
		head[len(head)-1] = strings.TrimRight(last[:min(m.BodyCol-1, len(last))], " \t\r")
		body := strings.Split(bodyOf(tl, t), "\n")
		if strings.TrimSpace(body[0]) == "" {
			body = body[1:]
		} else {
			body[0] = "    " + body[0]
		}
		return append(head, body...), nil
	}
	// The header is the controller's: one that says more than its comment
	// is not thrown away.
	for _, l := range ml[m.from-1 : m.BodyLine] {
		if lint.IsPragma(l) || strings.Contains(l, "@allow") || strings.Contains(l, "@logix") {
			return nil, fmt.Errorf("rung %s changed its comment on the controller, and here its comment has a setting (@allow, @logix) that would be lost", m.Name)
		}
	}
	name := m.Name
	if m.NameCol == 0 {
		name = t.Name
	}
	return renamedRung(tl, t, name), nil
}

var edgeRungOut = regexp.MustCompile(`(?i)\s*@logix\s+edge-rung\s+[A-Za-z_][A-Za-z0-9_]*`)

// renamedRung is the import's rung under another name, without the mark of
// the rung its edges are named for when that is the name.
func renamedRung(lines []string, r ladderRung, name string) []string {
	out := append([]string{}, lines[r.Line-1:r.EndLine]...)
	if r.NameCol > 0 {
		h := out[0]
		out[0] = h[:r.NameCol-1] + name + h[r.NameCol-1+len(r.Name):]
	}
	if strings.EqualFold(pragma.EdgeRung(r.Comment), name) {
		for i := 0; i <= r.BodyLine-r.Line; i++ {
			out[i] = strings.TrimRight(strings.Replace(edgeRungOut.ReplaceAllString(out[i], ""), "(* *)", "", 1), " \t")
		}
	}
	return out
}

// mergeDecls declares what the controller's rungs put in name and mine does
// not: as the import declares it, in mine's block of that kind.
func mergeDecls(mm, tm *ld.Model, ml, tl []string, used string) (edits []lineEdit, did []string, err error) {
	has, first := map[string]bool{}, map[string]int{}
	for _, v := range mm.Vars {
		if v.POU != "" {
			continue
		}
		has[strings.ToLower(v.Name)] = true
		if first[v.Section] == 0 {
			first[v.Section] = v.Line
		}
	}
	for _, v := range tm.Vars {
		if v.POU != "" || has[strings.ToLower(v.Name)] || !regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(v.Name)+`\b`).MatchString(used) {
			continue
		}
		at := first[v.Section]
		if at == 0 {
			if strings.EqualFold(v.Section, "VAR_EXTERNAL") {
				continue // the project does without: a tag resolves by its name
			}
			return nil, nil, fmt.Errorf("the controller's rungs use %s, a tag of its program that this file does not declare, and there is no VAR block to put it in", v.Name)
		}
		l := ml[at-1]
		indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		edits = append(edits, lineEdit{at, at - 1, []string{indent + strings.TrimSpace(tl[v.Line-1])}})
		if !strings.EqualFold(v.Section, "VAR_EXTERNAL") {
			did = append(did, "declares "+v.Name+", a tag of the controller's program")
		}
	}
	return edits, did, nil
}

// stagedProject is a copy of the project's source files with some replaced,
// for a comparison before anything is written.
func stagedProject(dir string, files map[string][]byte) (string, func(), error) {
	tmp, err := os.MkdirTemp("", "naut-pull-")
	if err != nil {
		return "", nil, err
	}
	done := func() { os.RemoveAll(tmp) }
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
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
		case ".yaml", ".yml", ".ld", ".st", ".fbd", ".l5x", ".json":
		default:
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		b, ok := files[filepath.ToSlash(rel)]
		if !ok {
			if b, err = os.ReadFile(p); err != nil {
				return err
			}
		}
		return writeUnder(filepath.Join(tmp, rel), b)
	})
	if err != nil {
		done()
		return "", nil, err
	}
	return tmp, done, nil
}
