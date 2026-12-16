//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const simArgsEnv = "NAUT_TEST_CHECK_ARGS"

// TestSimOnlyChild is naut check in a process of its own: sim-only is a
// setting of the process that nothing turns back.
func TestSimOnlyChild(t *testing.T) {
	raw := os.Getenv(simArgsEnv)
	if raw == "" {
		t.Skip("run by the other tests")
	}
	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		t.Fatal(err)
	}
	if args[0] == "run" {
		os.Exit(runRun(args[1:]))
	}
	os.Exit(runCheck(args[1:]))
}

type simRun struct {
	code        int
	out, errOut string
	report      struct {
		Render  string `json:"render"`
		SimOnly *struct {
			Replaced []struct{ Key, Name, Type, Action string } `json:"replaced"`
		} `json:"sim_only"`
		Diagnostics []struct{ File, Severity, ID, Message string } `json:"diagnostics"`
	}
}

func (r simRun) ids(severity string) string {
	var out []string
	for _, d := range r.report.Diagnostics {
		if d.Severity == severity && !slices.Contains(out, d.ID) {
			out = append(out, d.ID)
		}
	}
	slices.Sort(out)
	return strings.Join(out, " ")
}

// nautIn runs naut with args in dir.
func nautIn(t *testing.T, dir string, env []string, args ...string) simRun {
	t.Helper()
	raw, _ := json.Marshal(args)
	cmd := exec.Command(os.Args[0], "-test.run=^TestSimOnlyChild$")
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), simArgsEnv+"="+string(raw)), env...)
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := time.AfterFunc(2*time.Minute, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	if !stop.Stop() {
		t.Errorf("naut %v did not end", args)
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatal(err)
	}
	r := simRun{code: cmd.ProcessState.ExitCode(), out: out.String(), errOut: errOut.String()}
	if slices.Contains(args, "--json") && r.code != 2 {
		if err := json.Unmarshal(out.Bytes(), &r.report); err != nil {
			t.Fatalf("output is not JSON: %v\n%s\n%s", err, out.String(), errOut.String())
		}
	}
	return r
}

func simTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		var err error
		if to, ok := strings.CutPrefix(text, "-> "); ok {
			err = os.Symlink(to, p)
		} else {
			err = os.WriteFile(p, []byte(text), 0o755)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

const simMarker = "MARKER_FROM_OUTSIDE"

const simST = "PROGRAM P\nVAR_EXTERNAL Level : REAL; Pump : BOOL; END_VAR\nPump := Level > 1.0;\nEND_PROGRAM\n"

const simYAML = "tasks: [{program: p.st}]\ntags:\n  - {name: Level, role: input, type: REAL, init: 2.5}\n  - {name: Pump, role: output, init: false}\n"

// tripwire is a named pipe: its writing end opens only while somebody has it
// open to read, so a read of it is seen and not guessed at. The reader is
// given the marker.
func tripwire(t *testing.T, path string) (read func() bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skip("no named pipes here:", err)
	}
	var seen atomic.Bool
	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Millisecond):
			}
			if f, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				seen.Store(true)
				_, _ = f.WriteString(simMarker)
				f.Close()
			}
		}
	}()
	return seen.Load
}

