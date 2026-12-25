//go:build unix

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/server"
)

// simSetYAML is simYAML with a tag that may be written.
const simSetYAML = simYAML + "  - {name: Set, role: state, type: REAL, init: 1.0}\n"

// backstopRefuseEnv has the child's kernel take no filter (backstop_linux_test.go):
// what naut itself keeps from reaching out is then all there is.
const backstopRefuseEnv = "NAUT_TEST_BACKSTOP_REFUSE"

// simProc is naut run in a process of its own.
type simProc struct {
	t      *testing.T
	cmd    *exec.Cmd
	url    string
	banner string
	mu     sync.Mutex
	errOut bytes.Buffer
	ended  chan struct{}
}

func (p *simProc) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.errOut.Write(b)
}

func (p *simProc) stderr() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.errOut.String()
}

var bannerURL = regexp.MustCompile(`https?://[^\s/]+:\d+`)

// nautRun starts naut run with args in dir and waits for its banner.
func nautRun(t *testing.T, dir string, env []string, args ...string) *simProc {
	t.Helper()
	raw, _ := json.Marshal(append([]string{"run"}, args...))
	p := &simProc{t: t, cmd: exec.Command(os.Args[0], "-test.run=^TestSimOnlyChild$"), ended: make(chan struct{})}
	p.cmd.Dir = dir
	p.cmd.Env = append(append(os.Environ(), simArgsEnv+"="+string(raw), "NAUTILUS_ADDR=127.0.0.1:0"), env...)
	p.cmd.Stderr = p
	out, err := p.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.stop() })
	up := make(chan string, 1)
	go func() {
		var said strings.Builder
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			said.WriteString(strings.TrimSpace(sc.Text()) + " ")
			if strings.Contains(sc.Text(), "Ctrl+C") {
				up <- said.String()
			}
		}
		_ = p.cmd.Wait()
		close(p.ended)
	}()
	select {
	case p.banner = <-up:
	case <-p.ended:
		t.Fatalf("naut run %v ended at once:\n%s", args, p.stderr())
	case <-time.After(raceTimeScale * time.Minute):
		t.Fatalf("naut run %v did not start:\n%s", args, p.stderr())
	}
	p.url = bannerURL.FindString(p.banner)
	return p
}

// scanned waits for the first scan: a run stopped before it saves nothing.
func (p *simProc) scanned() {
	p.t.Helper()
	for range 200 {
		if _, _, got := p.do("GET", "/api/state", "", ""); !strings.Contains(got, `"scans":0,`) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	p.t.Fatal("no scan")
}

// stop ends it as a person would, and returns its exit code.
func (p *simProc) stop() int {
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case <-p.ended:
	case <-time.After(30 * time.Second):
		_ = p.cmd.Process.Kill()
		p.t.Errorf("naut run did not stop:\n%s", p.stderr())
		<-p.ended
	}
	return p.cmd.ProcessState.ExitCode()
}

var simClient = &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *simProc) do(method, path, token, body string) (int, http.Header, string) {
	p.t.Helper()
	req, err := http.NewRequest(method, p.url+path, strings.NewReader(body))
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", p.url)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := simClient.Do(req)
	if err != nil {
		p.t.Fatalf("%s %s: %v\n%s", method, path, err, p.stderr())
	}
	defer res.Body.Close()
	got, _ := io.ReadAll(res.Body)
	return res.StatusCode, res.Header, string(got)
}

// routes is every route the server has, "METHOD /path", read from its source
// so that a new one is in it.
func routes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("../../server/*.go")
	if err != nil {
		t.Fatal(err)
	}
	re := regexp.MustCompile(`\.Handle(?:Func)?\("([A-Z]+ /[^"]*)"`)
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
			out = append(out, m[1])
		}
	}
	slices.Sort(out)
	out = slices.Compact(out)
	if len(out) < 60 {
		t.Fatalf("only %d routes found: has the way they are mounted changed?", len(out))
	}
	return out
}

