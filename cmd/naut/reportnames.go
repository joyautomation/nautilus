package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/checkout"
	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/internal/plant"
	"github.com/joyautomation/nautilus/internal/project"
	problem "github.com/joyautomation/nautilus/internal/report"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/virtdev"
	"gopkg.in/yaml.v3"
)

// reportNames is every name the project, the machine and its user go by,
// for the scrubber to take out of a report (#1600 R2). It reads the
// project's files as they are, not through the manifest's checks: a
// report is most wanted when the manifest does not load.
//
//   - Every YAML file in the project (the manifest, tag, alarm and wiring
//     files, virtual devices, plant, checkout, device profiles): each
//     value, and each mapping key that is not one of nautilus's own keys
//     (a tag-meta entry, an auth user, an area, a role).
//   - Every name the sources declare: programs, function blocks,
//     functions, types, variables, struct members, steps.
//   - Every JSON file's (the drawings') ids, names, labels and tags.
//   - The host name, the OS user's login, full name and home folder, and
//     the folders the project sits in.
//
// It errs toward too much: a value that is also an English word is still
// taken out, so a tag called "Mixer" never reads as "mixer" in a message.
func reportNames(dir, manifest string, env reportEnv) []problem.Name {
	var names []problem.Name
	add := func(kind, text string) {
		if t := strings.TrimSpace(text); t != "" {
			names = append(names, problem.Name{Kind: kind, Text: t})
		}
	}
	// A project's two-letter names (a pin IN, a tag PT) are left to the
	// scrubber's other rules: declared, "in" would vanish from every
	// sentence, and two letters name no site.
	addProject := func(kind, text string) {
		if len([]rune(strings.TrimSpace(text))) > 2 {
			add(kind, text)
		}
	}
	addPhrase := func(kind, v string) {
		whole := strings.HasPrefix(v, wholeMark)
		for _, n := range valueNames(strings.TrimPrefix(v, wholeMark), whole) {
			addProject(kind, n)
		}
	}

	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".naut", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".yaml", ".yml":
			data, err := os.ReadFile(path)
			if err == nil {
				yamlNames(data, addPhrase)
			}
		case ".json":
			// Drawings (mimic, scene, kind, component): their ids and
			// labels show in check's messages.
			data, err := os.ReadFile(path)
			if err == nil {
				jsonNames(data, addPhrase)
			}
		case ".st", ".ld", ".fbd", ".sfc", ".il":
			data, err := os.ReadFile(path)
			if err == nil {
				sourceNames(string(data), addProject)
			}
		}
		return nil
	})

	if h, err := env.hostname(); err == nil {
		// Its labels are each declared words too: table.site.local takes
		// "table" out of every sentence.
		add("host", h)
	}
	for _, u := range env.user() {
		// DOMAIN\login; a full name's words are each declared words.
		for _, p := range strings.FieldsFunc(u, func(r rune) bool { return r == '\\' || r == '@' }) {
			add("user", p)
		}
	}
	// The folders the project sits in, and the working directory's.
	var paths []string
	if abs, err := filepath.Abs(dir); err == nil {
		paths = append(paths, abs)
	}
	if wd, err := env.cwd(); err == nil {
		paths = append(paths, wd)
	}
	if manifest != "" {
		add("project", strings.TrimSuffix(filepath.Base(manifest), filepath.Ext(manifest)))
	}
	for _, p := range paths {
		for _, part := range strings.FieldsFunc(filepath.ToSlash(p), func(r rune) bool { return r == '/' }) {
			if !commonFolders[strings.ToLower(part)] && !strings.HasSuffix(part, ":") {
				add("folder", part)
			}
		}
	}
	return names
}

// commonFolders are folder names every machine has: they name no one.
var commonFolders = map[string]bool{
	"home": true, "users": true, "root": true, "tmp": true, "var": true, "opt": true, "srv": true,
	"mnt": true, "media": true, "usr": true, "local": true, "lib": true, "etc": true, "run": true,
	"documents": true, "desktop": true, "downloads": true, "src": true, "source": true, "projects": true,
	"development": true, "dev": true, "code": true, "work": true, "repos": true, "git": true, "private": true,
	"volumes": true, "program files": true, "workspace": true, "workspaces": true, ".": true, "..": true,
}

