package project

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// manifestKeys is every key of the manifest, by path, at every depth, and
// whether it holds a mapping of its own.
func manifestKeys(t *testing.T) map[string]bool {
	t.Helper()
	keys := map[string]bool{}
	var walk func(at string, typ reflect.Type, in []reflect.Type) bool
	walk = func(at string, typ reflect.Type, in []reflect.Type) bool {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || slices.Contains(in, typ) {
			return false
		}
		in = append(slices.Clone(in), typ)
		found := false
		for i := range typ.NumField() {
			f := typ.Field(i)
			names, inline := simFieldKeys(typ, f)
			if inline {
				found = walk(at, f.Type, in) || found
				continue
			}
			for _, name := range names {
				found = true
				path := strings.TrimPrefix(at+"."+name, ".")
				keys[path] = walk(path, f.Type, in) || keys[path]
			}
		}
		return found
	}
	walk("", reflect.TypeFor[Manifest](), nil)
	if len(keys) < 400 || !keys["server"] || keys["server.addr"] {
		t.Fatalf("found %d manifest keys: the walk is broken", len(keys))
	}
	return keys
}

// A new manifest key is refused in sim-only until somebody decides what it
// may do. This is where they are asked.
func TestSimOnlyDecidesEveryManifestKey(t *testing.T) {
	keys := manifestKeys(t)
	for _, path := range slices.Sorted(maps.Keys(keys)) {
		if _, ok := simKeyFor(path); !ok {
			if i := strings.LastIndexByte(path, '.'); i > 0 {
				if _, ok := simKeyFor(path[:i]); !ok {
					continue // said for the key above it
				}
			}
			t.Errorf("manifest key %s has no sim-only decision: add it to simKeys (simonly.go says how to decide)", path)
		}
	}

	// And the table says nothing twice, nor about what is not there.
	seen := map[string]bool{}
	for _, r := range simKeys {
		for _, k := range strings.Fields(r.keys) {
			path := k
			if r.at != "" {
				path = r.at + "." + k
				if do, ok := simKeyFor(r.at); !ok || do != simKeep {
					t.Errorf("simKeys has a row for %s, but %s is not a kept key: the row has no effect", path, r.at)
				}
			}
			if _, ok := keys[path]; !ok {
				t.Errorf("simKeys decides %s, which is not a manifest key", path)
			}
			if seen[path] {
				t.Errorf("simKeys decides %s twice", path)
			}
			seen[path] = true
		}
	}
}

// Every key of the manifest that does not keep its meaning, with what
// becomes of it: to let one through, or to add one that is let through, is a
// change here that a person reads. (A key below one of these goes with it.)
func TestSimOnlyKeysThatAreNotKept(t *testing.T) {
	const want = `off alarms.channels
off alarms.escalation
off alarms.journal.dsn-env
off alarms.journal.path
off alarms.journal.sink
off alarms.notify.header
off alarms.notify.header-env
off alarms.notify.webhook
off alarms.oncall
off audit.dsn-env
off audit.sink
off auth.oidc
off camera-snapshots
off camera-streams
off cameras
off checkout
off opcua
off parameters
off redundancy
off server.addr
off server.historian
off server.tls
off server.trusted-proxies
off sparkplug
off tasks.cpu
off tasks.priority
off tasks.priority-guard
off tasks.share-cpu
channel channels
driver driver
driver drivers
state audit.path
state auth.state-dir
state retain`
	names := map[simDecision]string{simDriver: "driver", simChannel: "channel", simState: "state", simOff: "off"}
	var got []string
	for _, r := range simKeys {
		for _, k := range strings.Fields(r.keys) {
			if r.do != simKeep {
				got = append(got, names[r.do]+" "+strings.TrimPrefix(r.at+"."+k, "."))
			}
		}
	}
	slices.Sort(got)
	lines := strings.Split(want, "\n")
	slices.Sort(lines)
	if !slices.Equal(got, lines) {
		t.Errorf("not kept in sim-only:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(lines, "\n"))
	}
}

// handDecoders is every struct of the manifest that reads its own YAML.
func handDecoders(t *testing.T) []reflect.Type {
	t.Helper()
	var out []reflect.Type
	seen := map[reflect.Type]bool{}
	var walk func(typ reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] {
			return
		}
		seen[typ] = true
		if strings.HasPrefix(typ.PkgPath(), modulePath) && reflect.PointerTo(typ).Implements(reflect.TypeFor[yaml.Unmarshaler]()) {
			out = append(out, typ)
		}
		for i := range typ.NumField() {
			if keys, inline := simFieldKeys(typ, typ.Field(i)); inline || len(keys) > 0 {
				walk(typ.Field(i).Type)
			}
		}
	}
	walk(reflect.TypeFor[Manifest]())
	return out
}