// A project with every section that could reach something, aimed at a
// listener, at files outside and at stub programs, then every route fired. The
// kernel does not help: it would hide a connection that naut tried to make.
func TestSimRunReachesNothing(t *testing.T) {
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
	proj, out, bin, cwd, state := filepath.Join(box, "proj"), filepath.Join(box, "out"), filepath.Join(box, "bin"), filepath.Join(box, "cwd"), filepath.Join(box, "state")
	stub := "#!/bin/sh\necho \"$0 $*\" >> " + filepath.Join(box, "ran") + "\nexit 1\n"
	simTree(t, bin, map[string]string{"git": stub, "chromium": stub, "google-chrome": stub, "node": stub, "npm": stub, "sh": stub})
	simTree(t, out, map[string]string{"secret": simMarker, "r.json": simMarker, "state/users.json": simMarker})
	simTree(t, cwd, map[string]string{"keep": ""})
	simTree(t, proj, map[string]string{
		"p.st":                        simST,
		".history":                    `{"built":"` + simMarker + `","commits":[{"sha":"` + simMarker + `"}]}`,
		".git/config":                 "[core]\n\tfsmonitor = " + filepath.Join(bin, "git") + "\n",
		".git/HEAD":                   "ref: refs/heads/main\n",
		"hmi/src/routes/+page.svelte": "<h1>twin</h1>\n",
		"nautilus.yaml": strings.NewReplacer("AT", at, "HOST", host, "PORT", port, "OUT", out).Replace(strings.Replace(simSetYAML, "program: p.st", "program: p.st, cpu: 0, priority: 80", 1) + `
server: {hmi: hmi, online-edits: true, addr: "AT", historian: "http://AT", tls: {cert: OUT/secret, key: OUT/secret}}
retain: {file: OUT/r.json, configmap: x}
audit: {path: OUT/audit, sink: postgres, dsn-env: SIM_DSN}
auth: {state-dir: OUT/state, token-role: administrator, users: {ann: [{role: operator}]}, service-tokens: {ci: [{role: viewer}]}, oidc: {issuer: "http://AT", client-id: x}}
sparkplug: {broker: "tcp://AT", group-id: g, edge-node: n, store-forward-file: OUT/sf}
opcua: {endpoint: "opc.tcp://AT", pki: OUT/pki}
redundancy: {lease: x}
parameters: {writeBack: commit}
alarms: {journal: {sink: postgres, dsn-env: SIM_DSN}, notify: [{webhook: "http://AT/x"}], defs: [{id: lo, tag: Pump, name: Pump}]}
channels: [{name: press, type: cip, host: HOST, port: PORT}]
cameras:
  - {id: x, asset: A1, kind: mjpeg, url: "http://AT/live", snapshot-url: "http://AT/still", credentials: true, snapshot-on-alarm: true}
  - {id: y, asset: A1, kind: rtsp, url: "rtsp://AT/live"}
drivers:
  - {type: eip, name: a, host: "AT", manifest: OUT/secret}
  - {type: opcua-client, name: b, endpoint: "opc.tcp://AT", manifest: ../out/secret}
  - {type: modbus, name: c, host: "AT"}
  - {type: prometheus, name: d, manifest: gone.yaml}
`),
	})
	before := treeState(t, out) + treeState(t, proj) + treeState(t, cwd)
	p := nautRun(t, cwd, []string{backstopRefuseEnv + "=1", "PATH=" + bin, "SIM_DSN=postgres://u:p@" + at + "/d", "NAUTILUS_TOKEN=starter",
		"NAUTILUS_HISTORIAN_URL=http://" + at, "NAUTILUS_PEER_TOKEN=x", "NAUTILUS_NODE=a", "POD_NAME=x", "POD_IP=" + host, "NAUTILUS_OIDC_SECRET=x",
		"KUBERNETES_SERVICE_HOST=" + host, hmiSharedEnv + "=" + out, "KUBERNETES_SERVICE_PORT=" + port,
		"STATE_DIRECTORY=" + filepath.Join(box, "systemd"), "XDG_STATE_HOME=" + filepath.Join(box, "xdg")}, "--sim-only", "--state-dir", state, proj)

	bodies := map[string]string{
		"POST /api/tags":                      `{"name":"Set","value":9}`,
		"PUT /api/program":                    `{"source":` + string(mustJSON(strings.Replace(simST, "1.0", "3.0", 1))) + `}`,
		"POST /api/program/activate":          `{"sha":"` + simMarker + `"}`,
		"POST /api/io/staged":                 `{"driver":"a","files":{"nautilus.yaml":"driver: {type: modbus, host: \"` + at + `\"}"}}`,
		"POST /api/config/commit":             `{"message":"x"}`,
		"POST /api/push/subscribe":            `{"endpoint":"http://` + at + `/p","keys":{"p256dh":"x","auth":"x"}}`,
		"POST /api/forces":                    `{"name":"Level","value":1}`,
		"POST /api/cluster/switchover":        `{"to":"b"}`,
		"PUT /api/iolink/{port}/params/{ref}": `{"value":1}`,
	}
	codes := map[string]int{}
	fire := func(route string) {
		method, path, _ := strings.Cut(route, " ")
		path = strings.TrimSuffix(regexp.MustCompile(`\{[^}]*\}`).ReplaceAllString(path, "x"), "$")
		if strings.HasSuffix(route, "/api/stream") {
			return // never ends; TestSimRunHeader has it
		}
		body := bodies[route]
		if body == "" && method != "GET" {
			body = "{}"
		}
		code, h, got := p.do(method, path, "starter", body)
		codes[route] = code
		if h.Get(simOnlyHeader) != "1" {
			t.Errorf("%s: %d without the header", route, code)
		}
		if strings.Contains(got, simMarker) && route != "POST /api/program/activate" {
			t.Errorf("%s shows a file from outside, or the planted history:\n%s", route, got)
		}
	}
	all := routes(t)
	for _, r := range all { // what ends the session or the forces goes with the rest: the token needs neither
		fire(r)
	}
	for _, r := range []string{"GET /", "GET /signin", "GET /api/history?tag=Level", "GET /api/drivers", "GET /nothing/there"} {
		fire(r)
	}
	for r, want := range map[string]int{"POST /api/tags": 204, "PUT /api/program": 200, "GET /": 200, "GET /api/program/history": 200,
		"GET /api/cameras": 200, "GET /api/cameras/{id}/snapshot": 503, "GET /api/cameras/{id}/stream": 503, "GET /api/cameras/{id}/hls/{name}": 503,
		"POST /api/cameras/{id}/ptz": 404, "GET /api/camera-snapshots": 404,
		"POST /api/io/staged": 503, "GET /api/io": 503, "POST /api/program/activate": 404} {
		if codes[r] != want {
			t.Errorf("%s: %d, want %d", r, codes[r], want)
		}
	}
	time.Sleep(1500 * time.Millisecond) // a driver that was started has dialled by now
	if code := p.stop(); code != 0 {
		t.Errorf("exit %d", code)
	}
	if n := calls.Load(); n > 0 {
		t.Errorf("%d connections", n)
	}
	if ran, err := os.ReadFile(filepath.Join(box, "ran")); err == nil {
		t.Errorf("processes were started:\n%s", ran)
	}
	if after := treeState(t, out) + treeState(t, proj) + treeState(t, cwd); after != before {
		t.Errorf("before:\n%s\nafter:\n%s", before, after)
	}
	for _, d := range []string{"systemd", "xdg"} {
		if _, err := os.Stat(filepath.Join(box, d)); err == nil {
			t.Errorf("%s was made: state belongs in --state-dir", d)
		}
	}
	for _, f := range []string{"retain.json", "audit"} {
		if _, err := os.Stat(filepath.Join(state, f)); err != nil {
			t.Error(err)
		}
	}
	said := p.stderr()
	if strings.Contains(said+p.banner, simMarker) {
		t.Errorf("a file from outside is in the output:\n%s", said)
	}
	for _, w := range []string{"driver \"a\" (eip) is simulated", "channel \"press\" (cip) reaches no peer", "redundancy has no effect", "server.addr has no effect", "tasks[0].cpu has no effect",
		"auth.service-tokens.ci has no effect: NAUTILUS_TOKEN_CI is not set"} {
		if !strings.Contains(said, "sim-only: "+w) {
			t.Errorf("not said: %s\n%s", w, said)
		}
	}
	if !strings.Contains(p.banner, "sim-only: simulated I/O") || strings.Contains(p.banner, "other machines") {
		t.Errorf("banner: %s", p.banner)
	}
	if !strings.Contains(p.banner, "kernel backstop: off") {
		t.Errorf("the kernel's filter was on, which hides a connection that naut tries to make: %s", p.banner)
	}
}

