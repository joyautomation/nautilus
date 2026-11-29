package main

// The parameter write-back for an instance's retained memory member
// (#1458 slice 6, one-struct-model §7): "P102.SpeedSP" is written into the
// instance's set:, never into the TYPE (that would change every instance).
// A set: value already there is replaced in place, as a tag's init is. A
// member whose initial value comes from the TYPE gets a set: entry on its
// instance: added to the instance's set: mapping, or a set: mapping added
// to the instance. Comments, layout and every other byte stay as they were,
// and the edited files must load and read back what was meant (the
// caller's check, and verifyMemberSets).

import (
	"bytes"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wiring"
)

// isMemberParam says whether a parameter's name is a path: an instance
// member, unless a tag is named so (a tag may have a dot in its name).
func isMemberParam(name string) bool { return strings.ContainsAny(name, ".[") }

// normMemberPath is a member path compared as the runtime compares it:
// names case-folded, indexes as plain numbers.
func normMemberPath(p string) string {
	var b strings.Builder
	for i, s := range ir.PathSegments(p) {
		if strings.HasPrefix(s, "[") {
			n, err := strconv.Atoi(strings.TrimSpace(strings.Trim(s, "[]")))
			if err != nil {
				b.WriteString(s)
				continue
			}
			fmt.Fprintf(&b, "[%d]", n)
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(ir.NameKey(s))
	}
	return b.String()
}

// instItem is one instance as a file writes it.
type instItem struct {
	file string
	node *yaml.Node
}

// memberPlanner finds instances in the manifest and the wiring files.
type memberPlanner struct {
	read     readFn
	manifest string
	files    []string // the manifest, then each wiring file
	raws     map[string][]byte
	items    map[string]instItem // by ir.NameKey of the instance name
	loadErr  error
	// inserts are the set: entries to add, per instance item, in order.
	inserts map[*yaml.Node][]string
	insOrd  []*yaml.Node
	insFile map[*yaml.Node]string
}

func newMemberPlanner(read readFn, manifest string, m *project.Manifest, raws map[string][]byte) *memberPlanner {
	mp := &memberPlanner{read: read, manifest: manifest, raws: raws, items: map[string]instItem{}, inserts: map[*yaml.Node][]string{}, insFile: map[*yaml.Node]string{}}
	mp.files = append([]string{manifest}, m.WiringFiles...)
	for i, p := range mp.files {
		p = filepath.ToSlash(filepath.Clean(p))
		mp.files[i] = p
		raw, ok := raws[p]
		if !ok {
			var err error
			if raw, err = read(p); err != nil {
				mp.loadErr = fmt.Errorf("wiring-files: %w", err)
				return mp
			}
			if err := oddBreaks(raw); err != nil {
				mp.loadErr = fmt.Errorf("%s: %w", p, err)
				return mp
			}
			raws[p] = raw
		}
		var doc yaml.Node
		if err := yaml.Unmarshal(raw, &doc); err != nil || len(doc.Content) == 0 {
			continue
		}
		_, seq := child(doc.Content[0], "instances")
		if seq == nil || seq.Kind != yaml.SequenceNode {
			continue
		}
		for _, item := range seq.Content {
			if _, nv := child(item, "name"); nv != nil {
				if _, dup := mp.items[ir.NameKey(nv.Value)]; !dup {
					mp.items[ir.NameKey(nv.Value)] = instItem{file: p, node: item}
				}
			}
		}
	}
	return mp
}

// plan is pr's edit: in place (file, off, end, text), queued as an insert
// (queued), already in the repo (done), or unwritable (why).
func (mp *memberPlanner) plan(pr runtime.Parameter) (file string, off, end int, text, line string, queued, done bool, why string) {
	if mp.loadErr != nil {
		return "", 0, 0, "", "", false, false, mp.loadErr.Error()
	}
	if pr.Manual != "" {
		return "", 0, 0, "", "", false, false, pr.Manual
	}
	root, segs := ir.SplitAddress(pr.Name)
	path := strings.TrimPrefix(strings.TrimPrefix(pr.Name, root), ".")
	if len(segs) == 0 {
		return "", 0, 0, "", "", false, false, "not a member path"
	}
	it, ok := mp.items[ir.NameKey(root)]
	if !ok {
		return "", 0, 0, "", "", false, false, "its instance " + root + " is not written in the manifest or a wiring file: change its set: by hand"
	}
	val, ok := renderParamInit("", pr.Value)
	if !ok {
		return "", 0, 0, "", "", false, false, fmt.Sprintf("its value %v cannot be written as a set: value", pr.Value)
	}
	if why := shapeWhy(it); why != "" {
		return "", 0, 0, "", "", false, false, why
	}
	_, set := child(it.node, "set")
	if set != nil {
		if set.Kind != yaml.MappingNode {
			return "", 0, 0, "", "", false, false, fmt.Sprintf("%s line %d: instance %s's set: is not a mapping to edit", it.file, set.Line, root)
		}
		if vn, whole := findSet(set, "", normMemberPath(path)); vn != nil {
			switch {
			case whole != "":
				return "", 0, 0, "", "", false, false, fmt.Sprintf("%s line %d: set: gives %s whole, so %s is not a value the edit can replace in place: edit it by hand", it.file, vn.Line, whole, path)
			case vn.Kind != yaml.ScalarNode || vn.Anchor != "" || vn.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) != 0:
				return "", 0, 0, "", "", false, false, fmt.Sprintf("%s line %d: its set: value is not a plain number or boolean the edit can replace in place", it.file, vn.Line)
			}
			switch vn.ShortTag() {
			case "!!int", "!!float", "!!bool":
			default:
				return "", 0, 0, "", "", false, false, fmt.Sprintf("%s line %d: its set: value %q is not a number or boolean", it.file, vn.Line, vn.Value)
			}
			var cur any
			if err := vn.Decode(&cur); err != nil {
				return "", 0, 0, "", "", false, false, fmt.Sprintf("%s line %d: its set: value %q does not read as a value", it.file, vn.Line, vn.Value)
			}
			if runtime.ParamValuesEqual(cur, pr.Value) {
				return "", 0, 0, "", "", false, true, ""
			}
			if !runtime.ParamValuesEqual(cur, pr.Init) && (pr.LastCommitted == nil || !runtime.ParamValuesEqual(cur, pr.LastCommitted)) {
				return "", 0, 0, "", "", false, false, fmt.Sprintf("%s line %d: the file's set: value is %s, not the %v this controller started with, so the repo moved since: bring it up to date, then redeploy", it.file, vn.Line, vn.Value, pr.Init)
			}
			text, _ := renderParamInit(vn.Value, pr.Value)
			o, ok := scalarOffset(mp.raws[it.file], vn)
			if !ok {
				return "", 0, 0, "", "", false, false, fmt.Sprintf("%s line %d: could not place the edit", it.file, vn.Line)
			}
			return it.file, o, o + len(vn.Value), text, fmt.Sprintf("%s: %s -> %s", pr.Name, vn.Value, text), false, false, ""
		}
	}
	// No set: value for it: its initial value is the TYPE's. Add one, if
	// the instance is written so that one can be placed.
	if _, err := insertSite(mp.raws[it.file], it.node); err != nil {
		return "", 0, 0, "", "", false, false, err.Error()
	}
	key := path
	if strings.Contains(key, "[") {
		key = strconv.Quote(key)
	}
	if _, ok := mp.inserts[it.node]; !ok {
		mp.insOrd = append(mp.insOrd, it.node)
		mp.insFile[it.node] = it.file
	}
	mp.inserts[it.node] = append(mp.inserts[it.node], key+": "+val)
	return it.file, 0, 0, "", fmt.Sprintf("%s: set: %s (was the TYPE's %v)", pr.Name, val, pr.Init), true, false, ""
}

