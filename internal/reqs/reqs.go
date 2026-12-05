// Package reqs is the requirements file (#1730, docs/design/requirements.md):
// requirements.yaml, the numbered statements of what a control system must
// do, and the trace from each one to the acceptance tests that cite it.
//
// A published language like internal/plant and internal/iolist: it reads and
// checks its own file and knows no plant, tag, alarm or test runner. The
// names it checks against (plant ids, tags, alarms, the tests and whether
// each is skipped) are resolved by the caller and handed in (Env).
package reqs

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// The verification methods (§1).
const (
	Test = "test" // an acceptance test cites it (the default)
	FAT  = "fat"  // checked by hand at FAT, as how: says
)

// Kinds are the values of kind:, the spec's groups. general is the default.
var Kinds = []string{"mode", "sequence", "interlock", "alarm", "setpoint", "control", "general"}

// File is one requirements.yaml.
type File struct {
	Name string
	Reqs []*Req

	byID     map[string]*Req
	children map[string][]*Req // live children by parent ID
}

// Req is one requirement.
type Req struct {
	ID         string
	Title      string
	Text       string
	Kind       string
	Equipment  []string
	Area       []string
	Tags       []string
	Alarms     []string
	Verify     string // as given; "" is test
	How        string
	Doc        string
	Unverified bool
	Dropped    string
	Allow      map[string]string
	Line       int

	given map[string]int // the keys given, with their lines
}

// Live is a requirement that is not dropped.
func (r *Req) Live() bool { return r.Dropped == "" }

// Method is the requirement's verification method: test or fat.
func (r *Req) Method() string {
	if r.Verify == "" {
		return Test
	}
	return r.Verify
}

// Find is the requirement with the ID, exactly as written.
func (f *File) Find(id string) *Req { return f.byID[id] }

// Children are the live requirements directly under id, in file order.
func (f *File) Children(id string) []*Req { return f.children[id] }

// Leaf is a live requirement with no live children (§1: a parent whose
// children are all dropped is a leaf again).
func (f *File) Leaf(r *Req) bool { return r.Live() && len(f.children[r.ID]) == 0 }

// Parent is the ID of the requirement r's ID sits under ("R3" for "R3.1"),
// or "" for a top-level one.
func Parent(id string) string {
	if i := strings.LastIndexByte(id, '.'); i > 0 {
		return id[:i]
	}
	return ""
}

// Effective is r with kind, equipment, area and doc inherited from its
// parents where it gives none (§1). verify and allow are never inherited.
func (f *File) Effective(r *Req) Req {
	out := *r
	for p := f.byID[Parent(r.ID)]; p != nil; p = f.byID[Parent(p.ID)] {
		if out.Kind == "" {
			out.Kind = p.Kind
		}
		if out.Equipment == nil {
			out.Equipment = p.Equipment
		}
		if out.Area == nil {
			out.Area = p.Area
		}
		if out.Doc == "" {
			out.Doc = p.Doc
		}
	}
	if out.Kind == "" {
		out.Kind = "general"
	}
	return out
}

// idRe is a requirement ID (§2): R<n> or R<n>.<m>, decimal from 1, no
// leading zero. tools/agents-eval scores by the same pattern (Cited).
var idRe = regexp.MustCompile(`^R[1-9][0-9]*(\.[1-9][0-9]*)?$`)

// looseRe is what a test name's leading word that was meant as an ID looks
// like (§3): any case, any depth, leading zeros, anything stuck on the end
// ("R4.1:", "R4.1+", "R2-D2").
var looseRe = regexp.MustCompile(`^[Rr][0-9]+(\.[0-9]+)*\S*$`)

// IDPattern is the ID shape, for a schema or a message.
const IDPattern = `^R[1-9][0-9]*(\.[1-9][0-9]*)?$`

// Valid reports whether id has the shape of a requirement ID.
func Valid(id string) bool { return idRe.MatchString(id) }