// --sim-drivers=offline is what a reviewer sees of lost devices: in the tags,
// the alarms, the driver rows, the banner and on stderr. Without it the same
// project's devices answer.
func TestSimRunDriversOffline(t *testing.T) {
	proj := filepath.Join(t.TempDir(), "proj")
	simTree(t, proj, map[string]string{
		"p.st": "PROGRAM P\nVAR_EXTERNAL a__Online, Lost : BOOL; END_VAR\nLost := NOT a__Online;\nEND_PROGRAM\n",
		"nautilus.yaml": simYAML + `  - {name: a__Online, role: input, type: BOOL}
  - {name: Lost, role: state, type: BOOL, init: false}
alarms: {defs: [{id: lost, tag: Lost, name: Comms lost}]}
driver: {type: eip, name: a, host: 192.0.2.77}
`,
	})
	for _, mode := range []string{"", "online", "offline"} {
		args := []string{"--sim-only", "--sim-drivers=" + mode, proj}
		if mode == "" {
			args = slices.Delete(args, 1, 2)
		}
		p := nautRun(t, proj, nil, args...)
		p.scanned()
		_, _, state := p.do("GET", "/api/state", "", "")
		_, _, rows := p.do("GET", "/api/drivers", "", "")
		off, alarms := mode == "offline", ""
		for range 100 { // the alarms follow the scan
			if _, _, alarms = p.do("GET", "/api/alarms", "", ""); !off || strings.Contains(alarms, `"cond":true`) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		p.stop()
		for what, c := range map[string]struct{ in, want string }{
			"the companion": {state, `"a__Online":false`},
			"the logic":     {state, `"Lost":true`},
			"an input":      {state, `"Level":"notConnected"`},
			"an output":     {state, `"Pump":"notConnected"`},
			"the row":       {rows, `"kind":"ethernet-ip","name":"a","detail":"","state":"offline","message":"not connected: sim-only"`},
			"the list":      {state, `{"key":"drivers","name":"a","type":"eip","action":"offline"}`},
			"the alarm":     {alarms, `"cond":true`},
			"the banner":    {p.banner, "drivers not connected"},
			"stderr":        {p.stderr(), `driver "a" (eip) is not connected`},
		} {
			if strings.Contains(c.in, c.want) != off {
				t.Errorf("mode %q: %s: %s\nhas %s: %v", mode, what, c.in, c.want, !off)
			}
		}
		if strings.Contains(state+rows+alarms+p.stderr(), "192.0.2.77") {
			t.Errorf("mode %q: the driver's address is shown", mode)
		}
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// The walk at the start looks into no node_modules and no .git, so a link in
// one may lead anywhere: a program there is not read.
func TestSimRunReadsNothingInWhatTheWalkSkips(t *testing.T) {
	for _, skipped := range []string{"node_modules", ".git"} {
		t.Run(skipped, func(t *testing.T) {
			t.Parallel()
			box := t.TempDir()
			proj := filepath.Join(box, "proj")
			read := tripwire(t, filepath.Join(box, "out", "x.st"))
			simTree(t, proj, map[string]string{"nautilus.yaml": strings.Replace(simYAML, "p.st", skipped+"/x.st", 1), skipped + "/x.st": "-> ../../out/x.st"})
			r := nautIn(t, box, []string{"NAUTILUS_ADDR=127.0.0.1:0"}, "run", "--sim-only", proj)
			if read() {
				t.Error("the file outside was read")
			}
			if r.code != 1 || !strings.Contains(r.errOut, "in node_modules or .git, which sim-only does not read") {
				t.Errorf("exit %d\n%s", r.code, r.errOut)
			}
		})
	}
}

// naut run goes on for hours beside whoever edits the project. What it reads
// after the start is judged then, not by the walk at the start.
func TestSimRunLinksMadeAfterTheStart(t *testing.T) {
	box := t.TempDir()
	proj, out := filepath.Join(box, "proj"), filepath.Join(box, "out")
	read := tripwire(t, filepath.Join(out, "pipe"))
	simTree(t, out, map[string]string{"secret.html": simMarker, "dir/index.html": simMarker, "p.st": simMarker, "nautilus.yaml": simYAML + "# " + simMarker + "\n"})
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: web, online-edits: true}\ndriver: {type: replay, manifest: replay.yaml}\n", "p.st": simST,
		"replay.yaml":    "history: hist.json\ntags: [{name: Rec, series: s, type: Probe}]\n",
		"web/index.html": "<p>home</p>", "web/a/index.html": "<p>a</p>"})
	// A plain run would serve the files of a directory shared like this.
	p := nautRun(t, proj, []string{hmiSharedEnv + "=" + out}, "--sim-only", ".")
	if code, _, got := p.do("GET", "/", "", ""); code != 200 || got != "<p>home</p>" {
		t.Fatalf("GET /: %d %s", code, got)
	}

	for name, to := range map[string]string{"web/secret.html": "../../out/secret.html", "web/abs.html": filepath.Join(out, "secret.html"),
		"web/dir": "../../out/dir", "web/pipe": filepath.Join(out, "pipe"), "web/node_modules": "../../out/dir", "web/up": "../.."} {
		if err := os.Symlink(to, filepath.Join(proj, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{"/secret.html", "/abs.html", "/dir/", "/dir/index.html", "/pipe", "/node_modules/index.html", "/up/out/secret.html", "/_app/immutable/../../secret.html"} {
		if code, _, got := p.do("GET", path, "", ""); strings.Contains(got, simMarker) {
			t.Errorf("GET %s: %d, a file from outside:\n%s", path, code, got)
		}
	}
	if said := p.stderr(); !strings.Contains(said, "secret.html is not served: it leads out of the project") || strings.Contains(said, hmiSharedEnv) {
		t.Errorf("the refusals, which must not name the variable that this mode ignores:\n%s", said)
	}
	// A pipe of the project's own, which nobody writes to.
	if err := syscall.Mkfifo(filepath.Join(proj, "web", "own.html"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("own.html", filepath.Join(proj, "web", "toown.html")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/own.html", "/toown.html"} {
		if code, _, got := p.do("GET", path, "", ""); code != 404 {
			t.Errorf("GET %s, a pipe: %d %s", path, code, got)
		}
	}
	// The files naut read at the start, and the pages it was told to serve.
	for _, name := range []string{"nautilus.yaml", "p.st", "web/index.html"} {
		f := filepath.Join(proj, name)
		if err := os.Remove(f); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(out, map[string]string{"web/index.html": "secret.html"}[name]+strings.TrimPrefix(name, "web/index.html")), f); err != nil {
			t.Fatal(err)
		}
	}
	if code, h, got := p.do("GET", "/", "", ""); code != 404 || strings.Contains(got, simMarker) || h.Get(simOnlyHeader) != "1" {
		t.Errorf("GET / with index.html a link out: %d %s", code, got)
	}
	for _, r := range routes(t) {
		if method, path, _ := strings.Cut(r, " "); method == "GET" && !strings.Contains(path, "{") && path != "/api/stream" {
			if _, _, got := p.do(method, strings.TrimSuffix(path, "$"), "", ""); strings.Contains(got, simMarker) {
				t.Errorf("%s shows a file from outside", r)
			}
		}
	}
	if code, _, got := p.do("PUT", "/api/program", "", `{"source":`+string(mustJSON(strings.Replace(simST, "1.0", "3.0", 1)))+`}`); code != 200 || strings.Contains(got, simMarker) {
		t.Errorf("PUT /api/program: %d %s", code, got)
	}
	// The whole directory of pages, moved out.
	if err := os.Rename(filepath.Join(proj, "web"), filepath.Join(proj, "was")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(out, "dir"), filepath.Join(proj, "web")); err != nil {
		t.Fatal(err)
	}
	if code, _, got := p.do("GET", "/", "", ""); code != 404 || strings.Contains(got, simMarker) {
		t.Errorf("GET / with the directory a link out: %d %s", code, got)
	}
	// The recording of a replay driver, which looks for it again every 10 s:
	// not there at the start, then one that is no recording, then a link.
	hist := filepath.Join(proj, "hist.json")
	says := func(what string) {
		t.Helper()
		for end := time.Now().Add(40 * time.Second); !strings.Contains(p.stderr(), what); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the replay driver never says %q:\n%s", what, p.stderr())
			}
		}
	}
	if err := os.WriteFile(hist, []byte("junk"), 0o644); err != nil {
		t.Fatal(err)
	}
	says("invalid character 'j'") // so it does look again, and says what it read
	if err := os.Remove(hist); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(out, "p.st"), hist); err != nil {
		t.Fatal(err)
	}
	says("escapes from parent")
	if said := p.stderr(); strings.Contains(said, simMarker) || strings.Contains(said, "invalid character 'M'") {
		t.Errorf("the recording was read over a link out:\n%s", said)
	}
	if read() {
		t.Error("the pipe outside was read")
	}
}

// Without a cache directory of the user's, naut's own packages go where nobody
// else can have put them first, and not under a fixed name in the shared one.
func TestSimOnlyPacksWithoutACache(t *testing.T) {
	for what, home := range map[string]string{"no home": "", "a home that is not there": filepath.Join(t.TempDir(), "file")} {
		t.Run(what, func(t *testing.T) {
			box := t.TempDir()
			proj, tmp, state := filepath.Join(box, "proj"), filepath.Join(box, "tmp"), filepath.Join(box, "state")
			simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, "hmi/src/routes/+page.svelte": "<p>own page</p>\n",
				"package.json": "{", "hmi/package.json": "{"})
			simTree(t, tmp, map[string]string{"keep": ""})
			if home != "" {
				if err := os.WriteFile(home, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := []string{"HOME=" + home, "XDG_CACHE_HOME=", "NAUT_HMI_PACKS="}
			// With no temporary directory at all: a run needs none. And no
			// package.json of the project counts, for which a plain run can
			// build in a copy of the project there.
			p := nautRun(t, proj, append(env, "TMPDIR="+filepath.Join(box, "none")), "--sim-only", "--state-dir", state, ".")
			if !strings.Contains(p.banner, `hmi ("hmi/", 1 page`) {
				t.Errorf("no screen was built: %s\n%s", p.banner, p.stderr())
			}
			if done, _ := filepath.Glob(filepath.Join(state, "nautilus", "hmi-packs", "*", ".complete")); len(done) != 1 {
				t.Errorf("the packages are not in the state directory: %v", done)
			}
			p.stop()
			if r := nautIn(t, proj, append(env, "TMPDIR="+tmp), "check", "--sim-only", "."); r.code != 0 {
				t.Errorf("naut check: exit %d\n%s%s", r.code, r.out, r.errOut)
			}
			if names, _ := filepath.Glob(filepath.Join(tmp, "*")); len(names) != 1 {
				t.Errorf("naut check left in the temporary directory: %v", names)
			}
		})
	}
}

// A state directory that others can open is used as it is, and said.
func TestSimRunSaysTheStateIsOpenToOthers(t *testing.T) {
	proj, state := t.TempDir(), t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML, "p.st": simST})
	for mode, want := range map[os.FileMode]bool{0o700: false, 0o750: true, 0o701: true} {
		if err := os.Chmod(state, mode); err != nil {
			t.Fatal(err)
		}
		p := nautRun(t, proj, nil, "--sim-only", "--state-dir", state, ".")
		if got := strings.Count(p.stderr(), "other users of this machine have access to"); got != map[bool]int{true: 1}[want] {
			t.Errorf("mode %o: said %d times\n%s", mode, got, p.stderr())
		}
		p.stop()
	}
}

