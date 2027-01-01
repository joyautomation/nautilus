// readback_test.go: a written tag shows what the node has, not what this
// host asked for (the runtime above the driver included, as `naut run` puts
// them together).

package host

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// copyProgramST assigns both outputs from the program's own tags on every
// scan, which is how a link between two controllers is written.
const copyProgramST = `
PROGRAM Main
VAR_EXTERNAL
	Want_SP : LREAL;
	Want_Run : BOOL;
	N1_SP : LREAL;
	N1_Run : BOOL;
END_VAR
N1_SP := Want_SP;
N1_Run := Want_Run;
END_PROGRAM
`

func readbackManifest() Manifest {
	return Manifest{
		Group: "G",
		Nodes: []Node{{EdgeNode: "N1", Prefix: "N1"}},
		Tags: []Binding{
			{Name: "N1_SP", Node: "N1", Metric: "SP", Type: "Double", Writable: true, Init: 0.0},
			{Name: "N1_Run", Node: "N1", Metric: "Run", Type: "Boolean", Writable: true, Init: false},
		},
	}
}

// newCopyHost is a host controller just started: a fresh driver and a fresh
// runtime whose program wants sp and run.
func newCopyHost(t *testing.T, sp float64, run bool) (*Driver, *runtime.Runtime) {
	t.Helper()
	d, _ := newTestDriver(t, readbackManifest(), Config{})
	d.baseline = true
	d.started = true
	rt, err := runtime.New(runtime.Options{
		Program: copyProgramST,
		Driver:  d,
		Scan:    50 * time.Millisecond,
		Tags: []runtime.TagDef{
			runtime.State("Want_SP", sp),
			runtime.State("Want_Run", run),
			runtime.Output("N1_SP", runtime.Init(0.0)),
			runtime.Output("N1_Run", runtime.Init(false)),
			runtime.Input("N1__Online"),
		},
	})
	if err != nil {
		t.Fatalf("host runtime: %v", err)
	}
	return d, rt
}

// The host restarted during a break and its program still wants 33 and TRUE;
// the node came back with 45 and FALSE, and nothing is sent to it (the
// baseline rule). The host's tags must not pass 33 and TRUE off as the node's.
func TestRestartedHostDoesNotShowItsOwnWish(t *testing.T) {
	d, rt := newCopyHost(t, 33, true)
	rt.Scan() // the first scan, the node still away
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, dbl("SP", 45), boolean("Run", false))))
	for range 5 {
		rt.Scan()
	}
	if !rt.Tags().Bool("N1__Online") {
		t.Fatal("N1__Online is FALSE after the birth")
	}
	q := rt.Quality()
	if got := rt.Tags().Real("N1_SP"); got != 45 && q["N1_SP"] != nio.Stale {
		t.Errorf("N1_SP shows %v, quality %v; the node has 45, want Stale", got, q["N1_SP"])
	}
	if got := rt.Tags().Bool("N1_Run"); got && q["N1_Run"] != nio.Stale {
		t.Errorf("N1_Run shows TRUE, quality %v; the node has FALSE, want Stale", q["N1_Run"])
	}
	if len(d.pending) != 0 {
		t.Errorf("the restart queued commands: %v", d.pending)
	}
}

// handOver is one scan's push of the program's values.
func handOver(t *testing.T, d *Driver, vals map[string]any) {
	t.Helper()
	if err := d.WriteOutputs(vals); err != nil {
		t.Fatal(err)
	}
}