// Cited is the requirement IDs a test name cites: the words of its leading
// run that have the ID shape. "R5.2 R9 Auto pumps stay stopped" cites R5.2
// and R9; "R3 then R4" cites R3. A word that nearly has the shape
// ("R4.1:") cites nothing and does not end the run (NearMisses names it).
// An ID given twice is cited once.
func Cited(name string) []string {
	ids, _ := leading(name)
	return ids
}

// NearMisses are the words of a test name's leading run that look like an
// ID but do not have its shape ("R4.1:", "r4.1", "R01", "R1.2.3").
func NearMisses(name string) []string {
	_, near := leading(name)
	return near
}

func leading(name string) (ids, near []string) {
	for _, w := range strings.Fields(name) {
		switch {
		case idRe.MatchString(w):
			if !slices.Contains(ids, w) {
				ids = append(ids, w)
			}
		case looseRe.MatchString(w):
			near = append(near, w)
		default:
			return ids, near
		}
	}
	return ids, near
}

// meant is the ID a near miss was probably meant as ("r04.1:" -> "R4.1"),
// or "" when it has more than two levels.
func meant(w string) string {
	w = strings.TrimRightFunc(w, func(c rune) bool { return !(c >= '0' && c <= '9') })
	parts := strings.Split(strings.TrimLeft(w, "Rr"), ".")
	for i, p := range parts {
		p = strings.TrimLeft(p, "0")
		if p == "" {
			return ""
		}
		parts[i] = p
	}
	id := "R" + strings.Join(parts, ".")
	if !Valid(id) {
		return ""
	}
	return id
}

// Problem is one thing wrong, with where, and its rule's ID.
type Problem struct {
	File string
	Line int
	ID   string
	Msg  string
}

func (p Problem) Error() string {
	var b strings.Builder
	if p.File != "" {
		b.WriteString(p.File)
		if p.Line > 0 {
			fmt.Fprintf(&b, ":%d", p.Line)
		}
		b.WriteString(": ")
	}
	b.WriteString(p.ID + ": " + p.Msg)
	return b.String()
}

// Rule is one of the file's rule IDs (§4).
type Rule struct {
	ID string
	// Warning: a requirement's allow: may silence it, with a reason. Every
	// other ID is an error, and an error is never silenced.
	Warning bool
	// Disable: check.disable may switch it off project-wide. REQ005 may
	// not: a project-wide switch would hide every gap.
	Disable bool
	Rule    string
	Fix     string
}

// Rules are the requirements file's rule IDs: the one table naut check's
// pinned ID list, allow:, check.disable and the editor's schema read.
var Rules = []Rule{
	{ID: "REQ001", Rule: "the file's shape: a key, an ID, a parent, text, verify:/how:, allow: or a dropped requirement",
		Fix: "fix the requirement as the message says"},
	{ID: "REQ002", Rule: "equipment: or area: is not a plant id, or no plant: is named",
		Fix: "name a plant.yaml equipment or area id, or leave equipment:/area: out"},
	{ID: "REQ003", Rule: "tags: names a tag that is not declared, or alarms: an alarm that does not exist",
		Fix: "declare the tag or alarm, or correct the name"},
	{ID: "REQ004", Rule: "a test cites a requirement that does not exist, was dropped, or has children",
		Fix: "start the test's name with a leaf requirement's ID, or rename the test so its first word is not an ID"},
	{ID: "REQ005", Warning: true, Rule: "a requirement to be verified by test that no test covers",
		Fix: "write a test whose name starts with the ID, or give the requirement verify: fat and how:, or allow: { REQ005: \"<reason>\" } on it"},
	{ID: "REQ006", Warning: true, Disable: true, Rule: "an unverified requirement",
		Fix: "check the requirement against its source and remove unverified:"},
	{ID: "REQ007", Rule: "a test name that nearly cites a requirement",
		Fix: "write each ID as R<n> or R<n>.<m>, separated by spaces, with nothing stuck to it"},
	{ID: "REQ008", Rule: "a test file that does not load, so coverage cannot be worked out",
		Fix: "fix the test file so it loads (naut test names the problem)"},
}

// Warnings are the IDs allow: may silence, from Rules.
var Warnings = ruleIDs(func(r Rule) bool { return r.Warning })

