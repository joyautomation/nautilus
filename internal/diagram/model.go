package diagram

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/sfc"
)

// ModelSchema is the schema number of the Envelope `naut diagram model`
// prints. Within one number changes are additive (see the machine-output
// guide); a removed or retyped field bumps it.
const ModelSchema = 1

// Envelope is what `naut diagram model` prints: one JSON object, the same
// for LD, FBD and SFC. A file holds exactly one diagram language (LD may
// hold several POUs, which the ladder model carries itself), so one Lang and
// one Model say everything about it.
type Envelope struct {
	Schema int    `json:"schema"`
	File   string `json:"file"`
	Lang   string `json:"lang,omitempty"`
	// Model is the per-language render model, minus what depends on the
	// project around the file (tags, the block catalogue): see ModelOf.
	Model map[string]any `json:"model,omitempty"`
	// NotDrawn lists the units of the file that have no body of this
	// language (an ST block or function beside a ladder program, or a body
	// written with a keyword nautilus does not know): the model does not
	// show them. Omitted when every unit is drawn.
	NotDrawn []NotDrawn  `json:"notDrawn,omitempty"`
	Error    *ModelError `json:"error,omitempty"`
}

// NotDrawn is one unit the model does not draw.
type NotDrawn struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // PROGRAM, FUNCTION_BLOCK or FUNCTION
	Line int    `json:"line"`
}

// ModelError is why there is no model. Code is the contract (read,
// unknown_language, no_diagram, mixed_diagrams, wrong_language,
// multiple_bodies, parse); Message is for people. Line and
// Col are set only when the parser said where.
type ModelError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Line    int    `json:"line,omitempty"`
	Col     int    `json:"col,omitempty"`
}

var (
	bodyRe  = regexp.MustCompile(`(?i)^\s*(LD|FBD|SFC)\s*$`)
	pouRe   = regexp.MustCompile(`(?i)^\s*(PROGRAM|FUNCTION_BLOCK|FUNCTION)\s+([A-Za-z_][A-Za-z0-9_]*)`)
	endRe   = regexp.MustCompile(`(?i)^\s*END_(?:PROGRAM|FUNCTION_BLOCK|FUNCTION)\b`)
	posRe   = regexp.MustCompile(`line (\d+)(?: col(?:umn)? (\d+))?`)
	autoRe  = regexp.MustCompile(`^rung(\d+)$`)
	extLang = map[string]string{".ld": "ld", ".fbd": "fbd", ".sfc": "sfc"}
)

// stripComments blanks (* ... *) and // comments, keeping line numbers.
func stripComments(src string) []string {
	var out []string
	in := false
	for _, l := range strings.Split(src, "\n") {
		var b strings.Builder
		for i := 0; i < len(l); i++ {
			switch {
			case in:
				if strings.HasPrefix(l[i:], "*)") {
					in = false
					i++
				}
			case strings.HasPrefix(l[i:], "(*"):
				in = true
				i++
			case strings.HasPrefix(l[i:], "//"):
				i = len(l)
			default:
				b.WriteByte(l[i])
			}
		}
		out = append(out, b.String())
	}
	return out
}

func fail(file, lang, code, msg string) Envelope {
	e := &ModelError{Code: code, Message: msg}
	if m := posRe.FindStringSubmatch(msg); m != nil {
		e.Line, _ = strconv.Atoi(m[1])
		e.Col, _ = strconv.Atoi(m[2])
	}
	return Envelope{Schema: ModelSchema, File: file, Lang: lang, Error: e}
}

// unit is one PROGRAM, FUNCTION_BLOCK or FUNCTION of a source: its lines
// and the diagram bodies directly inside it.
type unit struct {
	name, kind string
	line, end  int
	bodies     map[string]int
}