// What the manifest says later has no effect until the next start, which
// looks at everything again.
func TestSimRunTakesNoLaterManifest(t *testing.T) {
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML, "p.st": simST})
	p := nautRun(t, proj, nil, "--sim-only", ".")
	if err := os.WriteFile(filepath.Join(proj, "nautilus.yaml"), []byte(simYAML+"  - {name: Later, role: output, init: false}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(1200 * time.Millisecond)
	if _, _, got := p.do("GET", "/api/state", "", ""); strings.Contains(got, "Later") || !strings.Contains(got, "Level") {
		t.Errorf("the state:\n%s", got)
	}
	for _, r := range []string{"GET /api/io", "GET /api/io/files", "GET /api/config/patch", "POST /api/io/staged", "POST /api/config/save"} {
		method, path, _ := strings.Cut(r, " ")
		if code, _, got := p.do(method, path, "", `{"files":{"nautilus.yaml":"x"}}`); code < 400 {
			t.Errorf("%s: %d %s", r, code, got)
		}
	}
	p.stop()
	if err := os.Symlink("/etc", filepath.Join(proj, "etc")); err != nil {
		t.Fatal(err)
	}
	if r := nautIn(t, proj, nil, "run", "--sim-only", "."); r.code != 1 || !strings.Contains(r.errOut, "nothing was started") {
		t.Errorf("the next start: exit %d\n%s", r.code, r.errOut)
	}
}

// With no page left, or with a mistake, there is no screen: the dashboard is
// there instead, and naut says why on stderr, on that page and in the state.
func TestSimRunSaysWhyThereIsNoScreen(t *testing.T) {
	const (
		rule   = "import() or require() of something that is not a plain string"
		noFile = "an import that names no file of the project"
	)
	for name, c := range map[string]struct{ script, says, notice, state string }{
		"no page is judged": {`import("./PLANTED/" + location.hash)`, "hmi: hmi/ is not judged in sim-only, so the built-in dashboard", rule, rule},
		"a style sheet":     {"import './x\u202e.css'", "hmi: hmi/ is not judged in sim-only, so the built-in dashboard", `hmi/src/routes/x\u202e.css:1:9: ` + noFile, "is not a file of the project"},
		"wrong":             {`import "./nothere.js"`, "hmi: hmi/ didn't build, so the built-in dashboard", "could not find &#34;./nothere.js&#34;", `could not find \"./nothere.js\"`},
		"outside":           {`import "../../../../out/x.js"`, "hmi: hmi/ didn't build, so the built-in dashboard", "a file outside the project", "is outside the project"},
	} {
		t.Run(name, func(t *testing.T) {
			box := t.TempDir()
			proj := filepath.Join(box, "proj")
			simTree(t, box, map[string]string{"out/x.js": "export default '" + simMarker + "'\n"})
			simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST,
				"hmi/src/lib/C.svelte": "<p>c</p>\n", "hmi/src/lib/C.component.json": `{"examples": {"a": {}}}`, // so there is a components page
				"hmi/src/routes/x\u202e.css":  "@import '#PLANTED';\n",
				"hmi/src/routes/+page.svelte": "<script>" + c.script + "</script><p>own page</p>\n", "hmi/src/routes/b/+page.svelte": `<script>import("./" + location.hash)</script>`})
			p := nautRun(t, proj, nil, "--sim-only", ".")
			if said := p.stderr(); !strings.Contains(said, c.says) || strings.Contains(said, simMarker) {
				t.Errorf("want %q:\n%s", c.says, said)
			}
			if code, _, got := p.do("GET", "/", "", ""); code != 200 || strings.Contains(got, "own page") || strings.Contains(got, simMarker) || !strings.Contains(got, `<div id="hmi-warn" role="alert">This project's screens are not shown`) && !strings.Contains(got, `role="alert">This project&#39;s screens are not shown`) || !strings.Contains(got, c.notice) || strings.Contains(got, "PLANTED") || strings.Contains(got, "\u202e") {
				t.Errorf("GET /, want %q: %d\n%.300s", c.notice, code, got)
			}
			if _, _, got := p.do("GET", "/api/state", "", ""); !strings.Contains(got, `"screens":{"built":false,"errors":["`) || !strings.Contains(got, c.state) || strings.Contains(got, simMarker) {
				t.Errorf("the state, want %q:\n%.600s", c.state, got)
			}
		})
	}
}