// Disableable are the IDs check.disable may switch off, from Rules.
var Disableable = ruleIDs(func(r Rule) bool { return r.Disable })

func ruleIDs(keep func(Rule) bool) []string {
	var out []string
	for _, r := range Rules {
		if keep(r) {
			out = append(out, r.ID)
		}
	}
	return out
}

// IsWarning reports whether the rule id is a warning.
func IsWarning(id string) bool { return contains(Warnings, id) }

// FixOf is the rule's fix hint.
func FixOf(id string) string {
	for _, r := range Rules {
		if r.ID == id {
			return r.Fix
		}
	}
	return ""
}

// The file's own keys.
var (
	fileKeys = []string{"requirements"}
	reqKeys  = []string{"id", "title", "text", "kind", "equipment", "area", "tags", "alarms",
		"verify", "how", "doc", "unverified", "dropped", "allow"}
)

// Keys are the file's own keys (file, requirement), copied, for the
// editor's schema test.
func Keys() map[string][]string {
	return map[string][]string{
		"file":        append([]string(nil), fileKeys...),
		"requirement": append([]string(nil), reqKeys...),
	}
}

// Decode reads a requirements.yaml. Problems of the file's shape (REQ001)
// are returned with the file; a file that is not YAML at all is nil.
func Decode(name string, raw []byte) (*File, []Problem) {
	f := &File{Name: name}
	d := &decoder{file: name}
	var root yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(raw)).Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			f.index()
			return f, nil
		}
		return nil, []Problem{{File: name, ID: "REQ001", Msg: err.Error()}}
	}
	doc := &root
	if doc.Kind == yaml.DocumentNode && len(doc.Content) > 0 {
		doc = doc.Content[0]
	}
	if doc.Kind != yaml.MappingNode {
		return nil, []Problem{{File: name, Line: doc.Line, ID: "REQ001", Msg: "a requirements file is a mapping with requirements:"}}
	}
	d.mapping(doc, "the file", fileKeys, func(k string, n *yaml.Node) {
		if n.Kind != yaml.SequenceNode {
			if !(n.Kind == yaml.ScalarNode && n.Tag == "!!null") {
				d.add(n.Line, "requirements: is a list")
			}
			return
		}
		for _, item := range n.Content {
			f.Reqs = append(f.Reqs, d.req(item))
		}
	})
	f.index()
	return f, d.probs
}

func (f *File) index() {
	f.byID = map[string]*Req{}
	f.children = map[string][]*Req{}
	for _, r := range f.Reqs {
		if r.ID == "" {
			continue
		}
		if _, dup := f.byID[r.ID]; !dup {
			f.byID[r.ID] = r
		}
	}
	for _, r := range f.Reqs {
		if p := Parent(r.ID); p != "" && r.Live() && f.byID[r.ID] == r {
			f.children[p] = append(f.children[p], r)
		}
	}
}

type decoder struct {
	file  string
	probs []Problem
}

func (d *decoder) add(line int, format string, a ...any) {
	d.probs = append(d.probs, Problem{File: d.file, Line: line, ID: "REQ001", Msg: fmt.Sprintf(format, a...)})
}

// mapping walks a mapping node: each own key goes to on, anything else is
// an unknown key with a did-you-mean.
func (d *decoder) mapping(n *yaml.Node, where string, own []string, on func(k string, v *yaml.Node)) {
	if n.Kind != yaml.MappingNode {
		d.add(n.Line, "%s is a mapping of keys", where)
		return
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		kn, vn := n.Content[i], n.Content[i+1]
		k := kn.Value
		switch {
		case seen[k]:
			d.add(kn.Line, "%s: %s is given twice", where, k)
		case contains(own, k):
			seen[k] = true
			on(k, vn)
		default:
			d.add(kn.Line, "%s: unknown key %q%s (it takes %s)", where, k, nearest(k, own), strings.Join(sorted(own), ", "))
		}
	}
}

