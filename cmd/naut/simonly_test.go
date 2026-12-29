//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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

	"github.com/joyautomation/nautilus/internal/project"
)

const simArgsEnv = "NAUT_TEST_CHECK_ARGS"

// simStreamsEnv has the child say on descriptor 3 whether its streams are filtered.
const simStreamsEnv = "NAUT_TEST_SIM_STREAMS"

// simChildStart is what a test for one system does in the child before naut runs.
var simChildStart = func() {}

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
	do := map[string]func([]string) int{"run": runRun, "build": runBuild, "hmi": runHMI, "users": runUsers, "check": runCheck, "screens": simScreensChild, "retain": simRetainChild}[args[0]]
	simChildStart()
	realOut, realErr := os.Stdout, os.Stderr
	code := do(args[1:])
	if os.Getenv(simStreamsEnv) != "" {
		on := os.Stdout != realOut && os.Stderr != realErr && len(plainStreams) == 2 && (args[0] != "check" || chk.out == io.Writer(os.Stdout))
		fmt.Fprintf(os.NewFile(3, "probe"), "filtered %v\n", on)
	}
	os.Exit(code)
}

// simScreensChild builds a project's screens as naut run --sim-only does,
// prints what is left out of them, and is done.
func simScreensChild(args []string) int {
	if problems, err := project.EnterSimOnly(args[0]); err != nil || len(problems) > 0 {
		fmt.Println(err, problems)
		return 1
	}
	simState.Store(&simOnlyState{})
	proj, err := project.Load(project.DirFS(args[0]), project.ManifestName)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	fmt.Println(buildHMIForRun(proj, args[0], os.Stdout))
	return 0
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
	stop := time.AfterFunc(raceTimeScale*2*time.Minute, func() { _ = cmd.Process.Kill() })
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
			"hmi/src/routes/+page.svelte": "<script>import x from '../../../../out/x.js'; console.log(x)</script>\n"}, nil, "sim/outside-project", false}, // no check does (hmi_outside_test.go)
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
		"run, after":              {[]string{"run", "proj", "--sim-only"}, 2, "after the path"},
		"run, state-dir after":    {[]string{"run", "--sim-only", "proj", "--state-dir", "s"}, 2, "after the path"},
		"run, state-dir alone":    {[]string{"run", "--state-dir", "s", "proj"}, 2, "goes with --sim-only"},
		"run, sim-drivers alone":  {[]string{"run", "--sim-drivers=online", "proj"}, 2, "goes with --sim-only"},
		"run, retain alone":       {[]string{"run", "--retain-from-project", "proj"}, 2, "goes with --sim-only"},
		"run, retain after":       {[]string{"run", "--sim-only", "proj", "--retain-from-project"}, 2, "after the path"},
		"check, retain":           {[]string{"check", "--sim-only", "proj", "--retain-from-project"}, 2, "a flag of naut run"},
		"run, sim-drivers empty":  {[]string{"run", "--sim-drivers=", "proj"}, 2, "goes with --sim-only"},
		"run, empty in sim-only":  {[]string{"run", "--sim-only", "--sim-drivers=", "proj"}, 2, "online or offline"},
		"check, sim-drivers":      {[]string{"check", "--sim-only", "proj", "--sim-drivers=offline"}, 2, "a flag of naut run"},
		"check, state-dir":        {[]string{"check", "--sim-only", "proj", "--state-dir", "s"}, 2, "a flag of naut run"},
		"run, sim-drivers after":  {[]string{"run", "--sim-only", "proj", "--sim-drivers=offline"}, 2, "after the path"},
		"run, sim-drivers wrong":  {[]string{"run", "--sim-only", "--sim-drivers=off", "proj"}, 2, "online or offline"},
		"run, state in it":        {[]string{"run", "--sim-only", "--state-dir", "proj/s", "proj"}, 2, "is in the project"},
		"run, a file":             {[]string{"run", "--sim-only", "proj/p.st"}, 2, "not a directory"},
		"run, two directories":    {[]string{"run", "--sim-only", "proj", "undecided"}, 2, "one directory"},
		"run, no manifest there":  {[]string{"run", "--sim-only", "proj/sub"}, 2, "no nautilus.yaml"},
		"run, -m outside":         {[]string{"run", "--sim-only", "-m", "../undecided/nautilus.yaml", "proj"}, 2, "not in it"},
		"run, a driver unknown":   {[]string{"run", "--sim-only", "undecided"}, 1, "bacnet"},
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
				"main.mimic.json": `{"schema": 1, "name": "main", "canvas": {"width": 400, "height": 300}, "equipment": [{"id": "o", "component": "Own", "x": 10, "y": 10, "width": 40, "height": 40}]}`})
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

