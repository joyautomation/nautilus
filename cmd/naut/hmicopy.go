package main

// naut hmi copy: a kit symbol copied into the project under a new name, so it
// can be changed (a new style option, a different drawing). The asset types
// and drawings that used the kit's symbol are pointed at the copy.

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/hmistyle"
	"github.com/joyautomation/nautilus/internal/project"
	"gopkg.in/yaml.v3"
)

const hmiCopyUsage = `Usage: naut hmi copy <Symbol> <NewName> [project-dir]

Copy a kit symbol into the project as your own, with its style options, ports
and example states, and point every asset type and drawing that used the kit's
at the copy. naut does not update the copy afterwards. No file of yours is
replaced by a new one; the files it rewrites are listed.

Symbols: %s
`

const kitPackage = "@joyautomation/nautilus-hmi"

// copyableSymbol is what a copy of a kit symbol needs besides its source: the
// ports pipes meet and the states it is drawn in, which naut check --render
// uses to try each option.
type copyableSymbol struct {
	ports    []map[string]any
	examples map[string]any
}

// copyable is every symbol of the kit, read from the kit naut carries, so a
// new symbol needs nothing here: its ports are its entry in BUILTIN_PORTS, its
// options and, if it gives any, its examples are its {Name}.component.json.
func copyable() (map[string]copyableSymbol, error) {
	js, err := hmibuild.PackFile(kitPackage + "/dist/mimic.js")
	if err != nil {
		return nil, err
	}
	out := map[string]copyableSymbol{}
	for name, ports := range kitPorts(string(js)) {
		sym := copyableSymbol{ports: ports}
		if raw, err := hmibuild.PackFile(kitPackage + "/dist/components/" + name + ".component.json"); err == nil {
			var sc struct{ Examples map[string]any }
			if err := json.Unmarshal(raw, &sc); err != nil {
				return nil, fmt.Errorf("%s.component.json: %w", name, err)
			}
			sym.examples = sc.Examples
		}
		if len(sym.examples) == 0 {
			sym.examples = stateExamples(project.BuiltinProps(name))
		}
		out[name] = sym
	}
	if len(out) == 0 {
		return nil, errors.New("the kit naut carries lists no symbols")
	}
	return out, nil
}

var (
	portTableRe = regexp.MustCompile(`(?s)BUILTIN_PORTS = \{(.*?)\n\};`)
	portListRe  = regexp.MustCompile(`(?s)(\w+): \[(.*?)\]`)
	portRe      = regexp.MustCompile(`\{([^}]*)\}`)
	portFieldRe = regexp.MustCompile(`(\w+): (?:'([^']*)'|([\d.]+))`)
	lineNoteRe  = regexp.MustCompile(`(?m)^\s*//.*$`)
)

// kitPorts is the kit's BUILTIN_PORTS table, symbol by symbol.
func kitPorts(js string) map[string][]map[string]any {
	out := map[string][]map[string]any{}
	table := portTableRe.FindStringSubmatch(lineNoteRe.ReplaceAllString(js, ""))
	if table == nil {
		return out
	}
	for _, list := range portListRe.FindAllStringSubmatch(table[1], -1) {
		ports := []map[string]any{}
		for _, p := range portRe.FindAllStringSubmatch(list[2], -1) {
			port := map[string]any{}
			for _, f := range portFieldRe.FindAllStringSubmatch(p[1], -1) {
				if n, err := strconv.ParseFloat(f[3], 64); err == nil {
					port[f[1]] = n
				} else {
					port[f[1]] = f[2]
				}
			}
			ports = append(ports, port)
		}
		out[list[1]] = ports
	}
	return out
}

// stateExamples are a symbol's example states, from the props it takes: each
// state gives the ones of its values the symbol has.
func stateExamples(takes []string) map[string]any {
	out := map[string]any{}
	for state, values := range map[string]map[string]any{
		"off":     {"running": false, "speedPct": 0, "openPct": 0, "levelPct": 10, "powerPct": 0, "value": 0, "values": []int{0, 0, 0}},
		"on":      {"running": true, "speedPct": 80, "openPct": 100, "levelPct": 70, "powerPct": 80, "value": 60, "values": []int{20, 60, 45, 80}},
		"faulted": {"fault": true},
	} {
		props := map[string]any{}
		for _, p := range takes {
			if v, ok := values[p]; ok {
				props[p] = v
			}
		}
		if len(props) > 0 {
			out[state] = props
		}
	}
	if len(out) == 0 {
		out["default"] = map[string]any{}
	}
	return out
}