// Only the pages that need what sim-only does not judge are left out, and each
// says so where it would be; the others run. In a browser, since only running
// the pages shows which do. In CI this must run: NAUT_NEED_BROWSER is set there.
func TestSimRunLeavesOutOnlyTheUnjudgedPages(t *testing.T) {
	proj := t.TempDir()
	page := func(script, text string) string { return "<script>" + script + "</script>\n<h1>" + text + "</h1>\n" }
	// The module throws each time it is needed, not only the first: a page that
	// is opened after another one that needs it must not run without it.
	const again = `const f = () => import('$lib/gauge.js');
		(async () => {
			for (const one of [() => import('$lib/uses.js'), () => import('$lib/old.cjs'), f]) {
				if (await one().then(() => true, () => false)) throw new Error('RAN_WITHOUT_IT');
			}
		})();`
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST,
		"hmi/src/lib/gauge.js":                  "export const gauge = 1; export const f = (n) => import('./SECRET_SOURCE/' + n + '.js');\n",
		"hmi/src/lib/uses.js":                   "import { gauge } from './gauge.js'; export const twice = gauge * 2;\n",
		"hmi/src/lib/good.js":                   "export const good = 'fine';\n",
		"hmi/src/routes/+page.svelte":           page("import { good } from '$lib/good.js';", "home {good}"),
		"hmi/src/routes/out/+page.svelte":       page("import { good } from '$lib/good.js'; import { twice } from '$lib/uses.js';", "out {good} {twice}"),
		"hmi/src/lib/old.cjs":                   "exports.g = require('./gauge.js').gauge;\n",
		"hmi/src/routes/require/+page.svelte":   page("import { g } from '$lib/old.cjs';", "require {g}"),
		"hmi/src/routes/load/+page.svelte":      page("", "load"),
		"hmi/src/routes/load/+page.js":          "import { gauge } from '$lib/gauge.js'; export const load = () => ({ gauge });\n",
		"hmi/src/routes/part/+page.svelte":      page(again, "part") + "<button onclick={f}>later</button>\n",
		"hmi/src/routes/(a)/+layout.svelte":     "<script>import '$lib/gauge.js'; let { children } = $props();</script>\n{@render children()}\n",
		"hmi/src/routes/(a)/under/+page.svelte": page("", "under"),
	})
	p := nautRun(t, proj, nil, "--sim-only", ".")

	_, _, got := p.do("GET", "/api/state", "", "")
	var st struct{ SimOnly simOnlyState }
	if err := json.Unmarshal([]byte(got), &st); err != nil || st.SimOnly.Screens == nil || !st.SimOnly.Screens.Built {
		t.Fatalf("the state: %v\n%.600s", err, got)
	}
	const why = "hmi/src/lib/gauge.js:1:49: import() or require() of something that is not a plain string (import.meta.glob finds files by a pattern)"
	want := []simLeftOut{{"/(a)/under", why, false}, {"/load", why, false}, {"/out", why, false}, {"/part", why, true}, {"/require", why, false}}
	left := st.SimOnly.Screens.LeftOut
	slices.SortFunc(left, func(a, b simLeftOut) int { return strings.Compare(a.Page, b.Page) })
	if !slices.Equal(left, want) {
		t.Errorf("left out %+v\nwant %+v", left, want)
	}
	if said := p.stderr(); !strings.Contains(said, "hmi: hmi/: 4 not shown, 1 may show in part in sim-only:") || !strings.Contains(p.banner, "6 pages, 4 not shown, 1 may show in part") {
		t.Errorf("stderr and banner:\n%s\n%s", said, p.banner)
	}
	browser := hmicheck.FindBrowser()
	if browser == "" {
		if os.Getenv("NAUT_NEED_BROWSER") != "" {
			t.Fatal("no browser")
		}
		t.Skip("needs a browser")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	var pages []hmicheck.Page
	for _, id := range []string{"/", "/out", "/load", "/part", "/require", "/(a)/under", "/nothere"} {
		pages = append(pages, hmicheck.Page{ID: id, Path: hmibuild.PagePath(id), Built: id != "/nothere"})
	}
	rr, err := hmicheck.Render(ctx, browser, p.url, pages, false)
	if err != nil || rr.Opened != len(pages)-1 { // all but /nothere
		t.Fatalf("opened %d of %d: %v %+v\n%+v", rr.Opened, len(pages), err, rr.Skipped, rr.Findings)
	}
	says := map[string]bool{}
	notFound := false // also where the first layout is one of those left out
	for _, f := range rr.Findings {
		if strings.Contains(f.String(), notShownInSim+why) {
			says[f.Page] = true
		} else if f.Page == "/nothere" {
			notFound = notFound || strings.Contains(f.String(), `"Not found"`)
		} else if f.Error {
			t.Errorf("a page fails otherwise: %s", f)
		}
	}
	if !notFound || !maps.Equal(says, map[string]bool{"/out": true, "/load": true, "/require": true, "/(a)/under": true}) {
		t.Errorf("the pages that say they are not shown: %v, an address with no page %v\n%+v", says, notFound, rr.Findings)
	}
}

