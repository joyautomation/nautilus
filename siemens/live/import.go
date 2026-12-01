// import.go is `naut siemens import`'s browse: it walks a CPU's variables
// over the Web API (PlcProgram.Browse only, read-only, one request at a
// time) and builds the siemens_manifest.yaml the driver reads.
//
// What the CPU can say decides the default scope (#1500 PR4, measured on
// one 1510SP FW 3.1): a top-level browse lists data blocks (datatype
// "datablock", with db_number) and tag-table tags (with area and address),
// and nothing tells an FB's instance DB from a global DB. Instance DBs are
// mostly internal state, so an import takes the tag-table tags by default
// and only the data blocks it is told to (Roots, or AllDBs), and lists
// every data block it saw so the next run can name them.
package live

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/siemens/webapi"
	"gopkg.in/yaml.v3"
)

// ImportOptions steer Import.
type ImportOptions struct {
	// Roots are the data blocks to import, by name (--root).
	Roots []string
	// AllDBs imports every data block. One that refuses to browse is
	// skipped with its reason, so a single protected block does not make
	// the whole CPU unimportable; a block named in Roots that refuses
	// fails the import.
	AllDBs bool
	// Patterns keep only the generated tag names matching one of these
	// globs; empty keeps every one.
	Patterns []string
	// Prefix is prepended to every tag name.
	Prefix string
	// Ident is applied last to every generated name: the CLI passes the
	// ST keyword escape. nil keeps the name.
	Ident func(string) string
	// Progress, when set, hears one line per data block browsed.
	Progress func(string)
}

// DB is one data block the CPU lists.
type DB struct {
	Name   string
	Number int
	// Members is the count of its top-level members; -1 when it refused
	// to browse (Refused says why).
	Members  int
	Refused  string
	Imported bool
}

// ImportResult is what Import found.
type ImportResult struct {
	Manifest Manifest
	// DBs are every data block on the CPU, by name.
	DBs []DB
	// TagTable is the count of tag-table tags the CPU lists.
	TagTable int
	// Skipped explains every variable browsed and not bound, one line
	// each, sorted.
	Skipped []string
	// Filtered counts the variables Patterns left out.
	Filtered int
}

// maxImportDepth bounds the walk below a data block or tag.
const maxImportDepth = 16

// Import browses the CPU and builds the manifest. It fails closed: any
// browse failure but an empty structure's answer and (under AllDBs) a
// data block that refuses ends the import with an error and no manifest,
// so a regenerated manifest never silently loses bindings.
func Import(ctx context.Context, c *webapi.Client, o ImportOptions) (ImportResult, error) {
	var res ImportResult
	top, err := c.Browse(ctx, "", false)
	if err != nil {
		return res, fmt.Errorf("browse the CPU's top level: %w", err)
	}
	wanted := map[string]bool{}
	for _, r := range o.Roots {
		wanted[r] = true
	}
	var found []found
	w := walker{ctx: ctx, c: c, skipped: &res.Skipped, found: &found}
	var tags []webapi.Var
	dbs := map[string]bool{}
	for _, v := range top {
		if isDataBlock(v) {
			dbs[v.Name] = true
			continue
		}
		tags = append(tags, v)
	}
	if missing := missingRoots(o.Roots, dbs); len(missing) > 0 {
		return res, fmt.Errorf("--root %s: the CPU has no data block so named; it has %s",
			strings.Join(missing, ", "), listNames(dbs))
	}
	res.TagTable = len(tags)
	for _, v := range tags {
		if err := w.member(nil, v, v.Area, 0); err != nil {
			return res, err
		}
	}
	for _, v := range top {
		if !isDataBlock(v) {
			continue
		}
		db := DB{Name: v.Name, Number: v.DBNumber, Imported: o.AllDBs || wanted[v.Name]}
		if o.Progress != nil && db.Imported {
			o.Progress("browsing data block " + v.Name)
		}
		sym, err := webapi.Symbol(v.Name)
		if err != nil {
			return res, err
		}
		members, err := c.Browse(ctx, sym, false)
		switch {
		case err == nil:
			db.Members = len(members)
		case webapi.Code(err) == webapi.CodeNotAStructure: // the CPU's answer for an empty block
			members = nil
		case refused(err) && !wanted[v.Name]:
			// Listed (or under AllDBs) but not named: a block that refuses
			// to browse is reported, not fatal.
			db.Members, db.Refused = -1, err.Error()
			if db.Imported {
				res.Skipped = append(res.Skipped, fmt.Sprintf("%s: the data block refused to browse: %v", v.Name, err))
				db.Imported = false
			}
		default:
			return res, fmt.Errorf("browse data block %s: %w", v.Name, err)
		}
		if db.Imported {
			for _, m := range members {
				if err := w.member([]string{v.Name}, m, "DB", 1); err != nil {
					return res, err
				}
			}
		}
		res.DBs = append(res.DBs, db)
	}
	sort.Slice(res.DBs, func(i, j int) bool { return res.DBs[i].Name < res.DBs[j].Name })

	m, filtered, err := bindings(found, o)
	if err != nil {
		return res, err
	}
	res.Manifest, res.Filtered = m, filtered
	sort.Strings(res.Skipped)
	if err := m.Validate(); err != nil {
		return res, fmt.Errorf("the generated manifest does not validate (a bug in the import): %w", err)
	}
	return res, nil
}

