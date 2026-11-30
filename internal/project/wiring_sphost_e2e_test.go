//go:build !js

package project

import (
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	mqttsrv "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"

	"github.com/joyautomation/nautilus/internal/testmqtt"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// A Sparkplug host fill end to end (#1458 slice 14b): an edge node publishes
// a template instance with a Quality property on its members, a host project
// fills an extended type and a wrapped member from it, and the values and
// each member's quality reach the runtime. The edge here is a client that
// publishes what our own edge publishes (a birth with a definition-less
// instance, then data), so the test needs no second project.

func spBroker(t *testing.T) string {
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
	return tcp.Address()
}

const spTypes = `TYPE Mode : (Idle, Run := 10, Fault) := Idle; END_TYPE
TYPE Pump_UDT : STRUCT
  Count : INT;
  Flow  : REAL;
  Held  : TIME;
  State : Mode;
  Taps  : ARRAY[2..4] OF REAL;
END_STRUCT; END_TYPE
TYPE Pump : STRUCT EXTENDS Pump_UDT
  Hours : REAL;
END_STRUCT; END_TYPE
TYPE Wrapped : STRUCT
  Plc  : Pump_UDT;
  Note : INT;
END_STRUCT; END_TYPE
`

const spManifest = `group: G
types:
  - name: Pump_UDT
    fields:
      - { name: Count, type: Int32, iectype: INT }
      - { name: Flow, type: Double, iectype: REAL }
      - { name: Held, type: Int64, iectype: TIME }
      - { name: State, type: Int32, iectype: Mode, enum: [{ name: Idle, value: 0 }, { name: Run, value: 10 }, { name: Fault, value: 11 }] }
      - { name: Taps, type: Double, arraylen: 3, iectype: REAL, lower: 2 }
nodes:
  - { edgenode: N1 }
tags: []
`

const spWiring = `wirings:
  - type: Pump
    params: { metric: null }
    sources: { edge: { driver: site } }
    fill: { from: edge, node: N1, metric: "{metric}" }
  - type: Wrapped
    params: { metric: null }
    sources: { edge: { driver: site } }
    fill: { from: edge, member: Plc, node: N1, metric: "{metric}" }
instances:
  - { name: P1, type: Pump, params: { metric: P1 } }
  - { name: W2, type: Wrapped, params: { metric: W2 } }
`

func spProject(broker, wiring string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: s
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: sparkplug-host, name: site, broker: "tcp://` + broker + `", host-id: nautilus-host-test, group-id: G, manifest: sp.yaml, primary: false, rebirth-requests: false }]
tags: []
` + wiring)},
		"main.st":  {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st": {Data: []byte(spTypes)},
		"sp.yaml":  {Data: []byte(spManifest)},
	}
}

type spEdge struct {
	t  *testing.T
	c  mqtt.Client
	bd int64
}

func newSPEdge(t *testing.T, broker string) *spEdge {
	t.Helper()
	c := mqtt.NewClient(mqtt.NewClientOptions().AddBroker("tcp://" + broker).SetClientID("edge-n1").SetCleanSession(true))
	if tok := c.Connect(); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("edge connect: %v", tok.Error())
	}
	t.Cleanup(func() { c.Disconnect(50) })
	return &spEdge{t: t, c: c, bd: 1}
}

func (e *spEdge) pub(kind string, p sparkplug.Payload) {
	e.t.Helper()
	b, err := p.Encode()
	if err != nil {
		e.t.Fatal(err)
	}
	if tok := e.c.Publish("spBv1.0/G/"+kind+"/N1", 0, false, b); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		e.t.Fatalf("publish %s: %v", kind, tok.Error())
	}
}

func spMember(name string, dt spb.DataType, v any, quality int32) sparkplug.Metric {
	m := sparkplug.Metric{Name: name, Datatype: dt, Value: v}
	if quality != 0 {
		m.Properties = []sparkplug.Property{{Key: sparkplug.PropQuality, Value: quality}}
	}
	return m
}

// instance is a Pump_UDT instance under a metric name.
func spInstance(metric string, ms ...sparkplug.Metric) sparkplug.Metric {
	return sparkplug.Metric{Name: metric, Datatype: spb.DataType_Template, Value: &sparkplug.Template{TemplateRef: "Pump_UDT", Metrics: ms}}
}

func (e *spEdge) birth(ms ...sparkplug.Metric) {
	head := []sparkplug.Metric{{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: e.bd}}
	e.pub("NBIRTH", sparkplug.Payload{Timestamp: uint64(time.Now().UnixMilli()), Seq: 0, Metrics: append(head, ms...)})
}

func pumpMembers(count, mode int64, held int64, flowQ int32) []sparkplug.Metric {
	return []sparkplug.Metric{
		spMember("Count", spb.DataType_Int32, count, 0),
		spMember("Flow", spb.DataType_Double, 12.5, flowQ),
		spMember("Held", spb.DataType_Int64, held, 0),
		spMember("State", spb.DataType_Int32, mode, 0),
		{Name: "Taps", Datatype: spb.DataType_DoubleArray, Value: []float64{1, 2, 3}},
	}
}

const (
	spBad   int32 = -2147483136 // 0x80000000 | 512, as the edge writes Bad
	spStale int32 = -2147483132
)

func TestSparkplugHostFillEndToEnd(t *testing.T) {
	broker := spBroker(t)
	proj, err := Load(spProject(broker, spWiring), "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	edge := newSPEdge(t, broker)

	// The host subscribes asynchronously: birth until it has the instance.
	eventually(t, "the fill takes the edge's template into the extended type", func() bool {
		edge.birth(
			spInstance("P1", pumpMembers(7, 10, 1500, spBad)...),
			spInstance("W2", pumpMembers(3, 0, 0, 0)...),
		)
		c, _ := rt.Tags().ReadPath("P1.Count")
		return c == int64(7)
	})
	eventually(t, "the wrapped member fills too", func() bool {
		c, _ := rt.Tags().ReadPath("W2.Plc.Count")
		return c == int64(3)
	})
	if f, _ := rt.Tags().ReadPath("P1.Flow"); f != 12.5 {
		t.Errorf("P1.Flow = %v, want 12.5", f)
	}
	if s, _ := rt.Tags().ReadPath("P1.State"); fmt.Sprint(s) != "Run" {
		t.Errorf("P1.State = %v, want the enumeration's member Run (its name rides with the value)", s)
	}
	if h, _ := rt.Tags().ReadPath("P1.Held"); fmt.Sprint(h) != "1500" {
		t.Errorf("P1.Held = %v, want the TIME 1500 ms", h)
	}
	if tp, _ := rt.Tags().ReadPath("P1.Taps[3]"); tp != 2.0 {
		t.Errorf("P1.Taps[3] = %v, want 2 (the array's bounds are 2..4)", tp)
	}
	if h, _ := rt.Tags().ReadPath("P1.Hours"); h != 0.0 {
		t.Errorf("the fill touched the extension's memory: P1.Hours = %v", h)
	}
	eventually(t, "the node's companion says online", func() bool {
		on, _ := rt.Tags().ReadPath("N1__Online")
		return on == true
	})
	// A member the edge worded Bad is Bad; its siblings stay Good.
	if q := rt.TagQuality("P1.Flow"); q != nio.Bad {
		t.Errorf("P1.Flow quality = %v, want Bad (the edge's own word)", q)
	}
	if q := rt.TagQuality("P1.Count"); q != nio.Good {
		t.Errorf("P1.Count quality = %v, want Good", q)
	}
	// The edge dies: every member goes Stale, the one worded Bad stays Bad.
	edge.pub("NDEATH", sparkplug.Payload{Timestamp: uint64(time.Now().UnixMilli()), OmitSeq: true, Metrics: []sparkplug.Metric{{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: edge.bd}}})
	eventually(t, "a dead node marks its members Stale, and a member's own Bad stays", func() bool {
		return rt.TagQuality("P1.Count") == nio.Stale && rt.TagQuality("W2.Plc.Count") == nio.Stale && rt.TagQuality("P1.Flow") == nio.Bad
	})
	var _ runtime.WriteOp
}

// What 14b refuses at load, each naming its fix.
func TestSparkplugHostWiringRefusals(t *testing.T) {
	broker := "127.0.0.1:1"
	for name, c := range map[string]struct{ wiring, want string }{
		"unknown key":    {strings.Replace(spWiring, "node: N1, metric: \"{metric}\" }\n  - type: Wrapped", "node: N1, tag: X, metric: \"{metric}\" }\n  - type: Wrapped", 1), "takes node, device, metric, not tag"},
		"no node":        {strings.Replace(spWiring, "fill: { from: edge, node: N1, metric: \"{metric}\" }", "fill: { from: edge, metric: \"{metric}\" }", 1), "give the edge node (node:)"},
		"unknown node":   {strings.Replace(spWiring, "node: N1, metric: \"{metric}\" }\n  - type: Wrapped", "node: Nx, metric: \"{metric}\" }\n  - type: Wrapped", 1), "no node of the driver's manifest"},
		"both: in fill":  {strings.Replace(spWiring, "fill: { from: edge, node: N1, metric: \"{metric}\" }", "fill: { from: edge, node: N1, metric: \"{metric}\" }\n    members: { Count: { both: edge } }", 1), "slice 14c"},
		"member outside": {strings.Replace(spWiring, "  - type: Wrapped\n    params: { metric: null }", "  - type: Wrapped\n    params: { metric: null }\n    members: { Note: { from: edge, metric: X } }", 1), "outside the fill"},
		"source keys":    {strings.Replace(spWiring, "sources: { edge: { driver: site } }\n    fill: { from: edge, node: N1, metric: \"{metric}\" }", "sources: { edge: { driver: site, host: x } }\n    fill: { from: edge, node: N1, metric: \"{metric}\" }", 1), "does not take"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(spProject(broker, c.wiring), "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Load = %v, want %q", err, c.want)
			}
		})
	}
	t.Run("two fills of one metric", func(t *testing.T) {
		w := strings.Replace(spWiring, "params: { metric: W2 }", "params: { metric: P1 }", 1)
		_, err := Load(spProject(broker, w), "")
		if err == nil || !strings.Contains(err.Error(), "fill each metric once") {
			t.Errorf("Load = %v", err)
		}
	})
	t.Run("fills a metric the manifest binds", func(t *testing.T) {
		fs := spProject(broker, spWiring)
		fs["sp.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(spManifest, "tags: []", "tags:\n  - { name: Old, node: N1, metric: P1, type: Pump_UDT }", 1))}
		_, err := Load(fs, "")
		if err == nil || !strings.Contains(err.Error(), "already bound") {
			t.Errorf("Load = %v", err)
		}
	})
	t.Run("a node whose online tag the manifest renames", func(t *testing.T) {
		fs := spProject(broker, spWiring)
		fs["sp.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(spManifest, "- { edgenode: N1 }", "- { edgenode: N1, onlinetag: Plant_Up }", 1))}
		_, err := Load(fs, "")
		if err == nil || !strings.Contains(err.Error(), "leave onlinetag: out") {
			t.Errorf("Load = %v", err)
		}
	})
	t.Run("a type the manifest lacks", func(t *testing.T) {
		fs := spProject(broker, spWiring)
		fs["sp.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(spManifest, "name: Pump_UDT", "name: Other", 1))}
		_, err := Load(fs, "")
		if err == nil || !strings.Contains(err.Error(), "is no Template of the driver's manifest") {
			t.Errorf("Load = %v", err)
		}
	})
}
