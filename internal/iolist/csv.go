package iolist

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// The CSV round trip (design §8). The YAML file is the source; the CSV is
// its table view for people who work in a spreadsheet. A column is a row
// key. A cell of a text key (signal, at, tag, kind, type, unit, instrument,
// desc, doc) is the text as it stands; a cell of any other key (range, raw,
// scale, offset, init, fail, monitor, unverified, spare, allow, a driver's
// address column) is YAML, so `[0, 100]` is a range and `{ IO010: "why" }`
// an allow. An empty cell is a key not given.

var textKeys = []string{"signal", "at", "tag", "kind", "type", "unit", "instrument", "desc", "doc"}

// Binding says what a change to the column does at the next deploy: "" for
// none, "rebinds" for the key that decides where a signal lands or what it
// is called, "rescales" for the ones that decide its numbers, and
// "changes the fail state" and "changes the first value" for the two that
// decide what it does with no I/O.
func Binding(key string, v Vocab) string {
	switch key {
	case "at", "kind", "tag", "type":
		return "rebinds"
	case "range", "raw", "scale", "offset":
		return "rescales"
	case "fail":
		return "changes the fail state"
	case "init":
		return "changes the first value"
	}
	if contains(v.Row, key) {
		return "rebinds"
	}
	return ""
}

// CSVColumns are the export's columns: the signal keys in their order, then
// the driver's address columns the vocabulary names.
func CSVColumns(v Vocab) []string {
	return append(append([]string(nil), signalKeys...), v.Row...)
}

func rootDoc(raw []byte) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.NewDecoder(bytes.NewReader(raw)).Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}, nil
		}
		return nil, err
	}
	if root.Kind != yaml.DocumentNode || len(root.Content) == 0 || root.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("the file is not a mapping with modules: and signals:")
	}
	return &root, nil
}

// section is the value of a top-level key, nil when absent.
func section(doc *yaml.Node, key string) (*yaml.Node, int) {
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1], i
		}
	}
	return nil, -1
}

func get(m *yaml.Node, key string) (*yaml.Node, int) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1], i
		}
	}
	return nil, -1
}

// flow is a node as one line of YAML, the form of a non-text cell.
func flow(n *yaml.Node) string {
	if n.Kind == yaml.ScalarNode {
		return n.Value
	}
	c := cloneFlow(n)
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(c); err != nil {
		return ""
	}
	e.Close()
	return strings.TrimSpace(b.String())
}

func cloneFlow(n *yaml.Node) *yaml.Node {
	c := *n
	c.HeadComment, c.LineComment, c.FootComment = "", "", ""
	if n.Kind == yaml.SequenceNode || n.Kind == yaml.MappingNode {
		c.Style |= yaml.FlowStyle
	}
	c.Content = make([]*yaml.Node, len(n.Content))
	for i, k := range n.Content {
		c.Content[i] = cloneFlow(k)
	}
	return &c
}

// cell is the node as a cell of the column key.
func cell(n *yaml.Node, key string) string {
	if n == nil {
		return ""
	}
	return flow(n)
}

// canon is a cell in a form that equal values share.
func canon(key, text string) string {
	if text == "" || contains(textKeys, key) {
		return text
	}
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(text), &n); err != nil || len(n.Content) == 0 {
		return text
	}
	if v := n.Content[0]; v.Kind == yaml.ScalarNode && v.Tag != "!!str" {
		// TRUE and true, 0.010 and 0.01 are one value.
		var x any
		if v.Decode(&x) == nil && x != nil {
			return fmt.Sprintf("%T:%v", x, x)
		}
	}
	return flow(n.Content[0])
}

// ExportCSV writes the file's signals as CSV: one row per signal, one
// column per CSVColumns key.
func ExportCSV(raw []byte, v Vocab) ([]byte, error) {
	doc, err := rootDoc(raw)
	if err != nil {
		return nil, err
	}
	cols := CSVColumns(v)
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.Write(cols)
	if sig, _ := section(doc, "signals"); sig != nil {
		for _, row := range sig.Content {
			if row.Kind != yaml.MappingNode {
				continue
			}
			rec := make([]string, len(cols))
			for i, k := range cols {
				n, _ := get(row, k)
				rec[i] = cell(n, k)
			}
			w.Write(rec)
		}
	}
	w.Flush()
	return b.Bytes(), w.Error()
}

