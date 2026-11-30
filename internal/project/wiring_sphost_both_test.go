//go:build !js

package project

import (
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	sphost "github.com/joyautomation/nautilus/sparkplug/host"
	sphostgen "github.com/joyautomation/nautilus/sparkplug/host/codegen"
	"github.com/joyautomation/nautilus/sparkplug/spb"
	"github.com/joyautomation/nautilus/wirebind"
)

// both: on a Sparkplug host end to end (#1458 slice 14c): a both: member a
// fill brings is commanded to the edge as a partial template (NCMD for a
// node's instance, DCMD for a device's), once per command; the runtime's
// in-flight hold, not the host, decides what happens to a command the edge
// does not take.

const spBothManifest = `group: G
types:
  - name: Pump_UDT
    fields:
      - { name: Count, type: Int32, iectype: INT }
      - { name: Flow, type: Double, iectype: REAL }
      - { name: Held, type: Int64, iectype: TIME }
      - { name: State, type: Int32, iectype: Mode, enum: [{ name: Idle, value: 0 }, { name: Run, value: 10 }, { name: Fault, value: 11 }] }
      - { name: Taps, type: Double, arraylen: 3, iectype: REAL, lower: 2 }
nodes:
  - { edgenode: N1, devices: [{ device: D1 }] }
tags: []
`

const spBothWiring = `wirings:
  - type: Pump
    params: { metric: null }
    sources: { edge: { driver: site } }
    fill: { from: edge, node: N1, metric: "{metric}" }
    members:
      Count: { both: edge }
      Flow: { both: edge }
      Held: { both: edge }
      State: { both: edge }
  - type: Wrapped
    params: { metric: null }
    sources: { edge: { driver: site } }
    fill: { from: edge, member: Plc, node: N1, device: D1, metric: "{metric}" }
    members:
      Plc.Count: { both: edge }
instances:
  - { name: P1, type: Pump, params: { metric: P1 } }
  - { name: W2, type: Wrapped, params: { metric: W2 } }
`

