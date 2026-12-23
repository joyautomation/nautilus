package diagram

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/st"
)

// DiffResult is what `naut diagram diff` prints: what changed between two
// sources of one diagram file. Positions (lines, columns, layers, pinned
// x/y) and comments that are not part of the diagram never make an item.
type DiffResult struct {
	Schema  int        `json:"schema"`
	Lang    string     `json:"lang,omitempty"`
	Changed bool       `json:"changed"`
	Items   []DiffItem `json:"items"`
	// Side says which source Error is about: "base" or "head".
	Side  string      `json:"side,omitempty"`
	Error *ModelError `json:"error,omitempty"`
}

// DiffItem is one difference. Kind is rung, var, unit, node, edge, step,
// transition, action or comment; Change is added, removed, changed or moved
// (its order among the others changed); Fields names what differs in a
// changed item. Pou is the block it belongs to, "" for the program.
type DiffItem struct {
	Kind   string   `json:"kind"`
	Key    string   `json:"key"`
	Change string   `json:"change"`
	Fields []string `json:"fields,omitempty"`
	Pou    string   `json:"pou,omitempty"`
}

// DiffSource is one side of a diff: the arguments of ModelOf.
type DiffSource struct{ File, Src, At string }

// Diff compares two sources. The second result is the CLI exit code: 0 they
// were compared, 1 a side has no usable diagram or the languages differ.
func Diff(base, head DiffSource) (DiffResult, int) {
	res := DiffResult{Schema: ModelSchema, Items: []DiffItem{}}
	be, _ := ModelOf(base.File, base.Src, base.At)
	he, _ := ModelOf(head.File, head.Src, head.At)
	// A side that does not exist (an added or removed file) is empty and
	// has no name to say its language: it takes the other side's.
	blank := func(s DiffSource, e Envelope, other string) Envelope {
		if e.Error != nil && e.Error.Code == "unknown_language" && strings.TrimSpace(s.Src) == "" && other != "" {
			e, _ = ModelOf("empty."+other, "", "")
		}
		return e
	}
	be = blank(base, be, he.Lang)
	he = blank(head, he, be.Lang)
	for _, s := range []struct {
		side string
		e    Envelope
	}{{"base", be}, {"head", he}} {
		if s.e.Error != nil {
			res.Side, res.Error, res.Lang = s.side, s.e.Error, s.e.Lang
			return res, 1
		}
	}
	if be.Lang != he.Lang {
		res.Side = "head"
		res.Error = &ModelError{Code: "language_mismatch", Message: fmt.Sprintf("base is %s and head is %s",
			strings.ToUpper(be.Lang), strings.ToUpper(he.Lang))}
		return res, 1
	}
	res.Lang = he.Lang
	d := &differ{}
	bt, ht := readText(base.Src, res.Lang), readText(head.Src, res.Lang)
	d.units(bt, ht)
	d.vars(bt, ht)
	switch res.Lang {
	case "ld":
		d.rungs(be.Model, he.Model)
		d.comments(texts(be.Model, "comments", "text"), texts(he.Model, "comments", "text"))
	case "fbd":
		d.fbd(be.Model, he.Model)
	case "sfc":
		d.sfc(be.Model, he.Model)
		d.comments(texts(be.Model, "comments", "text"), texts(he.Model, "comments", "text"))
	}
	res.Items = append(res.Items, d.items...)
	res.Changed = len(res.Items) > 0
	return res, 0
}

type differ struct{ items []DiffItem }

// thing is one comparable element of a side.
type thing struct {
	id     string            // matches the two sides
	key    string            // as reported
	pou    string            // the block it belongs to
	group  string            // things of one non-empty group have an order
	fields map[string]string // what is compared, in canonical form
}

