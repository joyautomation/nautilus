package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
)

func atMs(t *testing.T, s string) int64 {
	t.Helper()
	tm, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	return tm.UnixMilli()
}

func keptParams(t *testing.T) []runtime.Parameter {
	return []runtime.Parameter{
		{Name: "Tank.SP", Value: 62.0, Init: 55.0, Base: 62.0, State: runtime.ParamRepoAhead, EditedBy: "ann", EditedAtMs: atMs(t, "2026-11-28 10:00")},
		{Name: "Tank.Pid.Kp", Value: 2.0, Init: 3.0, Base: 1.0, State: runtime.ParamConflict},
		{Name: "Pump.Run", Value: true, Init: true, Base: true, State: runtime.ParamInStep},
		{Name: "Fan.Speed", Value: 12.0, Init: 10.0, Base: 10.0, State: runtime.ParamPlantAhead, EditedBy: "bob"},
	}
}

// Only a repo-ahead or conflicting value was KEPT by a deploy; a plant-ahead
// one is an edit the repo has not seen, and an in-step one is not drift.
func TestKeptValuesAreRepoAheadAndConflict(t *testing.T) {
	got := keptValues(keptParams(t))
	if len(got) != 2 || got[0].Name != "Tank.SP" || got[1].Name != "Tank.Pid.Kp" {
		t.Fatalf("kept %+v", got)
	}
}

func TestKeptReportNamesValueWhoWhenProjectAndBothFixes(t *testing.T) {
	r := keptReport(keptValues(keptParams(t)), "--host plc1")
	for _, want := range []string{
		"Kept 2 operator values (not deployed):\n",
		"  Tank.SP live 62 (ann, 11-28), project 55\n",
		"naut params pull --host plc1 Tank.SP\n",
		"naut params reset --host plc1 Tank.SP\n",
		"  Tank.Pid.Kp live 2, project 3 [the project's init and the plant's value both moved]\n",
		"naut params pull --host plc1 Tank.Pid.Kp\n", // keyed by the member path, not the top-level tag
		"naut params reset --host plc1 Tank.Pid.Kp\n",
	} {
		if !strings.Contains(r, want) {
			t.Errorf("report lacks %q:\n%s", want, r)
		}
	}
	if keptReport(nil, "--host plc1") != "" {
		t.Error("nothing kept must print nothing")
	}
	one := keptReport([]runtime.Parameter{{Name: "Arr[1]", Value: 1.0, Init: 2.0, State: runtime.ParamRepoAhead}}, "--host plc1")
	if !strings.Contains(one, "Kept 1 operator value (") || !strings.Contains(one, "pull --host plc1 'Arr[1]'\n") {
		t.Errorf("singular and shell quoting:\n%s", one)
	}
}

func TestApiTarget(t *testing.T) {
	for _, c := range []struct {
		target, api, host string
		port              int
		args              string
	}{
		{"root@plc1", "", "plc1", 8080, "--host plc1"},
		{"plc1", "", "plc1", 8080, "--host plc1"},
		{"root@plc1", "10.0.0.5:9000", "10.0.0.5", 9000, "--host 10.0.0.5 --port 9000"},
		{"root@[::1]", "", "::1", 8080, "--host ::1"},
		{"root@plc1", "[fe80::1]:9000", "fe80::1", 9000, "--host fe80::1 --port 9000"},
		{"root@plc1", "https://plc.example:8443", "https://plc.example:8443", 8080, "--host https://plc.example:8443"},
	} {
		h, p, a := apiTarget(c.target, c.api)
		if h != c.host || p != c.port || a != c.args {
			t.Errorf("apiTarget(%q,%q) = %q %d %q", c.target, c.api, h, p, a)
		}
	}
}