// A written tag follows the node through its life: not Good until the node
// reports the value, whatever became of the command.
func TestWrittenTagIsGoodOnlyWhileTheNodeHasIt(t *testing.T) {
	d, _ := newTestDriver(t, readbackManifest(), Config{})
	seq := uint64(0)
	node := func(ms ...sparkplug.Metric) {
		t.Helper()
		seq++
		d.handleMessage("spBv1.0/G/NDATA/N1", enc(t, data(seq, ms...)))
	}
	sp, run := 45.0, false
	expect := func(step string, wantSP, wantRun nio.Quality) {
		t.Helper()
		handOver(t, d, map[string]any{"N1_SP": sp, "N1_Run": run}) // every scan hands both
		if q := d.Quality(); q["N1_SP"] != wantSP || q["N1_Run"] != wantRun {
			t.Errorf("%s: SP %v, Run %v; want %v, %v", step, q["N1_SP"], q["N1_Run"], wantSP, wantRun)
		}
	}
	expect("the node has never reported", nio.NotConnected, nio.NotConnected)
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, dbl("SP", 45), boolean("Run", false))))
	// Equal to what the node has: nothing more will arrive (report by
	// exception), and nothing more is needed.
	expect("the node already has both", nio.Good, nio.Good)

	sp, run = 33, true
	expect("written, not reported yet", nio.Stale, nio.Stale)
	node(dbl("SP", 33), boolean("Run", true))
	expect("the node reports both", nio.Good, nio.Good)
	expect("the same values handed over again", nio.Good, nio.Good)

	sp = 120
	node(dbl("SP", 100))        // it clamps
	node(boolean("Run", false)) // and resets the pulse
	expect("clamped, and the pulse reset", nio.Stale, nio.Stale)
	sp, run = 100, false
	expect("the program follows the node", nio.Good, nio.Good)

	node(typedMetric("SP", spb.DataType_String, "x"))
	expect("a value the tag cannot hold", nio.Bad, nio.Good)
	node(dbl("SP", 100))
	d.handleMessage("spBv1.0/G/NDEATH/N1", enc(t, ndeath(1)))
	expect("the node is away", nio.Stale, nio.Stale)
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(2, dbl("SP", 100), boolean("Run", false))))
	expect("back with the same values", nio.Good, nio.Good)
}

// 33.3 has no exact float32: a Float metric, or a node that keeps its reals
// in 32 bits, reports the nearest one, and that is the value asked for.
func TestWrittenRealIsConfirmedAtTheNodesWidth(t *testing.T) {
	narrow := float64(float32(33.3))
	for _, typ := range []string{"Float", "Double"} {
		m := Manifest{Group: "G", Nodes: []Node{{EdgeNode: "N1", Prefix: "N1"}},
			Tags: []Binding{{Name: "N1_SP", Node: "N1", Metric: "SP", Type: typ, Writable: true}}}
		d, _ := newTestDriver(t, m, Config{})
		dt := spb.DataType_Float
		if typ == "Double" {
			dt = spb.DataType_Double
		}
		d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, typedMetric("SP", dt, narrow))))
		handOver(t, d, map[string]any{"N1_SP": 33.3})
		if q := d.Quality(); q["N1_SP"] != nio.Good {
			t.Errorf("%s: 33.3 reported as %v: %v, want Good", typ, narrow, q["N1_SP"])
		}
		handOver(t, d, map[string]any{"N1_SP": 33.30001})
		if q := d.Quality(); q["N1_SP"] != nio.Stale {
			t.Errorf("%s: another value: %v, want Stale", typ, q["N1_SP"])
		}
	}
}

// A member output answers for its own member of the template, and a both:
// leaf is left to the runtime.
func TestWrittenMemberFollowsItsTemplate(t *testing.T) {
	m := testManifest()
	m.Tags = append(m.Tags, Binding{Name: "W6_Pump1.Run", Node: "W6", Metric: "Pump1", Member: "Run", Type: "Motor", Writable: true, Command: true})
	d, _ := newTestDriver(t, m, Config{})
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, pumpTemplate(45))))
	handOver(t, d, map[string]any{"W6_Pump1_Speed": 33.0, "W6_Pump1.Run": false})
	if q := d.Quality(); q["W6_Pump1_Speed"] != nio.Stale || q["W6_Pump1"] != nio.Good {
		t.Errorf("unconfirmed: %v; want the member Stale, its struct tag Good", q)
	}
	if _, said := d.Quality()["W6_Pump1.Run"]; said {
		t.Error("a both: leaf got a verdict from the driver")
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, motorInstance("Pump1", dbl("Speed", 33)))))
	if q := d.Quality(); q["W6_Pump1_Speed"] != nio.Good {
		t.Errorf("the node reports 33: %v, want Good", q["W6_Pump1_Speed"])
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1", nullDbl("Speed")))))
	if q := d.Quality(); q["W6_Pump1_Speed"] != nio.Bad {
		t.Errorf("the node has no value for the member: %v, want Bad", q["W6_Pump1_Speed"])
	}
}