// valueNames is what one YAML value declares. A short value is a name, as
// it is (Pump_1, "North Lift", "Oak Street"), and so is a longer one under
// a key that names (whole: name:, id:, title:, "West Field Water
// Station"); a longer one elsewhere (a description), or one that
// reads as an expression, is free text, and only its identifier-looking
// words are names (the rest are scrubbed as words, or are ordinary ones).
// Numbers, booleans, addresses and file names are left to the scrubber's
// own rules.
func valueNames(v string, whole bool) []string {
	v = strings.TrimSpace(v)
	if v == "" || reNotAName.MatchString(v) || reFileRef.MatchString(v) {
		return nil
	}
	words := strings.Fields(v)
	if (len(words) <= 3 || whole && len(words) <= 8) && !reExpr.MatchString(v) {
		return []string{v}
	}
	var out []string
	for _, w := range reIdentToken.FindAllString(v, -1) {
		if reNamey.MatchString(w) && !stOperators[strings.ToUpper(w)] {
			out = append(out, w)
		}
	}
	return out
}

var (
	// Numbers, booleans, durations, times and addresses: no name in them
	// a pattern does not already catch.
	reNotAName = regexp.MustCompile(`(?i)^(?:[-+]?[0-9][0-9_.,:/x#e+-]*(?:ms|s|m|h|us|ns|d)?|true|false|yes|no|on|off|null|~)$`)
	// A file the project names (program: main.st, tag-files: [modbus.yaml]):
	// a message's file name is replaced by the scrubber's own rules, and
	// declared, "modbus" would vanish from every sentence.
	reFileRef = regexp.MustCompile(`(?i)^[\pL\pN_./\\-]+\.(?:ya?ml|st|ld|fbd|sfc|il|json|csv|l5x|scl|xml|md|txt)$`)
	// An expression's operators, or a sentence's punctuation.
	reExpr       = regexp.MustCompile(`(?i)[()=<>+*/;,:]|\b(?:AND|OR|NOT|XOR|MOD)\b`)
	reIdentToken = regexp.MustCompile(`[\pL\pN_.]+`)
	// A word that looks like a name: a digit and a letter, an underscore,
	// a dot inside, or a lower-to-upper step.
	reNamey     = regexp.MustCompile(`[0-9].*\pL|\pL.*[0-9]|_|\pL\.\pL|\p{Ll}\p{Lu}`)
	stOperators = map[string]bool{"AND": true, "OR": true, "NOT": true, "XOR": true, "MOD": true, "TRUE": true, "FALSE": true}
)

// yamlNames walks a YAML file, every document of it: every scalar value but those of
// nautilus's fixed-value keys (type:, kind:, …), and every mapping key that
// is not one of nautilus's own keys. A file that does not parse is read
// line by line instead (brokenYAMLNames).
func yamlNames(data []byte, add func(kind, v string)) {
	var docs []*yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			brokenYAMLNames(string(data), add)
			return
		}
		docs = append(docs, &doc)
	}
	var walk func(n *yaml.Node, key, section string)
	walk = func(n *yaml.Node, key, section string) {
		switch n.Kind {
		case yaml.DocumentNode, yaml.SequenceNode:
			for _, c := range n.Content {
				walk(c, key, section)
			}
		case yaml.MappingNode:
			for i := 0; i+1 < len(n.Content); i += 2 {
				k, v := n.Content[i], n.Content[i+1]
				sec := section
				if sec == "" {
					sec = k.Value
				}
				// A map nautilus keys by name (auth users, areas, roles,
				// tag-meta): every key is a name, even one spelled like a
				// key of ours.
				if !schemaKey(k.Value) || mapKey(key) {
					add(sectionKind(sec, key), k.Value)
				}
				walk(v, k.Value, sec)
			}
		case yaml.ScalarNode:
			if !fixedValueKeys[key] && !fixedValues[n.Value] {
				add(sectionKind(section, key), nameValue(key, n.Value))
			}
		case yaml.AliasNode:
		}
	}
	for _, doc := range docs {
		walk(doc, "", "")
	}
}