// A page may import a file below node_modules. The bundler would open what
// lies beside it, and above the project, for itself.
func TestSimOnlyReadsNothingBesideAnImport(t *testing.T) {
	box, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	proj := filepath.Join(box, "up", "proj")
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, "hmi/node_modules/kit/x.js": "export default 1\n", "hmi/node_modules/kit/lib/y.js": "export default 2\n",
		"hmi/src/routes/+page.svelte": "<script>import x from '../../node_modules/kit/x.js'; import y from '../../node_modules/kit/lib/y'; console.log(x, y)</script>\n"})
	read := map[string]func() bool{}
	for _, n := range []string{"package.json", ".pnp.data.json", ".pnp.cjs", ".pnp.js", "tsconfig.json", "jsconfig.json"} {
		for _, at := range []string{"hmi/node_modules/kit/", "hmi/node_modules/kit/lib/", "../"} {
			wire := filepath.Join(box, "out", strings.ReplaceAll(at, "/", "_")+n)
			read[at+n] = tripwire(t, wire)
			simTree(t, proj, map[string]string{at + n: "-> " + wire})
		}
	}
	if r := nautIn(t, box, nil, "check", "--json", "--sim-only", proj); r.code != 0 || strings.Contains(r.out+r.errOut, simMarker) {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.errOut)
	}
	for n, seen := range read {
		if seen() {
			t.Errorf("%s was read", n)
		}
	}
	// The plain check does read such a file, so the pipes are in the right places.
	nautIn(t, box, nil, "check", "--json", "--render=false", proj)
	for _, n := range []string{"hmi/node_modules/kit/package.json", "hmi/node_modules/kit/lib/package.json", "../package.json"} {
		if !read[n]() {
			t.Errorf("the plain check did not read %s", n)
		}
	}
}

// Above naut's own packages the bundler looks for a package.json and a
// .pnp.cjs, .pnp.js or .pnp.data.json, as the docs say, and for no tsconfig.json.
func TestSimOnlyReadsNoTsconfigAboveThePackages(t *testing.T) {
	t.Parallel()
	box := t.TempDir()
	read := tripwire(t, filepath.Join(box, "cache", "tsconfig.json"))
	proj := filepath.Join(box, "proj")
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, "hmi/src/routes/+page.svelte": "<p>x</p>\n"})
	r := nautIn(t, proj, []string{"NAUT_HMI_PACKS=", "HOME=" + filepath.Join(box, "cache"), "XDG_CACHE_HOME=" + filepath.Join(box, "cache")}, "check", "--json", "--sim-only", ".")
	if r.code != 0 || r.ids("error")+r.ids("warning") != "" {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.errOut)
	}
	if made, err := os.ReadDir(filepath.Join(box, "cache")); err != nil || len(made) < 2 {
		t.Fatalf("the packages are not below the test's directory: %v, %v", made, err)
	}
	if read() {
		t.Error("the tsconfig.json above naut's packages was read")
	}
}