// A member the node never sent is not the zero this host holds for it: the
// birth's template may carry only some members.
func TestWrittenMemberTheNodeNeverSent(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	expect := func(step string, want nio.Quality) {
		t.Helper()
		handOver(t, d, map[string]any{"W6_Pump1_Speed": 0.0})
		if q := d.Quality()["W6_Pump1_Speed"]; q != want {
			t.Errorf("%s: %v, want %v", step, q, want)
		}
	}
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, motorInstance("Pump1", boolean("Run", true)))))
	expect("the birth lacks the member", nio.NotConnected)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, motorInstance("Pump1", nullDbl("Speed")))))
	expect("the node has no value for it", nio.NotConnected)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1", dbl("Speed", 0)))))
	expect("the node reports it", nio.Good)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, motorInstance("Pump1", boolean("Run", false)))))
	expect("a partial update without it", nio.Good)
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(2, motorInstance("Pump1", boolean("Run", true)))))
	expect("a new birth lacks the member", nio.NotConnected)
}

// A member output whose metric no struct tag reads has nothing to compare.
func TestWrittenMemberWithoutAStructTag(t *testing.T) {
	m := testManifest()
	var tags []Binding
	for _, b := range m.Tags {
		if b.Name != "W6_Pump1" {
			tags = append(tags, b)
		}
	}
	m.Tags = tags
	d, _ := newTestDriver(t, m, Config{})
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, pumpTemplate(45))))
	handOver(t, d, map[string]any{"W6_Pump1_Speed": 45.0})
	if q := d.Quality()["W6_Pump1_Speed"]; q != nio.NotConnected {
		t.Errorf("%v, want NotConnected", q)
	}
}

// A nested member takes the node's word on itself and on every template it
// is inside, and not its siblings'.
func TestWrittenNestedMemberTakesItsParentsWord(t *testing.T) {
	m := testManifest()
	skid := func(ms ...sparkplug.Metric) sparkplug.Metric {
		return sparkplug.Metric{Name: "Skid1", Datatype: spb.DataType_Template, Value: &sparkplug.Template{TemplateRef: "Skid", Metrics: ms}}
	}
	nullTemplate := func(name string) sparkplug.Metric {
		return sparkplug.Metric{Name: name, Datatype: spb.DataType_Template, IsNull: true}
	}
	hours := typedMetric("Hours", spb.DataType_Int64, int64(7))
	for _, c := range []struct {
		step string
		then sparkplug.Metric
		want nio.Quality
	}{
		{"a sibling null", skid(motorInstance("Drive", nullDbl("Label"))), nio.Good},
		{"itself null", skid(motorInstance("Drive", nullDbl("Speed"))), nio.Bad},
		{"its template null", skid(nullTemplate("Drive")), nio.Bad},
		{"the whole metric null", nullTemplate("Skid1"), nio.Bad},
		{"itself a misfit", skid(motorInstance("Drive", str("Speed", "x"))), nio.Bad},
		{"its template a misfit", skid(dbl("Drive", 1)), nio.Bad},
	} {
		d, _ := newTestDriver(t, m, Config{})
		d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, skid(hours, motorInstance("Drive", dbl("Speed", 45))))))
		handOver(t, d, map[string]any{"W6_Skid1_Drive_Speed": 45.0})
		if q := d.Quality()["W6_Skid1_Drive_Speed"]; q != nio.Good {
			t.Fatalf("the node has 45: %v, want Good", q)
		}
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, c.then)))
		if q := d.Quality()["W6_Skid1_Drive_Speed"]; q != c.want {
			t.Errorf("%s: %v, want %v", c.step, q, c.want)
		}
	}
	d, _ := newTestDriver(t, m, Config{})
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, skid(motorInstance("Drive", dbl("Speed", 45))))))
	handOver(t, d, map[string]any{"W6_Skid1_Drive_Speed": 45.0})
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(2, hours)))
	if q := d.Quality()["W6_Skid1_Drive_Speed"]; q != nio.Bad {
		t.Errorf("the metric gone from the birth: %v, want Bad", q)
	}
}