// findSet finds the set: value for the member at want (normMemberPath) in
// a set: mapping, keys written nested or as paths. whole names the path a
// list sets whole when want lies inside it.
func findSet(m *yaml.Node, prefix, want string) (vn *yaml.Node, whole string) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i].Value, m.Content[i+1]
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		np := normMemberPath(p)
		switch {
		case np == want:
			return v, ""
		case v.Kind == yaml.MappingNode && strings.HasPrefix(want, np+"."):
			if f, w := findSet(v, p, want); f != nil {
				return f, w
			}
		case strings.HasPrefix(want, np+".") || strings.HasPrefix(want, np+"["):
			return v, p
		}
	}
	return nil, ""
}

// insertEdits renders the queued set: entries, one edit per instance.
// plan has already placed each (insertSite), so an error here is a bug.
func (mp *memberPlanner) insertEdits() (map[string][]paramEdit, error) {
	out := map[string][]paramEdit{}
	for _, item := range mp.insOrd {
		file := mp.insFile[item]
		raw := mp.raws[file]
		entries := mp.inserts[item]
		nl := "\n"
		if bytes.Contains(raw, []byte("\r\n")) {
			nl = "\r\n"
		}
		site, err := insertSite(raw, item)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		var text string
		switch site.how {
		case intoFlowSet:
			text = strings.Join(entries, ", ")
			switch {
			case site.comma:
				text = " " + text
			case site.nonEmpty:
				text = ", " + text
			}
		case intoBlockSet:
			var b strings.Builder
			for _, e := range entries {
				b.WriteString(site.ind + e + nl)
			}
			text = b.String()
		case newFlowSet:
			text = ", set: { " + strings.Join(entries, ", ") + " }"
			if site.comma {
				text = " set: { " + strings.Join(entries, ", ") + " }"
			}
		case newBlockSet:
			text = nl + site.ind + "set: { " + strings.Join(entries, ", ") + " }"
		}
		out[file] = append(out[file], paramEdit{site.off, site.off, text})
	}
	return out, nil
}