// brokenYAMLNames reads a YAML file that does not parse, line by line:
// every "key: value" pair (block or flow style), every item of a [list]
// and every "- item", by the same rules as a parsed file. A report is
// most wanted when the manifest is broken, so its names must still go.
func brokenYAMLNames(text string, add func(kind, v string)) {
	// The block keys above this line, by indent: a key under users: is a
	// name whatever it is spelled like.
	type open struct {
		indent int
		key    string
	}
	var stack []open
	for _, l := range strings.Split(text, "\n") {
		l = reYAMLComment.ReplaceAllString(l, "")
		if strings.TrimSpace(l) == "" {
			continue
		}
		indent := len(l) - len(strings.TrimLeft(l, " \t-"))
		for len(stack) > 0 && stack[len(stack)-1].indent >= indent {
			stack = stack[:len(stack)-1]
		}
		parent := ""
		if len(stack) > 0 {
			parent = stack[len(stack)-1].key
		}
		for i, m := range reYAMLPair.FindAllStringSubmatch(l, -1) {
			k, v := strings.Trim(m[1], `"'`), strings.TrimSpace(m[2])
			if i == 0 {
				stack = append(stack, open{indent, k})
			}
			if !schemaKey(k) || mapKey(parent) {
				add("name", k)
			}
			if i == 0 {
				// Later pairs on the line sit in its flow map: {users: {scan: …}}.
				parent = k
			}
			if v != "" && !fixedValueKeys[k] && !fixedValues[strings.Trim(v, `"'`)] {
				add("name", nameValue(k, strings.Trim(v, `"'`)))
			}
		}
		for _, m := range reYAMLList.FindAllStringSubmatch(l, -1) {
			for _, item := range strings.Split(m[1], ",") {
				add("name", strings.Trim(strings.TrimSpace(item), `"'`))
			}
		}
		if m := reYAMLItem.FindStringSubmatch(l); m != nil {
			add("name", strings.Trim(strings.TrimSpace(m[1]), `"'`))
		}
	}
}

var (
	reYAMLComment = regexp.MustCompile(`(^|\s)#.*$`)
	reYAMLPair    = regexp.MustCompile(`("[^"]*"|'[^']*'|[\pL\pN_.\-]+)\s*:(?:\s+|$)("[^"]*"|'[^']*'|[^,{}\[\]\n]*)`)
	reYAMLList    = regexp.MustCompile(`\[([^\[\]]*)\]?`)
	reYAMLItem    = regexp.MustCompile(`^\s*-\s+([^:{}\[\]]+)$`)
)

// wholeMark marks a value given under a key that names something
// (nameValue), for valueNames to keep whole at any length.
const wholeMark = "\x00whole\x00"

// nameKeys are the keys whose value is something's name, however many
// words it has.
var nameKeys = map[string]bool{
	"name": true, "id": true, "title": true, "label": true, "equipment": true, "area": true,
	"site": true, "location": true, "station": true, "display-name": true, "caption": true, "text": true,
}

func nameValue(key, v string) string {
	if nameKeys[key] {
		return wholeMark + v
	}
	return v
}

// sectionKind is the placeholder word for a name found under a top-level
// section: <tag1>, <program2>, <user3>.
func sectionKind(section, key string) string {
	switch key {
	case "users":
		return "user"
	case "areas":
		return "area"
	case "name":
		if section == "name" {
			return "project"
		}
	}
	switch section {
	case "tags", "tag-meta":
		return "tag"
	case "tasks":
		return "program"
	case "devices":
		return "device"
	case "channels":
		return "channel"
	case "drivers", "driver":
		return "driver"
	case "alarms":
		return "alarm"
	case "instances", "wirings":
		return "instance"
	}
	return "name"
}

// fixedValueKeys hold one of a fixed set of nautilus's values (a type, a
// kind, a protocol), never a name of the project's: taking them out would
// only hide what the report is for.
var fixedValueKeys = map[string]bool{
	"type": true, "kind": true, "driver": true, "protocol": true, "mode": true, "dialect": true,
	"severity": true, "priority": true, "direction": true, "sink": true, "unit": true, "units": true,
	"format": true, "access": true, "datatype": true, "data-type": true, "byte-order": true,
	"word-order": true, "encoding": true, "role": true, "anonymous": true, "token-role": true,
	"allow": true, "deny": true, "inherits": true, "language": true, "transport": true, "security-mode": true,
	"security-policy": true, "qos": true, "look": true, "edge": true, "class": true, "table": true,
	"dir": true, "agg": true, "device-commands": true, "state-form": true, "on-unknown": true,
}

// fixedValues are nautilus's own values wherever they sit: an alarm's
// state in a test file's expectations (state: {LSHH101: ack-active}).
var fixedValues = map[string]bool{
	"normal": true, "shelved": true, "suppressed": true, "ack-active": true, "unack-active": true,
	"unack-rtn": true, "ack-rtn": true, "out-of-service": true, "active": true,
}