// compare reports the things of one kind: removed, added, changed, and
// those whose order among their group changed.
func (d *differ) compare(kind string, base, head []thing) {
	index := func(ts []thing) map[string]int {
		m := map[string]int{}
		seen := map[string]int{}
		for i := range ts {
			seen[ts[i].id]++
			if n := seen[ts[i].id]; n > 1 {
				ts[i].id += fmt.Sprintf("\x00%d", n)
			}
			m[ts[i].id] = i
		}
		return m
	}
	bi, hi := index(base), index(head)
	for _, b := range base {
		if _, ok := hi[b.id]; !ok {
			d.items = append(d.items, DiffItem{Kind: kind, Key: b.key, Change: "removed", Pou: b.pou})
		}
	}
	var groups []string
	baseOrder, headOrder := map[string][]string{}, map[string][]string{}
	for _, b := range base {
		if _, ok := hi[b.id]; ok && b.group != "" {
			baseOrder[b.group] = append(baseOrder[b.group], b.id)
		}
	}
	for _, h := range head {
		j, ok := bi[h.id]
		if !ok {
			d.items = append(d.items, DiffItem{Kind: kind, Key: h.key, Change: "added", Pou: h.pou})
			continue
		}
		var fields []string
		for name, v := range h.fields {
			if base[j].fields[name] != v {
				fields = append(fields, name)
			}
		}
		for name := range base[j].fields {
			if _, ok := h.fields[name]; !ok {
				fields = append(fields, name)
			}
		}
		if len(fields) > 0 {
			slices.Sort(fields)
			d.items = append(d.items, DiffItem{Kind: kind, Key: h.key, Change: "changed", Fields: fields, Pou: h.pou})
		}
		if h.group != "" && base[j].group == h.group {
			if _, ok := headOrder[h.group]; !ok {
				groups = append(groups, h.group)
			}
			headOrder[h.group] = append(headOrder[h.group], h.id)
		}
	}
	for _, g := range groups {
		for _, id := range moved(baseOrder[g], headOrder[g]) {
			h := head[hi[id]]
			d.items = append(d.items, DiffItem{Kind: kind, Key: h.key, Change: "moved", Pou: h.pou})
		}
	}
}

// moved is the fewest ids of head that account for its order differing from
// base: those outside a longest common subsequence.
func moved(base, head []string) []string {
	n, m := len(base), len(head)
	l := make([][]int, n+1)
	for i := range l {
		l[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if base[i] == head[j] {
				l[i][j] = l[i+1][j+1] + 1
			} else {
				l[i][j] = max(l[i+1][j], l[i][j+1])
			}
		}
	}
	kept := map[string]bool{}
	for i, j := 0, 0; i < n && j < m; {
		switch {
		case base[i] == head[j]:
			kept[base[i]] = true
			i++
			j++
		case l[i+1][j] >= l[i][j+1]:
			i++
		default:
			j++
		}
	}
	var out []string
	for _, id := range head {
		if !kept[id] {
			out = append(out, id)
		}
	}
	return out
}

// ── the source text: units and declarations ──────────────────────────────

// sourceText is what a model does not carry, or carries only for the units
// it draws: the units, their declarations, and the rest of their text.
type sourceText struct {
	units []thing
	vars  []thing
}

var endBodyRe = regexp.MustCompile(`(?i)^\s*END_(LD|FBD|SFC)\b`)

var varSections = map[string]bool{
	"VAR": true, "VAR_INPUT": true, "VAR_OUTPUT": true, "VAR_IN_OUT": true,
	"VAR_EXTERNAL": true, "VAR_GLOBAL": true, "VAR_TEMP": true, "VAR_STAT": true,
	"VAR_INST": true, "VAR_ACCESS": true, "VAR_CONFIG": true,
}

var varQualifiers = map[string]bool{"CONSTANT": true, "RETAIN": true, "NON_RETAIN": true, "PERSISTENT": true}

// word is a token as compared: identifiers and keywords are not case
// sensitive, a string's text is.
func word(t st.Token) string {
	if t.Type == st.TokenString {
		return string(t.Quote) + t.Literal + string(t.Quote)
	}
	return strings.ToUpper(t.Literal)
}

// canon is ST text without its comments, spacing and letter case.
func canon(s string) string {
	var out []string
	for _, t := range st.Lex(s) {
		if t.Type != st.TokenEOF {
			out = append(out, word(t))
		}
	}
	return strings.Join(out, " ")
}

