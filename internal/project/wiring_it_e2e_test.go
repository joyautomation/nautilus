//go:build !js

package project

import (
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/hw"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/prom"
	promcodegen "github.com/joyautomation/nautilus/prom/codegen"
	promserve "github.com/joyautomation/nautilus/prom/serve"
	"github.com/joyautomation/nautilus/redfish/mockup"
	"time"

	"github.com/joyautomation/nautilus/snmp/agent"
	"github.com/joyautomation/nautilus/snmp/codegen"
	"github.com/joyautomation/nautilus/snmp/walk"
)

// IT-hardware sources of struct wiring (#1458 slice 15a), end to end through
// the real SNMP driver against the in-process agent: an instance fills one
// manifest tag, so the tag's members land under the instance's name and the
// source's __Online companion is the instance's.

const itWiring = `drivers:
  - { name: net, type: snmp, manifest: snmp_manifest.yaml }
wirings:
  - type: Port
    params: { tag: null }
    sources: { sw: { driver: net } }
    fill: { from: sw, tag: "{tag}" }
instances:
  - { name: Uplink, type: Port, params: { tag: SW1_Port01 } }
`

// itSNMPProject is a project with the switch's manifest imported from the
// recorded walk (pointed at agent a, with test-speed timing) and the
// instances yaml below it.
func itSNMPProject(t *testing.T, tail string) (fstest.MapFS, *agent.Agent) {
	t.Helper()
	raw, err := os.ReadFile("../../snmp/testdata/switch.snmpwalk")
	if err != nil {
		t.Fatal(err)
	}
	w, err := walk.ParseBytes(raw)
	if err != nil {
		t.Fatal(err)
	}
	a := agent.New(w, "public")
	a.SetLogger(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := a.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Stop)
	addr := a.Addr()
	i := strings.LastIndexByte(addr, ':')
	port := 0
	for _, c := range addr[i+1:] {
		port = port*10 + int(c-'0')
	}
	out, err := codegen.Generate(w, codegen.Options{Tag: "SW1", Host: addr[:i], Port: port})
	if err != nil {
		t.Fatal(err)
	}
	zero := 0
	out.Manifest.Sources[0].Timeout = 150 * time.Millisecond
	out.Manifest.Sources[0].Retries = &zero
	out.Manifest.Sources[0].Interval = 50 * time.Millisecond
	out.Manifest.Sources[0].StaleAfter = 400 * time.Millisecond
	t.Setenv(out.Manifest.Sources[0].CommunityEnv, "public")
	types, err := codegen.TypesST()
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{
		"nautilus.yaml":      {Data: []byte("name: w\ntasks: [{ program: main.st, scan: 20ms }]\n" + tail)},
		"main.st":            {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"hw_types.st":        {Data: types},
		"types.st":           {Data: []byte("TYPE Port : STRUCT EXTENDS SwitchPort\nEND_STRUCT; END_TYPE\n")},
		"snmp_manifest.yaml": {Data: codegen.ManifestYAML(out, "test")},
	}, a
}

func TestITInstanceEndToEnd(t *testing.T) {
	fsys, _ := itSNMPProject(t, itWiring)
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	eventually(t, "the tag's members land under the instance", func() bool {
		idx, _ := rt.Tags().ReadPath("Uplink.Index")
		name, _ := rt.Tags().ReadPath("Uplink.Name")
		return idx == int64(1) && name != "" && name != nil
	})
	eventually(t, "the source's companion is up", func() bool { return rt.Tags().Bool("SW1__Online") })
}

// A dark agent reads Bad even though its last poll was good: the instance's
// quality is the worst of the tag's own and the source's __Online.
func TestITInstanceGoesBadWhenTheAgentIsDark(t *testing.T) {
	fsys, ag := itSNMPProject(t, itWiring)
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	eventually(t, "online and good", func() bool {
		return rt.Tags().Bool("SW1__Online") && rt.Quality()["Uplink"] == nio.Good
	})
	ag.Stop()
	eventually(t, "the dark agent reads bad", func() bool {
		return !rt.Tags().Bool("SW1__Online") && rt.Quality()["Uplink"] != nio.Good
	})
}

// What an IT-hardware wiring refuses, each naming the fix.
func TestITWiringRefusals(t *testing.T) {
	hdr := "drivers:\n  - { name: net, type: snmp, manifest: snmp_manifest.yaml }\nwirings:\n  - type: Port\n    params: { tag: null }\n"
	fill := "    fill: { from: sw, tag: \"{tag}\" }\n"
	src := "    sources: { sw: { driver: net } }\n"
	inst := "instances:\n  - { name: Uplink, type: Port, params: { tag: SW1_Port01 } }\n"
	cases := map[string]struct{ yaml, want string }{
		"unknown tag":    {hdr + src + fill + "instances:\n  - { name: Uplink, type: Port, params: { tag: NOPE } }\n", `"NOPE" is no struct tag of the manifest of drivers: net`},
		"another type":   {hdr + src + fill + "instances:\n  - { name: Uplink, type: Port, params: { tag: SW1 } }\n", "tag SW1 is a Switch in the manifest"},
		"two instances":  {hdr + src + fill + inst + "  - { name: Again, type: Port, params: { tag: SW1_Port01 } }\n", "both fill the manifest tag SW1_Port01"},
		"wrap":           {hdr + src + "    fill: { from: sw, member: Plc, tag: \"{tag}\" }\n" + inst, "an IT-hardware driver delivers a tag under a name with no dot"},
		"fill key":       {hdr + src + "    fill: { from: sw, tag: \"{tag}\", scan-class: slow }\n" + inst, "takes tag: only, not scan-class"},
		"source key":     {hdr + "    sources: { sw: { driver: net, endpoint: \"192.0.2.1\" } }\n" + fill + inst, "an IT-hardware source does not take"},
		"both in fill":   {hdr + src + fill + "    members:\n      AdminUp: { both: sw }\n" + inst, "both: on an IT-hardware source"},
		"outside a fill": {hdr + src + fill + "    members:\n      Extra: { from: sw, tag: X }\n" + inst, "outside the fill"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fsys, _ := itSNMPProject(t, c.yaml)
			if name == "outside a fill" || name == "both in fill" {
				fsys["types.st"] = &fstest.MapFile{Data: []byte("TYPE Port : STRUCT EXTENDS SwitchPort\n  Extra : BOOL;\nEND_STRUCT; END_TYPE\n")}
			}
			if name == "wrap" {
				fsys["types.st"] = &fstest.MapFile{Data: []byte("TYPE Port : STRUCT\n  Plc : SwitchPort;\nEND_STRUCT; END_TYPE\n")}
			}
			_, err := Load(fsys, "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
}

// The Prometheus and Redfish drivers fill an instance the same way: a stand-in
// exporter serves a Server tag, a Redfish mockup a Fan.
func TestITInstanceOverPrometheus(t *testing.T) {
	srv, err := promserve.New([]byte("# TYPE node_load1 gauge\nnode_load1 1.5\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	m := prom.Manifest{
		Sources: []prom.Source{{ID: "NODE1", URL: srv.URL(), Interval: 20 * time.Millisecond, StaleAfter: 200 * time.Millisecond}},
		Tags: []prom.Tag{{Name: "NODE1", Type: "Server", Source: "NODE1", Members: map[string]prom.Binding{
			"PowerOn": {Binding: hw.Binding{Const: true}},
			"Load1":   {Metric: "node_load1"},
		}}},
	}
	types, err := hw.TypesST("prometheus")
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: w
tasks: [{ program: main.st, scan: 20ms }]
drivers:
  - { name: host, type: prometheus, manifest: prom_manifest.yaml }
wirings:
  - type: Node
    sources: { ex: { driver: host } }
    fill: { from: ex, tag: NODE1 }
instances:
  - { name: Rack1, type: Node }
`)},
		"main.st":            {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"hw_types.st":        {Data: types},
		"types.st":           {Data: []byte("TYPE Node : STRUCT EXTENDS Server\nEND_STRUCT; END_TYPE\n")},
		"prom_manifest.yaml": {Data: promcodegen.ManifestYAML(m, "test")},
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	eventually(t, "the exporter's members land under the instance", func() bool {
		v, _ := rt.Tags().ReadPath("Rack1.Load1")
		return v == 1.5 && rt.Tags().Bool("NODE1__Online")
	})
}

func TestITInstanceOverRedfish(t *testing.T) {
	tree, err := mockup.LoadDir("../../redfish/testdata/subsystem-1u")
	if err != nil {
		t.Fatal(err)
	}
	srv := mockup.New(tree, mockup.Options{Auth: mockup.AuthSession, User: "admin", Password: "pw"})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	t.Setenv("RF_WIRING_PASSWORD", "pw")
	types, err := hw.TypesST("redfish")
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: w
tasks: [{ program: main.st, scan: 20ms }]
drivers:
  - { name: bmc, type: redfish, manifest: redfish_manifest.yaml }
wirings:
  - type: FanUnit
    sources: { b: { driver: bmc } }
    fill: { from: b, tag: NODE1_Fan1 }
instances:
  - { name: Fan1, type: FanUnit }
`)},
		"main.st":     {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"hw_types.st": {Data: types},
		"types.st":    {Data: []byte("TYPE FanUnit : STRUCT EXTENDS Fan\nEND_STRUCT; END_TYPE\n")},
		"redfish_manifest.yaml": {Data: []byte(`sources:
  - id: NODE1
    host: ` + srv.URL() + `
    user: admin
    password-env: RF_WIRING_PASSWORD
    interval: 40ms
    stale-after: 400ms
    timeout: 1s
tags:
  - name: NODE1_Fan1
    type: Fan
    source: NODE1
    resource: /redfish/v1/Chassis/1/ThermalSubsystem/Fans/Fan1
    members:
      Name: {path: Name}
      RPM: {path: SpeedPercent.SpeedRPM}
`)},
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	eventually(t, "the fan's members land under the instance", func() bool {
		n, _ := rt.Tags().ReadPath("Fan1.Name")
		return n != nil && n != "" && rt.Tags().Bool("NODE1__Online")
	})
}