// The bundler looks for what an import means by itself, and opens what it
// passes. Each route out of the project that this gives a page, or a file or a
// package.json beside it, that needs no link: the plain check goes there,
// sim-only does not, and says what it did not judge instead of failing it.
func TestSimOnlyBundlerSearchesNothing(t *testing.T) {
	const page = "hmi/src/routes/+page.svelte"
	const notJudged = "sim/screen-not-judged"
	for name, c := range map[string]struct {
		script string
		files  map[string]string
		warn   string // the IDs of sim-only's warnings
		err    string // and of its errors
		quiet  bool   // the plain check goes nowhere either: it must not start to
		shared bool   // nor does it here, but it does where that directory is shared
	}{
		"a pattern":                              {script: `import("../../../../out/" + location.hash)`, warn: notJudged, shared: true},
		"a template":                             {script: "import(`../../../../out/${location.hash}`)", warn: notJudged, shared: true},
		"a pattern in a choice":                  {script: `import(location.port ? "svelte" : "../../../../out/" + location.hash)`, warn: notJudged, shared: true},
		"a pattern with a comment and an escape": {script: `import /* ( */ ( /* "x" */ "\u002e./../../../out/" + location.hash)`, warn: notJudged, shared: true},
		"a pattern with a constant":              {script: `const d = "../../../../out/"; import(d + location.hash)`, warn: notJudged, quiet: true},
		"a pattern in require":                   {script: `console.log(r\u0065quire("../../../../out/" + location.hash))`, warn: notJudged, shared: true},
		"a pattern in markup":                    {script: `</script><button onclick={() => import("../../../../out/" + location.hash)}>x</button><script module>`, warn: notJudged, shared: true},
		"a pattern in a script": {script: `import "./x.js"`, warn: notJudged, shared: true,
			files: map[string]string{"hmi/src/routes/x.js": `import("../../../../out/" + location.hash)`}},
		"a pattern in TypeScript": {script: `import "./x"`, warn: notJudged, shared: true,
			files: map[string]string{"hmi/src/routes/x.ts": `import(("../../../../out/" as string) + location.hash)`}},
		"a pattern in a file with no extension": {script: `import "./x"`, warn: notJudged, shared: true,
			files: map[string]string{"hmi/src/routes/x": `import("../../../../out/" + location.hash)`}},
		"a pattern in a rune module": {script: `import "./x.svelte.ts"`, warn: notJudged, shared: true,
			files: map[string]string{"hmi/src/routes/x.svelte.ts": `export const f = () => import("../../../../out/" + location.hash)`}},
		"a module in a data: URL": {script: `import "data:text/javascript,import('./a/out/'+location.hash)"`, warn: notJudged, quiet: true},
		"a style sheet in a data: URL": {script: `import "./x.css"`, warn: notJudged, quiet: true,
			files: map[string]string{"hmi/src/routes/x.css": `@import "data:text/css,@import '../../../../out/x.css';";`}},
		"a # import": {script: `import x from "#x"; console.log(x)`, warn: notJudged,
			files: map[string]string{"hmi/package.json": `{"imports": {"#x": "pkg"}}`}},
		"a name with a colon":        {script: `import x from "pkg:y"; console.log(x)`, warn: notJudged},
		"a package's name with dots": {script: `import x from "three/src/../../../../../../../../../../../../../../OUT/x"; console.log(x)`, warn: notJudged, quiet: true},
		"a package's name, encoded":  {script: `import x from "three/%2e%2e/%2e%2e/x"; console.log(x)`, warn: notJudged, quiet: true},
		"a package.json's main":      {script: `import x from "./d"; console.log(x)`, warn: notJudged, files: map[string]string{"hmi/src/routes/d/package.json": `{"main": "../../../../../out/nothere.js"}`}},
		"a package.json's browser map": {script: `import x from "./x.js"; console.log(x)`,
			files: map[string]string{"hmi/src/routes/x.js": "export default 1\n", "hmi/package.json": `{"browser": {"./src/routes/x.js": "../../out/x.js"}}`}},
		"a link by a shorter name": {script: `import x from "../../node_modules/l"; console.log(x)`, err: "sim/outside-project", quiet: true,
			files: map[string]string{"hmi/node_modules/l.js": "-> ../../../out/x.js"}},
		"a link with a query": {script: `import x from "../../node_modules/l.js?v=1"; console.log(x)`, err: "sim/outside-project", quiet: true,
			files: map[string]string{"hmi/node_modules/l.js": "-> ../../../out/x.js"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			box, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			up := filepath.Join(box, "a")
			read := map[string]func() bool{}
			for _, at := range []string{"out", "out/deep", "node_modules/pkg", "node_modules/pkg:y"} {
				for _, n := range []string{"package.json", ".pnp.data.json", "tsconfig.json"} {
					read[at+"/"+n] = tripwire(t, filepath.Join(up, filepath.FromSlash(at), n))
				}
			}
			proj := filepath.Join(up, "proj")
			script := strings.ReplaceAll(c.script, "OUT", strings.TrimPrefix(filepath.ToSlash(filepath.Join(up, "out")), "/"))
			simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, page: "<script>" + script + "</script>\n"})
			simTree(t, up, map[string]string{"out/x.js": "export default '" + simMarker + "'\n"})
			simTree(t, proj, c.files)
			touched := func() (at []string) {
				for n, seen := range read {
					if seen() {
						at = append(at, n)
					}
				}
				slices.Sort(at)
				return at
			}
			r := nautIn(t, box, nil, "check", "--json", "--sim-only", proj)
			if at := touched(); len(at) > 0 {
				t.Errorf("read: %v", at)
			}
			if strings.Contains(r.out+r.errOut, simMarker) || r.ids("error") != c.err || r.ids("warning") != c.warn || (r.code == 0) != (c.err == "") {
				t.Errorf("exit %d, errors %q, want %q; warnings %q, want %q\n%s%s", r.code, r.ids("error"), c.err, r.ids("warning"), c.warn, r.out, r.errOut)
			}
			r = nautIn(t, box, nil, "check", "--json", "--render=false", proj)
			if at := touched(); (len(at) == 0) != (c.quiet || c.shared) {
				t.Errorf("the plain check read %v\n%s%s", at, r.out, r.errOut)
			}
			if c.shared {
				if got := r.ids("error"); got != "hmi/outside-project" {
					t.Errorf("the plain check: errors %q\n%s%s", got, r.out, r.errOut)
				}
				nautIn(t, box, []string{hmiSharedEnv + "=" + filepath.Join(up, "out")}, "check", "--json", "--render=false", proj)
				if len(touched()) == 0 {
					t.Error("shared, nothing was read either, so this shows nothing")
				}
			}
			if strings.Contains(r.out, "sim/") {
				t.Errorf("the plain check refuses something:\n%s", r.out)
			}
		})
	}
}