var symbolNameRe = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

func copyableNames() []string {
	syms, err := copyable()
	if err != nil {
		return nil
	}
	return slices.Sorted(maps.Keys(syms))
}

func runHMICopy(args []string, w io.Writer) int {
	usage := func() { fmt.Fprintf(os.Stderr, hmiCopyUsage, strings.Join(copyableNames(), ", ")) }
	fl := flag.NewFlagSet("naut hmi copy", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	fl.Usage = usage
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if fl.NArg() < 2 || fl.NArg() > 3 {
		usage()
		return 2
	}
	dir := "."
	if fl.NArg() == 3 {
		dir = fl.Arg(2)
	}
	if err := copySymbol(dir, fl.Arg(0), fl.Arg(1), w); err != nil {
		fmt.Fprintln(os.Stderr, "naut hmi copy:", err)
		return 1
	}
	return 0
}

func copySymbol(dir, symbol, name string, w io.Writer) error {
	syms, err := copyable()
	if err != nil {
		return err
	}
	sym, ok := syms[symbol]
	if !ok {
		return fmt.Errorf("naut can copy %s, not %q", strings.Join(copyableNames(), ", "), symbol)
	}
	if !symbolNameRe.MatchString(name) {
		return fmt.Errorf("%q: a symbol's name is letters and digits and starts with a capital (MyPump)", name)
	}
	if _, taken := syms[name]; taken || project.IsBuiltinSymbol(name) {
		return fmt.Errorf("%s is a kit symbol's name: pick another (My%s)", name, symbol)
	}
	m, err := project.ReadManifest(project.DirFS(dir), project.ManifestName)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s is not a project (no %s)", dir, project.ManifestName)
	}
	if err != nil {
		return fmt.Errorf("%w\n(fix that first)", err)
	}
	files, err := ownFiles(dir)
	if err != nil {
		return err
	}
	// never overwrite, nor add a second component of one name
	for _, f := range files {
		b := path.Base(f)
		if strings.EqualFold(b, name+".svelte") || strings.EqualFold(b, name+".component.json") {
			return fmt.Errorf("%s already exists: nothing written", f)
		}
	}

	folder := "symbols"
	if m.Server.HMI != "" {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(m.Server.HMI), "src", "routes")); err == nil {
			folder = path.Join(path.Clean(m.Server.HMI), "src", "lib")
		}
	}
	if !fs.ValidPath(folder) {
		return fmt.Errorf("server.hmi: %s is not a folder in the project", m.Server.HMI)
	}
	if err := ownFolders(dir, folder); err != nil {
		return err
	}
	source, sidecar, err := symbolCopy(symbol, name, sym)
	if err != nil {
		return err
	}

	// ownFiles skips folders that are not the project's sources, so look at
	// the two destinations themselves
	for _, b := range []string{name + ".svelte", name + ".component.json"} {
		rel := path.Join(folder, b)
		if _, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(rel))); !errors.Is(err, fs.ErrNotExist) {
			if err != nil {
				return err
			}
			return fmt.Errorf("%s already exists: nothing written", rel)
		}
	}

	// work out every rewrite before the first write
	type rewrite struct {
		file string
		old  []byte
		data []byte
		mode fs.FileMode
	}
	var rewrites []rewrite
	var byHand []string // asset types naming the symbol in a form the rewrite misses
	for _, f := range files {
		var re *regexp.Regexp
		switch {
		case strings.HasSuffix(f, ".asset.yaml"):
			re = regexp.MustCompile(`(?m)^(component:[ \t]*["']?)` + symbol + `(["']?[ \t]*(?:#.*)?\r?)$`)
		case strings.HasSuffix(f, ".mimic.json"):
			re = regexp.MustCompile(`("component"[ \t\r\n]*:[ \t\r\n]*")` + symbol + `(")`)
		default:
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(f))
		info, err := os.Lstat(full)
		if err != nil {
			return err
		}
		old, err := os.ReadFile(full)
		if err != nil {
			return err
		}
		if strings.HasSuffix(f, ".asset.yaml") {
			var a struct {
				Component string `yaml:"component"`
			}
			if yaml.Unmarshal(re.ReplaceAll(old, []byte("${1}"+name+"${2}")), &a) == nil && a.Component == symbol {
				byHand = append(byHand, f)
			}
		}
		if !re.Match(old) {
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a plain file (a symlink?): nothing written", f)
		}
		rewrites = append(rewrites, rewrite{f, old, re.ReplaceAll(old, []byte("${1}"+name+"${2}")), info.Mode().Perm()})
	}

	if err := os.MkdirAll(filepath.Join(dir, filepath.FromSlash(folder)), 0o755); err != nil {
		return err
	}
	// a half-done copy could not be run again, so a failed write takes back
	// what was added and rewritten
	var added []string
	tried := 0
	undo := func(cause error) error {
		var left []string
		for _, r := range rewrites[:tried] {
			full := filepath.Join(dir, filepath.FromSlash(r.file))
			if now, err := os.ReadFile(full); err == nil && bytes.Equal(now, r.old) {
				continue
			}
			if os.WriteFile(full, r.old, r.mode) != nil {
				left = append(left, r.file)
			}
		}
		for _, rel := range added {
			if os.Remove(filepath.Join(dir, filepath.FromSlash(rel))) != nil {
				left = append(left, rel)
			}
		}
		if len(left) > 0 {
			return fmt.Errorf("%w\ncould not undo %s: restore it before you try again", cause, strings.Join(left, ", "))
		}
		return fmt.Errorf("%w\nnothing changed", cause)
	}
	for _, nf := range []struct {
		name string
		data []byte
	}{{name + ".svelte", source}, {name + ".component.json", sidecar}} {
		rel := path.Join(folder, nf.name)
		f, err := os.OpenFile(filepath.Join(dir, filepath.FromSlash(rel)), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return undo(err)
		}
		added = append(added, rel)
		_, err = f.Write(nf.data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return undo(err)
		}
	}
	for _, r := range rewrites {
		tried++
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(r.file)), r.data, r.mode); err != nil {
			return undo(err)
		}
	}
	for _, rel := range added {
		fmt.Fprintln(w, "added", rel)
	}
	for _, r := range rewrites {
		fmt.Fprintln(w, "rewrote", r.file)
	}
	for _, f := range byHand {
		fmt.Fprintf(w, "%s still names %s: change its component to %s by hand\n", f, symbol, name)
	}
	if len(rewrites) == 0 && len(byHand) == 0 {
		fmt.Fprintf(w, "no asset type or drawing used %s: point one at %s with `component: %s`\n", symbol, name, name)
	}
	fmt.Fprintf(w, "%s is the project's own now: naut no longer updates it.\n", name)
	if folder != "symbols" {
		fmt.Fprintf(w, "Your own app won't draw it until each page with a <Mimic> registers it:\n"+
			"  import %s from '$lib/%s.svelte';\n"+
			"  <Mimic registry={{ %s }} ...>   (add %s to the registry if there is one)\n"+
			"An app built with npm also needs the ports of %s.component.json as \"ports\" on each piece.\n", name, name, name, name, name)
	}
	return nil
}