// Each way a project can name a file outside itself. The plain check reads
// the file, which shows that the case is one; sim-only does not, and says so.
func TestSimOnlyReadsNothingOutside(t *testing.T) {
	const virt = "devices:\n  - {name: V, profile: %s, endpoint: 127.0.0.1}\n"
	for name, c := range map[string]struct {
		wire  string // the file outside, below the directory beside the project
		files map[string]string
		args  []string
		want  string // the IDs of the errors
		fifo  bool   // the plain check can read a pipe here
	}{
		"a linked program": {"x.st", map[string]string{"nautilus.yaml": simYAML, "p.st": "-> ../out/x.st"}, nil, "sim/outside-project", true},
		"a linked file nobody names": {"x.st", map[string]string{"nautilus.yaml": simYAML, "p.st": simST, "deep/er/q.st": "-> ../../../out/x.st"}, nil,
			"sim/outside-project", true},
		"a linked lib/":     {"lib/x.st", map[string]string{"nautilus.yaml": simYAML, "p.st": simST, "lib": "-> ../out/lib"}, nil, "sim/outside-project", false},
		"a linked manifest": {"x.yaml", map[string]string{"nautilus.yaml": "-> ../out/x.yaml"}, nil, "sim/outside-project", true},
		"a linked screen": {"x.json", map[string]string{"nautilus.yaml": simYAML, "p.st": simST, "plant.mimic.json": "-> ../out/x.json"}, nil,
			"sim/outside-project", true},
		"a virtual device's profile": {"x.yaml", map[string]string{"nautilus.yaml": simYAML, "p.st": simST,
			"virtual-devices.yaml": strings.ReplaceAll(virt, "%s", `"../out/x.yaml"`)}, nil, "sim/outside-project", true},
		"a virtual device's profile, absolute": {"x.yaml", map[string]string{"nautilus.yaml": simYAML, "p.st": simST,
			"virtual-devices.yaml": strings.ReplaceAll(virt, "%s", `"OUT/x.yaml"`)}, nil, "sim/outside-project", true},
		"a process model": {"x.st", map[string]string{"nautilus.yaml": simYAML, "p.st": simST,
			"virtual-devices.yaml": "devices: []\nmodel: {program: ../out/x.st}\n"}, nil, "sim/outside-project", false},
		"the Logix hardware file": {"x.L5X", map[string]string{"nautilus.yaml": simYAML + "target: {logix: {hardware: ../out/x.L5X}}\n", "p.st": simST}, nil,
			"sim/outside-project", true},
		"a Logix routine's file": {"x.st", map[string]string{"nautilus.yaml": simYAML + "target: {logix: {programs: [{name: P, main: M, routines: [{name: M, file: ../out/x.st}]}]}}\n", "p.st": simST}, nil,
			"logix/programs", true},
		"a program": {"x.st", map[string]string{"nautilus.yaml": strings.ReplaceAll(simYAML, "p.st", "../out/x.st") + "target: {siemens: {}}\n", "p.st": simST}, nil,
			"manifest/missing-file", false},
		"a tag file": {"x.yaml", map[string]string{"nautilus.yaml": simYAML + "tag-files: [../out/x.yaml]\n", "p.st": simST}, nil,
			"manifest/missing-file", true},
		"a device row's profile": {"x.yaml", map[string]string{"nautilus.yaml": simYAML + "devices: [{name: V, profile: ../../out/x, endpoint: 192.0.2.1}]\n", "p.st": simST}, nil,
			"manifest/load", false},
		"a manifest above": {"../nautilus.yaml", map[string]string{"sim.yaml": simYAML, "p.st": simST}, []string{"-m", "sim.yaml"}, "", true},
		"a page's import": {"x.js", map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST,
			"hmi/src/routes/+page.svelte": "<script>import x from '../../../../out/x.js'; console.log(x)</script>\n"}, nil, "sim/outside-project", true},
		"a driver's password file": {"pw", map[string]string{"nautilus.yaml": simYAML + "drivers: [{type: siemens, name: plc, host: 192.0.2.1, username: u, password-file: 'OUT/pw', manifest: m.yaml}]\n", "p.st": simST,
			"m.yaml": "tags: []\n"}, nil, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, sim := range []bool{false, true} {
				box, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				// Two down, so that "above" is still in the test's own place.
				proj, out := filepath.Join(box, "a", "proj"), filepath.Join(box, "a", "out")
				read := tripwire(t, filepath.Join(out, filepath.FromSlash(c.wire)))
				files := map[string]string{}
				for f, text := range c.files {
					files[f] = strings.ReplaceAll(text, "OUT", out)
				}
				simTree(t, proj, files)
				args := append([]string{"check", "--json"}, c.args...)
				if !sim {
					nautIn(t, box, nil, append(args, "--render=false", proj)...)
					if !read() && c.fifo {
						t.Errorf("the plain check did not read %s: this case shows nothing", c.wire)
					}
					continue
				}
				r := nautIn(t, box, nil, append(args, "--sim-only", proj)...)
				if read() {
					t.Errorf("%s was read", c.wire)
				}
				if strings.Contains(r.out+r.errOut, simMarker) {
					t.Errorf("the file's content is in the output:\n%s%s", r.out, r.errOut)
				}
				if got := r.ids("error"); got != c.want || (r.code == 0) != (c.want == "") {
					t.Errorf("exit %d, errors %q, want %q\n%s%s", r.code, got, c.want, r.out, r.errOut)
				}
			}
		})
	}
}

