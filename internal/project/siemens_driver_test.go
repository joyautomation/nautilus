package project

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
	"github.com/joyautomation/nautilus/siemens/live"
	"github.com/joyautomation/nautilus/siemens/webapi/webapitest"
)

const siemensManifestYAML = `tags:
  - { name: Level, symbol: '"Tags".Level', type: REAL }
  - { name: Count, symbol: '"Tags".Count', type: INT, scanclass: slow }
`

var pin = strings.Repeat("ab", 32)

func siemensProject(host, driverExtra string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml": &fstest.MapFile{Data: []byte(fmt.Sprintf(`
name: s7
tasks:
  - program: program.st
    scan: 50ms
tags:
  - { name: Level, role: input }
  - { name: Count, role: input }
  - { name: cpu1__Online, role: input }
  - { name: cpu1__Run, role: input }
  - { name: Alarm, role: output, init: false }
driver:
  type: siemens
  name: cpu1
  host: %s
  username: naut
  cert-sha256: %s
  manifest: siemens_manifest.yaml
  scan-rate: 200ms
  scan-classes: { slow: 1s }
%s`, host, pin, driverExtra))},
		"program.st": &fstest.MapFile{Data: []byte(`PROGRAM Main
VAR_EXTERNAL Level : REAL; Count : INT; cpu1__Online : BOOL; cpu1__Run : BOOL; Alarm : BOOL; END_VAR
Alarm := cpu1__Online AND cpu1__Run AND Level > 10.0 AND Count > 0;
END_PROGRAM`)},
		"siemens_manifest.yaml": &fstest.MapFile{Data: []byte(siemensManifestYAML)},
	}
}

// A siemens project loads and compiles with no CPU in sight; pointed at a
// CPU that is down, it scans: no read error, the tags NotConnected, the
// companions FALSE (the Fable note on #1608: a lone driver's unreachable
// CPU shows in __Online and per-tag quality, not the input-read alarm).
func TestSiemensProjectCPUDownAtStart(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := "https://" + l.Addr().String()
	l.Close()
	t.Setenv("NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT", "pw")
	p, err := Load(siemensProject(host, ""), "")
	if err != nil {
		t.Fatalf("a siemens project must load with no CPU: %v", err)
	}
	drv, ok := p.Runtime.Driver.(*live.Driver)
	if !ok {
		t.Fatalf("driver = %T, want *live.Driver", p.Runtime.Driver)
	}
	rt, err := runtime.New(p.Runtime)
	if err != nil {
		t.Fatalf("a siemens project must compile: %v", err)
	}
	drv.Start(context.Background())
	defer drv.Stop()
	deadline := time.Now().Add(5 * time.Second)
	for !drv.InputsReady() {
		if time.Now().After(deadline) {
			t.Fatal("inputs never ready with the CPU down")
		}
		time.Sleep(5 * time.Millisecond)
	}
	rt.Scan()
	if rt.InputReadFailing() {
		t.Fatal("the read failed: a CPU that is down costs its own tags, not the read")
	}
	if st := rt.Stats(); st.LogicErrors != 0 {
		t.Fatalf("the program faulted (%s): an input not yet delivered is seeded (a comms driver's)", st.LastError)
	}
	for _, n := range []string{"Level", "Count"} {
		if q := rt.TagQuality(n); q != nio.NotConnected {
			t.Errorf("%s quality %v, want NotConnected", n, q)
		}
	}
	snap := rt.Tags().Snapshot()
	if snap["cpu1__Online"].B || snap["cpu1__Run"].B {
		t.Fatalf("companions %v %v, want FALSE", snap["cpu1__Online"], snap["cpu1__Run"])
	}
	if up := driverHealth(drv); up == nil || up() {
		t.Fatal("driverHealth must follow __Online (FALSE with the CPU down)")
	}
	rows := p.DriverStatus(nil, nil)()
	if len(rows) != 1 || rows[0].Kind != "siemens" || rows[0].Name != "cpu1" {
		t.Fatalf("status rows %+v", rows)
	}
}

func TestSiemensProjectErrors(t *testing.T) {
	t.Setenv("NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT", "pw")
	for _, tc := range []struct{ name, extra, want string }{
		{"both password keys", "  password-env: A\n  password-file: /x\n", "password-env and password-file are both set"},
		{"too fast", "  tag-classes: { slow: ['*'] }\n  scan-classes: { slow: 50ms }\n", "not measured"},
		{"writable", "", ""}, // TIME: its write encoding is not measured
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := siemensProject("192.0.2.10", tc.extra)
			if tc.name == "writable" {
				files["siemens_manifest.yaml"] = &fstest.MapFile{Data: []byte(siemensManifestYAML + "  - { name: Alarm, symbol: '\"Tags\".A', type: TIME, writable: true }\n")}
				tc.want = "writable: true on a TIME"
			}
			if tc.name == "too fast" {
				// scan-classes appears twice: drop the first.
				m := string(files["nautilus.yaml"].Data)
				files["nautilus.yaml"].Data = []byte(strings.Replace(m, "  scan-classes: { slow: 1s }\n", "", 1))
			}
			_, err := Load(files, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// End to end: a project whose manifest has a writable tag runs, and the
// program's output reaches the CPU; reassert-on-reconnect reaches the
// driver.
func TestSiemensProjectWritesTheCPU(t *testing.T) {
	cpu := webapitest.New()
	cpu.Users["naut"] = webapitest.User{Password: "pw", Permissions: []string{"read_value", "write_value", "read_diagnostics"}}
	cpu.Put(`"Tags".Level`, &webapitest.Var{Datatype: "real", Value: 11.0})
	cpu.Put(`"Tags".Count`, &webapitest.Var{Datatype: "int", Value: 1})
	cpu.Put(`"Tags".A`, &webapitest.Var{Datatype: "bool", Value: false})
	url, cert := cpu.Start(t)
	t.Setenv("NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT", "pw")
	files := siemensProject(url, "  reassert-on-reconnect: false\n")
	files["nautilus.yaml"].Data = []byte(strings.Replace(string(files["nautilus.yaml"].Data), pin, cert, 1))
	files["siemens_manifest.yaml"] = &fstest.MapFile{Data: []byte(siemensManifestYAML + "  - { name: Alarm, symbol: '\"Tags\".A', type: BOOL, writable: true }\n")}
	p, err := Load(files, "")
	if err != nil {
		t.Fatal(err)
	}
	drv := p.Runtime.Driver.(*live.Driver)
	if got := drv.OutputNames(); len(got) != 1 || got[0] != "Alarm" {
		t.Fatalf("outputs %v", got)
	}
	if drv.ReassertOnReconnect() {
		t.Fatal("reassert-on-reconnect: false did not reach the driver")
	}
	rt, err := runtime.New(p.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	drv.Start(context.Background())
	defer drv.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for cpu.Value(`"Tags".A`) != true {
		if time.Now().After(deadline) {
			t.Fatalf("the program's Alarm never reached the CPU: %+v", drv.Health())
		}
		rt.Scan()
		time.Sleep(20 * time.Millisecond)
	}
}

// siemensPassword's routes, and what it says when none has a password:
// every route, so a status row or naut check is enough to fix it.
func TestSiemensPassword(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "pw")
	if err := os.WriteFile(file, []byte("fromfile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"MY_PW": "fromenv", "NAUTILUS_SIEMENS_WEB_PASSWORD_WEB_1": "default"}
	get := func(k string) string { return env[k] }
	routes := []string{"NAUTILUS_SIEMENS_WEB_PASSWORD_", "_FILE", "password-env:", "password-file:"}
	for _, tc := range []struct {
		name    string
		d       DriverConfig
		pw      string
		missing string
	}{
		{"password-env", DriverConfig{Username: "x", PasswordEnv: "MY_PW"}, "fromenv", ""},
		{"password-env unset", DriverConfig{Username: "x", PasswordEnv: "NOPE"}, "", "password-env: NOPE is unset here"},
		{"password-file", DriverConfig{Username: "x", PasswordFile: file}, "fromfile", ""},
		{"password-file missing", DriverConfig{Username: "x", PasswordFile: file + ".gone"}, "", "cannot be read"},
		{"default", DriverConfig{Username: "web-1"}, "default", ""},
		{"default unset", DriverConfig{Username: "other"}, "", "NAUTILUS_SIEMENS_WEB_PASSWORD_OTHER is unset here"},
	} {
		pw, missing, err := siemensPassword("cpu1", tc.d, get)
		if err != nil || pw != tc.pw || !strings.Contains(missing, tc.missing) || (tc.missing == "") != (missing == "") {
			t.Errorf("%s: %q %q %v", tc.name, pw, missing, err)
		}
		if missing != "" {
			for _, r := range routes {
				if !strings.Contains(missing, r) {
					t.Errorf("%s: %q does not name %s", tc.name, missing, r)
				}
			}
		}
	}
	if _, _, err := siemensPassword("cpu1", DriverConfig{Username: "x", PasswordFile: "secrets/pw"}, get); err == nil || !strings.Contains(err.Error(), "must be an absolute path") {
		t.Errorf("a relative password-file: %v", err)
	}
	env["NAUTILUS_SIEMENS_WEB_PASSWORD_VIAFILE_FILE"] = file
	if pw, _, _ := siemensPassword("cpu1", DriverConfig{Username: "viafile"}, get); pw != "fromfile" {
		t.Errorf("the default variable's _FILE: %q", pw)
	}
}

// With no password the project still loads (naut check runs on laptops
// without the secrets): naut check warns, and the status row says how.
func TestSiemensNoPasswordWarnsAndReports(t *testing.T) {
	p, err := Load(siemensProject("192.0.2.10", ""), "")
	if err != nil {
		t.Fatal(err)
	}
	drv := p.Runtime.Driver.(*live.Driver)
	if w := drv.Warnings(); len(w) != 1 || !strings.Contains(w[0], "NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT") {
		t.Fatalf("warnings %v", w)
	}
	row := p.DriverStatus(nil, nil)()[0]
	if row.State != "error" || !strings.Contains(row.Message, "password-file:") {
		t.Fatalf("row %+v", row)
	}
}

func TestSiemensRefusedUnderRedundancy(t *testing.T) {
	err := checkNetworkSections(Manifest{Redundancy: &RedundancyConfig{}, Drivers: []DriverConfig{{Type: "Siemens"}}})
	if err == nil || !strings.Contains(err.Error(), "driver siemens with redundancy: is not supported yet") || !strings.Contains(err.Error(), "send gate") {
		t.Fatalf("err = %v", err)
	}
}

func TestSiemensDriverOnSiemensTarget(t *testing.T) {
	m := &Manifest{Drivers: []DriverConfig{{Type: "modbus"}, {Type: "siemens", Name: "cpu1"}}}
	err := DriversOnTarget(m, "siemens")
	if err == nil || !strings.Contains(err.Error(), "driver cpu1 is type: siemens") || !strings.Contains(err.Error(), "remove target: siemens") {
		t.Fatalf("err = %v", err)
	}
	if err := DriversOnTarget(m, "logix"); err != nil {
		t.Fatalf("logix: %v", err)
	}
	if err := DriversOnTarget(&Manifest{Driver: DriverConfig{Type: "modbus"}}, "siemens"); err != nil {
		t.Fatalf("modbus on siemens: %v", err)
	}
}

func TestSiemensStatus(t *testing.T) {
	h := live.DriverHealth{Name: "cpu1", Host: "192.0.2.10", Online: true, Run: true, Mode: "run", Tags: 3, Classes: 2}
	if s := siemensStatus(h); s.State != "connected" || s.Message != "RUN · reading 3 tags in 2 scan classes" || !s.Devices[0].Online {
		t.Fatalf("connected: %+v", s)
	}
	h.Failing = 1
	if s := siemensStatus(h); s.State != "degraded" || !strings.Contains(s.Message, "1 of 3 tags refused") {
		t.Fatalf("a bad symbol: %+v", s)
	}
	h.Failing, h.RunError = 0, "the operating mode is unreadable (permission denied); cpu1__Run stays FALSE: the web user needs read_diagnostics"
	if s := siemensStatus(h); s.State != "degraded" || s.Message != h.RunError {
		t.Fatalf("no mode: %+v", s)
	}
	h = live.DriverHealth{Name: "cpu1", Host: "192.0.2.10", LastError: "no answer"}
	if s := siemensStatus(h); s.State != "error" || s.Devices[0].Online {
		t.Fatalf("down: %+v", s)
	}
	h.LoginRefused = "the CPU refused web user \"naut\"'s login: check the password"
	if s := siemensStatus(h); s.State != "error" || s.Message != h.LoginRefused {
		t.Fatalf("login refused: %+v", s)
	}
	h = live.DriverHealth{Name: "cpu1", Host: "192.0.2.10", Online: true, Mode: "stop", Tags: 3, Classes: 1, Outputs: 1,
		WritesHeld: "the CPU is in STOP, not RUN", Queued: 1}
	if s := siemensStatus(h); s.State != "degraded" || s.Message != "STOP · writes held: the CPU is in STOP, not RUN (1 queued)" {
		t.Fatalf("held: %+v", s)
	}
	h.Queued = 0 // nothing waits: a CPU in STOP is no fault of the driver's
	if s := siemensStatus(h); s.State != "connected" || s.Message != "STOP · reading 3 tags in 1 scan class, writing 1" {
		t.Fatalf("stop, nothing queued: %+v", s)
	}
	h.Mode, h.Run, h.WritesHeld, h.WriteErrors, h.LastWriteError = "run", true, "", 1, "write Alarm (\"Tags\".A): permission denied"
	if s := siemensStatus(h); s.State != "degraded" || !strings.HasSuffix(s.Message, h.LastWriteError) {
		t.Fatalf("a write refused: %+v", s)
	}
	h = live.DriverHealth{Name: "cpu1", Host: "192.0.2.10", LastError: "no answer", LoginRefused: ""}
	h.NoPassword = "no password: set X"
	if s := siemensStatus(h); s.State != "error" || s.Message != h.NoPassword {
		t.Fatalf("no password: %+v", s)
	}
	// Event commands dropped rather than sent late: a metric once there
	// are any, none before.
	h = live.DriverHealth{Name: "cpu1", Host: "192.0.2.10", Online: true, Run: true, Mode: "run", Tags: 1, Classes: 1, Outputs: 1}
	dropped := func(s server.DriverStatus) (float64, bool) {
		for _, m := range s.Metrics {
			if m.Label == "late commands dropped" {
				return m.Value, true
			}
		}
		return 0, false
	}
	if _, ok := dropped(siemensStatus(h)); ok {
		t.Fatal("a late-commands metric with none dropped")
	}
	h.DroppedEvents = 2
	if n, ok := dropped(siemensStatus(h)); !ok || n != 2 {
		t.Fatalf("late commands dropped = %v, %v; want 2", n, ok)
	}
}

// The schema requires what buildDriver requires of a siemens driver, and
// the complete config builds offline (New never dials).
func TestSchemaRequiresWhatSiemensRequires(t *testing.T) {
	files := fstest.MapFS{"m.yaml": &fstest.MapFile{Data: []byte(siemensManifestYAML)}}
	full := DriverConfig{Type: "siemens", Host: "192.0.2.10", Username: "naut", CertSHA256: pin, Manifest: "m.yaml",
		ScanClasses: map[string]Duration{"slow": Duration(time.Second)}}
	if _, err := buildDriver(files, full); err != nil {
		t.Fatalf("a complete siemens driver must build offline: %v", err)
	}
	req := driverRequires(t, "siemens")
	for _, key := range []string{"host", "manifest", "username", "cert-sha256"} {
		cfg := full
		switch key {
		case "host":
			cfg.Host = ""
		case "manifest":
			cfg.Manifest = ""
		case "username":
			cfg.Username = ""
		case "cert-sha256":
			cfg.CertSHA256 = ""
		}
		if _, err := buildDriver(files, cfg); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("no %s: %v", key, err)
		}
		found := false
		for _, r := range req {
			found = found || r == key
		}
		if !found {
			t.Errorf("the loader requires siemens %s, the schema lists %v", key, req)
		}
	}
}

// The browser build names a siemens driver's __Run without importing the
// driver: the same name the driver delivers.
func TestSiemensRunTagForMatchesTheDriver(t *testing.T) {
	for _, name := range []string{"", "cpu1", "plc-1", "9x"} {
		if got, want := siemensRunTagFor(name), live.RunTagFor(onlineTagFor(name, "siemens")); got != want {
			t.Errorf("%q: %s, the driver delivers %s", name, got, want)
		}
	}
}

// `naut siemens import` names the companions exactly as Load does: found
// by host, by manifest, or as the only one, and for an unnamed driver.
func TestSiemensDriverForAgreesWithLoad(t *testing.T) {
	t.Setenv("NAUTILUS_SIEMENS_WEB_PASSWORD_NAUT", "pw")
	for _, tc := range []struct {
		name, host, manifest, project string
	}{
		{"by host", "192.0.2.10", "", "cpu1"},
		{"by host and port", "192.0.2.10:443", "", "cpu1"},
		{"by manifest", "", "siemens_manifest.yaml", "cpu1"},
		{"the only one", "", "", "cpu1"},
		{"unnamed", "192.0.2.10", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := siemensProject("192.0.2.10", "")
			if tc.project == "" {
				raw := strings.Replace(string(fsys["nautilus.yaml"].Data), "  name: cpu1\n", "", 1)
				raw = strings.ReplaceAll(raw, "cpu1__", "siemens__")
				fsys["nautilus.yaml"] = &fstest.MapFile{Data: []byte(raw)}
				fsys["program.st"] = &fstest.MapFile{Data: []byte(strings.ReplaceAll(string(fsys["program.st"].Data), "cpu1__", "siemens__"))}
			}
			p, err := Load(fsys, "")
			if err != nil {
				t.Fatal(err)
			}
			drv := p.Runtime.Driver.(*live.Driver)
			d, err := SiemensDriverFor(fsys, "", tc.host, tc.manifest)
			if err != nil {
				t.Fatal(err)
			}
			if d.Config == nil || d.Name != drv.Name() || d.Online != drv.OnlineTagName() || d.Run != drv.RunTagName() {
				t.Errorf("import names %+v, Load names %s %s %s", d, drv.Name(), drv.OnlineTagName(), drv.RunTagName())
			}
		})
	}
	// A name Load must reduce to an identifier.
	if d := SiemensNamed("plc-7 a"); d.Online != "plc_7_a__Online" || d.Run != "plc_7_a__Run" {
		t.Errorf("SiemensNamed: %+v", d)
	}
	// Among several, host:port finds the one at that host.
	two := fstest.MapFS{"nautilus.yaml": &fstest.MapFile{Data: []byte("name: x\ndrivers:\n  - { type: siemens, name: a, host: 192.0.2.10 }\n  - { type: siemens, name: b, host: 192.0.2.11 }\n")}}
	if d, err := SiemensDriverFor(two, "", "192.0.2.11:443", ""); err != nil || d.Name != "b" {
		t.Errorf("by host:port among several: %+v %v", d, err)
	}
	if d, err := SiemensDriverFor(two, "b", "192.0.2.10", ""); err != nil || d.Name != "b" || d.Config.Host != "192.0.2.11" {
		t.Errorf("by name first: %+v %v", d, err)
	}
	d, err := SiemensDriverFor(fstest.MapFS{}, "", "h", "")
	if err != nil || d.Config != nil || d.Online != "siemens__Online" || d.Run != "siemens__Run" {
		t.Errorf("no project: %+v %v", d, err)
	}
}