// How a set: entry is added to an instance.
const (
	intoFlowSet  = iota // set: { a: 1 } gets ", k: v" before its brace
	intoBlockSet        // a block set: gets a line before its first entry
	newFlowSet          // { name: P1, ... } gets ", set: { k: v }"
	newBlockSet         // a block item gets a set: line after its name: line
)

type site struct {
	how      int
	off      int
	ind      string
	nonEmpty bool
	comma    bool // a flow mapping that already ends in a comma ({ a: 1, })
}

// shapeWhy refuses an instance an edit must not touch: one built with an
// anchor, an alias or a merge key, where a change in one place shows in
// another.
func shapeWhy(it instItem) string {
	bad := func(n *yaml.Node) bool {
		if n == nil {
			return false
		}
		if n.Anchor != "" || n.Kind == yaml.AliasNode {
			return true
		}
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "<<" || n.Content[i+1].Kind == yaml.AliasNode {
				return true
			}
		}
		return false
	}
	_, set := child(it.node, "set")
	if bad(it.node) || bad(set) {
		return fmt.Sprintf("%s line %d: instance is written with an anchor, an alias or a merge key, which the edit does not touch: change its set: by hand", it.file, it.node.Line)
	}
	return ""
}

// insertSite is where a set: entry goes in an instance item, or why none
// can be placed.
func insertSite(raw []byte, item *yaml.Node) (site, error) {
	_, set := child(item, "set")
	_, name := child(item, "name")
	switch {
	case set != nil && set.Kind == yaml.MappingNode && set.Style&yaml.FlowStyle != 0:
		o, ok := flowCloseAfter(raw, set)
		if !ok {
			return site{}, fmt.Errorf("line %d: the instance's set: could not be read to add to it: add the value by hand", set.Line)
		}
		return site{how: intoFlowSet, off: o, nonEmpty: len(set.Content) > 0, comma: o > 0 && raw[o-1] == ','}, nil
	case set != nil && set.Kind == yaml.MappingNode && len(set.Content) > 0:
		o, ok := lineStart(raw, set.Content[0].Line)
		if !ok {
			return site{}, fmt.Errorf("line %d: could not place the set: edit", set.Line)
		}
		return site{how: intoBlockSet, off: o, ind: strings.Repeat(" ", set.Content[0].Column-1)}, nil
	case set != nil:
		return site{}, fmt.Errorf("line %d: the instance's set: is not a mapping the edit can add to: add the value by hand", set.Line)
	case item.Style&yaml.FlowStyle != 0:
		o, ok := flowCloseAfter(raw, item)
		if !ok {
			return site{}, fmt.Errorf("line %d: the instance could not be read to add set: to it: add it by hand", item.Line)
		}
		return site{how: newFlowSet, off: o, comma: o > 0 && raw[o-1] == ','}, nil
	case name != nil && name.Kind == yaml.ScalarNode && name.Style&(yaml.LiteralStyle|yaml.FoldedStyle) == 0 && len(item.Content) > 0 && item.Content[0].Line > 0:
		o, ok := lineEnd(raw, name.Line)
		if !ok {
			return site{}, fmt.Errorf("line %d: could not place the set: edit", name.Line)
		}
		return site{how: newBlockSet, off: o, ind: strings.Repeat(" ", item.Content[0].Column-1)}, nil
	}
	return site{}, fmt.Errorf("line %d: the instance is not written in a way the edit can add set: to: add it by hand", item.Line)
}

// paramEdit replaces raw[off:end] with text (an insert when off == end).
type paramEdit struct {
	off, end int
	text     string
}