// What an npm package in the project does that its package.json decides is
// not judged; the rest of it builds, and a page's own mistakes stay errors.
func TestSimOnlyDoesNotFailAPackage(t *testing.T) {
	for name, c := range map[string]struct{ script, warn, err string }{
		"by its files":             {`import x from "../../node_modules/kit/lib/x.js"`, "", ""},
		"by its directory":         {`import x from "../../node_modules/kit"`, "sim/screen-not-judged", ""},
		"what a browser map hides": {`import x from "../../node_modules/kit/lib/node.js"`, "sim/screen-not-judged", ""},
		"by its name":              {`import x from "kit"`, "", "hmi/error"},
		"the page's own mistake":   {`import x from "./nothere.js"`, "", "hmi/error"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			proj := t.TempDir()
			simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST,
				"hmi/node_modules/kit/package.json": `{"name": "kit", "main": "lib/x.js", "browser": {"./lib/node.js": "./lib/x.js"}}`,
				"hmi/node_modules/kit/lib/x.js":     "export default 1\n",
				"hmi/node_modules/kit/lib/node.js":  "import fs from 'fs'; export default fs\n",
				"hmi/src/routes/+page.svelte":       "<script>" + c.script + "; console.log(x)</script>\n"})
			r := nautIn(t, proj, nil, "check", "--json", "--sim-only", proj)
			if r.ids("error") != c.err || r.ids("warning") != c.warn {
				t.Errorf("errors %q, want %q; warnings %q, want %q\n%s%s", r.ids("error"), c.err, r.ids("warning"), c.warn, r.out, r.errOut)
			}
			render := map[bool]string{true: `"render": "failed"`, false: `"render": "off"`}[c.err != ""]
			if !strings.Contains(r.out, render) {
				t.Errorf("want %s\n%s", render, r.out)
			}
			// The plain check fails what is an error here, and nothing else.
			if r := nautIn(t, proj, nil, "check", "--json", "--render=false", proj); r.ids("error") != c.err {
				t.Errorf("plain: errors %q, want %q\n%s%s", r.ids("error"), c.err, r.out, r.errOut)
			}
		})
	}
}