func spBothProject(broker, wiring string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: s
tasks: [{ program: main.st, scan: 20ms }]
drivers:
  - { type: sparkplug-host, name: site, broker: "tcp://` + broker + `", host-id: nautilus-host-both, group-id: G, manifest: sp.yaml, rebirth-requests: false }
  - { type: runtime, name: stats, tags: [{ name: Main__Faulting, task: main, status: faulting }] }   # a second driver: the commands route through io.Multi
tags:
  - { name: Want, role: setpoint, type: REAL, init: 0.0 }
` + wiring)},
		"main.st":  {Data: []byte("PROGRAM Main\nIF Want > 0.0 THEN P1.Flow := Want; END_IF;\nEND_PROGRAM\n")},
		"types.st": {Data: []byte(spTypes)},
		"sp.yaml":  {Data: []byte(spBothManifest)},
	}
}

// spCmd is one command the edge received: its topic and the members of
// its one template, by name.
type spCmd struct {
	topic, metric string
	members       map[string]sparkplug.Metric
}

// spCommands records the NCMD and DCMD an edge receives.
type spCommands struct {
	mu   sync.Mutex
	cmds []spCmd
}

func (e *spEdge) listen(t *testing.T) *spCommands {
	t.Helper()
	rec := &spCommands{}
	h := func(_ mqtt.Client, m mqtt.Message) {
		p, err := sparkplug.DecodePayload(m.Payload())
		if err != nil {
			return
		}
		for _, mm := range p.Metrics {
			tm, ok := mm.Value.(*sparkplug.Template)
			if !ok || tm == nil {
				continue // a Rebirth request
			}
			c := spCmd{topic: m.Topic(), metric: mm.Name, members: map[string]sparkplug.Metric{}}
			for _, x := range tm.Metrics {
				c.members[x.Name] = x
			}
			rec.mu.Lock()
			rec.cmds = append(rec.cmds, c)
			rec.mu.Unlock()
		}
	}
	for _, f := range []string{"spBv1.0/G/NCMD/N1", "spBv1.0/G/DCMD/N1/D1"} {
		if tok := e.c.Subscribe(f, 0, h); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			t.Fatalf("edge subscribe: %v", tok.Error())
		}
	}
	return rec
}

// count is how many commands carried the member of the metric.
func (r *spCommands) count(metric, member string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.cmds {
		if _, ok := c.members[member]; ok && c.metric == metric {
			n++
		}
	}
	return n
}

// last is the latest command carrying the member of the metric.
func (r *spCommands) last(metric, member string) (spCmd, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.cmds) - 1; i >= 0; i-- {
		if _, ok := r.cmds[i].members[member]; ok && r.cmds[i].metric == metric {
			return r.cmds[i], true
		}
	}
	return spCmd{}, false
}

func (e *spEdge) dbirth(ms ...sparkplug.Metric) {
	e.t.Helper()
	b, err := sparkplug.Payload{Timestamp: uint64(time.Now().UnixMilli()), Seq: 1, Metrics: ms}.Encode()
	if err != nil {
		e.t.Fatal(err)
	}
	if tok := e.c.Publish("spBv1.0/G/DBIRTH/N1/D1", 0, false, b); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		e.t.Fatalf("publish DBIRTH: %v", tok.Error())
	}
}

func (e *spEdge) ndata(seq uint64, ms ...sparkplug.Metric) {
	e.t.Helper()
	e.pub("NDATA", sparkplug.Payload{Timestamp: uint64(time.Now().UnixMilli()), Seq: seq, Metrics: ms})
}

func TestSparkplugHostBothEndToEnd(t *testing.T) {
	broker := spBroker(t)
	proj, err := Load(spBothProject(broker, spBothWiring), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, multi := proj.Runtime.Driver.(*nio.Multi); !multi {
		t.Fatalf("the driver is a %T, want the io.Multi of two", proj.Runtime.Driver)
	}
	rt := startWired(t, proj)
	edge := newSPEdge(t, broker)
	got := edge.listen(t)
	write := func(path string, v any) {
		t.Helper()
		if errs := rt.Tags().Write([]runtime.WriteOp{{Path: path, Value: v}}); errs[0] != nil {
			t.Fatalf("write %s: %v", path, errs[0])
		}
	}
	birth := func() {
		edge.birth(spInstance("P1", pumpMembers(7, 0, 0, 0)...))
		edge.dbirth(spInstance("W2", pumpMembers(3, 0, 0, 0)...))
	}
	eventually(t, "the fills read the node's and the device's instances", func() bool {
		birth()
		c, _ := rt.Tags().ReadPath("P1.Count")
		w, _ := rt.Tags().ReadPath("W2.Plc.Count")
		return c == int64(7) && w == int64(3)
	})

	// Outside writes: each leaf goes out in a partial template of the
	// instance's metric, a node's by NCMD, a device's by DCMD, at the
	// edge's own datatype.
	write("P1.Count", int64(5))
	write("P1.State", int64(11))
	write("P1.Held", "T#2500ms")
	write("W2.Plc.Count", int64(4))
	eventually(t, "the commands reach the edge", func() bool {
		return got.count("P1", "Count") == 1 && got.count("P1", "State") == 1 && got.count("P1", "Held") == 1 && got.count("W2", "Count") == 1
	})
	c, _ := got.last("P1", "Count")
	if c.topic != "spBv1.0/G/NCMD/N1" || c.members["Count"].Datatype != spb.DataType_Int32 || c.members["Count"].Value != int64(5) && c.members["Count"].Value != int32(5) {
		t.Errorf("P1.Count command = %s %+v", c.topic, c.members["Count"])
	}
	if _, other := c.members["Flow"]; other {
		t.Error("a member nothing commanded rode in the partial template")
	}
	if s, _ := got.last("P1", "State"); s.members["State"].Value != int64(11) && s.members["State"].Value != int32(11) {
		t.Errorf("P1.State command = %+v, want the enumeration's value 11", s.members["State"])
	}
	if h, _ := got.last("P1", "Held"); h.members["Held"].Datatype != spb.DataType_Int64 || h.members["Held"].Value != int64(2500) {
		t.Errorf("P1.Held command = %+v, want the TIME as 2500 ms", h.members["Held"])
	}
	if w, _ := got.last("W2", "Count"); w.topic != "spBv1.0/G/DCMD/N1/D1" {
		t.Errorf("W2's command went to %s, want the device's DCMD", w.topic)
	}

	// The program assigns P1.Flow every scan while the edge keeps showing
	// its own 12.5: one command, through the hold and after the refusal
	// (the slice 12 hard condition).
	write("Want", 99.0)
	eventually(t, "the program's command reaches the edge", func() bool { return got.count("P1", "Flow") == 1 })
	stop := time.Now().Add(sphost.AcceptWithin(0) + 1500*time.Millisecond)
	for seq := uint64(1); time.Now().Before(stop); seq++ {
		edge.ndata(seq, spInstance("P1", spMember("Flow", spb.DataType_Double, 12.5, 0)))
		time.Sleep(200 * time.Millisecond)
	}
	if f, _ := rt.Tags().ReadPath("P1.Flow"); f != 12.5 {
		t.Errorf("P1.Flow = %v after the hold, want the edge's 12.5 (refused)", f)
	}
	if n := got.count("P1", "Flow"); n != 1 {
		t.Fatalf("Flow commands = %d through the hold and after the refusal, want 1", n)
	}

	// The node dies. A command made while it is dark is not sent, then or
	// at its birth (the host never parks one); the birth re-arms the
	// refused Flow, and the program's assignment goes out once more.
	edge.pub("NDEATH", sparkplug.Payload{Timestamp: uint64(time.Now().UnixMilli()), OmitSeq: true, Metrics: []sparkplug.Metric{{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: edge.bd}}})
	eventually(t, "the node's companion goes FALSE", func() bool {
		on, _ := rt.Tags().ReadPath("N1__Online")
		return on == false
	})
	write("P1.Count", int64(6))
	time.Sleep(500 * time.Millisecond)
	if n := got.count("P1", "Flow") + got.count("P1", "Count"); n != 2 {
		t.Fatalf("commands while the node is dark: Flow+Count = %d, want the earlier 2", n)
	}
	edge.bd++
	birth()
	eventually(t, "the birth re-arms Flow and the program's 99 goes out once", func() bool { return got.count("P1", "Flow") == 2 })
	time.Sleep(time.Second)
	if n := got.count("P1", "Flow"); n != 2 {
		t.Errorf("Flow commands after the birth = %d, want 2", n)
	}
	if n := got.count("P1", "Count"); n != 1 {
		t.Errorf("Count commands = %d: the one made while the node was dark went out at its birth", n)
	}
}

// The hold of a both: member on a Sparkplug host is the host's AcceptWithin
// for the entry's command interval, and its re-arm companion is the node's
// (or the device's) online tag.
func TestSparkplugHostBothBound(t *testing.T) {
	proj, err := Load(spBothProject("127.0.0.1:1", spBothWiring), "")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, d := range proj.Runtime.Tags {
		var md runtime.MemberDef
		var online string
		switch d.Name {
		case "P1":
			md, online = d.Instance.Members["Flow"], wirebind.HostCompanion("N1", "")
		case "W2":
			md, online = d.Instance.Members["Plc.Count"], wirebind.HostCompanion("N1", "D1")
		default:
			continue
		}
		seen++
		if md.AcceptWithin != sphost.AcceptWithin(0) || md.Online != online {
			t.Errorf("%s: AcceptWithin %v Online %q, want %v %q", d.Name, md.AcceptWithin, md.Online, sphost.AcceptWithin(0), online)
		}
	}
	if seen != 2 {
		t.Fatalf("saw %d instances", seen)
	}
	// Off the 3 s floor: the hold follows the interval the driver is built
	// with.
	m := Manifest{Drivers: []DriverConfig{{Type: "sparkplug-host", Name: "site", commandInterval: 2 * time.Second}}}
	if got := m.hostAcceptWithin(wirebind.Conn{Driver: "site", DriverType: "sparkplug-host"}); got != 6*time.Second {
		t.Errorf("hold at a 2 s command interval = %v, want 6s", got)
	}
	if got := hostConfig(m.Drivers[0]).CommandInterval; got != 2*time.Second {
		t.Errorf("the driver is built with interval %v, want the entry's 2s", got)
	}
}

// What 14c refuses at load, each naming its fix.
func TestSparkplugHostBothRefusals(t *testing.T) {
	for name, c := range map[string]struct{ wiring, want string }{
		"array":         {strings.Replace(spBothWiring, "State: { both: edge }", "State: { both: edge }\n      Taps: { both: edge }", 1), "writes no array member"},
		"address":       {strings.Replace(spBothWiring, "Count: { both: edge }\n      Flow", "Count: { both: edge, metric: X }\n      Flow", 1), "takes no address keys"},
		"outside":       {strings.Replace(spBothWiring, "Plc.Count: { both: edge }", "Plc.Count: { both: edge }\n      Note: { both: edge }", 1), "outside the fill"},
		"struct member": {strings.Replace(spBothWiring, "Plc.Count: { both: edge }", "Plc: { both: edge }", 1), "member Plc: Taps is an array"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(spBothProject("127.0.0.1:1", c.wiring), "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Load = %v, want %q", err, c.want)
			}
		})
	}
	t.Run("passive host", func(t *testing.T) {
		fs := spBothProject("127.0.0.1:1", spBothWiring)
		fs["nautilus.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(string(fs["nautilus.yaml"].Data), "rebirth-requests: false }", "rebirth-requests: false, primary: false }", 1))}
		_, err := Load(fs, "")
		if err == nil || !strings.Contains(err.Error(), "primary: false") {
			t.Errorf("Load = %v", err)
		}
	})
}

// The importer's --writable under -wiring loads as both: members (#1458
// slice 14c): the instance's member is a MemberBoth on the host's bound.
func TestSparkplugImportWritableLoadsAsBoth(t *testing.T) {
	def := &sparkplug.Template{IsDefinition: true, Metrics: []sparkplug.Metric{
		{Name: "Count", Datatype: spb.DataType_Int32, IsNull: true, Properties: []sparkplug.Property{{Key: sparkplug.PropIECType, Value: "INT"}}},
		{Name: "Flow", Datatype: spb.DataType_Double, IsNull: true, Properties: []sparkplug.Property{{Key: sparkplug.PropIECType, Value: "REAL"}}},
	}}
	raw, err := sparkplug.Payload{Metrics: []sparkplug.Metric{
		{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: int64(0)},
		{Name: "Pump_UDT", Datatype: spb.DataType_Template, Value: def},
		{Name: "P1", Datatype: spb.DataType_Template, Value: &sparkplug.Template{TemplateRef: "Pump_UDT"}},
	}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	payload, err := sparkplug.DecodePayload(raw)
	if err != nil {
		t.Fatal(err)
	}
	var insts []sphostgen.Instance
	m, err := sphostgen.FromBirths([]sphost.Birth{{Group: "G", EdgeNode: "N1", Payload: payload}},
		sphostgen.Options{Wiring: true, Writable: []string{"P1.Flow"}, OnInstance: func(i sphostgen.Instance) { insts = append(insts, i) }})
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
	proj, err := Load(fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: s
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: sparkplug-host, name: site, broker: "tcp://127.0.0.1:1", host-id: h, group-id: G, manifest: sparkplug_manifest.yaml }]
wiring-files: [sparkplug_wiring.yaml]
tags: []
`)},
		"main.st":                 {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"sparkplug_types.st":      {Data: []byte(string(types) + "\n" + wrap)},
		"sparkplug_manifest.yaml": {Data: my},
		"sparkplug_wiring.yaml":   {Data: wy},
	}, "")
	if err != nil {
		t.Fatalf("the importer's output does not load: %v\n%s", err, wy)
	}
	for _, d := range proj.Runtime.Tags {
		if d.Name == "N1_P1" {
			if md := d.Instance.Members["Data.Flow"]; md.Kind != runtime.MemberBoth || md.AcceptWithin != sphost.AcceptWithin(0) {
				t.Errorf("Data.Flow = %+v, want a both: member on the host's bound", md)
			}
			return
		}
	}
	t.Fatal("no instance N1_P1")
}