// A whole struct is Good only when the node has sent every member of it and
// each one agrees, arrays included: a host never sends those.
func TestWrittenStructIsComparedMemberByMember(t *testing.T) {
	m := Manifest{Group: "G", Nodes: []Node{{EdgeNode: "N1", Prefix: "N1"}},
		Types: []TypeDef{
			{Name: "In", Fields: []FieldDef{{Name: "SP", Type: "Double"}}},
			{Name: "M", Fields: []FieldDef{{Name: "Run", Type: "Boolean"}, {Name: "H", Type: "Int32", ArrayLen: 2}, {Name: "In", Type: "In"}}},
		},
		Tags: []Binding{{Name: "M1", Node: "N1", Metric: "M", Type: "M", Writable: true}}}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	d, _ := newTestDriver(t, m, Config{})
	tmpl := func(name string, ms ...sparkplug.Metric) sparkplug.Metric {
		return sparkplug.Metric{Name: name, Datatype: spb.DataType_Template, Value: &sparkplug.Template{TemplateRef: name, Metrics: ms}}
	}
	value := func(run bool, h1 int64, sp float64) ir.Value {
		v := ir.Zero(&ir.Type{Kind: ir.TypeStruct, Struct: d.defs["M"]})
		v.Fld[0] = ir.BoolVal(run)
		v.Fld[1].Arr = []ir.Value{ir.IntVal(1), ir.IntVal(h1)}
		v.Fld[2].Fld = []ir.Value{ir.RealVal(sp)}
		return v
	}
	expect := func(step string, v ir.Value, want nio.Quality) {
		t.Helper()
		handOver(t, d, map[string]any{"M1": v})
		if q := d.Quality()["M1"]; q != want {
			t.Errorf("%s: %v, want %v", step, q, want)
		}
	}
	h := sparkplug.Metric{Name: "H", Datatype: spb.DataType_Int32Array, Value: []int64{1, 2}}
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, tmpl("M", boolean("Run", true), h))))
	expect("the nested member never sent", value(true, 2, 0), nio.NotConnected)
	d.handleMessage("spBv1.0/G/NDATA/N1", enc(t, data(1, tmpl("M", tmpl("In", dbl("SP", 4))))))
	expect("every member agrees", value(true, 2, 4), nio.Good)
	expect("a BOOL differs", value(false, 2, 4), nio.Stale)
	expect("an array element differs", value(true, 9, 4), nio.Stale)
	expect("a nested member differs", value(true, 2, 5), nio.Stale)
}

// The program's kind and the metric's may differ: 5 and 5.0 are one value.
func TestWrittenValueIsComparedAcrossIntAndReal(t *testing.T) {
	for _, c := range []struct {
		typ           string
		dt            spb.DataType
		node          any
		same, another any
	}{
		{"Int32", spb.DataType_Int32, int64(5), 5.0, 5.5},
		{"Double", spb.DataType_Double, 5.0, int64(5), int64(6)},
	} {
		d, _ := newTestDriver(t, Manifest{Group: "G", Nodes: []Node{{EdgeNode: "N1", Prefix: "N1"}},
			Tags: []Binding{{Name: "T", Node: "N1", Metric: "M", Type: c.typ, Writable: true}}}, Config{})
		d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, typedMetric("M", c.dt, c.node))))
		handOver(t, d, map[string]any{"T": c.same})
		if q := d.Quality()["T"]; q != nio.Good {
			t.Errorf("%s: %v against the node's %v: %v, want Good", c.typ, c.same, c.node, q)
		}
		handOver(t, d, map[string]any{"T": c.another})
		if q := d.Quality()["T"]; q != nio.Stale {
			t.Errorf("%s: %v against the node's %v: %v, want Stale", c.typ, c.another, c.node, q)
		}
	}
}

// gate is a runtime.Coordinator a test flips.
type gate struct{ atomic.Bool }

func (g *gate) IsLeader() bool { return g.Load() }