// lineStart is the offset of line n (1-based).
func lineStart(raw []byte, n int) (int, bool) {
	off := 0
	for i := 1; i < n; i++ {
		j := bytes.IndexByte(raw[off:], '\n')
		if j < 0 {
			return 0, false
		}
		off += j + 1
	}
	return off, true
}

// lineEnd is the offset of line n's line ending (or the end of the file).
func lineEnd(raw []byte, n int) (int, bool) {
	off, ok := lineStart(raw, n)
	if !ok {
		return 0, false
	}
	j := bytes.IndexByte(raw[off:], '\n')
	if j < 0 {
		return len(raw), true
	}
	end := off + j
	if end > off && raw[end-1] == '\r' {
		end--
	}
	return end, true
}

// flowCloseAfter is where an entry goes in the flow mapping n: right after
// its last non-blank byte before the closing brace.
func flowCloseAfter(raw []byte, n *yaml.Node) (int, bool) {
	start, ok := lineStart(raw, n.Line)
	if !ok {
		return 0, false
	}
	// The column counts characters; walk them.
	off := start
	for col := 1; col < n.Column; col++ {
		if off >= len(raw) {
			return 0, false
		}
		_, size := decodeRune(raw[off:])
		off += size
	}
	if off >= len(raw) || raw[off] != '{' {
		return 0, false
	}
	depth, quote := 0, byte(0)
	for i := off; i < len(raw); i++ {
		c := raw[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#' && i > 0 && (raw[i-1] == ' ' || raw[i-1] == '\t'):
			j := bytes.IndexByte(raw[i:], '\n')
			if j < 0 {
				return 0, false
			}
			i += j
		case c == '{' || c == '[':
			depth++
		case c == '}' || c == ']':
			depth--
			if depth == 0 {
				k := i
				for k > off+1 && (raw[k-1] == ' ' || raw[k-1] == '\t' || raw[k-1] == '\n' || raw[k-1] == '\r') {
					k--
				}
				return k, true
			}
		}
	}
	return 0, false
}

// verifyMemberSets reads the edited files back and checks that each
// written member parameter's set: value is what was meant.
func verifyMemberSets(base fs.FS, manifest string, changed map[string][]byte, written map[string]any) error {
	var names []string // written holds member parameters only
	for n := range written {
		names = append(names, n)
	}
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	insts, err := fileInstances(base, manifest, changed)
	if err != nil {
		return err
	}
	for _, n := range names {
		got, found := memberSet(insts, n)
		if !found || !runtime.ParamValuesEqual(got, written[n]) {
			return fmt.Errorf("the edit of %s does not read back as %v (it reads %v), so nothing is written", n, written[n], got)
		}
	}
	return nil
}

// memberSet is the set: value the files give a member parameter (by full
// path, "P102.SpeedSP"); found is false when its instance gives none.
func memberSet(insts map[string]wiring.Instance, name string) (any, bool) {
	root, _ := ir.SplitAddress(name)
	in, ok := insts[ir.NameKey(root)]
	if !ok {
		return nil, false
	}
	return setValue(in.Set, "", normMemberPath(strings.TrimPrefix(strings.TrimPrefix(name, root), ".")))
}

// fileInstances are the instances the manifest and its wiring files
// declare, by ir.NameKey of the name, with changed files read as changed.
func fileInstances(base fs.FS, manifest string, changed map[string][]byte) (map[string]wiring.Instance, error) {
	m, err := project.ReadManifest(overlayRead{base: base, files: changed, name: manifest}, manifest)
	if err != nil {
		return nil, err
	}
	insts := map[string]wiring.Instance{}
	for _, in := range m.Instances {
		insts[ir.NameKey(in.Name)] = in
	}
	for _, p := range m.WiringFiles {
		p = filepath.ToSlash(filepath.Clean(p))
		raw, ok := changed[p]
		if !ok {
			if raw, err = fs.ReadFile(base, p); err != nil {
				return nil, err
			}
		}
		f, err := wiring.Decode(p, raw)
		if err != nil {
			return nil, err
		}
		for _, in := range f.Instances {
			if _, dup := insts[ir.NameKey(in.Name)]; !dup {
				insts[ir.NameKey(in.Name)] = in
			}
		}
	}
	return insts, nil
}

// setValue is the value a decoded set: gives the member at want.
func setValue(m map[string]any, prefix, want string) (any, bool) {
	for k, v := range m {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		np := normMemberPath(p)
		if np == want {
			return v, true
		}
		if sub, ok := v.(map[string]any); ok && strings.HasPrefix(want, np+".") {
			if got, ok := setValue(sub, p, want); ok {
				return got, true
			}
		}
	}
	return nil, false
}