// moduleColumns are the modules' columns; groups is YAML, since it nests.
var moduleColumns = []string{"id", "driver", "desc", "doc", "part", "slot", "kind", "channels", "alias"}

// ExportModulesCSV writes the file's modules as CSV: the keys every module
// has, then the connection keys any module gives (endpoint, unit-id, …),
// then groups as one YAML cell. It is for reading; import takes signals.
func ExportModulesCSV(raw []byte) ([]byte, error) {
	doc, err := rootDoc(raw)
	if err != nil {
		return nil, err
	}
	mods, _ := section(doc, "modules")
	var rows []*yaml.Node
	extra := map[string]bool{}
	if mods != nil {
		for _, m := range mods.Content {
			if m.Kind != yaml.MappingNode {
				continue
			}
			rows = append(rows, m)
			for i := 0; i+1 < len(m.Content); i += 2 {
				if k := m.Content[i].Value; k != "groups" && !contains(moduleColumns, k) {
					extra[k] = true
				}
			}
		}
	}
	var more []string
	for k := range extra {
		more = append(more, k)
	}
	sort.Strings(more)
	cols := append(append(append([]string(nil), moduleColumns...), more...), "groups")
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.Write(cols)
	for _, m := range rows {
		rec := make([]string, len(cols))
		for i, k := range cols {
			n, _ := get(m, k)
			rec[i] = cell(n, k)
		}
		w.Write(rec)
	}
	w.Flush()
	return b.Bytes(), w.Error()
}

// Field is one key of a row that an import changes.
type Field struct {
	Key, Old, New string
	// Binding is Binding(Key): what the change does at the next deploy.
	Binding string
}

// RowChange is one row an import adds or updates.
type RowChange struct {
	// Row names the row: its signal, or "at X" for a spare.
	Row    string
	Added  bool
	Fields []Field
}

// Imported is what ImportCSV did.
type Imported struct {
	// Out is the new file; nil when nothing changed.
	Out       []byte
	Rows      []RowChange
	Unchanged int
	// Missing are the file's rows the CSV lacks, kept unless pruned.
	Missing []string
	Pruned  bool
	// Lost are the comments of the file that the merged text lacks: a
	// pruned row's own line comment, or any comment the re-encode fallback
	// could not keep. Empty on an ordinary import.
	Lost []string
}

// Bindings counts the changed fields that rebind, rescale or change a
// fail state or first value, and the rows added: what a reviewer reads
// before the next deploy.
func (r *Imported) Bindings() int {
	n := 0
	for _, rc := range r.Rows {
		if rc.Added {
			n++
			continue
		}
		for _, f := range rc.Fields {
			if f.Binding != "" {
				n++
			}
		}
	}
	return n
}

func rowKey(row *yaml.Node) (key, label string) {
	if s, _ := get(row, "signal"); s != nil && s.Value != "" {
		return "signal:" + s.Value, s.Value
	}
	if a, _ := get(row, "at"); a != nil && a.Value != "" {
		return "at:" + a.Value, "at " + a.Value
	}
	return "", ""
}