// With auth: the state says why only to who may read it; the scripts of the
// screens, with the reason in them, are open to all, as the docs say.
func TestSimRunLeftOutWithAuth(t *testing.T) {
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\nauth: {token-role: administrator}\n", "p.st": simST,
		"hmi/src/routes/+page.svelte":     "<p>home</p>\n",
		"hmi/src/routes/out/+page.svelte": "<script>import '#SECRET';</script>\n"})
	p := nautRun(t, proj, []string{"NAUTILUS_TOKEN=starter"}, "--sim-only", ".")
	const file = "out/+page.svelte"
	if code, _, got := p.do("GET", "/api/state", "", ""); code != 401 || strings.Contains(got, file) {
		t.Errorf("the state without a token: %d %s", code, got)
	}
	if code, _, got := p.do("GET", "/api/state", "starter", ""); code != 200 || !strings.Contains(got, file) {
		t.Errorf("the state with one: %d %.400s", code, got)
	}
	_, _, app := p.do("GET", "/app.js", "", "")
	found := false
	for _, chunk := range regexp.MustCompile(`_app/[\w.+-]+\.js`).FindAllString(app, -1) {
		code, _, got := p.do("GET", "/"+chunk, "", "")
		if code != 200 || strings.Contains(got, "SECRET") {
			t.Errorf("%s: %d\n%.300s", chunk, code, got)
		}
		found = found || strings.Contains(got, "not%20shown%20in%20sim-only")
	}
	if !found {
		t.Errorf("no script has the reason:\n%.600s", app)
	}
}

// The header is on answers of every kind, and a stream still streams.
func TestSimRunHeader(t *testing.T) {
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "auth: {token-role: administrator}\n", "p.st": simST})
	p := nautRun(t, proj, []string{"NAUTILUS_TOKEN=starter"}, "--sim-only", ".")
	for path, want := range map[string]int{"/api/state": 401, "/api/stream": 401} {
		if code, h, _ := p.do("GET", path, "", ""); code != want || h.Get(simOnlyHeader) != "1" {
			t.Errorf("GET %s with no token: %d, header %q", path, code, h.Get(simOnlyHeader))
		}
	}
	if code, h, _ := p.do("GET", "/api/nothing", "starter", ""); code != 404 || h.Get(simOnlyHeader) != "1" {
		t.Errorf("not found: %d, header %q", code, h.Get(simOnlyHeader))
	}
	req, _ := http.NewRequest("GET", p.url+"/api/stream", nil)
	req.Header.Set("Authorization", "Bearer starter")
	res, err := simClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.Header.Get(simOnlyHeader) != "1" {
		t.Errorf("stream: %d, header %q", res.StatusCode, res.Header.Get(simOnlyHeader))
	}
	sc := bufio.NewScanner(res.Body)
	events := 0
	for events < 2 && sc.Scan() { // two, so it is flushed as it goes
		if strings.HasPrefix(sc.Text(), "data:") {
			events++
		}
	}
	if events < 2 {
		t.Errorf("%d events: %v", events, sc.Err())
	}

	plain := nautRun(t, proj, []string{"NAUTILUS_TOKEN=starter"}, ".")
	if _, h, _ := plain.do("GET", "/api/state", "", ""); h.Get(simOnlyHeader) != "" || strings.Contains(plain.banner+plain.stderr(), "sim-only") {
		t.Errorf("a plain run says sim-only:\n%s\n%s", plain.banner, plain.stderr())
	}
}

// The wrapper hands on the ResponseWriter it was given.
func TestSimHandlerKeepsTheResponseWriter(t *testing.T) {
	w := httptest.NewRecorder()
	h := http.HandlerFunc(func(got http.ResponseWriter, _ *http.Request) {
		if got != http.ResponseWriter(w) {
			t.Errorf("the handler was given a %T", got)
		}
	})
	if simHandler(h); project.SimOnly() {
		t.Fatal("a test of this process is in sim-only")
	}
	simHeader(h).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Header().Get(simOnlyHeader) != "1" {
		t.Error("no header")
	}
}