func readText(src, lang string) sourceText {
	src = strings.TrimPrefix(src, "\ufeff")
	units, _ := scanUnits(src)
	// The bodies of the diagram language are the model's business.
	lines := strings.Split(src, "\n")
	in := false
	for i, l := range stripComments(src) {
		switch {
		case in && endBodyRe.MatchString(l):
			in = false
			lines[i] = ""
		case in:
			lines[i] = ""
		case bodyRe.MatchString(l) && strings.EqualFold(strings.TrimSpace(l), lang):
			in = true
			lines[i] = ""
		}
	}
	// The tokens of each unit, innermost first; nil is the file around them.
	at := func(line int) (in *unit) {
		for _, u := range units {
			if line >= u.line && line <= u.end && (in == nil || u.line >= in.line) {
				in = u
			}
		}
		return in
	}
	pragmas := map[*unit][]string{}
	for _, p := range logixPragmas(src) {
		u := at(p.line)
		pragmas[u] = append(pragmas[u], p.text)
	}
	own := map[*unit][]st.Token{}
	for _, t := range st.Lex(strings.Join(lines, "\n")) {
		if t.Type == st.TokenEOF {
			continue
		}
		in := at(t.Line)
		own[in] = append(own[in], t)
	}
	var out sourceText
	read := func(u *unit) {
		key, pou, kind := "", "", ""
		if u != nil {
			key, kind = u.name, u.kind
			if kind != "PROGRAM" {
				pou = u.name
			}
		}
		var rest []string
		toks := own[u]
		for i := 0; i < len(toks); i++ {
			sec := word(toks[i])
			if !varSections[sec] {
				rest = append(rest, word(toks[i]))
				continue
			}
			var quals []string
			for i+1 < len(toks) && varQualifiers[word(toks[i+1])] {
				i++
				quals = append(quals, word(toks[i]))
			}
			slices.Sort(quals)
			var decl []st.Token
			depth := 0
			flush := func() {
				out.addVars(decl, strings.TrimSpace(sec+" "+strings.Join(quals, " ")), pou, kind)
				decl = nil
			}
			for i++; i < len(toks); i++ {
				w := word(toks[i])
				if w == "END_VAR" {
					break
				}
				switch w {
				case "(", "[", "STRUCT":
					depth++
				case ")", "]", "END_STRUCT":
					depth--
				}
				if w == ";" && depth <= 0 {
					flush()
					continue
				}
				decl = append(decl, toks[i])
			}
			flush()
		}
		text := "declarations"
		if u != nil && u.bodies[lang] == 0 {
			text = "body"
		}
		t := thing{id: strings.ToUpper(key), key: key, fields: map[string]string{text: strings.Join(rest, " ")}}
		if p := pragmas[u]; len(p) > 0 {
			t.fields["pragmas"] = strings.Join(p, "\n")
		}
		if u != nil {
			t.group = "units"
		}
		out.units = append(out.units, t)
	}
	read(nil)
	for _, u := range units {
		read(u)
	}
	return out
}

type pragma struct {
	line int
	text string
}

// logixPragmas are src's (* @logix ... *) comments: the one kind of comment
// that changes what is written to a controller. Each is compared with the
// name it stands by (on its line, else on the next), so one that moves to
// another declaration is a change. A rung's verbatim pragma is the rung's.
func logixPragmas(src string) []pragma {
	var out []pragma
	lines := stripComments(src)
	name := func(line int) string {
		for _, i := range []int{line - 1, line} {
			if i < len(lines) {
				if t := st.Lex(lines[i]); t[0].Type != st.TokenEOF {
					return word(t[0])
				}
			}
		}
		return ""
	}
	line := 1
	for i := 0; i < len(src); i++ {
		switch c := src[i]; {
		case c == '\n':
			line++
		case c == '\'' || c == '"':
			end, _ := st.StringEnd(src, i)
			i = max(i, end-1)
		case strings.HasPrefix(src[i:], "//"):
			for i+1 < len(src) && src[i+1] != '\n' {
				i++
			}
		case st.BlockCommentOpens(src, i):
			end, ok := st.BlockCommentEnd(src, i)
			text := src[i+2 : end]
			if ok {
				text = text[:len(text)-2]
			}
			f := strings.Fields(text)
			if len(f) > 1 && f[0] == "@logix" && f[1] != "verbatim" {
				out = append(out, pragma{line, name(line) + " " + strings.Join(f, " ")})
			}
			line += strings.Count(src[i:end], "\n")
			i = end - 1
		}
	}
	return out
}

// addVars reads one declaration, `a, b AT x : TYPE := init`, of a section.
func (s *sourceText) addVars(toks []st.Token, section, pou, kind string) {
	decl := make([]string, len(toks))
	for i, t := range toks {
		decl[i] = word(t)
	}
	colon := slices.Index(decl, ":")
	if colon < 0 {
		return
	}
	typ, init := decl[colon+1:], []string(nil)
	if a := slices.Index(typ, ":="); a >= 0 {
		typ, init = typ[:a], typ[a+1:]
	}
	var names []int // where each name starts, and ends
	start := 0
	for i := 0; i <= colon; i++ {
		if i == colon || decl[i] == "," {
			if i > start {
				names = append(names, start, i)
			}
			start = i + 1
		}
	}
	for k := 0; k < len(names); k += 2 {
		n := decl[names[k]:names[k+1]]
		t := thing{id: strings.ToUpper(pou) + "/" + n[0], key: toks[names[k]].Literal, pou: pou, fields: map[string]string{
			"type": strings.Join(typ, " "), "init": strings.Join(init, " "),
			"section": section, "declaration": strings.Join(n[1:], " "),
		}}
		// A block's pins have an order: a call may pass them by position.
		if kind == "FUNCTION_BLOCK" || kind == "FUNCTION" {
			switch word, _, _ := strings.Cut(section, " "); word {
			case "VAR_INPUT", "VAR_OUTPUT", "VAR_IN_OUT":
				t.group = strings.ToUpper(pou) + " " + word
			}
		}
		s.vars = append(s.vars, t)
	}
}