// What a message is about is the build's to say: a project that writes the
// sentences of the build's own refusals into a name gets an error, as ever,
// in the plain check and in sim-only.
func TestSimOnlyAProjectCannotWriteItsOwnVerdict(t *testing.T) {
	const (
		unjudged = "this build does not judge the screen that needs it"
		outside  = "is outside the project or in its .git, and this build reads only files of the project"
	)
	for name, c := range map[string]struct {
		script  string
		files   map[string]string
		simOnly string // the IDs of sim-only's errors, when not the plain check's
	}{
		"an import that is not there":    {script: `import "./nothere ` + unjudged + `"`},
		"a file with a syntax error":     {script: `import "./` + unjudged + `.js"`, files: map[string]string{unjudged + ".js": "let = = 1\n"}},
		"a component with one":           {script: `import "./` + unjudged + `.svelte"`, files: map[string]string{unjudged + ".svelte": "{#if}\n"}},
		"a word of the bundler's":        {script: `import "./x.js"`, files: map[string]string{"x.js": `import "./nothere.js"; console.log({"not a string literal": 1, "not a string literal": 2})` + "\n"}},
		"a package by name":              {script: `import "kit/` + unjudged + `"`, simOnly: "sim/screen-not-judged"},
		"outside, in an import":          {script: `import "./nothere ` + outside + `"`},
		"outside and not judged at once": {script: `import "../../../../nothere ` + unjudged + `"`, simOnly: "sim/outside-project"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			proj := filepath.Join(t.TempDir(), "proj")
			simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, "hmi/src/routes/+page.svelte": "<script>" + c.script + "</script>\n"})
			for f, text := range c.files {
				simTree(t, proj, map[string]string{"hmi/src/routes/" + f: text})
			}
			plain := "hmi/error"
			if c.simOnly == "sim/outside-project" {
				plain = "hmi/outside-project"
			}
			if r := nautIn(t, proj, nil, "check", "--json", "--render=false", "."); r.code != 1 || r.ids("error") != plain || r.ids("warning") != "" {
				t.Errorf("plain: exit %d, errors %q, warnings %q\n%s%s", r.code, r.ids("error"), r.ids("warning"), r.out, r.errOut)
			}
			r := nautIn(t, proj, nil, "check", "--json", "--sim-only", ".")
			switch c.simOnly {
			case "sim/screen-not-judged": // a name with spaces is no package's: really not judged
				if r.code != 0 || r.ids("error") != "" || r.ids("warning") != c.simOnly {
					t.Errorf("sim-only: exit %d, errors %q, warnings %q\n%s%s", r.code, r.ids("error"), r.ids("warning"), r.out, r.errOut)
				}
			default:
				want := "hmi/error"
				if c.simOnly != "" {
					want = c.simOnly
				}
				if r.code != 1 || r.ids("error") != want || r.ids("warning") != "" {
					t.Errorf("sim-only: exit %d, errors %q, want %q, warnings %q\n%s%s", r.code, r.ids("error"), want, r.ids("warning"), r.out, r.errOut)
				}
			}
		})
	}
}