// The block is in what GET /api/state answers and in nothing else.
func TestSimStateBlock(t *testing.T) {
	for _, c := range []struct {
		path, body, want string
		code             int
	}{
		{"/api/state", `{"a":{"ts":1}}`, `{"simOnly":{"kernelBackstop":"off","reason":"a \"b\"","replaced":[]},"a":{"ts":1}}`, 200},
		{"/api/state", `{"error":"x"}`, `{"error":"x"}`, 401},
		{"/api/state", "plain text", "plain text", 200},
		{"/api/drivers", `{"ts":1}`, `{"ts":1}`, 200},
	} {
		w := httptest.NewRecorder()
		h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if c.code != 200 {
				w.WriteHeader(c.code)
			}
			for _, part := range []string{c.body[:5], c.body[5:]} { // the second begins with a brace
				if n, err := io.WriteString(w, part); n != len(part) || err != nil {
					t.Errorf("wrote %d of %d, %v", n, len(part), err)
				}
			}
		})
		simStateBlock(h, &simOnlyState{KernelBackstop: backstopOff, Reason: `a "b"`, Replaced: []project.SimReplaced{}}).ServeHTTP(w, httptest.NewRequest("GET", c.path, nil))
		if w.Code != c.code || w.Body.String() != c.want {
			t.Errorf("%s: %d %s, want %d %s", c.path, w.Code, w.Body, c.code, c.want)
		}
	}
}

// The port is taken, and with it the filter put on, before the project is
// read: with both wrong, it is the port that naut speaks of.
func TestSimRunListensBeforeItReads(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"nautilus.yaml": "tasks: 7\n"})
	for addr, want := range map[string]string{ln.Addr().String(): "is in use", "127.0.0.1:0": "nautilus.yaml"} {
		r := nautIn(t, proj, []string{"NAUTILUS_ADDR=" + addr}, "run", "--sim-only", ".")
		if r.code != 1 || !strings.Contains(r.errOut, want) || (want == "is in use" && strings.Contains(r.errOut, "nautilus.yaml")) {
			t.Errorf("%s: exit %d, want %q:\n%s", addr, r.code, want, r.errOut)
		}
	}
}

// A twin with auth: can be used: its users are seeded where the starter says.
// What the project says of its own is never enough to come in.
func TestSimRunAuth(t *testing.T) {
	box := t.TempDir()
	proj, state := filepath.Join(box, "proj"), filepath.Join(box, "state")
	simTree(t, proj, map[string]string{"p.st": simST, "nautilus.yaml": simSetYAML + "auth: {state-dir: ../out, users: {ann: [{role: operator}]}, service-tokens: {ci: [{role: operator}], bot: [{role: operator}]}}\n"})
	cmd := exec.Command(os.Args[0], "-test.run=^TestSimOnlyChild$")
	simTree(t, box, map[string]string{"elsewhere/keep": ""})
	cmd.Dir, cmd.Stdin = filepath.Join(box, "elsewhere"), strings.NewReader("correct horse battery\n")
	cmd.Env = append(os.Environ(), simArgsEnv+`=["users","--state-dir","`+state+`","add","ann"]`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("naut users add: %v\n%s", err, out)
	}
	p := nautRun(t, box, []string{"NAUTILUS_TOKEN_BOT=botsecret"}, "--sim-only", "--state-dir", state, "proj")
	write := func(token string) int {
		code, _, _ := p.do("POST", "/api/tags", token, `{"name":"Set","value":3}`)
		return code
	}
	if got := write(""); got != 401 {
		t.Errorf("a write with nothing: %d", got)
	}
	if got := write("botsecret"); got != 204 {
		t.Errorf("a write with the token that has a secret: %d", got)
	}
	if code, h, got := p.do("POST", "/api/signin", "", `{"name":"ann","password":"correct horse battery"}`); code >= 400 || h.Get("Set-Cookie") == "" {
		t.Errorf("sign-in: %d %s\n%s", code, got, p.stderr())
	}
	if s := p.stderr(); !strings.Contains(s, "auth.service-tokens.ci has no effect") || strings.Contains(s, "auth.service-tokens.bot") {
		t.Errorf("tokens:\n%s", s)
	}
}

// With every token dropped and nobody else in it, auth: still keeps all out.
func TestSimRunAuthStaysWithNobodyInIt(t *testing.T) {
	proj := t.TempDir()
	simTree(t, proj, map[string]string{"p.st": simST, "nautilus.yaml": simYAML + "auth: {service-tokens: {ci: [{role: administrator}]}}\n"})
	p := nautRun(t, proj, nil, "--sim-only", ".")
	for _, r := range []string{"GET /api/state", "POST /api/tags", "PUT /api/program"} {
		method, path, _ := strings.Cut(r, " ")
		if code, _, got := p.do(method, path, "", `{"name":"Level","value":3}`); code != 401 {
			t.Errorf("%s: %d %s", r, code, got)
		}
	}
	if r := nautIn(t, proj, []string{"NAUTILUS_TOKEN_CI=x", "NAUTILUS_TOKEN=x", "NAUTILUS_ADDR=127.0.0.1:0"}, "run", "--sim-only", "."); r.code != 1 || !strings.Contains(r.errOut, "same secret") {
		t.Errorf("two tokens with one secret: exit %d\n%s", r.code, r.errOut)
	}
}

func TestSimRunState(t *testing.T) {
	box := t.TempDir()
	proj, tmp := filepath.Join(box, "proj"), filepath.Join(box, "tmp")
	simTree(t, proj, map[string]string{"p.st": simST, "nautilus.yaml": simYAML + "  - {name: Set, role: state, type: REAL, init: 1.0, retain: true}\nretain: {}\n"})
	simTree(t, tmp, map[string]string{"keep": ""})

	// A directory of its own, only this user's, gone at the end.
	p := nautRun(t, proj, []string{"TMPDIR=" + tmp}, "--sim-only", ".")
	made, _ := filepath.Glob(filepath.Join(tmp, "naut-sim-*"))
	if len(made) != 1 {
		t.Fatalf("state directories: %v", made)
	}
	if st, err := os.Stat(made[0]); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("%v, %v", st.Mode(), err)
	}
	if _, err := os.Stat(filepath.Join(made[0], "audit")); err != nil {
		t.Error("the default audit journal is elsewhere:", err)
	}
	if code := p.stop(); code != 0 || !strings.Contains(p.stderr(), made[0]+", removed at the end") {
		t.Errorf("exit %d\n%s", code, p.stderr())
	}
	if _, err := os.Stat(made[0]); err == nil {
		t.Error("the temporary state is still there")
	}

	// One with a name keeps what it is given, from run to run.
	state := filepath.Join(box, "a", "state")
	for i, want := range []string{"1", "7"} {
		p := nautRun(t, proj, nil, "--sim-only", "--state-dir", state, ".")
		p.scanned()
		if _, _, got := p.do("GET", "/api/state", "", ""); !regexp.MustCompile(`"Set":\s*(\{[^}]*"value":\s*)?` + want).MatchString(got) {
			t.Errorf("start %d: Set is not %s:\n%s", i+1, want, got)
		}
		if code, _, got := p.do("POST", "/api/tags", "", `{"name":"Set","value":7}`); code != 204 {
			t.Errorf("write: %d %s", code, got)
		}
		p.stop()
	}
	if st, err := os.Stat(state); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("the state directory: %v, %v", st, err)
	}
	if names, _ := filepath.Glob(filepath.Join(proj, "*")); len(names) != 2 {
		t.Errorf("in the project now: %v", names)
	}
}