// ownFiles lists the project's own files, slash-separated, without
// dependencies and build output.
func ownFiles(dir string) ([]string, error) {
	var out []string
	err := fs.WalkDir(os.DirFS(dir), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules" || d.Name() == "build" || d.Name() == "dist") {
				return fs.SkipDir
			}
			// a project inside this one has its own symbols and drawings
			if p != "." {
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(p), project.ManifestName)); err == nil {
					return fs.SkipDir
				}
			}
			return nil
		}
		out = append(out, p)
		return nil
	})
	return out, err
}

// symbolCopy is the copy's two files, from the kit naut carries.
func symbolCopy(symbol, name string, sym copyableSymbol) (source, sidecar []byte, err error) {
	src, err := hmibuild.PackFile(kitPackage + "/dist/components/" + symbol + ".svelte")
	if err != nil {
		return nil, nil, err
	}
	index, err := hmibuild.PackFile(kitPackage + "/dist/index.js")
	if err != nil {
		return nil, nil, err
	}
	text, unresolved := rewriteKitImports(string(src), indexExports(string(index)))
	if len(unresolved) > 0 {
		return nil, nil, fmt.Errorf("%s imports what the kit does not export: %s", symbol, strings.Join(unresolved, "; "))
	}
	header := fmt.Sprintf("\t// %s: the kit's %s, copied by naut hmi copy. It is this project's own now:\n\t// change the drawing and its options (%s.component.json) here.\n", name, symbol, name)
	at := scriptTagRe.FindStringIndex(text)
	if at == nil {
		return nil, nil, fmt.Errorf("%s.svelte has no <script>", symbol)
	}
	text = text[:at[1]] + header + text[at[1]:]

	doc := struct {
		Options  []hmistyle.Option `json:"options,omitempty"`
		Ports    []map[string]any  `json:"ports"`
		Examples map[string]any    `json:"examples"`
		// Like is the kit symbol it was copied from: naut hmi scheme and
		// naut check treat it as that one (size, pipes).
		Like string `json:"like"`
	}{hmistyle.KitComponents()[symbol], sym.ports, sym.examples, symbol}
	sidecar, err = json.MarshalIndent(doc, "", "\t")
	if err != nil {
		return nil, nil, err
	}
	return []byte(text), append(sidecar, '\n'), nil
}