// scanUnits lists src's units in source order, and counts its diagram
// bodies by language.
func scanUnits(src string) ([]*unit, map[string]int) {
	counts := map[string]int{}
	var units []*unit
	var stack []*unit // units still open: a block may sit inside a PROGRAM
	lines := stripComments(src)
	for i, l := range lines {
		if m := bodyRe.FindStringSubmatch(l); m != nil {
			k := strings.ToLower(m[1])
			counts[k]++
			if len(stack) > 0 {
				stack[len(stack)-1].bodies[k]++
			}
		} else if m := pouRe.FindStringSubmatch(l); m != nil {
			u := &unit{name: m[2], kind: strings.ToUpper(m[1]), line: i + 1, end: len(lines), bodies: map[string]int{}}
			units = append(units, u)
			stack = append(stack, u)
		} else if endRe.MatchString(l) && len(stack) > 0 {
			stack[len(stack)-1].end = i + 1
			stack = stack[:len(stack)-1]
		}
	}
	return units, counts
}

// ModelOf answers `naut diagram model` for src, read from file ("" when it
// came from stdin). at is the file the source belongs to (its project's
// libraries are in scope for a user block's pins); "" for none. The second
// result is the CLI exit code: 0 a model, 1 the unit has no usable diagram.
//
// The model is the one `naut <lang> graph` builds, with the parts that
// change with the project around the file left out (the manifest's tags, the
// whole block catalogue): an LD model keeps only the catalogue entries its
// rungs use, an FBD node already carries its own pins. So two commits that
// differ only elsewhere in the project give equal models for a unit.
func ModelOf(file, src, at string) (Envelope, int) {
	want := extLang[strings.ToLower(filepath.Ext(file))]
	if want == "" && at != "" {
		want = extLang[strings.ToLower(filepath.Ext(at))]
	}
	src = strings.TrimPrefix(src, "\ufeff")
	units, counts := scanUnits(src)
	var langs []string
	for _, k := range []string{"ld", "fbd", "sfc"} {
		if counts[k] > 0 {
			langs = append(langs, k)
		}
	}
	var lang string
	switch {
	case len(langs) > 1:
		return fail(file, "", "mixed_diagrams", fmt.Sprintf("the source has %s bodies; a file holds one diagram language", strings.ToUpper(strings.Join(langs, " and ")))), 1
	case len(langs) == 1:
		lang = langs[0]
		if want != "" && want != lang {
			return fail(file, lang, "wrong_language", fmt.Sprintf("the file is named for %s but its body is %s", strings.ToUpper(want), strings.ToUpper(lang))), 1
		}
	case strings.TrimSpace(src) == "" && want != "":
		lang = want // a new, empty diagram is valid
	case want == "" && strings.TrimSpace(src) == "":
		return fail(file, "", "unknown_language", "an empty source with no .ld, .fbd or .sfc name has no language"), 1
	default:
		return fail(file, want, "no_diagram", "the source has no LD, FBD or SFC body"), 1
	}
	if lang != "ld" && counts[lang] > 1 {
		return fail(file, lang, "multiple_bodies", fmt.Sprintf("%d %s bodies; the model carries one", counts[lang], strings.ToUpper(lang))), 1
	}
	var model any
	var err error
	libs := libraries(at)
	switch lang {
	case "ld":
		var m *ld.Model
		if m, err = ld.Graph(src, libs...); err == nil {
			m.FBTypes = usedTypes(m)
			model = m
		}
	case "fbd":
		var m *fbd.Model
		if m, err = fbd.GraphWithLibs(src, libs); err == nil {
			m.FBTypes, m.Funcs = nil, nil
			model = m
		}
	case "sfc":
		model, err = sfc.Graph(src)
	}
	if err != nil {
		return fail(file, lang, "parse", err.Error()), 1
	}
	var notDrawn []NotDrawn
	for _, u := range units {
		if u.bodies[lang] == 0 {
			notDrawn = append(notDrawn, NotDrawn{Name: u.name, Kind: u.kind, Line: u.line})
		}
	}
	raw, err := json.Marshal(model)
	if err != nil {
		return fail(file, lang, "parse", err.Error()), 1
	}
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	// A variable inside a unit the model does not draw would read as the
	// drawn program's: name its unit (the innermost one around it).
	vars, _ := out["vars"].([]any)
	for _, v := range vars {
		vm, _ := v.(map[string]any)
		if p, _ := vm["pou"].(string); p != "" {
			continue
		}
		ln, _ := vm["line"].(float64)
		var in *unit
		for _, u := range units {
			if int(ln) > u.line && int(ln) <= u.end && (in == nil || u.line >= in.line) {
				in = u
			}
		}
		if in != nil && in.bodies[lang] == 0 {
			vm["pou"] = in.name
		}
	}
	switch lang {
	case "ld":
		keyRungs(out)
	case "sfc":
		keyTransitions(out)
	}
	return Envelope{Schema: ModelSchema, File: file, Lang: lang, Model: out, NotDrawn: notDrawn}, 0
}