// Every section that could reach something, aimed at a listener and at files
// outside: no connection, no process, nothing written, and all of it listed.
func TestSimOnlyReachesNothing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	var calls atomic.Int32
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			calls.Add(1)
			c.Close()
		}
	}()
	at := ln.Addr().String()
	host, port, _ := net.SplitHostPort(at)
	box := t.TempDir()
	proj, out, bin := filepath.Join(box, "proj"), filepath.Join(box, "out"), filepath.Join(box, "bin")
	stub := "#!/bin/sh\necho \"$0 $*\" >> " + filepath.Join(box, "ran") + "\nexit 1\n"
	simTree(t, bin, map[string]string{"git": stub, "chromium": stub, "google-chrome": stub, "node": stub, "npm": stub, "sh": stub})
	simTree(t, out, map[string]string{"secret": simMarker, "r.json": simMarker, "state/users.json": simMarker})
	simTree(t, proj, map[string]string{
		"p.st":                        simST,
		".git/config":                 "[core]\n\tfsmonitor = " + filepath.Join(bin, "git") + "\n",
		".git/HEAD":                   "ref: refs/heads/main\n",
		"hmi/src/routes/+page.svelte": "<h1>twin</h1>\n",
		"nautilus.yaml": strings.NewReplacer("AT", at, "HOST", host, "PORT", port, "OUT", out).Replace(simYAML + `
server: {hmi: hmi, addr: "AT", historian: "http://AT", tls: {cert: OUT/secret, key: OUT/secret}}
retain: {file: OUT/r.json}
audit: {path: OUT/audit, sink: postgres, dsn-env: SIM_DSN}
auth: {state-dir: OUT/state, users: {ann: [{role: operator}]}, oidc: {issuer: "http://AT", client-id: x}}
sparkplug: {broker: "tcp://AT", group-id: g, edge-node: n, store-forward-file: OUT/sf}
opcua: {endpoint: "opc.tcp://AT", pki: OUT/pki}
alarms: {journal: {sink: postgres, dsn-env: SIM_DSN}, notify: [{webhook: "http://AT/x"}]}
channels: [{name: press, type: cip, host: HOST, port: PORT}]
drivers:
  - {type: eip, name: a, host: "AT", manifest: OUT/secret}
  - {type: opcua-client, name: b, endpoint: "opc.tcp://AT", manifest: ../out/secret}
  - {type: modbus, name: c, host: "AT"}
  - {type: prometheus, name: d, manifest: gone.yaml}
`),
	})
	before := treeState(t, out)
	r := nautIn(t, box, []string{"PATH=" + bin, "NAUT_BROWSER=" + filepath.Join(bin, "chromium"), "SIM_DSN=postgres://u:p@" + at + "/d",
		"NAUTILUS_HISTORIAN_URL=http://" + at}, "check", "--json", "--sim-only", proj)
	if r.code != 0 || r.ids("error") != "" {
		t.Errorf("exit %d, errors %s\n%s%s", r.code, r.ids("error"), r.out, r.errOut)
	}
	if n := calls.Load(); n > 0 {
		t.Errorf("%d connections", n)
	}
	if ran, err := os.ReadFile(filepath.Join(box, "ran")); err == nil {
		t.Errorf("processes were started:\n%s", ran)
	}
	if after := treeState(t, out); after != before {
		t.Errorf("outside the project, before:\n%s\nafter:\n%s", before, after)
	}
	if strings.Contains(r.out+r.errOut, simMarker) {
		t.Error("a file from outside is in the output")
	}
	if r.report.Render != "off" {
		t.Errorf("render: %s", r.report.Render)
	}
	if r.report.SimOnly == nil {
		t.Fatal("no sim_only in the JSON")
	}
	var got []string
	for _, x := range r.report.SimOnly.Replaced {
		got = append(got, strings.TrimSpace(x.Key+" "+x.Name)+"="+x.Action)
	}
	slices.Sort(got)
	want := strings.Fields(`alarms.journal.dsn-env=off alarms.journal.sink=off alarms.notify[0].webhook=off audit.dsn-env=off audit.path=state-dir
		audit.sink=off auth.oidc=off auth.state-dir=state-dir channels_press=offline drivers_a=simulated drivers_b=simulated drivers_c=simulated
		drivers_d=simulated opcua=off retain=state-dir server.addr=off server.historian=off server.tls=off sparkplug=off`)
	if g := strings.Fields(strings.ReplaceAll(strings.Join(got, "\n"), " ", "_")); !slices.Equal(g, want) {
		t.Errorf("replaced:\n%s\nwant:\n%s", strings.Join(g, " "), strings.Join(want, " "))
	}
	infos := 0
	for _, d := range r.report.Diagnostics {
		if d.ID == "sim/replaced" && d.Severity == "info" {
			infos++
		}
	}
	if infos != len(want) {
		t.Errorf("%d sim/replaced infos for %d in the JSON", infos, len(want))
	}
}