const modulePath = "github.com/joyautomation/nautilus/"

// decoderKeys is the keys in the source of typ's UnmarshalYAML and what it
// calls in its package: what it compares with, and the yaml tags of a struct
// of its own.
func decoderKeys(t *testing.T, of reflect.Type) []string {
	t.Helper()
	dir, typ := filepath.Join("../..", filepath.FromSlash(strings.TrimPrefix(of.PkgPath(), modulePath))), of.Name()
	paths, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	funcs := map[string]ast.Node{} // "f", or "T.m" for a method
	types := map[string]ast.Node{} // the package's own unexported structs
	for _, p := range paths {
		if strings.HasSuffix(p, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				name := d.Name.Name
				if d.Recv != nil {
					r := d.Recv.List[0].Type
					if s, ok := r.(*ast.StarExpr); ok {
						r = s.X
					}
					if id, ok := r.(*ast.Ident); ok {
						name = id.Name + "." + name
					}
				}
				funcs[name] = d
			case *ast.GenDecl:
				for _, sp := range d.Specs {
					if sp, ok := sp.(*ast.TypeSpec); ok && !sp.Name.IsExported() {
						types[sp.Name.Name] = sp
					}
				}
			}
		}
	}
	keys := map[string]bool{}
	key := regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	add := func(e ast.Expr) {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING {
			if s, _ := strconv.Unquote(lit.Value); key.MatchString(s) {
				keys[s] = true
			}
		}
	}
	done := map[ast.Node]bool{}
	var read func(n ast.Node)
	read = func(n ast.Node) {
		if n == nil || done[n] {
			return
		}
		done[n] = true
		ast.Inspect(n, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.CaseClause:
				for _, e := range n.List {
					add(e)
				}
			case *ast.BinaryExpr:
				add(n.X)
				add(n.Y)
			case *ast.Field:
				if n.Tag != nil {
					tag, _ := strconv.Unquote(n.Tag.Value)
					if name, _, _ := strings.Cut(reflect.StructTag(tag).Get("yaml"), ","); key.MatchString(name) {
						keys[name] = true
					}
				}
			case *ast.Ident:
				read(funcs[n.Name])
				read(types[n.Name])
			case *ast.SelectorExpr:
				if n.Sel.Name != "UnmarshalYAML" {
					read(funcs[typ+"."+n.Sel.Name])
				}
			}
			return true
		})
	}
	if funcs[typ+".UnmarshalYAML"] == nil {
		t.Fatalf("%s: no UnmarshalYAML of %s found", dir, typ)
	}
	read(funcs[typ+".UnmarshalYAML"])
	return slices.Sorted(maps.Keys(keys))
}

// A type that reads its own YAML can take a key that no field shows. So the
// keys its code names must be the ones simFieldKeys gives for its fields, and
// a key its code does not name must be refused by it, or the type is marked
// free-form ("*"). A new decoder is found by itself.
func TestSimOnlyKnowsTheHandDecoders(t *testing.T) {
	types := handDecoders(t)
	if len(types) < 12 {
		t.Fatalf("found %d types that read their own YAML: the search is broken", len(types))
	}
	for name := range simHandKeys {
		if !slices.ContainsFunc(types, func(typ reflect.Type) bool { return typ.String() == name }) {
			t.Errorf("simHandKeys has %s, which does not read its own YAML, or is not in the manifest", name)
		}
	}
	for _, typ := range types {
		byField := map[string]bool{}
		inlined := false
		var fields func(typ reflect.Type)
		fields = func(typ reflect.Type) {
			for i := range typ.NumField() {
				names, inline := simFieldKeys(typ, typ.Field(i))
				if inline {
					inlined = true
					fields(typ.Field(i).Type.Elem())
				}
				for _, n := range names {
					byField[n] = true
				}
			}
			for f := range simHandKeys[typ.String()] {
				if _, ok := typ.FieldByName(f); !ok {
					t.Errorf("simHandKeys has %s.%s, which is gone", typ, f)
				}
			}
		}
		fields(typ)
		inCode := map[string]bool{}
		for _, k := range decoderKeys(t, typ) {
			inCode[k] = true
			if !byField[k] {
				t.Errorf("%s reads the key %q, and no field shows it: look at where its value goes, then add it to simHandKeys and simKeys (simonly.go)", typ, k)
			}
		}
		for k := range byField {
			if !inCode[k] && k != "*" && !inlined {
				t.Errorf("simonly.go says %s reads the key %q, and its code does not name it", typ, k)
			}
		}
		if byField["*"] || inlined { // inlined: any other key is the name of an entry
			continue
		}
		err := yaml.Unmarshal([]byte("zz-unknown: 1\n"), reflect.New(typ).Interface())
		if err == nil || !strings.Contains(err.Error(), "zz-unknown") {
			t.Errorf("%s does not refuse a key its code does not name (error %v): refuse it there, or give simHandKeys a field for \"*\" if it is free-form", typ, err)
		}
	}
}