// A page that imports from the project's own .git is refused in every check,
// under the ID of the check that ran.
func TestEveryCheckRefusesGitToAPage(t *testing.T) {
	dir := t.TempDir()
	simTree(t, dir, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, ".git/x.js": "export default 1\n",
		"hmi/src/routes/+page.svelte": "<script>import x from '../../../.git/x.js'; console.log(x)</script>\n"})
	if r := nautIn(t, dir, nil, "check", "--json", "--render=false", "."); r.code != 1 || r.ids("error") != "hmi/outside-project" || !strings.Contains(r.out, ".git/x.js") {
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

// A key of the manifest that names a file, aimed at one in a directory the
// walk does not look into, where a link may lead anywhere.
func TestSimOnlyOpensNothingAKeyNamesInWhatTheWalkSkips(t *testing.T) {
	for name, c := range map[string]struct {
		yaml string // after the tags, or the whole manifest when it starts with "tasks"
		says string // in an error, "" for any
	}{
		"program":      {yaml: "tasks: [{program: %s}]\ntags:\n  - {name: Level, role: input, type: REAL, init: 2.5}\n", says: "is in node_modules or .git, which sim-only does not read"},
		"tag-files":    {yaml: "tag-files: [%s]\n", says: "is in node_modules or .git, which sim-only does not read"},
		"alarm-files":  {yaml: "alarm-files: [%s]\n", says: "is in node_modules or .git, which sim-only does not read"},
		"plant":        {yaml: "plant: %s\n"},
		"io-list":      {yaml: "io-list: %s\n"},
		"requirements": {yaml: "requirements: %s\n"},
		"wiring-files": {yaml: "wiring-files: [%s]\n"},
		"-m":           {says: "cannot use -m"},
	} {
		for _, skipped := range []string{"node_modules", ".git"} {
			t.Run(name+" in "+skipped, func(t *testing.T) {
				t.Parallel()
				box := t.TempDir()
				proj := filepath.Join(box, "proj")
				read := tripwire(t, filepath.Join(box, "out", "x.yaml"))
				text := simYAML + c.yaml
				if strings.HasPrefix(c.yaml, "tasks") {
					text = c.yaml
				}
				args := []string{"check", "--json", "--sim-only"}
				if name == "-m" {
					args = append(args, "-m", skipped+"/x.yaml")
				}
				simTree(t, proj, map[string]string{"nautilus.yaml": strings.ReplaceAll(text, "%s", skipped+"/x.yaml"), "p.st": simST, skipped + "/x.yaml": "-> ../../out/x.yaml"})
				r := nautIn(t, box, nil, append(args, proj)...)
				if read() {
					t.Error("the file outside was read")
				}
				if r.code == 0 || !strings.Contains(r.out+r.errOut, c.says) || strings.Contains(r.out+r.errOut, simMarker) {
					t.Errorf("exit %d, want an error that says %q\n%s%s", r.code, c.says, r.out, r.errOut)
				}
				if args[2] = "--render=false"; nautIn(t, box, nil, append(args, proj)...).code == 99 || !read() {
					t.Error("the plain check did not read it either")
				}
			})
		}
	}
}

// The contacts an alarm pages are the machine's, in a state directory the
// environment names; sim-only does not look there.
func TestSimOnlyLooksForNoContacts(t *testing.T) {
	t.Parallel()
	box := t.TempDir()
	proj, sd := filepath.Join(box, "proj"), filepath.Join(box, "state")
	simTree(t, box, map[string]string{"state/alarm-contacts.json": "{ " + simMarker, "state/alarm-secrets.json": "{ " + simMarker})
	simTree(t, proj, map[string]string{"main.st": "PROGRAM Main\nVAR_EXTERNAL\n  Hi : BOOL;\nEND_VAR\nEND_PROGRAM\n",
		"nautilus.yaml": strings.ReplaceAll(contactsManifest, "auth:\n  state-dir: STATEDIR\n", "")})
	env := []string{"STATE_DIRECTORY=" + sd}
	if r := nautIn(t, proj, env, "check", "--json", "--sim-only", proj); strings.Contains(r.out, "alarm-contacts.json") || strings.Contains(r.out, sd) || r.ids("error") != "" {
		t.Errorf("the state directory was looked at:\n%s", r.out)
	}
	if r := nautIn(t, proj, env, "check", "--json", "--render=false", proj); r.ids("error") != "alarms/contact" {
		t.Errorf("the plain check did not read the contacts:\n%s", r.out)
	}
}

// A plain build sets an empty package.json aside in a copy of the project, in
// the temporary directory. Sim-only writes nothing.
func TestSimOnlyMakesNoCopy(t *testing.T) {
	t.Parallel()
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML, "p.st": simST, "package.json": "",
		"plant.mimic.json": `{"title": "Plant", "canvas": {"width": 400, "height": 200}, "equipment": []}`})
	env := []string{"TMPDIR=" + filepath.Join(proj, "nothere")} // a copy fails
	if r := nautIn(t, proj, env, "check", "--json", "--sim-only", proj); r.code != 0 {
		t.Errorf("exit %d\n%s%s", r.code, r.out, r.errOut)
	}
	if r := nautIn(t, proj, env, "check", "--json", "--render=false", proj); !strings.Contains(r.out, "nothere") {
		t.Errorf("the plain check made no copy: exit %d\n%s%s", r.code, r.out, r.errOut)
	}
}