// ImportCSV merges a CSV into the file's text by signal (by at for a
// spare). A new row is appended, a changed row is edited in place, so every
// comment on the file stays, and a row the CSV lacks is listed and kept,
// unless prune removes it. Columns the CSV lacks leave their keys alone; a
// column it has with an empty cell removes the key from the row. A column
// that is not a signal key or a driver column is refused, naming the known
// ones. The result is not checked: the caller decodes it.
func ImportCSV(raw, data []byte, v Vocab, prune bool) (*Imported, error) {
	doc, err := rootDoc(raw)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	r := csv.NewReader(bytes.NewReader(data))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = false
	recs, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("csv: %w", err)
	}
	if len(recs) == 0 {
		return nil, errors.New("csv: no header row")
	}
	known := CSVColumns(v)
	head := recs[0]
	seen := map[string]bool{}
	for i, h := range head {
		h = strings.TrimSpace(h)
		head[i] = h
		if !contains(known, h) {
			return nil, fmt.Errorf("csv: column %q is not a key of a signal row%s; the columns are %s", h, nearest(h, known), strings.Join(known, ", "))
		}
		if seen[h] {
			return nil, fmt.Errorf("csv: column %q appears twice", h)
		}
		seen[h] = true
	}
	if !seen["signal"] && !seen["at"] {
		return nil, errors.New("csv: needs a signal column (and at, for spares)")
	}

	sigs, _ := section(doc, "signals")
	if sigs == nil {
		sigs = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		m := doc.Content[0]
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "signals"}, sigs)
	}
	if sigs.Kind == yaml.ScalarNode && sigs.Tag == "!!null" {
		*sigs = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"} // a bare signals: key
	}
	if sigs.Kind != yaml.SequenceNode {
		return nil, errors.New("signals: is not a list")
	}
	byKey := map[string]*yaml.Node{}
	for _, row := range sigs.Content {
		if row.Kind != yaml.MappingNode {
			continue
		}
		if k, _ := rowKey(row); k != "" && byKey[k] == nil {
			byKey[k] = row
		}
	}
	flowRows := len(sigs.Content) > 0 && sigs.Content[0].Style&yaml.FlowStyle != 0
	sp := newSplicer(raw, sigs)

	res := &Imported{Pruned: prune}
	inCSV := map[string]bool{}
	for li, rec := range recs[1:] {
		line := li + 2
		if len(rec) > len(head) {
			return nil, fmt.Errorf("csv line %d: %d cells under %d columns", line, len(rec), len(head))
		}
		cells := map[string]string{}
		for i, h := range head {
			if i < len(rec) {
				cells[h] = strings.TrimSpace(rec[i])
			}
		}
		if allEmpty(cells) {
			continue
		}
		var key, label string
		switch {
		case cells["signal"] != "":
			key, label = "signal:"+cells["signal"], cells["signal"]
		case cells["at"] != "":
			key, label = "at:"+cells["at"], "at "+cells["at"]
		default:
			return nil, fmt.Errorf("csv line %d: a row needs a signal, or an at for a spare", line)
		}
		if inCSV[key] {
			return nil, fmt.Errorf("csv line %d: %s appears twice", line, label)
		}
		inCSV[key] = true

		row := byKey[key]
		if row == nil {
			nr := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
			if flowRows {
				nr.Style = yaml.FlowStyle
			}
			rc := RowChange{Row: label, Added: true}
			for _, k := range known {
				if c, ok := cells[k]; ok && c != "" {
					kn, vn, err := keyNodes(k, c, line)
					if err != nil {
						return nil, err
					}
					nr.Content = append(nr.Content, kn, vn)
					rc.Fields = append(rc.Fields, Field{Key: k, New: c, Binding: Binding(k, v)})
				}
			}
			sigs.Content = append(sigs.Content, nr)
			sp.added(nr)
			res.Rows = append(res.Rows, rc)
			continue
		}
		rc := RowChange{Row: label}
		orig := row
		for _, k := range head {
			c := cells[k]
			old, at := get(row, k)
			oldCell := cell(old, k)
			if canon(k, oldCell) == canon(k, c) {
				continue
			}
			if c == "" {
				row.Content = append(row.Content[:at], row.Content[at+2:]...)
			} else {
				kn, vn, err := keyNodes(k, c, line)
				if err != nil {
					return nil, err
				}
				if old != nil {
					vn.HeadComment, vn.LineComment, vn.FootComment = old.HeadComment, old.LineComment, old.FootComment
					row.Content[at+1] = vn
				} else {
					row.Content = append(row.Content, kn, vn)
				}
			}
			rc.Fields = append(rc.Fields, Field{Key: k, Old: oldCell, New: c, Binding: Binding(k, v)})
		}
		if len(rc.Fields) == 0 {
			res.Unchanged++
		} else {
			res.Rows = append(res.Rows, rc)
			sp.changed(orig)
		}
	}

	var kept []*yaml.Node
	for _, row := range sigs.Content {
		if row.Kind == yaml.MappingNode {
			if k, label := rowKey(row); k != "" && !inCSV[k] && byKey[k] == row {
				res.Missing = append(res.Missing, label)
				if prune {
					sp.removed(row)
					continue
				}
			}
		}
		kept = append(kept, row)
	}
	sigs.Content = kept
	if len(res.Rows) == 0 && !(prune && len(res.Missing) > 0) {
		return res, nil
	}
	if out, ok := sp.apply(); ok {
		res.Out = out
		res.Lost = lostComments(raw, out)
		return res, nil
	}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(doc); err != nil {
		return nil, err
	}
	e.Close()
	res.Out = b.Bytes()
	res.Lost = lostComments(raw, res.Out)
	return res, nil
}