// treeState is every entry of a tree with its size and time.
func treeState(t *testing.T, dir string) string {
	t.Helper()
	var b strings.Builder
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := d.Info()
		if err == nil {
			b.WriteString(p + " " + i.Mode().String() + " " + i.ModTime().String() + "\n")
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// How the flag may be written. One that would do nothing must not pass.
func TestSimOnlyFlag(t *testing.T) {
	box := t.TempDir()
	simTree(t, box, map[string]string{
		"proj/nautilus.yaml": simYAML, "proj/p.st": simST, "proj/sub/q.st": "PROGRAM Q\nEND_PROGRAM\n",
		"disabled/nautilus.yaml": simYAML + "driver: {type: bacnet, name: x}\ncheck: {disable: [sim/undecided-driver]}\n", "disabled/p.st": simST,
		"allowed/nautilus.yaml": "# @allow sim/undecided-driver: test\n" + simYAML + "# @allow sim/undecided-driver: test\ndriver: {type: bacnet, name: x}\n", "allowed/p.st": "// @allow sim/undecided-driver: test\n" + simST,
		"undecided/nautilus.yaml": simYAML + "driver: {type: bacnet, name: x}\n", "undecided/p.st": simST,
	})
	for name, c := range map[string]struct {
		args []string
		code int
		says string
	}{
		"right":                   {[]string{"check", "--sim-only", "proj"}, 0, "2 file(s), 0 with errors"},
		"single dash":             {[]string{"check", "-sim-only", "proj"}, 0, ""},
		"after the path":          {[]string{"check", "proj", "--sim-only"}, 2, "after the path"},
		"after, =true":            {[]string{"check", "proj", "-sim-only=true"}, 2, "after the path"},
		"after, with JSON":        {[]string{"check", "proj", "--json", "--sim-only"}, 2, "after the path"},
		"a file":                  {[]string{"check", "--sim-only", "proj/p.st"}, 2, "not a directory"},
		"two directories":         {[]string{"check", "--sim-only", "proj", "undecided"}, 2, "one directory"},
		"no manifest there":       {[]string{"check", "--sim-only", "proj/sub"}, 2, "no nautilus.yaml"},
		"not there":               {[]string{"check", "--sim-only", "gone"}, 2, "not a directory"},
		"with render":             {[]string{"check", "--sim-only", "--render", "proj"}, 2, "no browser"},
		"-m outside":              {[]string{"check", "--sim-only", "-m", "../undecided/nautilus.yaml", "proj"}, 2, "not in it"},
		"disabled by the project": {[]string{"check", "--sim-only", "disabled"}, 1, "not a rule ID"},
		"allowed by the project":  {[]string{"check", "--sim-only", "allowed"}, 1, "bacnet"},
		"a driver unknown":        {[]string{"check", "--sim-only", "undecided"}, 1, "bacnet"},
		"run has none":            {[]string{"run", "--sim-only", "gone"}, 2, "not defined"},
		"run, after":              {[]string{"run", "gone", "--sim-only"}, 2, "after the path"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := nautIn(t, box, nil, c.args...)
			if r.code != c.code || !strings.Contains(r.out+r.errOut, c.says) {
				t.Errorf("exit %d, want %d saying %q\n%s%s", r.code, c.code, c.says, r.out, r.errOut)
			}
		})
	}
	if r := nautIn(t, box, nil, "check", "--json", "--render=false", "proj"); strings.Contains(r.out, "sim") {
		t.Errorf("a plain check speaks of sim-only:\n%s", r.out)
	}
}

// The walk at the start looks into no node_modules and no .git, and lets a
// link of either name be. That holds only while nothing else that reads a
// project looks into them: here each is full of links to pipes outside, with
// the names every reader looks for, in each place that is read.
func TestSimOnlyReadsNothingInWhatTheWalkSkips(t *testing.T) {
	names := strings.Fields("x.st x.ld x.fbd x.sfc x.L5X x.yaml x.test.yaml x.json x.mimic.json x.scene.json x.md x.js x.ts x.svelte x.component.json x.css " +
		"nautilus.yaml virtual-devices.yaml plant.yaml alarms.yaml package.json AGENTS.md app.html +page.svelte +layout.svelte +page.ts")
	target := fillManifest("http://127.0.0.1:1", "    controller-scoped:\n      - { name: Step }\n    programs: [{name: Fill, main: M, routines: [{name: M, file: Fill.ld}]}]\n")
	screen := func(text string) func(t *testing.T, proj string) {
		return func(t *testing.T, proj string) {
			simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, "hmi/src/routes/+page.svelte": text})
		}
	}
	const refused = "sim/outside-project"
	for name, c := range map[string]struct {
		make func(t *testing.T, proj string)
		in   string // the directories that hold a node_modules and a .git
		// The errors when those hold the links, and when they are links.
		// Nothing follows a linked directory.
		want, linked string
	}{
		"a Logix project": {func(t *testing.T, proj string) {
			simTree(t, proj, map[string]string{"nautilus.yaml": target, "Fill.ld": fillLadder, "lib/b.st": "FUNCTION_BLOCK B\nEND_FUNCTION_BLOCK\n"})
		}, ". lib sub", "", ""},
		"devices with ports": {func(t *testing.T, proj string) {
			if err := os.MkdirAll(proj, 0o755); err != nil {
				t.Fatal(err)
			}
			portsProjectIn(t, proj, "192.0.2.1", true)
			if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", proj}, io.Discard); code != 0 {
				t.Fatalf("devices add: exit %d", code)
			}
		}, ". lib iodd profiles", "", ""},
		"a screen": {screen("<h1>x</h1>\n"), ". hmi hmi/src", "", ""},
		"mimics and no page": {func(t *testing.T, proj string) {
			simTree(t, proj, map[string]string{"nautilus.yaml": simYAML, "p.st": simST, "Own.svelte": "<b>own</b>\n",
				"main.mimic.json": `{"schema": 1, "name": "main", "width": 400, "height": 300, "equipment": [{"id": "o", "component": "Own", "x": 10, "y": 10, "width": 40, "height": 40}]}`})
		}, ". screens", "", ""},
		// The build reads these as it reads any other directory, so it is the
		// one to refuse them.
		"a screen that takes every file": {screen("<script>const all = import.meta.glob('/**/*.js', {eager: true}); console.log(all)</script>\n"), ". hmi hmi/src", refused, ""},
		"a screen's routes":              {screen("<h1>x</h1>\n"), "hmi/src/routes", refused, ""},
		"a screen's static files":        {screen("<h1>x</h1>\n"), "hmi/static", refused, refused},
	} {
		for _, linked := range []bool{false, true} { // the directory itself is the link
			t.Run(name+map[bool]string{true: ", linked"}[linked], func(t *testing.T) {
				t.Parallel()
				want := c.want
				if linked {
					want = c.linked
				}
				box, err := filepath.EvalSymlinks(t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				proj, out := filepath.Join(box, "a", "proj"), filepath.Join(box, "a", "out")
				read := map[string]func() bool{}
				for _, n := range names {
					read[n] = tripwire(t, filepath.Join(out, n))
				}
				c.make(t, proj)
				for _, in := range strings.Fields(c.in) {
					for _, skipped := range []string{"node_modules", ".git"} {
						at := filepath.Join(proj, filepath.FromSlash(in), skipped)
						if linked {
							simTree(t, filepath.Dir(at), map[string]string{skipped: "-> " + out})
							continue
						}
						for _, n := range names {
							simTree(t, at, map[string]string{"deep/" + n: "-> " + filepath.Join(out, n)})
							if n != "nautilus.yaml" { // some pass over a directory that has one, whatever its name
								simTree(t, at, map[string]string{n: "-> " + filepath.Join(out, n)})
							}
						}
					}
				}
				r := nautIn(t, box, nil, "check", "--json", "--sim-only", proj)
				for _, n := range names {
					if read[n]() {
						t.Errorf("%s was read", n)
					}
				}
				if strings.Contains(r.out+r.errOut, simMarker) {
					t.Errorf("a file's content is in the output:\n%s%s", r.out, r.errOut)
				}
				if got := r.ids("error"); got != want || (r.code == 0) != (want == "") {
					t.Errorf("exit %d, errors %q, want %q\n%s%s", r.code, got, want, r.out, r.errOut)
				}
			})
		}
	}
}