func keptServer(t *testing.T, ps []runtime.Parameter) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/parameters" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"writeBack": "off", "parameters": ps})
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestDeployListsKeptValuesAndExitsZero(t *testing.T) {
	fakeSSH(t, "x86_64", 0)
	api := keptServer(t, keptParams(t))
	ctl := filepath.Join(t.TempDir(), "ctl")
	os.WriteFile(ctl, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	var code int
	out := captureStdout(t, func() int {
		code = runDeploy([]string{"update", "-controller", ctl, "-api", api, "root@plc1"})
		return code
	})
	if code != 0 {
		t.Fatalf("a deploy that kept values is not an error: exit %d", code)
	}
	if !strings.Contains(out, "Kept 2 operator values (not deployed):") || !strings.Contains(out, "Tank.SP live 62 (ann, 11-28), project 55") ||
		!strings.Contains(out, "naut params pull --host "+api+" Tank.SP") || !strings.Contains(out, "naut params reset --host "+api+" Tank.SP") {
		t.Fatalf("deploy output:\n%s", out)
	}
}

// A deploy whose controller cannot be asked still succeeds: it says how to
// check by hand. A rolled-back update (exit 3) prints no kept list.
func TestDeployKeptCheckNeverChangesTheExit(t *testing.T) {
	ctl := filepath.Join(t.TempDir(), "ctl")
	os.WriteFile(ctl, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	fakeSSH(t, "x86_64", 0)
	var code int
	out := captureStdout(t, func() int {
		code = runDeploy([]string{"update", "-controller", ctl, "-api", "127.0.0.1:1", "root@plc1"})
		return code
	})
	if code != 0 || !strings.Contains(out, "could not check for kept operator values") || !strings.Contains(out, "naut params diff --host 127.0.0.1 --port 1") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	fakeSSH(t, "x86_64", 3)
	api := keptServer(t, keptParams(t))
	out = captureStdout(t, func() int {
		code = runDeploy([]string{"update", "-controller", ctl, "-api", api, "root@plc1"})
		return code
	})
	if code != 3 || strings.Contains(out, "Kept") {
		t.Fatalf("rolled back: exit %d:\n%s", code, out)
	}
}

const pullManifest = `name: plant
tasks:
  - program: main.st
tags:
  # the tank's setpoint
  - name: Tank.SP
    role: setpoint
    init: 55   # degC
  - name: Fan
    role: setpoint
    init: 10.0
  - name: Label
    role: setpoint
    init: "a"
`

func pullProject(t *testing.T) string {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(pullManifest), 0o644)
	os.WriteFile(filepath.Join(dir, "main.st"), []byte("PROGRAM P\nEND_PROGRAM\n"), 0o644)
	return dir
}

func pullParams() []runtime.Parameter {
	return []runtime.Parameter{
		{Name: "Tank.SP", Value: 62.0, Init: 40.0, Base: 62.0, State: runtime.ParamRepoAhead}, // the running init is 40; the file moved to 55 since
		{Name: "Fan", Value: 12.5, Init: 10.0, Base: 10.0, State: runtime.ParamPlantAhead},
		{Name: "Label", Value: "b", Init: "a", Base: "a", State: runtime.ParamPlantAhead},
		{Name: "Pump.Run", Value: true, Init: true, Base: true, State: runtime.ParamInStep},
	}
}

func TestParamsPullWritesLiveValuesIntoInitLines(t *testing.T) {
	api := keptServer(t, pullParams())
	dir := pullProject(t)
	var code int
	out := captureStdout(t, func() int {
		code = runParams([]string{"pull", "--host", api, "--project", dir, "tank.sp", "Fan"})
		return code
	})
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	got, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	want := strings.NewReplacer("init: 55   # degC", "init: 62   # degC", "init: 10.0", "init: 12.5").Replace(pullManifest)
	if string(got) != want {
		t.Fatalf("manifest:\n%s\nwant:\n%s", got, want)
	}
	for _, l := range []string{"pull     Fan: 10.0 -> 12.5", "pull     Tank.SP: 55 -> 62"} {
		if !strings.Contains(out, l) {
			t.Errorf("output lacks %q:\n%s", l, out)
		}
	}
	if !strings.Contains(out, "nothing is committed") {
		t.Errorf("output: %s", out)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		t.Error("pull must not commit")
	}
}

func TestParamsPullDryRunAllAndRefusals(t *testing.T) {
	api := keptServer(t, pullParams())
	dir := pullProject(t)
	var code int
	out := captureStdout(t, func() int {
		code = runParams([]string{"pull", "--host", api, "--project", dir, "--all", "--dry-run"})
		return code
	})
	if got, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml")); string(got) != pullManifest {
		t.Fatalf("dry run wrote:\n%s", got)
	}
	// Label's init is a quoted string: refused with why, exit 1, the rest planned.
	if code != 1 || !strings.Contains(out, "REFUSED  Label:") || !strings.Contains(out, "pull     Fan: 10.0 -> 12.5") || !strings.Contains(out, "dry run: nothing written") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	// --all writes every writable one and still exits 1 for the refused.
	out = captureStdout(t, func() int {
		code = runParams([]string{"pull", "--host", api, "--project", dir, "--all"})
		return code
	})
	got, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if code != 1 || !strings.Contains(string(got), "init: 62   # degC") || !strings.Contains(string(got), "init: 12.5") || !strings.Contains(string(got), `init: "a"`) {
		t.Fatalf("exit %d:\n%s\n%s", code, out, got)
	}
	// An in-step parameter is left alone, and the argument errors are 2.
	out = captureStdout(t, func() int {
		code = runParams([]string{"pull", "--host", api, "--project", dir, "Pump.Run"})
		return code
	})
	if code != 0 || !strings.Contains(out, "unchanged Pump.Run") {
		t.Fatalf("in step: exit %d:\n%s", code, out)
	}
	for _, args := range [][]string{
		{"pull", "--host", api, "--project", dir},                    // neither names nor --all
		{"pull", "--host", api, "--project", dir, "--all", "Fan"},    // both
		{"pull", "--host", api, "--project", dir, "Nope"},            // unknown
		{"pull", "--project", dir, "Fan"},                            // no host
		{"pull", "--host", api, "--project", t.TempDir(), "Tank.SP"}, // no manifest
	} {
		if c := runParams(args); c != 2 {
			t.Errorf("%v = %d, want 2", args, c)
		}
	}
}