// usedTypes is the ladder catalogue cut to the function blocks the rungs
// instantiate.
func usedTypes(m *ld.Model) []ld.FBType {
	used := map[string]bool{}
	var walk func(es []ld.Element)
	walk = func(es []ld.Element) {
		for _, e := range es {
			if e.Type != "" {
				used[strings.ToUpper(e.Type)] = true
			}
			for _, leg := range e.Legs {
				walk(leg)
			}
		}
	}
	for _, r := range m.Rungs {
		walk(r.Elements)
		walk(r.Coils)
	}
	var out []ld.FBType
	for _, t := range m.FBTypes {
		if used[strings.ToUpper(t.Name)] {
			out = append(out, t)
		}
	}
	return out
}

// keyRungs gives every rung a "key" that survives an edit elsewhere in the
// file: "<pou>/<name>" (just "<name>" in the PROGRAM) for a rung the author named, with "~2", "~3" for a
// repeated name, and "<pou>/#<n>" (n-th unnamed rung of the POU) for a rung
// without a name, whose own "name" is only rung<line>.
func keyRungs(model map[string]any) {
	rungs, _ := model["rungs"].([]any)
	seen := map[string]int{}
	unnamed := map[string]int{}
	for _, r := range rungs {
		rg, _ := r.(map[string]any)
		pou, _ := rg["pou"].(string)
		name, _ := rg["name"].(string)
		line, _ := rg["line"].(float64)
		pre := ""
		if pou != "" {
			pre = pou + "/"
		}
		var k string
		if m := autoRe.FindStringSubmatch(name); m != nil && m[1] == strconv.Itoa(int(line)) {
			unnamed[pou]++
			k = fmt.Sprintf("%s#%d", pre, unnamed[pou])
		} else {
			k = pre + name
			seen[k]++
			if seen[k] > 1 {
				k += "~" + strconv.Itoa(seen[k])
			}
		}
		rg["key"] = k
	}
}

// keyTransitions gives every SFC transition a "key" that survives an edit
// above it: its name, or "<from>><to>" (steps joined by ",") for an unnamed
// one, whose "id" is tr:<line>; "~2", "~3" on a repeat.
func keyTransitions(model map[string]any) {
	trans, _ := model["trans"].([]any)
	seen := map[string]int{}
	names := func(v any) string {
		var out []string
		list, _ := v.([]any)
		for _, x := range list {
			out = append(out, fmt.Sprint(x))
		}
		return strings.Join(out, ",")
	}
	for _, t := range trans {
		tm, _ := t.(map[string]any)
		k, _ := tm["name"].(string)
		if k == "" {
			k = names(tm["from"]) + ">" + names(tm["to"])
		}
		seen[k]++
		if seen[k] > 1 {
			k += "~" + strconv.Itoa(seen[k])
		}
		tm["key"] = k
	}
}