// A standby sends nothing, so its written tags are not Good, even where the
// node has the same value. After a switchover the new leader's write goes
// out, and the tag turns Good when the node reports it, not before.
func TestWrittenTagAfterASwitchover(t *testing.T) {
	srv, addr := startBroker(t, "")
	t.Cleanup(func() { _ = closeBroker(srv) })
	w := watchHost(t, addr, "watch-readback", "h-readback")
	lead := &gate{}
	cfg := testConfig(addr, "h-readback")
	cfg.NoRebirthOnStart = true
	d, err := New(readbackManifest(), cfg, WithLogger(quietLogger()))
	if err != nil {
		t.Fatal(err)
	}
	d.SetWriteGate(lead.IsLeader)
	rt, err := runtime.New(runtime.Options{
		Program: copyProgramST, Driver: d, Scan: 50 * time.Millisecond, Coordinator: lead,
		Tags: []runtime.TagDef{
			runtime.State("Want_SP", 45.0),
			runtime.State("Want_Run", false),
			runtime.Output("N1_SP", runtime.Init(45.0)),
			runtime.Output("N1_Run", runtime.Init(false)),
			runtime.Input("N1__Online"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Start(t.Context())
	t.Cleanup(d.Stop)
	waitConnected(t, d)
	edge := edgePublisher(t, addr, "edge-readback")
	birth := func(bd int64, sp float64) {
		t.Helper()
		publishPayload(t, edge, "spBv1.0/G/NBIRTH/N1", nbirth(bd, dbl("SP", sp), boolean("Run", false)))
		waitForValue(t, d, "N1__Online", func(v any) bool { return v == true })
	}
	// sent are the SP values commanded so far.
	sent := func() (out []any) {
		w.mu.Lock()
		defer w.mu.Unlock()
		for _, m := range w.msgs {
			if !strings.HasPrefix(m.topic, "spBv1.0/G/NCMD/") {
				continue
			}
			p, err := sparkplug.DecodePayload(m.payload)
			if err != nil {
				t.Fatal(err)
			}
			for _, mm := range p.Metrics {
				if mm.Name == "SP" {
					out = append(out, mm.Value)
				}
			}
		}
		return out
	}

	birth(1, 45)
	rt.Scan() // a standby: nothing runs
	if q := d.Quality(); q["N1_SP"] != nio.Stale || q["N1_Run"] != nio.Stale {
		t.Errorf("a standby: driver says %v, want both Stale", q)
	}
	if v, good := reportOf(t, d, "N1_SP", nio.Values{}); v != 45.0 || !good {
		t.Errorf("a standby: the node's report is %v, good %v; want 45, good", v, good)
	}
	if q := rt.Quality()["N1_SP"]; q != nio.Stale {
		t.Errorf("a standby: runtime says %v, want Stale", q)
	}

	lead.Store(true)
	waitUntil(t, "STATE online as the leader", func() bool {
		s := w.states(t)
		return len(s) > 0 && s[len(s)-1].Online
	})
	waitConnected(t, d)
	birth(2, 45)
	waitUntil(t, "the new leader to agree with the node", func() bool {
		rt.Scan()
		_, said := rt.Quality()["N1_SP"]
		return !said
	})
	if got := sent(); len(got) != 0 {
		t.Fatalf("the takeover itself commanded %v", got)
	}

	rt.Tags().Set("Want_SP", 50.0)
	waitUntil(t, "the new leader's command", func() bool { rt.Scan(); return len(sent()) > 0 })
	if got := sent(); len(got) != 1 || got[0] != 50.0 {
		t.Fatalf("commanded %v, want 50 once", got)
	}
	if q := rt.Quality()["N1_SP"]; q != nio.Stale {
		t.Errorf("sent, not reported yet: %v, want Stale", q)
	}
	publishPayload(t, edge, "spBv1.0/G/NDATA/N1", data(1, dbl("SP", 50)))
	waitUntil(t, "Good once the node reports 50", func() bool {
		rt.Scan()
		_, said := rt.Quality()["N1_SP"]
		return !said
	})

	// The leader that is a standby again: tag and node still agree, and it
	// holds what it last handed over, but it no longer sends anything.
	lead.Store(false)
	if q := d.Quality(); q["N1_SP"] != nio.Stale || q["N1_Run"] != nio.Stale {
		t.Errorf("a standby that has led: driver says %v, want both Stale", q)
	}
}

// A node that leaves the datatype out of its data (borntype.go) confirms a
// written tag as one that states it does; a report that cannot be read as the
// metric was born confirms nothing.
func TestWrittenTagConfirmedByDataWithoutDatatype(t *testing.T) {
	d, _ := newTestDriver(t, readbackManifest(), Config{})
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, dbl("SP", 45), boolean("Run", false))))
	expect := func(step string, wantSP, wantRun nio.Quality) {
		t.Helper()
		handOver(t, d, map[string]any{"N1_SP": 33.0, "N1_Run": true})
		if q := d.Quality(); q["N1_SP"] != wantSP || q["N1_Run"] != wantRun {
			t.Errorf("%s: SP %v, Run %v; want %v, %v", step, q["N1_SP"], q["N1_Run"], wantSP, wantRun)
		}
	}
	expect("written, not reported yet", nio.Stale, nio.Stale)
	untyped(t, d, "NDATA/N1", 1, uDbl("SP", 33))
	expect("SP reported", nio.Good, nio.Stale)
	untyped(t, d, "NDATA/N1", 2, uInt("Run", 1)) // not what a Boolean is sent as
	expect("Run reported unreadably", nio.Good, nio.Bad)
	untyped(t, d, "NDATA/N1", 3, uBool("Run", true))
	expect("both reported", nio.Good, nio.Good)
}