func (d *decoder) req(n *yaml.Node) *Req {
	r := &Req{Line: n.Line, given: map[string]int{}}
	where := fmt.Sprintf("requirement at line %d", n.Line)
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if n.Content[i].Value == "id" && n.Content[i+1].Kind == yaml.ScalarNode {
				where = "requirement " + strings.TrimSpace(n.Content[i+1].Value)
			}
		}
	}
	d.mapping(n, where, reqKeys, func(k string, v *yaml.Node) {
		r.given[k] = v.Line
		switch k {
		case "id":
			r.ID = d.str(v, where, k)
		case "title":
			r.Title = d.str(v, where, k)
		case "text":
			if v.Tag != "!!null" { // no value: check says it needs text
				r.Text = d.str(v, where, k)
			}
		case "kind":
			r.Kind = d.str(v, where, k)
		case "equipment":
			r.Equipment = d.list(v, where, k)
		case "area":
			r.Area = d.list(v, where, k)
		case "tags":
			r.Tags = d.list(v, where, k)
		case "alarms":
			r.Alarms = d.list(v, where, k)
		case "verify":
			r.Verify = d.str(v, where, k)
		case "how":
			r.How = d.str(v, where, k)
		case "doc":
			r.Doc = d.str(v, where, k)
		case "unverified":
			if v.Kind != yaml.ScalarNode || (v.Value != "true" && v.Value != "false") {
				d.add(v.Line, "%s: unverified is true or false", where)
			}
			r.Unverified = v.Value == "true"
		case "dropped":
			if v.Tag != "!!null" {
				r.Dropped = d.str(v, where, k)
			}
			if r.Dropped == "" && (v.Tag == "!!null" || v.Kind == yaml.ScalarNode) {
				d.add(v.Line, "%s: dropped: gives the reason it was dropped", where)
			}
		case "allow":
			r.Allow = d.allow(v, where)
		}
	})
	return r
}

func (d *decoder) str(n *yaml.Node, where, k string) string {
	if n.Kind != yaml.ScalarNode || n.Tag == "!!null" {
		d.add(n.Line, "%s: %s is a single value", where, k)
		return ""
	}
	return strings.TrimSpace(n.Value)
}

// list is one value or a list of them.
func (d *decoder) list(n *yaml.Node, where, k string) []string {
	if n.Kind == yaml.ScalarNode && n.Tag != "!!null" {
		return []string{strings.TrimSpace(n.Value)}
	}
	if n.Kind != yaml.SequenceNode {
		d.add(n.Line, "%s: %s is a name or a list of names", where, k)
		return nil
	}
	out := []string{}
	for _, c := range n.Content {
		if c.Kind != yaml.ScalarNode || c.Tag == "!!null" || strings.TrimSpace(c.Value) == "" {
			d.add(c.Line, "%s: %s is a list of names", where, k)
			continue
		}
		out = append(out, strings.TrimSpace(c.Value))
	}
	return out
}

func (d *decoder) allow(n *yaml.Node, where string) map[string]string {
	if n.Kind != yaml.MappingNode {
		d.add(n.Line, "%s: allow: is a mapping of a warning ID to the reason it does not apply", where)
		return nil
	}
	out := map[string]string{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		// A reason is text: a null or a list is no reason.
		reason := ""
		if v := n.Content[i+1]; v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
			reason = strings.TrimSpace(v.Value)
		}
		id := strings.ToUpper(strings.TrimSpace(n.Content[i].Value))
		switch {
		case !contains(Warnings, id):
			d.add(n.Content[i].Line, "%s: allow: %s is not a warning a requirement may silence (%s; an error never is)", where, n.Content[i].Value, strings.Join(Warnings, ", "))
		case reason == "":
			d.add(n.Content[i].Line, "%s: allow: %s needs the reason it does not apply", where, id)
		default:
			out[id] = reason
		}
	}
	return out
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}

// nearest is " (did you mean X?)" for the known name one or two edits from
// k, case aside, or "".
func nearest(k string, known []string) string {
	best, bestD := "", 3
	for _, c := range known {
		if dist := editDistance(strings.ToLower(k), strings.ToLower(c)); dist < bestD {
			best, bestD = c, dist
		}
	}
	if best == "" {
		return ""
	}
	return " (did you mean " + best + "?)"
}

func editDistance(a, b string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(b)]
}