// schemaKey says k is one of the keys nautilus's own files use (every yaml
// tag of the manifest's types, the virtual devices', the plant's, the
// checkout sheet's, a device profile's and a test file's), not a name of the project's.
func schemaKey(k string) bool {
	schemaOnce.Do(func() {
		schemaKeys, mapKeys = map[string]bool{}, map[string]bool{}
		seen := map[reflect.Type]bool{}
		for _, t := range []reflect.Type{
			reflect.TypeOf(project.Manifest{}), reflect.TypeOf(virtdev.Set{}),
			reflect.TypeOf(plant.Plant{}), reflect.TypeOf(checkout.Sheet{}), reflect.TypeOf(devprofile.Profile{}),
			reflect.TypeOf(acceptance.Suite{}),
		} {
			collectYAMLKeys(t, seen)
		}
	})
	return schemaKeys[k]
}

var (
	schemaOnce sync.Once
	schemaKeys map[string]bool
	// mapKeys are the keys of nautilus's maps keyed by a name (auth
	// users:, areas:, roles:, tag-meta:).
	mapKeys map[string]bool
)

// mapKey says k holds a map keyed by names.
func mapKey(k string) bool {
	schemaKey("")
	return mapKeys[k]
}

func collectYAMLKeys(t reflect.Type, seen map[reflect.Type]bool) {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct || seen[t] {
		return
	}
	seen[t] = true
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := f.Tag.Get("yaml")
		name, _, _ := strings.Cut(tag, ",")
		if name != "" && name != "-" {
			schemaKeys[name] = true
			ft := f.Type
			for ft.Kind() == reflect.Pointer {
				ft = ft.Elem()
			}
			if ft.Kind() == reflect.Map && ft.Key().Kind() == reflect.String {
				mapKeys[name] = true
			}
		}
		if tag != "-" {
			collectYAMLKeys(f.Type, seen)
		}
	}
}

// sourceNames adds the names a source declares: the one after PROGRAM,
// FUNCTION_BLOCK, FUNCTION or TYPE, every name before a ":" in a
// declaration list ("a, b : INT", a struct member, a step), and an
// enumeration's values. Names the source only uses (TON, a pin) are not declared there.
func sourceNames(src string, add func(kind, v string)) {
	toks := st.Lex(src)
	for i, t := range toks {
		// An enumeration's values: ": (Idle, Filling := 2)".
		if t.Type == st.TokenColon && i+1 < len(toks) && toks[i+1].Type == st.TokenLParen {
			for j := i + 2; j < len(toks) && toks[j].Type != st.TokenRParen; j++ {
				if toks[j].Type == st.TokenIdent {
					add("var", toks[j].Literal)
				}
			}
		}
		if t.Type != st.TokenIdent {
			if i+1 < len(toks) && toks[i+1].Type == st.TokenIdent {
				switch t.Type {
				case st.TokenProgram:
					add("program", toks[i+1].Literal)
				case st.TokenFunctionBlock:
					add("fb", toks[i+1].Literal)
				case st.TokenFunction:
					add("function", toks[i+1].Literal)
				case st.TokenTypeKw:
					add("type", toks[i+1].Literal)
				}
			}
			continue
		}
		// a, b, c : → each of them.
		j := i + 1
		for j+1 < len(toks) && toks[j].Type == st.TokenComma && toks[j+1].Type == st.TokenIdent {
			j += 2
		}
		if j < len(toks) && toks[j].Type == st.TokenColon {
			add("var", t.Literal)
		}
		// STEP / ACTION / TRANSITION names in SFC, and a METHOD's: the
		// word after the keyword.
		switch strings.ToUpper(t.Literal) {
		case "STEP", "INITIAL_STEP", "ACTION", "TRANSITION", "METHOD":
			if i+1 < len(toks) && toks[i+1].Type == st.TokenIdent {
				add("var", toks[i+1].Literal)
			}
		}
	}
}

// jsonNames adds a JSON file's names: the values of its naming keys (id,
// name, label, title, text, tag, equipment, from, to, …), at any depth.
// Its other values are a drawing's own (a kind, a colour, a look).
func jsonNames(data []byte, add func(kind, v string)) {
	var doc any
	if json.Unmarshal(data, &doc) != nil {
		return
	}
	var walk func(v any, key string)
	walk = func(v any, key string) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				walk(c, k)
			}
		case []any:
			for _, c := range x {
				walk(c, key)
			}
		case string:
			if nameKeys[key] || jsonRefKeys[key] {
				add("name", nameValue(key, x))
			}
		}
	}
	walk(doc, "")
}

// jsonRefKeys name something else's name in a drawing: a tag, a node a
// pipe joins.
var jsonRefKeys = map[string]bool{"tag": true, "tags": true, "from": true, "to": true, "node": true, "device": true, "bind": true, "binding": true, "ref": true}