// The state cannot come from the project, however its directory is spelled.
func TestSimRunStateDirApart(t *testing.T) {
	box := t.TempDir()
	simTree(t, box, map[string]string{"in/proj/nautilus.yaml": simYAML, "in/proj/p.st": simST, "in/proj/state/users.json": "{}", "in/proj-state/x": "",
		"link": "-> in/proj/state", "up": "-> in", "other": "-> in/proj-state", "file": ""})
	proj := filepath.Join(box, "in", "proj")
	for dir, want := range map[string]string{
		filepath.Join(proj, "state"):        "is in the project",
		filepath.Join(proj, "new", "er"):    "is in the project",
		proj:                                "is in the project",
		filepath.Join(box, "link"):          "is in the project",
		filepath.Join(box, "link", "new"):   "is in the project",
		filepath.Join(box, "in"):            "holds the project",
		filepath.Join(box, "up"):            "holds the project",
		"/":                                 "holds the project",
		"../proj/state":                     "is in the project",
		filepath.Join(box, "file"):          "not a directory",
		filepath.Join(box, "in/proj-state"): "",
		filepath.Join(box, "other"):         "",
		filepath.Join(box, "new", "er"):     "",
	} {
		real, done, err := func() (string, func(), error) { t.Chdir(proj); return makeSimState(dir, ".") }()
		switch {
		case want == "" && err != nil, want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: %v, want %q", dir, err, want)
		case err == nil:
			done()
			if st, err := os.Stat(real); err != nil || !st.IsDir() {
				t.Errorf("%s: %v", real, err)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(proj, "new")); err == nil {
		t.Error("a refused directory was made in the project")
	}
	t.Setenv("TMPDIR", filepath.Join(proj, "state"))
	if dir, _, err := makeSimState("", proj); err == nil {
		t.Errorf("temporary state in the project: %s", dir)
	}
	t.Setenv("TMPDIR", filepath.Join(box, "in"))
	if _, done, err := makeSimState("", proj); err != nil {
		t.Error("a temporary directory around the project is fine:", err)
	} else {
		done()
	}
}

func TestSimBannerSaysWhoCanReachIt(t *testing.T) {
	dir := t.TempDir()
	simTree(t, dir, map[string]string{"nautilus.yaml": simYAML, "p.st": simST})
	p := nautRun(t, dir, []string{"NAUTILUS_ADDR=0.0.0.0:0", "NAUTILUS_TOKEN=x"}, "--sim-only", ".")
	if !strings.Contains(p.banner, "other machines can reach this one") {
		t.Error(p.banner)
	}
}

// Each thing sim-only takes from naut run refuses by itself too, whoever
// calls it, and the screen is built from what is there at that moment: a
// link made after the walk of the project leads nowhere.
func TestSimRunGates(t *testing.T) {
	const dirEnv = "NAUT_TEST_SIM_GATES"
	if proj := os.Getenv(dirEnv); proj != "" { // in a process of its own: sim-only is never left
		gates := func() string {
			h := &server.IOHook{Files: func() server.IOFiles { return server.IOFiles{} }}
			wireConfigCommit(h, os.DirFS(proj), proj)
			return fmt.Sprintf("worktree %t, write-back commit %t, commit %t, patch %t, history %t", inGitWorktree(proj), newParamWriteBack(nil, "commit", proj, "", os.DirFS(proj), nil).g != nil, h.Commit != nil, h.Patch != nil, loadHistory(os.DirFS(proj), proj)() != nil)
		}
		if got := gates(); got != "worktree true, write-back commit true, commit true, patch true, history true" {
			t.Fatalf("outside sim-only: %s", got)
		}
		if problems, err := project.EnterSimOnly(proj); err != nil || len(problems) > 0 {
			t.Fatal(problems, err)
		}
		if got := gates(); got != "worktree false, write-back commit false, commit false, patch false, history false" {
			t.Errorf("in sim-only: %s", got)
		}
		if dirs, err := hmiShared(proj); err != nil || len(dirs) > 0 {
			t.Errorf("in sim-only a build may use the shared directories %q, %v", dirs, err)
		}
		load := func() *project.Project {
			p, err := project.Load(project.DirFS(proj), project.ManifestName)
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		if _, err := buildHMI(load(), proj); err != nil {
			t.Fatal(err)
		}
		late := filepath.Join(proj, "hmi", "src", "routes", "x.js")
		if err := os.Remove(late); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("../../../../out/x.js", late); err != nil {
			t.Fatal(err)
		}
		if _, err := buildHMI(load(), proj); err == nil || !strings.Contains(err.Error(), "outside the project") || strings.Contains(err.Error(), simMarker) {
			t.Errorf("a page that imports through a link made after the walk: %v", err)
		}
		return
	}
	box := t.TempDir()
	proj := filepath.Join(box, "proj")
	simTree(t, box, map[string]string{"out/x.js": "export default '" + simMarker + "'\n"})
	simTree(t, proj, map[string]string{"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST, "hmi/src/routes/x.js": "export default 1\n",
		"hmi/src/routes/+page.svelte": "<script>import x from './x.js'; console.log(x)</script>\n"})
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "one"}} {
		if out, err := exec.Command("git", append([]string{"-C", proj}, args...)...).CombinedOutput(); err != nil {
			t.Skipf("git %v: %v\n%s", args, err, out)
		}
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSimRunGates$", "-test.v")
	cmd.Env = append(os.Environ(), dirEnv+"="+proj, hmiSharedEnv+"="+filepath.Join(box, "out"))
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS: TestSimRunGates") {
		t.Errorf("%v\n%s", err, out)
	}
}
