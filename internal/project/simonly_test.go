package project

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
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
			name, opts, _ := strings.Cut(f.Tag.Get("yaml"), ",")
			if !f.IsExported() || name == "-" {
				continue
			}
			found = true
			if strings.Contains(opts, "inline") {
				walk(at, f.Type, in)
				continue
			}
			if name == "" {
				name = strings.ToLower(f.Name) // yaml.v3's own rule
			}
			path := name
			if at != "" {
				path = at + "." + name
			}
			keys[path] = false
			if walk(path, f.Type, in) {
				keys[path] = true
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
	for _, path := range []string{"", "webhook", "server.webhook", "tasks.webhook", "alarms.notify.webhooks", "name.x"} {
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