func TestParamsReset(t *testing.T) {
	var got map[string]any
	var posts int
	status, reply := http.StatusOK, `{"dryRun":false,"applied":true,"results":[{"name":"Tank.SP","from":62,"to":55,"status":"applied"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/parameters":
			json.NewEncoder(w).Encode(map[string]any{"parameters": keptParams(t)})
		case r.Method == http.MethodPost && r.URL.Path == "/api/parameters/import":
			posts++
			got = nil
			json.NewDecoder(r.Body).Decode(&got)
			w.WriteHeader(status)
			w.Write([]byte(reply))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	var code int
	out := captureStdout(t, func() int { code = runParams([]string{"reset", "--host", srv.URL, "tank.sp"}); return code })
	params, _ := got["parameters"].(map[string]any)
	expect, _ := got["expectFrom"].(map[string]any)
	if code != 0 || len(params) != 1 || params["Tank.SP"] != 55.0 || expect["Tank.SP"] != 62.0 || got["dryRun"] != false || !strings.Contains(out, "applied") {
		t.Fatalf("exit %d, sent %v:\n%s", code, got, out)
	}
	// --all resets every drifted one (the in-step one is not sent).
	if c := runParams([]string{"reset", "--host", srv.URL, "--all", "--dry-run"}); c != 0 {
		t.Fatalf("--all = %d", c)
	}
	params, _ = got["parameters"].(map[string]any)
	if len(params) != 3 || params["Tank.Pid.Kp"] != 3.0 || params["Fan.Speed"] != 10.0 || got["dryRun"] != true {
		t.Fatalf("--all sent %v", got)
	}
	// Nothing differs: no POST at all.
	before := posts
	out = captureStdout(t, func() int { code = runParams([]string{"reset", "--host", srv.URL, "Pump.Run"}); return code })
	if code != 0 || posts != before || !strings.Contains(out, "no differences") {
		t.Fatalf("in step: exit %d posts %d->%d:\n%s", code, before, posts, out)
	}
	// The controller refuses (a value moved since the list): exit 1.
	status, reply = http.StatusConflict, `{"error":"a value moved","answer":{"results":[{"name":"Tank.SP","status":"moved"}]}}`
	if c := runParams([]string{"reset", "--host", srv.URL, "Tank.SP"}); c != 1 {
		t.Fatalf("409 = %d", c)
	}
	for _, args := range [][]string{{"reset", "--host", srv.URL}, {"reset", "--host", srv.URL, "--all", "Fan"}, {"reset", "--host", srv.URL, "Nope"}, {"reset", "Tank.SP"}} {
		if c := runParams(args); c != 2 {
			t.Errorf("%v = %d, want 2", args, c)
		}
	}
}

// A parameter pull and reset cannot move yet (a TIME, enum or STRING
// member) is still in the deploy report, and both commands refuse it,
// naming the fix, without touching the others.
func TestUnsupportedKeptValueIsReportedAndRefused(t *testing.T) {
	odd := runtime.Parameter{Name: "P102.Mode", Value: "T#5s", Init: "T#3s", Base: "T#5s", State: runtime.ParamRepoAhead}
	ps := append(pullParams(), odd)
	if r := keptReport(keptValues(ps), "--host plc1"); !strings.Contains(r, "P102.Mode live \"T#5s\", project \"T#3s\"") {
		t.Fatalf("the report must print it:\n%s", r)
	}
	api := keptServer(t, ps)
	dir := pullProject(t)
	var code int
	out := captureStdout(t, func() int {
		code = runParams([]string{"pull", "--host", api, "--project", dir, "Fan", "P102.Mode"})
		return code
	})
	got, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if code != 1 || !strings.Contains(out, "REFUSED  P102.Mode:") || !strings.Contains(out, "by hand and redeploy") || !strings.Contains(string(got), "init: 12.5") {
		t.Fatalf("pull: exit %d:\n%s\n%s", code, out, got)
	}
	posts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		json.NewEncoder(w).Encode(map[string]any{"parameters": ps})
	}))
	defer srv.Close()
	out = captureStdout(t, func() int { code = runParams([]string{"reset", "--host", srv.URL, "Fan", "P102.Mode"}); return code })
	if code != 1 || posts != 0 || !strings.Contains(out, "REFUSED  P102.Mode:") {
		t.Fatalf("reset: exit %d posts %d:\n%s", code, posts, out)
	}
	// --all resets the rest and still exits 1 for the one it cannot move.
	out = captureStdout(t, func() int { code = runParams([]string{"reset", "--host", srv.URL, "--all"}); return code })
	if code != 1 || posts != 1 || !strings.Contains(out, "REFUSED  P102.Mode:") {
		t.Fatalf("reset --all: exit %d posts %d:\n%s", code, posts, out)
	}
}

// keptMemStore is a retain store in memory.
type keptMemStore struct{ st retain.State }

func (m *keptMemStore) Kind() string                { return "memory" }
func (m *keptMemStore) Load() (retain.State, error) { return m.st, nil }
func (m *keptMemStore) Save(s retain.State) error   { m.st = s; return nil }

// An instance's retained members end to end (#1458 slice 6): a project
// loaded and run, its /api/parameters as the controller serves it, the
// deploy report naming a kept member and a TIME member marked manual, and a
// pull that writes the member into its instance's set: and refuses the
// manual one with its text.
func TestKeptInstanceMembersEndToEnd(t *testing.T) {
	dir := t.TempDir()
	manifest := `name: plant
tasks:
  - program: main.st
retain: {}
wirings:
  - type: Pump
    members:
      Running: { memory: initial }
instances:
  - { name: P102, type: Pump, set: { SpeedSP: 40.0 } }   # tuned
`
	os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(manifest), 0o644)
	os.WriteFile(filepath.Join(dir, "main.st"), []byte("PROGRAM P\nEND_PROGRAM\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "types.st"), []byte("TYPE Pump : STRUCT\n  Running : BOOL;\n  SpeedSP : REAL := 50.0;\n  Delay : TIME := T#5s;\n  Hi : REAL := 90.0;\nEND_STRUCT; END_TYPE\n"), 0o644)
	proj, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	// The plant kept what an earlier deploy (set: 50, the TYPE's 3 s) gave;
	// Hi moved off its old 95 with no write from outside: the program's.
	proj.Runtime.Retain = &keptMemStore{st: retain.State{
		Members:    map[string]map[string]retain.Member{"P102": {"SpeedSP": {Type: "REAL", Value: 50.0}, "Delay": {Type: "TIME", Value: 3000}, "Hi": {Type: "REAL", Value: 60.0}}},
		ParamBases: map[string]any{"P102.SpeedSP": 50.0, "P102.Delay": 3000, "P102.Hi": 95.0},
	}}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt.LoadRetained()
	api := keptServer(t, rt.Parameters())

	r := keptReport(keptValues(rt.Parameters()), "--host plc1")
	for _, w := range []string{"Kept 3 operator values (not deployed):", "P102.SpeedSP live 50", "project 40", "P102.Delay live 3000", "P102.Hi live 60 (program), project 90"} {
		if !strings.Contains(r, w) {
			t.Errorf("the deploy report lacks %q:\n%s", w, r)
		}
	}

	// The project moved on since the controller started (45, not its 40):
	// a pull is the order to overwrite it all the same.
	moved := strings.Replace(manifest, "SpeedSP: 40.0", "SpeedSP: 45.0", 1)
	os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(moved), 0o644)
	var code int
	out := captureStdout(t, func() int {
		code = runParams([]string{"pull", "--host", api, "--project", dir, "P102.SpeedSP", "P102.Delay"})
		return code
	})
	got, _ := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if want := strings.Replace(manifest, "set: { SpeedSP: 40.0 }", "set: { SpeedSP: 50.0 }", 1); string(got) != want {
		t.Errorf("pull wrote:\n%s\nwant:\n%s", got, want)
	}
	if code != 1 || !strings.Contains(out, "REFUSED  P102.Delay: a TIME member is not pulled or reset by naut params yet") || !strings.Contains(out, "pull     P102.SpeedSP: 45.0 -> 50.0") {
		t.Errorf("pull: exit %d:\n%s", code, out)
	}
	// Reset never writes the manual one either.
	posts := 0
	ps := rt.Parameters()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		json.NewEncoder(w).Encode(map[string]any{"parameters": ps})
	}))
	defer srv.Close()
	out = captureStdout(t, func() int { code = runParams([]string{"reset", "--host", srv.URL, "P102.Delay"}); return code })
	if code != 1 || posts != 0 || !strings.Contains(out, "REFUSED  P102.Delay: a TIME member") {
		t.Errorf("reset: exit %d posts %d:\n%s", code, posts, out)
	}
}