func TestSimOnlyKeyLookup(t *testing.T) {
	for path, want := range map[string]simDecision{
		"server":                     simKeep,
		"server.online-edits":        simKeep,
		"server.tls":                 simOff,
		"server.tls.cert":            simOff, // covered by the key above it
		"drivers.host":               simDriver,
		"channels.host":              simChannel,
		"retain.file":                simState,
		"audit.path":                 simState,
		"audit.sink":                 simOff,
		"alarms.notify.webhook":      simOff,
		"alarms.channels.email.smtp": simOff,
		"sparkplug.broker":           simOff,
	} {
		if got, ok := simKeyFor(path); !ok || got != want {
			t.Errorf("%s: decision %v, %v; want %v", path, got, ok, want)
		}
	}
	for _, path := range []string{"", "webhook", "server.webhook", "tasks.webhook", "alarms.notify.webhooks", "name.x",
		// A free-form mapping's own names: the walk takes them by its "*",
		// and here they stay undecided.
		"wirings.sources.address", "wirings.members.address", "instances.wire.address", "server.*"} {
		if got, ok := simKeyFor(path); ok {
			t.Errorf("%q: decision %v for a key nobody decided on", path, got)
		}
	}
}

// driverKinds is every type: buildDriver has a case for, read from its source.
func driverKinds(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "project_full.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "buildDriver" {
			continue
		}
		for _, st := range fn.Body.List {
			sw, ok := st.(*ast.SwitchStmt)
			if !ok {
				continue
			}
			call, ok := sw.Tag.(*ast.CallExpr) // strings.ToLower(d.Type)
			if !ok || len(call.Args) != 1 {
				continue
			}
			if arg, ok := call.Args[0].(*ast.SelectorExpr); !ok || arg.Sel.Name != "Type" {
				continue
			}
			for _, c := range sw.Body.List {
				for _, e := range c.(*ast.CaseClause).List {
					lit, ok := e.(*ast.BasicLit)
					if !ok {
						t.Fatalf("buildDriver has a case that is not a plain string: teach this test to read it")
					}
					k, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					kinds = append(kinds, k)
				}
			}
		}
	}
	return kinds
}

// A new driver kind is refused in sim-only until somebody decides whether it
// may run as it is.
func TestSimOnlyDecidesEveryDriverKind(t *testing.T) {
	kinds := driverKinds(t)
	for _, k := range kinds {
		if _, ok := simDriverFor(k); !ok {
			t.Errorf("driver type %q has no sim-only decision: add it to simDrivers (simonly.go). Only a driver that reaches nothing outside the process but project files may run; the rest are replaced", k)
		}
	}
	for k := range simDrivers {
		if !slices.Contains(kinds, k) {
			t.Errorf("simDrivers decides %q, which buildDriver does not know", k)
		}
	}
	// What the editor offers is built there too.
	s := loadSchema(t)
	for _, k := range enumOf(t, s, "driver", "type") {
		if !slices.Contains(kinds, k) {
			t.Errorf("the schema offers driver type %q, and no case of buildDriver was found for it", k)
		}
	}

	if d, ok := simDriverFor("Modbus"); !ok || d != simReplace {
		t.Errorf("Modbus: %v, %v; a type is matched without case, as buildDriver does", d, ok)
	}
	if _, ok := simDriverFor("bacnet"); ok {
		t.Error("a kind nobody decided on has a decision")
	}
	// The whole list of what runs, so that moving a kind here is seen.
	var run []string
	for k, d := range simDrivers {
		if d == simRun {
			run = append(run, k)
		}
	}
	slices.Sort(run)
	if want := []string{"", "memory", "replay", "runtime"}; !slices.Equal(run, want) {
		t.Errorf("drivers that run in sim-only: %q, want %q", run, want)
	}
}
