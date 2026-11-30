package project

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	mqttsrv "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/joyautomation/nautilus/internal/testmqtt"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// firstNBirth loads fsys with a sparkplug: section, runs its edge node
// against an in-process broker and returns the first NBIRTH, decoded.
func firstNBirth(t *testing.T, fsys fstest.MapFS) sparkplug.Payload {
	t.Helper()
	srv := mqttsrv.New(&mqttsrv.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err := srv.AddHook(new(auth.AllowHook), nil); err != nil {
		t.Fatal(err)
	}
	tcp := testmqtt.NewTCP(srv, listeners.Config{ID: "t", Address: "127.0.0.1:0"})
	if err := srv.AddListener(tcp); err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = testmqtt.Close(srv) })
	url := "tcp://" + tcp.Address()

	obs := &wireObserver{}
	cli := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(url).SetClientID("tmpl-obs").
		SetCleanSession(true).SetOrderMatters(true).
		SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) {
			obs.mu.Lock()
			obs.msgs = append(obs.msgs, wireMsg{m.Topic(), append([]byte(nil), m.Payload()...)})
			obs.mu.Unlock()
		}))
	if tok := cli.Connect(); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("observer connect: %v", tok.Error())
	}
	t.Cleanup(func() { cli.Disconnect(50) })
	if tok := cli.Subscribe("spBv1.0/G/#", 1, nil); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("observer subscribe: %v", tok.Error())
	}

	manifest := string(fsys["nautilus.yaml"].Data) + "sparkplug:\n  broker: \"" + url + "\"\n  group-id: G\n  edge-node: plant\n  publish-interval: 20ms\n"
	fsys["nautilus.yaml"] = &fstest.MapFile{Data: []byte(manifest)}
	p, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(p.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	node, err := p.Sparkplug(rt)
	if err != nil || node == nil {
		t.Fatalf("node: %v, %v", node, err)
	}
	if err := node.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(node.Stop)
	deadline := time.Now().Add(8 * time.Second)
	for {
		for _, m := range obs.all() {
			if strings.HasSuffix(m.topic, "/NBIRTH/plant") {
				pl, err := sparkplug.DecodePayload(m.payload)
				if err != nil {
					t.Fatal(err)
				}
				return pl
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("no NBIRTH")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func metricNamed(t *testing.T, p sparkplug.Payload, name string, def bool) *sparkplug.Template {
	t.Helper()
	for _, m := range p.Metrics {
		if tm, ok := m.Value.(*sparkplug.Template); ok && m.Name == name && tm.IsDefinition == def {
			return tm
		}
	}
	t.Fatalf("no %s (definition %v) in the NBIRTH", name, def)
	return nil
}

func paramNamed(ps []sparkplug.Parameter, name string) (sparkplug.Parameter, bool) {
	for _, p := range ps {
		if p.Name == name {
			return p, true
		}
	}
	return sparkplug.Parameter{}, false
}

// The wirings' params and version reach the Template definition and each
// instance on the wire (#1458 slice 13a): the published params, their
// defaults, each instance's own values; an endpoint-feeding param and a
// publish: false one stay off the broker.
func TestWiredTypePublishesVersionAndParameters(t *testing.T) {
	wiring := strings.Replace(pumpWiring, "params: { endpoint: null, unit-id: 1 }",
		`version: "7"
    params: { endpoint: null, unit-id: 1, area: North, secret: { default: s3, publish: false } }`, 1)
	p := firstNBirth(t, wiredProject(`name: w
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
`+wiring+`instances:
  - { name: P101, type: Pump, params: { endpoint: "127.0.0.1:1", area: South } }
  - { name: P102, type: Pump, params: { endpoint: "127.0.0.1:2", unit-id: 4 } }
`, "PROGRAM Main\nEND_PROGRAM\n"))

	def := metricNamed(t, p, "Pump", true)
	if def.Version != "7" {
		t.Errorf("Pump version = %q, want the wiring's 7", def.Version)
	}
	if got := paramNames(def.Parameters); got != "area,unit-id" {
		t.Errorf("Pump definition parameters = %s, want area,unit-id (endpoint feeds an address, secret is publish: false)", got)
	}
	if a, _ := paramNamed(def.Parameters, "area"); a.Datatype != spb.DataType_String || a.Value != "North" {
		t.Errorf("area = %+v, want the default North, String", a)
	}
	if u, _ := paramNamed(def.Parameters, "unit-id"); u.Datatype != spb.DataType_Int64 || u.Value != int64(1) {
		t.Errorf("unit-id = %+v, want the default 1, Int64", u)
	}
	for name, want := range map[string]map[string]any{
		"P101": {"area": "South", "unit-id": int64(1)},
		"P102": {"area": "North", "unit-id": int64(4)},
	} {
		in := metricNamed(t, p, name, false)
		if got := paramNames(in.Parameters); got != "area,unit-id" {
			t.Errorf("%s parameters = %s, want area,unit-id", name, got)
		}
		for k, w := range want {
			if got, _ := paramNamed(in.Parameters, k); got.Value != w {
				t.Errorf("%s %s = %v, want %v", name, k, got.Value, w)
			}
		}
	}
}

func paramNames(ps []sparkplug.Parameter) string {
	var names []string
	for _, p := range ps {
		names = append(names, p.Name)
	}
	return strings.Join(names, ",")
}

// Without a version: the wiring leaves the content hash; and a param that
// feeds an endpoint goes out when the wiring says publish: true.
func TestWiredTypeVersionHashAndEndpointOptIn(t *testing.T) {
	wiring := strings.Replace(pumpWiring, "endpoint: null,", "endpoint: { default: null, publish: true },", 1)
	p := firstNBirth(t, wiredProject(`name: w
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
`+wiring+`instances:
  - { name: P101, type: Pump, params: { endpoint: "127.0.0.1:1" } }
`, "PROGRAM Main\nEND_PROGRAM\n"))
	def := metricNamed(t, p, "Pump", true)
	if len(def.Version) != 8 {
		t.Errorf("Pump version = %q, want an 8-digit hash", def.Version)
	}
	if got := paramNames(def.Parameters); got != "endpoint,unit-id" {
		t.Errorf("Pump definition parameters = %s, want endpoint,unit-id (publish: true)", got)
	}
	if e, _ := paramNamed(def.Parameters, "endpoint"); e.Value != nil {
		t.Errorf("endpoint default = %v: no default, so none", e.Value)
	}
	if e, _ := paramNamed(metricNamed(t, p, "P101", false).Parameters, "endpoint"); e.Value != "127.0.0.1:1" {
		t.Errorf("P101 endpoint = %v", e.Value)
	}
}

// Two wirings of one type: the definition is one, with the params of both,
// and a default only where they agree.
func TestTwoWiringsOneDefinitionParams(t *testing.T) {
	proj, err := Load(wiredProject(`name: w
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
wirings:
  - name: A
    type: Pump
    params: { endpoint: null, unit-id: 1, gain: 2 }
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}", unit-id: "{unit-id}" }
    members:
      Running: { from: drive, table: coil, address: 0 }
  - name: B
    type: Pump
    params: { endpoint: null, unit-id: 2, area: N }
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}", unit-id: "{unit-id}" }
    members:
      Running: { from: drive, table: coil, address: 1 }
instances:
  - { name: P101, type: Pump, wiring: A, params: { endpoint: "127.0.0.1:1" } }
  - { name: P102, type: Pump, wiring: B, params: { endpoint: "127.0.0.1:2" } }
`, "PROGRAM Main\nEND_PROGRAM\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	ti := proj.wired.Types[ir.NameKey("Pump")]
	if ti == nil {
		t.Fatal("no type info for Pump")
	}
	got := map[string]any{}
	var names []string
	for _, p := range ti.Params {
		got[p.Name] = p.Default
		names = append(names, p.Name)
	}
	if strings.Join(names, ",") != "area,gain,unit-id" {
		t.Errorf("params = %v, want area,gain,unit-id", names)
	}
	if got["unit-id"] != nil {
		t.Errorf("unit-id default = %v: the wirings say 1 and 2, so none", got["unit-id"])
	}
	if got["gain"] != 2 || got["area"] != "N" {
		t.Errorf("defaults = %v, want gain 2 and area N (one wiring declares each)", got)
	}
}

// A profile-produced instance in `device-commands: members` publishes at
// node level, with Quality on the members of a connection that never
// delivered (#1458 slice 13a, item 5).
func TestMembersModeProfileInstanceCarriesQuality(t *testing.T) {
	raw, err := os.ReadFile("../../devprofile/profiles/waveshare-relay-16ch.yaml")
	if err != nil {
		t.Fatal(err)
	}
	p := firstNBirth(t, fstest.MapFS{
		"nautilus.yaml":                      {Data: []byte("name: d\ntasks: [{ program: main.st }]\ndevice-commands: members\ndevices:\n  - { name: RELAY, profile: waveshare-relay-16ch, endpoint: 192.0.2.5 }\n")},
		"main.st":                            {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"profiles/waveshare-relay-16ch.yaml": {Data: raw},
	})
	inst := metricNamed(t, p, "RELAY", false) // a node-level metric, not a DBIRTH's
	withQuality := 0
	for _, m := range inst.Metrics {
		for _, pr := range m.Properties {
			if pr.Key == sparkplug.PropQuality {
				withQuality++
				if _, ok := pr.Value.(int32); !ok {
					t.Errorf("%s Quality = %T, want int32", m.Name, pr.Value)
				}
			}
		}
	}
	if withQuality == 0 {
		t.Errorf("no member of RELAY carries Quality though its connection never delivered: %+v", inst.Metrics)
	}
}