// A page that imports from the project's own .git builds in a plain check, as
// it always has; only sim-only refuses it.
func TestSimOnlyAloneRefusesGitToAPage(t *testing.T) {
	dir := t.TempDir()
	simTree(t, dir, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, ".git/x.js": "export default 1\n",
		"hmi/src/routes/+page.svelte": "<script>import x from '../../../.git/x.js'; console.log(x)</script>\n"})
	if r := nautIn(t, dir, nil, "check", "--json", "--render=false", "."); r.code != 0 || r.ids("error") != "" {
		t.Errorf("plain: exit %d, errors %q\n%s%s", r.code, r.ids("error"), r.out, r.errOut)
	}
	r := nautIn(t, dir, nil, "check", "--json", "--sim-only", ".")
	if r.code != 1 || r.ids("error") != "sim/outside-project" || !strings.Contains(r.out, ".git/x.js") {
		t.Errorf("sim-only: exit %d, errors %q\n%s%s", r.code, r.ids("error"), r.out, r.errOut)
	}
}

// The sample of sim_only in the docs is what such a project prints, the order
// of the list and of its fields included.
func TestSimOnlyDocSample(t *testing.T) {
	dir := t.TempDir()
	simTree(t, dir, map[string]string{"p.st": simST, "nautilus.yaml": simYAML + `server: {historian: "http://192.0.2.1"}
retain: {file: r.json}
channels: [{name: press, type: cip, host: 192.0.2.1}]
drivers: [{type: eip, name: plc, host: 192.0.2.1, manifest: plc.yaml}]
`})
	r := nautIn(t, dir, nil, "check", "--json", "--sim-only", ".")
	var all struct {
		SimOnly json.RawMessage `json:"sim_only"`
	}
	if err := json.Unmarshal([]byte(r.out), &all); err != nil {
		t.Fatalf("%v\n%s%s", err, r.out, r.errOut)
	}
	var doc, got bytes.Buffer
	if err := json.Compact(&doc, []byte("{"+docSamples(t)[1]+"}")); err != nil {
		t.Fatal(err)
	}
	if err := json.Compact(&got, []byte(`{"sim_only":`+string(all.SimOnly)+"}")); err != nil {
		t.Fatal(err)
	}
	if doc.String() != got.String() {
		t.Errorf("the doc sample is not what the tool prints.\ndoc:  %s\ntool: %s", doc.String(), got.String())
	}
}