func (d *differ) units(base, head sourceText) {
	d.compare("unit", base.units, head.units)
}

// vars compares the declarations. A variable's name is reported as head
// spells it (base, for a removed one).
func (d *differ) vars(base, head sourceText) {
	d.compare("var", base.vars, head.vars)
}

// ── the models ───────────────────────────────────────────────────────────

func list(m map[string]any, field string) []map[string]any {
	l, _ := m[field].([]any)
	out := make([]map[string]any, 0, len(l))
	for _, x := range l {
		if o, ok := x.(map[string]any); ok {
			out = append(out, o)
		}
	}
	return out
}

func str(m map[string]any, field string) string {
	s, _ := m[field].(string)
	return s
}

func texts(m map[string]any, field, text string) []string {
	var out []string
	for _, o := range list(m, field) {
		if t := str(o, text); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// comments compares free comments by their text: they have no names.
func (d *differ) comments(base, head []string) {
	things := func(in []string) []thing {
		var out []thing
		for _, s := range in {
			s = strings.TrimSpace(s)
			out = append(out, thing{id: s, key: s})
		}
		return out
	}
	d.compare("comment", things(base), things(head))
}

// elements is ladder elements in canonical form. An edge contact's instance
// name is derived from where the rung stands, not written. A block's power
// pins stay: they come from its declaration, and the rung's power follows
// them.
func elements(v any) any {
	switch x := v.(type) {
	case []any:
		out := make([]any, len(x))
		for i := range x {
			out[i] = elements(x[i])
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, val := range x {
			if k != "trig" {
				out[k] = elements(val)
			}
		}
		return out
	case string:
		return canon(x)
	}
	return v
}

func encoded(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

var unnamedKeyRe = regexp.MustCompile(`(^|/)#\d+$`)

func rungThings(model map[string]any) []thing {
	var out []thing
	for _, r := range list(model, "rungs") {
		pou, key := str(r, "pou"), str(r, "key")
		comment := strings.TrimSpace(str(r, "comment"))
		if r["verbatim"] != nil {
			comment = "" // the header comment is the pragma "verbatim" holds
		}
		out = append(out, thing{id: strings.ToUpper(key), key: key, pou: pou, group: "rungs " + strings.ToUpper(pou),
			fields: map[string]string{
				"comment":  comment,
				"elements": encoded(elements(r["elements"])),
				"coils":    encoded(elements(r["coils"])),
				"verbatim": encoded(r["verbatim"]),
			}})
	}
	return out
}

// rungs compares ladder rungs by key. An unnamed rung's key is its number
// among the unnamed ones, so identical unnamed rungs are paired first and
// only the rest by number.
func (d *differ) rungs(base, head map[string]any) {
	bt, ht := rungThings(base), rungThings(head)
	content := func(t thing) string { return strings.ToUpper(t.pou) + "\x00" + encoded(t.fields) }
	free := map[string][]int{}
	for i, t := range bt {
		if unnamedKeyRe.MatchString(t.key) {
			free[content(t)] = append(free[content(t)], i)
		}
	}
	for j, t := range ht {
		if !unnamedKeyRe.MatchString(t.key) {
			continue
		}
		if c := free[content(t)]; len(c) > 0 {
			ht[j].id = fmt.Sprintf("\x00same %d", c[0])
			bt[c[0]].id = ht[j].id
			free[content(t)] = c[1:]
		}
	}
	d.compare("rung", bt, ht)
}

// names is a list of pin or step names as compared: upper case, each once
// (a call that spells a pin in another case than its block lists it twice).
func names(v any) string {
	l, _ := v.([]any)
	var out []string
	for _, x := range l {
		if n := strings.ToUpper(fmt.Sprint(x)); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return strings.Join(out, ",")
}

// signalIDs maps the id of every chip that reads a variable to "v:<name>".
// The model draws one chip for each place a signal is read and numbers them
// in that order (v:a, v:a#2), so those ids move with any edit that reads the
// signal earlier. What a chip feeds is in its edges.
func signalIDs(m map[string]any) map[string]string {
	out := map[string]string{}
	spelled := map[string]string{}
	for _, n := range list(m, "nodes") {
		id, label := str(n, "id"), str(n, "label")
		if str(n, "kind") != "input" || !strings.HasPrefix(id, "v:") {
			continue
		}
		k := strings.ToUpper(label)
		if spelled[k] == "" {
			spelled[k] = "v:" + label
		}
		out[id] = spelled[k]
	}
	return out
}

func (d *differ) fbd(base, head map[string]any) {
	nodes := func(m map[string]any) (out []thing, notes []string) {
		ns := list(m, "nodes")
		// Statements run by network, then by their order in it.
		slices.SortStableFunc(ns, func(a, b map[string]any) int {
			for _, f := range []string{"net", "exec"} {
				x, _ := a[f].(float64)
				y, _ := b[f].(float64)
				if x != y {
					return int(x - y)
				}
			}
			return 0
		})
		chips, drawn := signalIDs(m), map[string]bool{}
		for _, n := range ns {
			if ghost, _ := n["ghost"].(bool); ghost {
				continue
			}
			if str(n, "kind") == "comment" {
				notes = append(notes, str(n, "label"))
				continue
			}
			id := str(n, "id")
			if signal := chips[id]; signal != "" {
				if drawn[signal] {
					continue
				}
				id, drawn[signal] = signal, true
			}
			t := thing{id: strings.ToUpper(id), key: id, fields: map[string]string{
				"label": canon(str(n, "label")), "type": canon(str(n, "type")),
				"inputs": names(n["inputs"]), "outputs": names(n["outputs"]),
			}}
			if exec, _ := n["exec"].(float64); exec > 0 {
				t.group = "statements"
			}
			out = append(out, t)
		}
		return out, append(notes, texts(m, "networks", "title")...)
	}
	edges := func(m map[string]any) (out []thing) {
		chips := signalIDs(m)
		for _, e := range list(m, "edges") {
			from, to := str(e, "from"), str(e, "to")
			if signal := chips[from]; signal != "" {
				from = signal
			}
			if p := str(e, "fromPin"); p != "" {
				from += "." + p
			}
			if p := str(e, "toPin"); p != "" {
				to += "." + p
			}
			neg, _ := e["negated"].(bool)
			out = append(out, thing{id: strings.ToUpper(from + "\x00" + to), key: from + " -> " + to,
				fields: map[string]string{"negated": fmt.Sprint(neg), "wire": canon(str(e, "wire"))}})
		}
		return out
	}
	bn, bc := nodes(base)
	hn, hc := nodes(head)
	d.compare("node", bn, hn)
	d.compare("edge", edges(base), edges(head))
	d.comments(bc, hc)
}

func (d *differ) sfc(base, head map[string]any) {
	named := func(m map[string]any, field string, fields func(map[string]any) map[string]string) (out []thing) {
		for _, o := range list(m, field) {
			name := str(o, "name")
			out = append(out, thing{id: strings.ToUpper(name), key: name, fields: fields(o)})
		}
		return out
	}
	steps := func(o map[string]any) map[string]string {
		var actions []string
		for _, a := range list(o, "actions") {
			actions = append(actions, canon(str(a, "qualifier"))+"|"+canon(str(a, "target"))+"|"+canon(str(a, "time")))
		}
		initial, _ := o["initial"].(bool)
		return map[string]string{"initial": fmt.Sprint(initial), "attrs": canon(str(o, "attrs")), "actions": encoded(actions)}
	}
	trans := func(m map[string]any) (out []thing) {
		for _, t := range list(m, "trans") {
			key := str(t, "key")
			// The order of transitions is their priority.
			out = append(out, thing{id: strings.ToUpper(key), key: key, group: "transitions", fields: map[string]string{
				"from": names(t["from"]), "to": names(t["to"]), "cond": canon(str(t, "cond")),
			}})
		}
		return out
	}
	d.compare("step", named(base, "steps", steps), named(head, "steps", steps))
	d.compare("transition", trans(base), trans(head))
	body := func(o map[string]any) map[string]string { return map[string]string{"body": canon(str(o, "body"))} }
	d.compare("action", named(base, "actions", body), named(head, "actions", body))
}
