//go:build !js

package project

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	sphost "github.com/joyautomation/nautilus/sparkplug/host"
	sphostgen "github.com/joyautomation/nautilus/sparkplug/host/codegen"
)

// The round trip (#1458 slice 14d, design §11.3): a nautilus edge A
// publishes wired instances; `naut sparkplug import -wiring` run over A's
// births generates project B's types, manifest and wiring; B loads them and
// fills from A, and a both: member's command reaches A. What B generated
// must be what A declared: any type, width or version that comes back
// different is a gap in codegen or the host.

const rtTypes = `TYPE Mode : (Idle, Run := 10, Fault) := Idle; END_TYPE
TYPE Cmd_UDT : STRUCT
  Start : BOOL;
  Ref   : INT;
END_STRUCT; END_TYPE
TYPE Base : STRUCT
  Tag : STRING;
END_STRUCT; END_TYPE
TYPE Unit : STRUCT EXTENDS Base
  S8  : SINT;
  I16 : INT;
  I32 : DINT;
  I64 : LINT;
  U8  : USINT;
  U16 : UINT;
  U32 : UDINT;
  U64 : ULINT;
  R   : REAL;
  L   : LREAL;
  Dur : TIME;
  Md  : Mode;
  Taps : ARRAY[2..4] OF REAL;
  Cmd : Cmd_UDT;
  Twice : DINT;
END_STRUCT; END_TYPE
`

const rtWiring = `wirings:
  - type: Unit
    version: "3"
    params: { endpoint: null, area: North }
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}" }
    members:
      S8:   { memory: initial }
      I16:  { memory: initial }
      I32:  { memory: initial }
      I64:  { memory: initial }
      U8:   { memory: initial }
      U16:  { memory: initial }
      U32:  { memory: initial }
      U64:  { memory: initial }
      R:    { memory: initial }
      L:    { memory: initial }
      Dur:  { memory: initial }
      Md:   { memory: initial }
      Tag:  { memory: initial }
      Taps: { memory: initial }
      Cmd.Start: { to: drive, table: coil, address: 10 }
      Cmd.Ref:   { to: drive, table: holding, address: 20, format: int16 }
      Twice: { expr: "I32 + I32" }
instances:
  - { name: U1, type: Unit, params: { endpoint: "127.0.0.1:1", area: South } }
`

