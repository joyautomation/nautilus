//go:build !js

package project

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/stproject"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/runtime"

	"gopkg.in/yaml.v3"
)

// enterForTest is sim-only for one test. A process cannot leave the mode;
// what it does as a whole is tested in a process of its own (cmd/naut).
func enterForTest(t *testing.T, dir string) []*SimError {
	t.Helper()
	s, problems, err := newSimRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	simMode.Store(s)
	t.Cleanup(func() { simMode.Store(nil); s.root.Close() })
	return problems
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if to, ok := strings.CutPrefix(text, "-> "); ok {
			if err := os.Symlink(to, p); err != nil {
				t.Skip("no symlinks here:", err)
			}
			continue
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// Every link that leads out of the project is found, whatever it is named and
// wherever it is, but for those only the HMI build could follow.
func TestSimWalk(t *testing.T) {
	box := t.TempDir()
	writeTree(t, box, map[string]string{"out/secret.st": "x", "out/dir/a.st": "x"})
	out := filepath.Join(box, "out")
	for name, c := range map[string]struct {
		files map[string]string
		want  string // the entry refused, "" for none
	}{
		"plain":                           {map[string]string{"a/b.st": "x"}, ""},
		"link inside":                     {map[string]string{"a/b.st": "x", "c.st": "-> a/b.st", "d": "-> a"}, ""},
		"file outside":                    {map[string]string{"a.st": "-> ../out/secret.st"}, "a.st"},
		"file outside, absolute":          {map[string]string{"a.st": "-> " + out + "/secret.st"}, "a.st"},
		"directory outside":               {map[string]string{"lib": "-> ../out/dir"}, "lib"},
		"over a link inside":              {map[string]string{"x/y": "-> z", "x/z": "-> ../../out"}, "x/y x/z"},
		"hidden directory":                {map[string]string{".a/b": "-> ../../out/secret.st"}, ".a/b"},
		"vendor":                          {map[string]string{"vendor/b.st": "-> ../../out/secret.st"}, "vendor/b.st"},
		"nothing there, outside":          {map[string]string{"a": "-> ../nothing"}, "a"},
		"nothing there, inside":           {map[string]string{"a": "-> nothing"}, ""},
		"nothing there, by a link":        {map[string]string{"x/y": "-> z", "x/z": "-> ../../nothing"}, "x/y x/z"},
		"nothing there, over a directory": {map[string]string{"d": "-> ../nothing", "a": "-> d/b"}, "a d"},
		"nothing there, inside by a link": {map[string]string{"a": "-> b", "b": "-> nothing"}, ""},
		"nothing there, out and back in":  {map[string]string{"a": "-> ../nothingthereoutandbackin/b"}, ""},
		"a circle":                        {map[string]string{"a": "-> b", "b": "-> a"}, "a b"},
		"package manager's":               {map[string]string{"hmi/node_modules/kit": "-> ../../../out"}, ""},
		"into node_modules":               {map[string]string{"node_modules/kit": "-> ../../out/dir", "lib": "-> node_modules/kit"}, "lib"},
		"into real node_modules":          {map[string]string{"node_modules/kit/a.st": "x", "lib": "-> node_modules/kit"}, "lib"},
		"into .git":                       {map[string]string{".git/x/a": "-> ../../../out", "lib": "-> .git/x"}, "lib"},
		"node_modules, other case":        {map[string]string{"lib/Node_Modules/a.st": "-> ../../../out/secret.st"}, "lib/Node_Modules/a.st"},
	} {
		t.Run(name, func(t *testing.T) {
			proj := filepath.Join(box, strings.Map(func(r rune) rune {
				if r < 'a' || r > 'z' {
					return -1
				}
				return r
			}, name))
			if err := os.Mkdir(proj, 0o755); err != nil {
				t.Fatal(err)
			}
			writeTree(t, proj, c.files)
			var got []string
			for _, p := range enterForTest(t, proj) {
				if p.ID != SimOutsideProject {
					t.Errorf("%s: ID %s", p.File, p.ID)
				}
				got = append(got, p.File)
				if strings.Contains(name, "outside") && p.Msg != "is a link to a place outside it: sim-only reads nothing from outside the project" {
					t.Errorf("%s: %s", p.File, p.Msg) // the same whether or not it is there
				}
			}
			if g := strings.Join(got, " "); g != c.want {
				t.Errorf("refused %q, want %q", g, c.want)
			}
		})
	}
}

// The file system itself refuses too: a link made after the walk, a path up
// and out, and the directories the walk left out.
func TestSimDirFS(t *testing.T) {
	box := t.TempDir()
	proj := filepath.Join(box, "proj")
	writeTree(t, box, map[string]string{
		"secret.yaml": "SECRET", "proj/sub/a.yaml": "a", "proj/node_modules/k.yaml": "k", "proj/.git/config": "c",
	})
	enterForTest(t, proj)
	writeTree(t, proj, map[string]string{"late.yaml": "-> ../secret.yaml", "sub/late": "-> ../.."})

	sub := DirFS(filepath.Join(proj, "sub"))
	if b, err := fs.ReadFile(sub, "a.yaml"); err != nil || string(b) != "a" {
		t.Errorf("a file of the project: %q, %v", b, err)
	}
	root := DirFS(proj)
	for _, name := range []string{"late.yaml", "sub/late/secret.yaml", "../secret.yaml", "node_modules/k.yaml", "NODE_MODULES/k.yaml", ".git/config"} {
		if b, err := fs.ReadFile(root, name); err == nil {
			t.Errorf("ReadFile %s: %q", name, b)
		}
		if f, err := root.Open(name); err == nil {
			f.Close()
			t.Errorf("Open %s worked", name)
		}
		if _, err := fs.Stat(root, name); err == nil {
			t.Errorf("Stat %s worked", name)
		}
	}
	list, err := fs.ReadDir(root, ".")
	var names []string
	for _, d := range list {
		names = append(names, d.Name())
	}
	if got := strings.Join(names, " "); got != "late.yaml sub" || err != nil {
		t.Errorf("ReadDir: %s, %v", got, err)
	}
	if _, err := fs.ReadFile(DirFS(box), "secret.yaml"); err == nil {
		t.Error("a directory above the project was opened")
	}
}

func TestSimPath(t *testing.T) {
	proj := t.TempDir()
	writeTree(t, proj, map[string]string{"site/a.yaml": ""})
	if SimPath(proj, "/etc/passwd") != nil {
		t.Error("a path was refused outside sim-only")
	}
	enterForTest(t, proj)
	for name, ok := range map[string]bool{
		"a.yaml": true, "./x/../a.yaml": true, "../a.yaml": true, // site/.. is the project
		"../../a.yaml": false, "x/../../../a.yaml": false, "/etc/passwd": false,
		"node_modules/a.yaml": false, "x/.GIT/a": false, "../node_modules/a": false,
	} {
		if err := SimPath(filepath.Join(proj, "site"), name); (err == nil) != ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

const simProgram = "PROGRAM P\nVAR_EXTERNAL Level : REAL; Pump : BOOL; END_VAR\nPump := Level > 1.0;\nEND_PROGRAM\n"

const simTags = `
tags:
  - {name: Level, role: input, type: REAL, init: 2.5}
  - {name: plc__Online, role: input, type: BOOL}
  - {name: Pump, role: output, init: false}
`

func simLoad(t *testing.T, files map[string]string) (*Project, error) {
	t.Helper()
	dir := t.TempDir()
	writeTree(t, dir, files)
	if p := enterForTest(t, dir); len(p) > 0 {
		t.Fatal(p[0])
	}
	return Load(DirFS(dir), "")
}

func replacedText(list []SimReplaced) string {
	var out []string
	for _, r := range list {
		s := r.Key + "=" + r.Action
		if r.Name != "" {
			s = r.Key + " " + r.Name + " " + r.Type + "=" + r.Action
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// What is off is gone before anything is built from the manifest, and each
// is said.
func TestSimManifestTakesOutWhatReachesOutside(t *testing.T) {
	proj, err := simLoad(t, map[string]string{
		"p.st": simProgram,
		"nautilus.yaml": `name: twin
tasks:
  - {program: p.st, scan: 50ms, cpu: 1, priority: 40}
server:
  addr: 0.0.0.0:80
  historian: http://192.0.2.1:9090
  online-edits: true
  tls: {cert: /etc/c.pem, key: /etc/k.pem}
  trusted-proxies: [192.0.2.0/24]
retain: {file: ../../r.json}
audit: {path: /var/lib/x, sink: postgres, dsn-env: HOME, keep-days: 7}
auth:
  state-dir: /var/lib/y
  users: {ann: [{role: operator}]}
sparkplug: {broker: "tcp://192.0.2.1:1883", group-id: g}
opcua: {endpoint: "opc.tcp://0.0.0.0:4840"}
parameters: {writeBack: commit}
alarms:
  journal: {keep: 10, sink: postgres, dsn-env: HOME}
  notify: [{webhook: "http://192.0.2.1/x"}, {log: true}]
channels:
  - {name: press, type: cip, host: 192.0.2.1}
driver: {type: eip, name: plc, host: 192.0.2.1, manifest: ../../x.yaml}
` + simTags,
	})
	if err != nil {
		t.Fatal(err)
	}
	const want = `alarms.journal.dsn-env=off
alarms.journal.sink=off
alarms.notify[0].webhook=off
audit.dsn-env=off
audit.path=state-dir
audit.sink=off
auth.state-dir=state-dir
channels press cip=offline
drivers plc eip=simulated
opcua=off
parameters=off
retain=state-dir
server.addr=off
server.historian=off
server.tls=off
server.trusted-proxies=off
sparkplug=off
tasks[0].cpu=off
tasks[0].priority=off`
	if got := replacedText(proj.SimReplaced); got != want {
		t.Errorf("replaced:\n%s\nwant:\n%s", got, want)
	}
	if proj.OPCUA != nil || proj.SparkplugWritable() != nil || proj.sparkplug != nil || proj.Server.HistorianURL != "" ||
		proj.Addr != "localhost:8080" || proj.tls != nil || len(proj.Server.TrustedProxies) > 0 || proj.Audit.Path != "" || proj.Audit.Sink != "" ||
		proj.AuthStateDir != "" || proj.Runtime.CPUs != nil || proj.Runtime.Priority != 0 || len(proj.Alarms.Notify) != 1 || !proj.Alarms.Notify[0].Log {
		t.Errorf("something that was said to be off is still there: %+v", proj)
	}
	if proj.Retain == nil || *proj.Retain != (RetainConfig{}) {
		t.Errorf("retain: %+v, want the section without its paths", proj.Retain)
	}
	if !proj.Server.OnlineEdits || proj.Audit.KeepDays != 7 || proj.Auth == nil || !proj.Auth.HasUsers() {
		t.Error("a kept key was lost")
	}
	if _, ok := proj.Runtime.Channels[0].Channel.(offlineChannel); !ok {
		t.Errorf("channel: %T", proj.Runtime.Channels[0].Channel)
	}
	// And the twin runs: inputs at their init, the device online.
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	for tag, want := range map[string]any{"Level": 2.5, "plc__Online": true, "Pump": true} {
		if got, _ := rt.Tags().ReadPath(tag); got != want {
			t.Errorf("%s = %v, want %v", tag, got, want)
		}
	}
}

// A YAML alias or merge does not carry a key past the table.
func TestSimManifestSeesThroughAliases(t *testing.T) {
	proj, err := simLoad(t, map[string]string{
		"p.st": simProgram, "q.st": strings.ReplaceAll(simProgram, "PROGRAM P", "PROGRAM Q"),
		"nautilus.yaml": "tasks:\n  - &t {program: p.st, cpu: 1}\n  - {<<: *t, name: two, program: q.st}\n" + simTags,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := replacedText(proj.SimReplaced); got != "tasks[0].cpu=off\ntasks[1].cpu=off" || proj.Runtime.Tasks[0].CPUs != nil {
		t.Errorf("replaced %s; second task's CPUs %v", got, proj.Runtime.Tasks[0].CPUs)
	}
}

// A key nobody has decided on is refused when it is set, in the manifest and
// in a file it names, and the rest of the project is not.
func TestSimManifestRefusesAnUndecidedKey(t *testing.T) {
	old := simKeys
	t.Cleanup(func() { simKeys = old })
	simKeys = slices.Clone(old)
	for i, r := range simKeys {
		drop := map[string]string{"server": "interval", "tags": "unit"}[r.at]
		if drop != "" && r.do == simKeep {
			simKeys[i].keys = strings.Join(slices.DeleteFunc(strings.Fields(r.keys), func(k string) bool { return k == drop }), " ")
		}
	}
	const tasks = "tasks: [{program: p.st}]\n"
	for name, c := range map[string]struct {
		files map[string]string
		key   string
	}{
		"not set":       {map[string]string{"nautilus.yaml": tasks + "server: {online-edits: true}\n" + simTags}, ""},
		"set":           {map[string]string{"nautilus.yaml": tasks + "server: {interval: 1s}\n" + simTags}, "server.interval"},
		"in a tag file": {map[string]string{"nautilus.yaml": tasks + "tag-files: [t.yaml]\n" + simTags, "t.yaml": "- {name: X, role: state, init: 1, unit: m}\n"}, "tags[0].unit"},
	} {
		t.Run(name, func(t *testing.T) {
			c.files["p.st"] = simProgram
			_, err := simLoad(t, c.files)
			var sim *SimError
			switch {
			case c.key == "" && err != nil:
				t.Error(err)
			case c.key != "" && (!errors.As(err, &sim) || sim.ID != SimUndecidedKey || !strings.Contains(sim.Msg, c.key)):
				t.Errorf("error %v, want %s naming %s", err, SimUndecidedKey, c.key)
			}
		})
	}
}

// Whatever kind a driver is, what is built is simulated or is on the short
// list of what runs, and its settings are not even looked at.
func TestSimBuildsNoRealDriver(t *testing.T) {
	enterForTest(t, t.TempDir())
	for _, kind := range driverKinds(t) {
		d, err := buildDriver(DirFS("."), DriverConfig{Type: strings.ToUpper(kind), Host: "192.0.2.1"})
		do, _ := simDriverFor(kind)
		_, isSim := d.(*simulated)
		if do == simReplace && (!isSim || err != nil) || do == simRun && isSim {
			t.Errorf("%q: built %T, %v", kind, d, err)
		}
	}
	var sim *SimError
	if d, err := buildDriver(DirFS("."), DriverConfig{Type: "bacnet"}); !errors.As(err, &sim) || sim.ID != SimUndecidedDriver {
		t.Errorf("a kind nobody decided on: built %T, %v", d, err)
	}
}

// Live I/O reads the manifest's drivers anew and connects to them. Nothing
// wires it in sim-only, and it refuses when something does.
func TestSimRefusesLiveIO(t *testing.T) {
	probe := func() (nio.Driver, error) {
		c := &IOCandidate{configs: map[string]DriverConfig{"a": {Type: "modbus"}}, units: map[string]ioUnit{"a/d": {driver: "a", device: "d", typ: "modbus", src: modbus.Source{Host: "192.0.2.1", Port: 502}}}}
		targets := probeTargets(c, []IOChange{{Driver: "a", Device: "d"}}, nil)
		if len(targets) != 1 {
			t.Fatalf("%d targets", len(targets))
		}
		return targets[0].build()
	}
	live := func() error {
		_, err := NewIOConfig(&Project{}, nil, DirFS(t.TempDir()), "")
		return err
	}
	if _, err := probe(); errors.Is(err, errSimLiveIO) {
		t.Error("a probe is refused outside sim-only")
	}
	if err := live(); errors.Is(err, errSimLiveIO) {
		t.Error("live I/O is refused outside sim-only")
	}
	enterForTest(t, t.TempDir())
	if d, err := probe(); !errors.Is(err, errSimLiveIO) {
		t.Errorf("a probe built %T, %v", d, err)
	}
	if err := live(); !errors.Is(err, errSimLiveIO) {
		t.Errorf("live I/O: %v", err)
	}
}

// The runtime's own status driver beside replaced ones: each tag has one
// owner, and the replaced ones collapse to one.
func TestSimDriversBesideOneThatRuns(t *testing.T) {
	proj, err := simLoad(t, map[string]string{
		"p.st": simProgram,
		"nautilus.yaml": `tasks: [{program: p.st}]
drivers:
  - {type: eip, name: plc}
  - {type: modbus}
  - {type: runtime, name: health, tags: [{name: Faulting, task: main, status: faulting}]}
` + simTags + "  - {name: Faulting, role: input, type: BOOL}\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := replacedText(proj.SimReplaced); got != "drivers modbus modbus=simulated\ndrivers plc eip=simulated" {
		t.Error(got)
	}
	m, ok := proj.Runtime.Driver.(*nio.Multi)
	if !ok || len(m.Children()) != 2 {
		t.Fatalf("driver: %T", proj.Runtime.Driver)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	for tag, want := range map[string]any{"Level": 2.5, "plc__Online": true, "Pump": true, "Faulting": false} {
		if got, _ := rt.Tags().ReadPath(tag); got != want {
			t.Errorf("%s = %v, want %v", tag, got, want)
		}
	}
	d, _ := m.Child("plc")
	if got, _ := d.ReadInputs(); got["Pump"] != true {
		t.Error("the simulated driver did not get the output")
	}
}

// A search for a file's manifest or library root ends at the project, and a
// second task's program is not read from outside it.
func TestSimLooksNowhereAbove(t *testing.T) {
	box := t.TempDir()
	proj := filepath.Join(box, "lib", "proj")
	writeTree(t, box, map[string]string{
		"nautilus.yaml":     "tasks: [{program: lib/proj/lib/a.st}, {program: up.st}]\ntags: [{name: Above, role: state, init: 1}]\n",
		"up.st":             "PROGRAM Up\nEND_PROGRAM\n",
		"lib/l.st":          "FUNCTION_BLOCK Above\nEND_FUNCTION_BLOCK\n",
		"lib/proj/sim.yaml": "tasks: [{program: lib/a.st}]\n",
		"lib/proj/lib/a.st": simProgram,
	})
	file := filepath.Join(proj, "lib", "a.st")
	if len(TagDefsFor(file)) == 0 || len(PeersFor(file, nil, nil)) == 0 || stproject.ProjectRoot(file) == filepath.Dir(file) {
		t.Fatal("without the mode the directory above is not looked at: the test shows nothing")
	}
	if os.Getenv("NAUT_TEST_SIM_ABOVE") == "" {
		t.Setenv("NAUT_TEST_SIM_ABOVE", "1")
		again(t) // the stop cannot be taken back
		return
	}
	if _, err := EnterSimOnly(proj); err != nil {
		t.Fatal(err)
	}
	if d := TagDefsFor(file); len(d) > 0 {
		t.Errorf("tags from above: %v", d)
	}
	if p := PeersFor(file, nil, nil); len(p) > 0 {
		t.Errorf("peers from above: %v", p)
	}
	if r := stproject.ProjectRoot(file); r != filepath.Dir(file) {
		t.Errorf("root %s", r)
	}
	if _, err := EnterSimOnly(box); err == nil || !SimOnly() {
		t.Error("the mode was entered again, for another directory")
	}

	writeTree(t, proj, map[string]string{"nautilus.yaml": "tasks: [{program: lib/a.st}, {program: ../../up.st}]\n"})
	if p := PeersFor(file, nil, nil); len(p) != 1 {
		t.Errorf("%d peers, want the one inside", len(p))
	}
}

// again runs the calling test in a process of its own.
func again(t *testing.T) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
		t.Errorf("%v\n%s", err, out)
	}
}

// Everything a manifest names is folded in before the last look at it, and
// nothing after: what came later would not be decided.
func TestSimManifestIsTheLastToTouchTheManifest(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "project.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "readManifest" {
			continue
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch f := call.Fun.(type) {
			case *ast.Ident:
				name = f.Name
			case *ast.SelectorExpr:
				name = f.Sel.Name
			}
			reads := slices.ContainsFunc(call.Args, func(a ast.Expr) bool { id, ok := a.(*ast.Ident); return ok && id.Name == "fsys" })
			if reads || name == "simManifest" || name == "Decode" {
				calls = append(calls, name)
			}
			return true
		})
	}
	first, last := slices.Index(calls, "simManifest"), len(calls)-1
	if len(calls) < 8 || calls[last] != "simManifest" || first == last || calls[first-1] != "Decode" {
		t.Errorf("readManifest reads files and looks at the manifest in this order: %v\nwant simManifest right after Decode, so that nothing uses a key that is off, and again after the last file", calls)
	}
}

// What the walk over a manifest cannot judge is refused, not let through.
func TestSimWalkFailsClosed(t *testing.T) {
	type odd struct {
		Name   string `yaml:"name"`
		Hidden string `yaml:"-"`
		inner  string
		Kind   any               `yaml:"scan"`
		Plain  map[string]string `yaml:"late-threshold"`
	}
	for name, c := range map[string]struct {
		v   odd
		key string
	}{
		"a kept key":          {odd{Name: "a"}, ""},
		"a field of no key":   {odd{Hidden: "x"}, "tasks.Hidden"},
		"an unexported field": {odd{inner: "x"}, "tasks.inner"},
		"a free value":        {odd{Kind: map[string]any{"url": "x"}}, "tasks.scan"},
		"a map of free keys":  {odd{Plain: map[string]string{"url": "x"}}, "tasks.late-threshold"},
	} {
		w := simWalk{seen: map[string]bool{}}
		err := w.value(reflect.ValueOf(&c.v).Elem(), "tasks", "tasks", nil)
		var sim *SimError
		if c.key == "" && err != nil || c.key != "" && (!errors.As(err, &sim) || sim.ID != SimUndecidedKey || !strings.HasPrefix(sim.Msg, c.key+":")) {
			t.Errorf("%s: %v, want it to name %q", name, err, c.key)
		}
	}
}

// Wirings and instances have mappings whose keys are the project's own names
// (a source, a driver's setting). The walk takes those that hold free values
// as they are, and judges what is under a source's name by the table.
func TestSimWalkTakesNamesTheProjectMakesUp(t *testing.T) {
	const text = `
wirings:
  - type: Skid
    sources: {a: {driver: modbus, endpoint: 192.0.2.1, made-up: 1}}
    members: {M: {both: a, read: {table: coil, made-up: 2}, write: {made-up: {deep: 3}}}}
instances:
  - name: S1
    type: Skid
    offline-alarm: {a: {priority: low}, b: false}
    wire: {M: {both: a, read: {made-up: 4}, write: {made-up: 5}}}
`
	read := func() *Manifest {
		var m Manifest
		if err := yaml.Unmarshal([]byte(text), &m); err != nil {
			t.Fatal(err)
		}
		return &m
	}
	enterForTest(t, t.TempDir())
	m := read()
	if len(m.Instances[0].OfflineAlarm.BySource) != 2 || m.Wirings[0].Members["M"].Read["made-up"] != 2 {
		t.Fatalf("the test's manifest does not read as meant: %+v", m)
	}
	if err := simManifest(m, "x"); err != nil || len(m.sim) > 0 {
		t.Fatalf("error %v, replaced %v", err, m.sim)
	}
	if !reflect.DeepEqual(m, read()) {
		t.Errorf("the walk changed the manifest:\n%+v\nwas\n%+v", m, read())
	}

	old := simKeys
	t.Cleanup(func() { simKeys = old })
	simKeys = slices.Clone(old)
	for i, r := range simKeys {
		if r.at == "instances.offline-alarm" {
			simKeys[i].keys = strings.Replace(r.keys, "priority", "", 1)
		}
	}
	var sim *SimError
	if err := simManifest(read(), "x"); !errors.As(err, &sim) || sim.ID != SimUndecidedKey || !strings.HasPrefix(sim.Msg, "instances[0].offline-alarm.a.priority:") {
		t.Errorf("error %v, want it to name instances[0].offline-alarm.a.priority", err)
	}
}

// Of several things wrong in a mapping, the one named is the same every time.
func TestSimWalkTakesAMappingInOrder(t *testing.T) {
	type odd struct {
		Hidden string `yaml:"-"`
	}
	v := map[string]odd{}
	for _, k := range strings.Split("hgfedcba", "") {
		v[k] = odd{Hidden: "x"}
	}
	for range 20 {
		w := simWalk{seen: map[string]bool{}}
		if err := w.value(reflect.ValueOf(v), "tasks", "tasks", nil); err == nil || !strings.HasPrefix(err.Error(), "tasks.a.Hidden:") {
			t.Fatalf("%v, want tasks.a.Hidden", err)
		}
	}
}

// The fields no key sets and the values that are free are listed, so that a
// new one is met here and not by the first project that has it.
func TestSimOnlyKnowsWhatItCannotJudge(t *testing.T) {
	noKey, free := map[string]bool{}, map[string]bool{}
	var walk func(at string, typ reflect.Type, in []reflect.Type)
	walk = func(at string, typ reflect.Type, in []reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Map {
			if simPlainMap(typ) {
				free[at] = true
			}
			typ = typ.Elem()
		}
		if typ.Kind() == reflect.Interface {
			free[at] = true
		}
		if typ.Kind() != reflect.Struct || slices.Contains(in, typ) {
			return
		}
		in = append(slices.Clone(in), typ)
		for i := range typ.NumField() {
			f := typ.Field(i)
			keys, inline := simFieldKeys(typ, f)
			if inline {
				walk(at, f.Type, in)
			} else if _, ok := simHandKeys[typ.String()][f.Name]; !ok && len(keys) == 0 {
				noKey[typ.String()+" "+f.Name] = true
			}
			for _, k := range keys {
				if do, _ := simRowKey(at, k); do == simKeep {
					walk(strings.TrimPrefix(at+"."+k, "."), f.Type, in)
				}
			}
		}
	}
	walk("", reflect.TypeFor[Manifest](), nil)
	listed := map[string]bool{}
	for typ, fields := range simNoKey {
		for _, f := range strings.Fields(fields) {
			listed[typ+" "+f] = true
		}
	}
	if !maps.Equal(noKey, listed) {
		t.Errorf("fields no key sets: %v\nsimNoKey lists: %v", slices.Sorted(maps.Keys(noKey)), slices.Sorted(maps.Keys(listed)))
	}
	if got, want := slices.Sorted(maps.Keys(free)), slices.Sorted(slices.Values(strings.Fields(simFreeValues))); !slices.Equal(got, want) {
		t.Errorf("free values: %v\nsimFreeValues lists: %v", got, want)
	}
}

// The one place check reads the manifest a second time for values it uses,
// the types of devices: rows, sees the rows and nothing that was unset.
func TestSimSecondReadOfTheManifestUsesOnlyKeptKeys(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "devicetypes.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	ast.Inspect(f, func(n ast.Node) bool {
		if fl, ok := n.(*ast.Field); ok && fl.Tag != nil {
			tag, _ := strconv.Unquote(fl.Tag.Value)
			keys = append(keys, reflect.StructTag(tag).Get("yaml"))
		}
		return true
	})
	if len(keys) == 0 {
		t.Fatal("devicetypes.go reads no key of the manifest: the test is out of date")
	}
	for _, k := range keys {
		if do, ok := simKeyFor(k); !ok || do != simKeep {
			t.Errorf("devicetypes.go reads %s from the file itself, where sim-only has not taken it out", k)
		}
	}
}