// lostComments are the comments of before that after lacks, each as
// written, in order.
func lostComments(before, after []byte) []string {
	count := func(raw []byte) (map[string]int, []string) {
		m := map[string]int{}
		var order []string
		doc, err := rootDoc(raw)
		if err != nil {
			return m, nil
		}
		var walk func(n *yaml.Node)
		walk = func(n *yaml.Node) {
			for _, c := range []string{n.HeadComment, n.LineComment, n.FootComment} {
				for _, l := range strings.Split(c, "\n") {
					if l = strings.TrimSpace(l); l != "" {
						m[l]++
						order = append(order, l)
					}
				}
			}
			for _, k := range n.Content {
				walk(k)
			}
		}
		walk(doc)
		return m, order
	}
	_, was := count(before)
	have, _ := count(after)
	var lost []string
	for _, c := range was {
		if have[c] > 0 {
			have[c]--
		} else {
			lost = append(lost, c)
		}
	}
	return lost
}

func allEmpty(m map[string]string) bool {
	for _, c := range m {
		if c != "" {
			return false
		}
	}
	return true
}

// keyNodes builds the key and value nodes of a cell.
func keyNodes(k, c string, line int) (*yaml.Node, *yaml.Node, error) {
	kn := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k}
	if contains(textKeys, k) {
		vn := &yaml.Node{}
		if err := vn.Encode(c); err != nil {
			return nil, nil, err
		}
		return kn, vn, nil
	}
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(c), &n); err != nil || len(n.Content) == 0 {
		return nil, nil, fmt.Errorf("csv line %d: %s: %q is not a value (a number, true or false, [lo, hi] or { ID: reason })", line, k, c)
	}
	vn := n.Content[0]
	if vn.Kind != yaml.ScalarNode {
		vn.Style |= yaml.FlowStyle
	}
	return kn, vn, nil
}

// splicer writes an import as edits of the original text, so a row the
// import does not touch keeps its bytes and a review sees only the rows
// that changed. It handles the common shape, every touched row a flow
// mapping on one line ({ signal: A.B, at: RIO.DI0 }), and says no for any
// other, when the caller re-encodes the document instead (which keeps
// comments but may reformat).
type splicer struct {
	lines   []string
	nl      string
	ok      bool
	rows    []*yaml.Node
	span    map[*yaml.Node][3]int // line (1-based), column (1-based), last line
	end     map[*yaml.Node]int    // index in the line just past the row's closing brace
	edits   []*yaml.Node
	cuts    []*yaml.Node
	adds    []*yaml.Node
	lastRow *yaml.Node
}