func TestSparkplugRoundTrip(t *testing.T) {
	broker := spBroker(t)
	aFS := fstest.MapFS{
		"nautilus.yaml": {Data: []byte("name: a\ntasks: [{ program: main.st, scan: 20ms }]\ndrivers: [{ type: modbus, scan-rate: 20ms }]\nsparkplug: { broker: \"tcp://" + broker + "\", group-id: G, edge-node: N1, publish-interval: 20ms, writable: ['U1.*'] }\n" + rtWiring)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(rtTypes)},
	}
	a, err := Load(aFS, "")
	if err != nil {
		t.Fatal(err)
	}
	rtA, err := runtime.New(a.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	node, err := a.Sparkplug(rtA)
	if err != nil || node == nil {
		t.Fatalf("A's edge: %v, %v", node, err)
	}
	obs := observeGroup(t, broker)
	if err := node.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(node.Stop)
	nbirth := obs.nbirth(t)

	// Import over A's births, as `naut sparkplug import -wiring` does.
	var insts []sphostgen.Instance
	m, err := sphostgen.FromBirths([]sphost.Birth{{Group: "G", EdgeNode: "N1", Payload: nbirth}},
		sphostgen.Options{Wiring: true, Writable: []string{"U1.I32", "U1.Dur"}, OnInstance: func(i sphostgen.Instance) { insts = append(insts, i) }})
	if err != nil {
		t.Fatal(err)
	}
	types, err := sphostgen.TypesST(m)
	if err != nil {
		t.Fatal(err)
	}
	wrap, wy, err := sphostgen.WiringFiles(m, insts, "site")
	if err != nil {
		t.Fatal(err)
	}
	my, err := sphostgen.ManifestYAML(m)
	if err != nil {
		t.Fatal(err)
	}

	// What B generated is what A declared: the same types, members, widths,
	// enumerations and bounds (A's EXTENDS comes back flattened).
	if got, want := typeShapes(t, string(types)), typeShapes(t, rtTypes); got != want {
		t.Fatalf("the imported TYPEs differ from A's flattened ones\n--- imported\n%s\n--- A\n%s", got, want)
	}
	// The definition's version and each instance's params come back.
	if !strings.Contains(string(wy), "Unit: 3") || !strings.Contains(string(wy), "area: South") || !strings.Contains(string(wy), "area: North") {
		t.Errorf("version 3 and the params (default North, instance South) did not come back:\n%s", wy)
	}

	bFS := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: b
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: sparkplug-host, name: site, broker: "tcp://` + broker + `", host-id: nautilus-host-rt, group-id: G, manifest: sparkplug_manifest.yaml }]
wiring-files: [sparkplug_wiring.yaml]
tags: []
`)},
		"main.st":                 {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"sparkplug_types.st":      {Data: []byte(string(types) + "\n" + wrap)},
		"sparkplug_manifest.yaml": {Data: my},
		"sparkplug_wiring.yaml":   {Data: wy},
	}
	b, err := Load(bFS, "")
	if err != nil {
		t.Fatalf("the importer's output does not load: %v\n%s", err, wy)
	}
	rtB := startWired(t, b)

	// A's values, one per width, reach B at the declared type.
	set := func(path string, v any) {
		t.Helper()
		if errs := rtA.Tags().Write([]runtime.WriteOp{{Path: path, Value: v}}); errs[0] != nil {
			t.Fatalf("A write %s: %v", path, errs[0])
		}
	}
	vals := map[string]any{
		"S8": int64(-100), "I16": int64(-30000), "I32": int64(-2000000000), "I64": int64(-9000000000000000000),
		"U8": int64(200), "U16": int64(60000), "U32": int64(4000000000), "U64": uint64(1<<63 + 5),
		"R": 1.5, "L": 2.25, "Dur": "T#2500ms", "Md": "Run", "Tag": "hello",
	}
	for k, v := range vals {
		set("U1."+k, v)
	}
	want := func(path string) any { v, _ := rtA.Tags().ReadPath("U1." + path); return v }
	for k := range vals {
		k := k
		eventually(t, "B reads A's "+k, func() bool {
			got, _ := rtB.Tags().ReadPath("N1_U1.Data." + k)
			return fmt.Sprint(got) == fmt.Sprint(want(k))
		})
	}
	if got, _ := rtB.Tags().ReadPath("N1_U1.Data.Twice"); got == nil {
		t.Error("the expr member did not reach B")
	}

	// B commands A: a both: member's write goes out as a command A applies.
	if errs := rtB.Tags().Write([]runtime.WriteOp{{Path: "N1_U1.Data.I32", Value: int64(77)}}); errs[0] != nil {
		t.Fatal(errs[0])
	}
	eventually(t, "A takes B's command", func() bool {
		v, _ := rtA.Tags().ReadPath("U1.I32")
		return v == int64(77)
	})
	eventually(t, "B sees A's answer", func() bool {
		v, _ := rtB.Tags().ReadPath("N1_U1.Data.I32")
		return v == int64(77)
	})
}

// typeShapes parses ST TYPE declarations and renders them as one line per
// member, EXTENDS flattened, enumerations with their resolved values.
func typeShapes(t *testing.T, src string) string {
	t.Helper()
	p, err := st.Parse(src)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, src)
	}
	// A type that only serves as another's base is not published; its
	// members are in the extending type.
	bases := map[string]bool{}
	for _, td := range p.TypeDecls {
		if sty, ok := td.Type.(*st.StructType); ok && sty.Base != "" {
			bases[sty.Base] = true
		}
	}
	var lines []string
	for _, td := range p.TypeDecls {
		if bases[td.Name] {
			continue
		}
		switch ty := td.Type.(type) {
		case *st.EnumType:
			next, parts := int64(0), []string{}
			for _, m := range ty.Members {
				if n, ok := m.Value.(*st.NumberLit); ok {
					v, err := strconv.ParseInt(n.Value, 10, 64)
					if err != nil {
						t.Fatal(err)
					}
					next = v
				}
				parts = append(parts, fmt.Sprintf("%s=%d", m.Name, next))
				next++
			}
			lines = append(lines, td.Name+" enum "+strings.Join(parts, ","))
		case *st.StructType:
			fields, err := st.FlattenStruct(p.TypeDecls, td)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range fields {
				lines = append(lines, fmt.Sprintf("%s.%s : %s", td.Name, f.Name, f.Type))
			}
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// groupObserver records what a broker carries for group G.
type groupObserver struct{ *wireObserver }

func observeGroup(t *testing.T, broker string) groupObserver {
	t.Helper()
	obs := &wireObserver{}
	cli := mqtt.NewClient(mqtt.NewClientOptions().AddBroker("tcp://" + broker).SetClientID("rt-obs").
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
	return groupObserver{obs}
}

// nbirth waits for A's NBIRTH and decodes it.
func (o groupObserver) nbirth(t *testing.T) sparkplug.Payload {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range o.all() {
			if strings.HasSuffix(m.topic, "/NBIRTH/N1") {
				pl, err := sparkplug.DecodePayload(m.payload)
				if err != nil {
					t.Fatal(err)
				}
				return pl
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no NBIRTH from A")
	return sparkplug.Payload{}
}