var (
	scriptTagRe  = regexp.MustCompile(`<script\b[^>]*>\r?\n?`)
	kitImportRe  = regexp.MustCompile(`(?m)^([ \t]*)import[ \t]+(type[ \t]+)?([^'"\n]+?)[ \t]+from[ \t]+['"](\.\.?/[^'"]+)['"];?[ \t]*$`)
	sideImportRe = regexp.MustCompile(`(?m)^[ \t]*import[ \t]+['"]\.\.?/[^'"]+['"];?[ \t]*$`)
	bracedRe     = regexp.MustCompile(`export\s*\{([^}]*)\}`)
	exportedRe   = regexp.MustCompile(`export\s+(?:async\s+)?(?:function|const|let|class)\s+([\w$]+)`)
	asRe         = regexp.MustCompile(`^(?:default|[\w$]+)\s+as\s+([\w$]+)$`)
)

// indexExports are the names the kit's root index exports. The extension's
// "Copy Kit Component" does the same (copyKitComponentLogic.ts).
func indexExports(js string) map[string]bool {
	out := map[string]bool{}
	for _, m := range bracedRe.FindAllStringSubmatch(js, -1) {
		for _, part := range strings.Split(m[1], ",") {
			spec := strings.TrimSpace(part)
			if a := asRe.FindStringSubmatch(spec); a != nil {
				out[a[1]] = true
			} else if spec != "" {
				out[spec] = true
			}
		}
	}
	for _, m := range exportedRe.FindAllStringSubmatch(js, -1) {
		out[m[1]] = true
	}
	return out
}

// rewriteKitImports turns a kit component's relative imports into imports of
// the package. What the package does not export is returned.
func rewriteKitImports(source string, exported map[string]bool) (string, []string) {
	var unresolved []string
	text := kitImportRe.ReplaceAllStringFunc(source, func(line string) string {
		m := kitImportRe.FindStringSubmatch(line)
		indent, typeKw, clause, spec := m[1], m[2], strings.TrimSpace(m[3]), m[4]
		if typeKw != "" {
			return indent + "import type " + clause + " from '" + kitPackage + "';"
		}
		var names []string
		ok := !strings.HasPrefix(clause, "*")
		brace := strings.Index(clause, "{")
		def := clause
		if brace >= 0 {
			def = clause[:brace]
		}
		if def = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(def), ",")); def != "" && ok {
			base := strings.TrimSuffix(path.Base(spec), ".svelte")
			switch {
			case !exported[base]:
				ok = false
			case base == def:
				names = append(names, base)
			default:
				names = append(names, base+" as "+def)
			}
		}
		if brace >= 0 {
			inner := clause[brace+1 : strings.LastIndex(clause, "}")]
			for _, part := range strings.Split(inner, ",") {
				one := strings.Join(strings.Fields(part), " ")
				if one == "" {
					continue
				}
				if !strings.HasPrefix(one, "type ") && !exported[strings.Fields(one)[0]] {
					ok = false
				}
				names = append(names, one)
			}
		}
		if !ok || len(names) == 0 {
			unresolved = append(unresolved, strings.TrimSpace(line))
			return line
		}
		return indent + "import { " + strings.Join(names, ", ") + " } from '" + kitPackage + "';"
	})
	for _, l := range sideImportRe.FindAllString(text, -1) {
		unresolved = append(unresolved, strings.TrimSpace(l))
	}
	return text, unresolved
}