func newSplicer(raw []byte, sigs *yaml.Node) *splicer {
	sp := &splicer{nl: "\n", span: map[*yaml.Node][3]int{}, end: map[*yaml.Node]int{}, ok: true}
	if bytes.Contains(raw, []byte("\r\n")) {
		sp.nl = "\r\n"
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	sp.lines = strings.Split(text, "\n")
	for _, row := range sigs.Content {
		sp.rows = append(sp.rows, row)
		sp.span[row] = [3]int{row.Line, row.Column, lastLine(row)}
		sp.lastRow = row
	}
	return sp
}

func lastLine(n *yaml.Node) int {
	l := n.Line
	for _, c := range n.Content {
		if x := lastLine(c); x > l {
			l = x
		}
	}
	return l
}

func (sp *splicer) oneLineFlow(row *yaml.Node) bool {
	s, ok := sp.span[row]
	if !ok || row.Kind != yaml.MappingNode || row.Style&yaml.FlowStyle == 0 || s[2] != s[0] {
		return false
	}
	line := sp.lines[s[0]-1]
	if s[1]-1 >= len(line) || line[s[1]-1] != '{' {
		return false
	}
	end := flowEnd(line, s[1]-1)
	if end < 0 {
		return false
	}
	// What follows the row's own brace must be nothing or a comment, which
	// stays; anything else (a comma and a next row, a closing bracket) is
	// not a row alone on its line.
	rest := strings.TrimSpace(line[end:])
	if rest != "" && !strings.HasPrefix(rest, "#") {
		return false
	}
	sp.end[row] = end
	return true
}

// flowEnd is the index just past the } that closes the { at line[i], or -1.
func flowEnd(line string, i int) int {
	depth := 0
	for ; i < len(line); i++ {
		switch c := line[i]; c {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		case '"':
			for i++; i < len(line) && line[i] != '"'; i++ {
				if line[i] == '\\' {
					i++
				}
			}
		case '\'':
			for i++; i < len(line); i++ {
				if line[i] == '\'' {
					if i+1 < len(line) && line[i+1] == '\'' {
						i++
						continue
					}
					break
				}
			}
		}
	}
	return -1
}

func (sp *splicer) changed(row *yaml.Node) {
	if !sp.oneLineFlow(row) {
		sp.ok = false
	}
	sp.edits = append(sp.edits, row)
}

func (sp *splicer) removed(row *yaml.Node) {
	if !sp.oneLineFlow(row) {
		sp.ok = false
	}
	sp.cuts = append(sp.cuts, row)
}

func (sp *splicer) added(row *yaml.Node) { sp.adds = append(sp.adds, row) }

// render is a flow row as the project's own style writes it.
func renderRow(row *yaml.Node) string {
	var parts []string
	for i := 0; i+1 < len(row.Content); i += 2 {
		parts = append(parts, row.Content[i].Value+": "+inline(row.Content[i+1]))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}

func inline(n *yaml.Node) string {
	c := cloneFlow(n)
	// Encoded inside a flow sequence, so a scalar is quoted where a flow
	// mapping needs it (a comma, a colon, a brace).
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle, Content: []*yaml.Node{c}}
	var b bytes.Buffer
	e := yaml.NewEncoder(&b)
	e.SetIndent(2)
	if err := e.Encode(seq); err != nil {
		return n.Value
	}
	e.Close()
	out := strings.TrimSpace(b.String())
	return strings.TrimSuffix(strings.TrimPrefix(out, "["), "]")
}

func (sp *splicer) apply() ([]byte, bool) {
	if !sp.ok {
		return nil, false
	}
	if len(sp.adds) > 0 && (sp.lastRow == nil || !sp.oneLineFlow(sp.lastRow)) {
		return nil, false
	}
	out := append([]string(nil), sp.lines...)
	drop := map[int]bool{}
	for _, row := range sp.edits {
		s := sp.span[row]
		line := out[s[0]-1]
		out[s[0]-1] = line[:s[1]-1] + renderRow(row) + line[sp.end[row]:]
	}
	for _, row := range sp.cuts {
		s := sp.span[row]
		drop[s[0]-1] = true
	}
	var res []string
	var after int
	if sp.lastRow != nil {
		after = sp.span[sp.lastRow][2] - 1
	}
	for i, l := range out {
		if !drop[i] {
			res = append(res, l)
		}
		if i == after && len(sp.adds) > 0 {
			prefix := out[after][:sp.span[sp.lastRow][1]-1]
			for _, row := range sp.adds {
				res = append(res, prefix+renderRow(row))
			}
		}
	}
	return []byte(strings.Join(res, sp.nl)), true
}