// isDataBlock reports a top-level entry that is a data block (measured:
// datatype "datablock"; a tag-table tag has an area).
func isDataBlock(v webapi.Var) bool { return strings.EqualFold(v.Datatype, "datablock") }

// refused is a CPU's no to one browse (a protected or missing block, no
// permission): the CPU answered. A busy or out-of-resources CPU, or no
// answer at all, is not a refusal: the import stops and says so.
func refused(err error) bool {
	switch webapi.Code(err) {
	case 0, webapi.CodeSystemIsBusy, webapi.CodeNoResources:
		return false
	}
	return true
}

func missingRoots(roots []string, dbs map[string]bool) []string {
	var out []string
	for _, r := range roots {
		if !dbs[r] {
			out = append(out, r)
		}
	}
	return out
}

func listNames(set map[string]bool) string {
	if len(set) == 0 {
		return "none"
	}
	names := make([]string, 0, len(set))
	for n := range set {
		names = append(names, n)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// found is one bindable variable.
type found struct {
	path   []string // from the top: DB, member, … or the tag-table tag
	symbol string
	typ    string
	desc   string
	area   string
}

type walker struct {
	ctx     context.Context
	c       *webapi.Client
	skipped *[]string
	found   *[]found
}

// member handles one browsed entry below parent (nil at the top level).
// area is where it lives: "DB" in a data block, else the tag-table tag's.
func (w walker) member(parent []string, v webapi.Var, area string, depth int) error {
	p := append(append([]string(nil), parent...), v.Name)
	where := strings.Join(p, ".")
	sym, err := webapi.Symbol(p[0], p[1:]...)
	if err != nil {
		*w.skipped = append(*w.skipped, fmt.Sprintf("%s: cannot be addressed: %v", where, err))
		return nil
	}
	switch {
	case len(v.ArrayDimensions) > 0:
		*w.skipped = append(*w.skipped, where+": arrays are not imported yet")
		return nil
	case v.HasChildren || strings.EqualFold(v.Datatype, "struct"):
		if depth >= maxImportDepth {
			*w.skipped = append(*w.skipped, fmt.Sprintf("%s: nested deeper than %d levels", where, maxImportDepth))
			return nil
		}
		children, err := w.c.Browse(w.ctx, sym, false)
		if err != nil {
			if !v.HasChildren && webapi.Code(err) == webapi.CodeNotAStructure {
				return nil // listed as a structure with no members: empty
			}
			return fmt.Errorf("browse %s: %w", sym, err)
		}
		for _, ch := range children {
			if err := w.member(p, ch, area, depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	t, ok := IECType(v.Datatype)
	if !ok {
		*w.skipped = append(*w.skipped, fmt.Sprintf("%s: type %s is not read by the driver yet", where, v.Datatype))
		return nil
	}
	f := found{path: p, symbol: sym, typ: t, area: area}
	if v.Address != "" {
		f.desc = "PLC tag " + v.Address
	}
	*w.found = append(*w.found, f)
	return nil
}

// bindings names the found variables and keeps those Patterns select. A
// collision (case folded, as ST names are) is an error: two variables
// silently sharing a tag is what a review must see.
func bindings(fs []found, o ImportOptions) (Manifest, int, error) {
	var m Manifest
	filtered := 0
	by := map[string]found{}
	for _, f := range fs {
		name := o.Prefix + TagName(f.path)
		if o.Ident != nil {
			name = o.Ident(name)
		}
		if len(o.Patterns) > 0 && !matchesAny(name, o.Patterns) {
			filtered++
			continue
		}
		key := strings.ToLower(name)
		if prev, dup := by[key]; dup {
			return m, 0, fmt.Errorf("tag name %s is generated for both %s and %s: leave one out with --tags, or rename one on the CPU",
				name, prev.symbol, f.symbol)
		}
		by[key] = f
		m.Tags = append(m.Tags, Tag{Name: name, Symbol: f.symbol, Type: f.typ, Area: f.area, Desc: f.desc})
	}
	sort.Slice(m.Tags, func(i, j int) bool { return m.Tags[i].Name < m.Tags[j].Name })
	return m, filtered, nil
}

// TagName is the nautilus name for a CPU variable's path from the top:
// its parts joined with "_", reduced to an identifier (ASCII letters,
// digits and single underscores, not starting with a digit). A double
// underscore never appears, so no generated name looks like a driver
// companion (<name>__Online).
func TagName(p []string) string {
	var b strings.Builder
	for i, seg := range p {
		if i > 0 {
			b.WriteByte('_')
		}
		for _, r := range seg {
			if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
		}
	}
	s := b.String()
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	s = strings.Trim(s, "_")
	if s == "" {
		return "_"
	}
	if s[0] >= '0' && s[0] <= '9' {
		s = "_" + s
	}
	return s
}

func matchesAny(name string, pats []string) bool {
	for _, p := range pats {
		if ok, _ := path.Match(p, name); ok {
			return true
		}
	}
	return false
}

// YAML renders the manifest with header lines as comments: one flow
// mapping per tag, by name, with only the keys that are set, so a
// regenerated file diffs line for line against the last.
func (m Manifest) YAML(header []string) ([]byte, error) {
	tags := append([]Tag(nil), m.Tags...)
	sort.Slice(tags, func(i, j int) bool { return tags[i].Name < tags[j].Name })
	seq := &yaml.Node{Kind: yaml.SequenceNode}
	str := func(s string) *yaml.Node { return &yaml.Node{Kind: yaml.ScalarNode, Value: s} }
	for _, t := range tags {
		mp := &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}
		add := func(k string, v *yaml.Node) { mp.Content = append(mp.Content, str(k), v) }
		add("name", str(t.Name))
		add("symbol", str(t.Symbol))
		add("type", str(t.Type))
		if t.Area != "" {
			add("area", str(t.Area))
		}
		if t.Writable {
			add("writable", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"})
		}
		if t.ScanClass != "" {
			add("scanclass", str(t.ScanClass))
		}
		if t.Desc != "" {
			add("desc", str(t.Desc))
		}
		seq.Content = append(seq.Content, mp)
	}
	doc := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{str("tags"), seq}}
	if len(tags) == 0 {
		seq.Style = yaml.FlowStyle
	}
	var b strings.Builder
	for _, h := range header {
		if h == "" {
			b.WriteString("#\n")
			continue
		}
		b.WriteString("# " + h + "\n")
	}
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}
