// reported_test.go: the read-only companions of a written tag, __Reported
// (what the node has) and __ReportedGood (whether to believe it).

package host

import (
	"maps"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// reportOf is a written tag's two companions as the driver delivers them,
// after checking what must hold at every moment: the flag is there and says
// what __Reported's quality says, and both read paths agree. dst is the map
// the runtime hands back scan after scan.
func reportOf(t *testing.T, d *Driver, tag string, dst nio.Values) (v any, good bool) {
	t.Helper()
	d.mu.Lock()
	d.started = true
	d.mu.Unlock()
	in, err := d.ReadInputs()
	if err != nil {
		t.Fatal(err)
	}
	if err := d.ReadInputsInto(dst); err != nil {
		t.Fatal(err)
	}
	same := func(a, b any) bool { return sameValue(a, b) }
	if !maps.EqualFunc(in, dst, same) {
		t.Errorf("ReadInputsInto = %v, ReadInputs = %v", dst, in)
	}
	q := d.Quality()
	for _, b := range d.reported {
		g, ok := in[b.ReportedGoodTagName()].(bool)
		if !ok {
			t.Fatalf("%s is not delivered", b.ReportedGoodTagName())
		}
		if _, bad := q[b.ReportedTagName()]; g == bad {
			t.Errorf("%s is %v, %s has quality %v", b.ReportedGoodTagName(), g, b.ReportedTagName(), q[b.ReportedTagName()])
		}
	}
	return in[tag+"__Reported"], in[tag+"__ReportedGood"].(bool)
}

// A program reads both signs through the runtime: what the node has, and
// whether that is to be believed, a restart of the host included.
func TestProgramSeesWhatTheNodeReports(t *testing.T) {
	d, _ := newTestDriver(t, readbackManifest(), Config{})
	d.baseline, d.started = true, true
	rt, err := runtime.New(runtime.Options{
		Program: `
PROGRAM Main
VAR_EXTERNAL
	Want_SP, N1_SP, N1_SP__Reported, Seen : LREAL;
	N1_SP__ReportedGood, N1__Online, Good, Confirmed : BOOL;
END_VAR
N1_SP := Want_SP;
Seen := N1_SP__Reported;
Good := N1_SP__ReportedGood;
Confirmed := N1_SP__ReportedGood AND N1_SP = N1_SP__Reported;
END_PROGRAM
`,
		Driver: d, Scan: 50 * time.Millisecond,
		Tags: []runtime.TagDef{
			runtime.State("Want_SP", 33.0), runtime.State("Seen", 0.0),
			runtime.State("Good", true), runtime.State("Confirmed", true),
			runtime.Output("N1_SP", runtime.Init(0.0)),
			{Name: "N1_SP__Reported", Role: runtime.RoleInput, Comms: true, DriverType: d.InputType("N1_SP__Reported")},
			{Name: "N1_SP__ReportedGood", Role: runtime.RoleInput, Comms: true, DriverType: d.InputType("N1_SP__ReportedGood")},
			runtime.Input("N1__Online"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	expect := func(step string, seen float64, good, confirmed bool, q nio.Quality) {
		t.Helper()
		rt.Scan()
		if g, c := rt.Tags().Bool("Good"), rt.Tags().Bool("Confirmed"); rt.Tags().Real("Seen") != seen || g != good || c != confirmed {
			t.Errorf("%s: the program sees %v, good %v, confirmed %v; want %v, %v, %v",
				step, rt.Tags().Real("Seen"), g, c, seen, good, confirmed)
		}
		if got := rt.Quality()["N1_SP__Reported"]; got != q {
			t.Errorf("%s: N1_SP__Reported is %v, want %v", step, got, q)
		}
	}
	expect("the first scan, no report in this run", 0, false, false, nio.NotConnected)
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, dbl("SP", 45), boolean("Run", false))))
	expect("the node has another value than the restarted host wants", 45, true, false, nio.Good)
	if q := rt.Quality()["N1_SP"]; q != nio.Stale {
		t.Errorf("the written tag is %v, want still Stale", q)
	}
	d.handleMessage("spBv1.0/G/NDATA/N1", enc(t, data(1, dbl("SP", 33))))
	expect("the node reports the value asked for", 33, true, true, nio.Good)
	rt.Tags().Set("Want_SP", 50.0)
	expect("a new value, in the scan that assigns it", 33, true, false, nio.Good)
	d.handleMessage("spBv1.0/G/NDEATH/N1", enc(t, ndeath(1)))
	expect("the node died", 33, false, false, nio.Stale)
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(2, dbl("SP", 50), boolean("Run", false))))
	expect("back, with the new value", 50, true, true, nio.Good)
}

// The flag falls with everything that takes the node out of reach, and with
// the node's own word, for a tag on a device and one bound to a member of a
// template alike. The value last reported stays.
func TestReportedGoodFallsWhenTheNodeIsOutOfReach(t *testing.T) {
	const sp, speed = "W6_PLC1_Pump_SpeedSP", "W6_Pump1_Speed"
	null := func(d *Driver) {
		d.handleMessage("spBv1.0/G/DDATA/W6/PLC1", enc(t, data(2, nullDbl("Pump/SpeedSP"))))
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, motorInstance("Pump1", nullDbl("Speed")))))
	}
	for _, c := range []struct {
		name                string
		do                  func(d *Driver)
		spGood, memberStays bool
	}{
		{"NDEATH", func(d *Driver) { d.handleMessage("spBv1.0/G/NDEATH/W6", enc(t, ndeath(1))) }, false, false},
		{"DDEATH", func(d *Driver) { d.handleMessage("spBv1.0/G/DDEATH/W6/PLC1", enc(t, data(2))) }, false, true},
		{"the broker connection lost", func(d *Driver) { d.mu.Lock(); d.brokerLostLocked(); d.mu.Unlock() }, false, false},
		{"the node silent", func(d *Driver) { d.sweepStale(time.Now().Add(2 * time.Minute)) }, false, false},
		{"the node has no value", null, false, false},
		{"an alias the birth never gave", func(d *Driver) {
			d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, sparkplug.Metric{Alias: 99, Datatype: spb.DataType_Double, Value: 1.0})))
		}, false, false},
		{"a message lost", func(d *Driver) {
			d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, dbl("Well/Level", 1)))) // 2 never comes
			waiting := func() bool {
				d.mu.Lock()
				defer d.mu.Unlock()
				return d.nodes[nodeKey{"G", "W6"}].seqPrimed
			}
			for end := time.Now().Add(5 * time.Second); waiting(); time.Sleep(time.Millisecond) {
				if time.Now().After(end) {
					t.Fatal("the gap was never given up")
				}
			}
			if d.snapshot()["W6__Online"] != true {
				t.Error("a lost message took the node offline")
			}
		}, false, false},
	} {
		d, _ := newTestDriver(t, testManifest(), Config{StaleAfter: time.Minute, ReorderTimeout: 20 * time.Millisecond})
		dst := nio.Values{}
		for _, tag := range []string{sp, speed} {
			if v, good := reportOf(t, d, tag, dst); v != nil || good {
				t.Errorf("before the birth: %s reported %v, good %v", tag, v, good)
			}
		}
		fullBirth(t, d)
		handOver(t, d, map[string]any{sp: 99.0, speed: 99.0})
		for tag, want := range map[string]float64{sp: 30, speed: 58.25} {
			if v, good := reportOf(t, d, tag, dst); v != want || !good {
				t.Errorf("born: %s reported %v, good %v; want %v, good", tag, v, good, want)
			}
		}
		c.do(d)
		if v, good := reportOf(t, d, sp, dst); v != 30.0 || good != c.spGood {
			t.Errorf("%s: %s reported %v, good %v; want 30 held, %v", c.name, sp, v, good, c.spGood)
		}
		if v, good := reportOf(t, d, speed, dst); v != 58.25 || good != c.memberStays {
			t.Errorf("%s: %s reported %v, good %v; want 58.25 held, %v", c.name, speed, v, good, c.memberStays)
		}
	}
}

// A scalar tag bound to one member of a template reports that member alone,
// and nothing when a birth leaves the member out.
func TestReportedMemberFollowsItsTemplate(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	dst := nio.Values{}
	expect := func(step string, want any, wantGood bool) {
		t.Helper()
		if v, good := reportOf(t, d, "W6_Pump1_Speed", dst); v != want || good != wantGood {
			t.Errorf("%s: %v, good %v; want %v, %v", step, v, good, want, wantGood)
		}
	}
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, motorInstance("Pump1", boolean("Run", true)))))
	expect("a birth without the member", nil, false)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, motorInstance("Pump1", dbl("Speed", 7)))))
	expect("the member arrives", 7.0, true)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1", nullDbl("Label")))))
	expect("a sibling without a value", 7.0, true)
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(2, motorInstance("Pump1", boolean("Run", true)))))
	expect("the next birth leaves it out", nil, false)
}

// A written struct tag's report is a struct of the same type.
func TestReportedStruct(t *testing.T) {
	m := Manifest{Group: "G", Nodes: []Node{{EdgeNode: "N1", Prefix: "N1"}},
		Types: []TypeDef{{Name: "Mot", Fields: []FieldDef{{Name: "Run", Type: "Boolean"}, {Name: "SP", Type: "Double"}}}},
		Tags:  []Binding{{Name: "M1", Node: "N1", Metric: "M", Type: "Mot", Writable: true}}}
	d, _ := newTestDriver(t, m, Config{})
	tmpl := func(ms ...sparkplug.Metric) sparkplug.Metric {
		return sparkplug.Metric{Name: "M", Datatype: spb.DataType_Template, Value: &sparkplug.Template{TemplateRef: "Mot", Metrics: ms}}
	}
	dst := nio.Values{}
	d.handleMessage("spBv1.0/G/NBIRTH/N1", enc(t, nbirth(1, tmpl(boolean("Run", true)))))
	if v, good := reportOf(t, d, "M1", dst); v != nil || good {
		t.Errorf("half a struct: %v, good %v; want no report", v, good)
	}
	d.handleMessage("spBv1.0/G/NDATA/N1", enc(t, data(1, tmpl(dbl("SP", 4)))))
	v, good := reportOf(t, d, "M1", dst)
	if s, ok := v.(ir.Value); !ok || !good || !s.Fld[0].B || s.Fld[1].F != 4 {
		t.Errorf("reported %v, good %v; want Run TRUE, SP 4", v, good)
	}
	if typ := d.InputType("M1__Reported"); typ != "Mot" {
		t.Errorf("M1__Reported is a %q, want Mot", typ)
	}
	for _, s := range m.TagSpecs() {
		if s.Name == "M1__Reported" && s.Type != "Mot" {
			t.Errorf("declared as %+v, want type Mot", s)
		}
	}
}

// Who gets companions, under which names and types.
func TestReportedCompanionNames(t *testing.T) {
	m := testManifest()
	m.Types[0].Fields = append(m.Types[0].Fields, FieldDef{Name: "Mode", Type: "Int16"})
	m.Tags = append(m.Tags,
		Binding{Name: "W6_Pump1_Mode", Node: "W6", Metric: "Pump1", Member: "Mode", Type: "Motor", Writable: true},
		// A struct wiring's members: a both: leaf, and a to: leaf.
		Binding{Name: "P101.Run", Node: "W6", Metric: "Pump1", Member: "Run", Type: "Motor", Writable: true, Command: true},
		Binding{Name: "P101.Label", Node: "W6", Metric: "Pump1", Member: "Label", Type: "Motor", Writable: true})
	d, _ := newTestDriver(t, m, Config{})
	inputs := strings.Join(d.InputNames(), " ") + " "
	for name, typ := range map[string]string{
		"W6_PLC1_Pump_SpeedSP__Reported": "LREAL", "W6_PLC1_Pump_SpeedSP__ReportedGood": "BOOL",
		"W6_Pump1_Mode__Reported": "INT", "W6_Pump1_Mode__ReportedGood": "BOOL",
		"W6_Skid1_Drive_Run__Reported": "BOOL",
	} {
		if !strings.Contains(inputs, name+" ") || d.InputType(name) != typ {
			t.Errorf("%s: type %q, want %q, among the inputs %s", name, d.InputType(name), typ, inputs)
		}
	}
	for _, not := range []string{"P101.", "W6_Well_Level__", "__Rebirth__"} {
		if strings.Contains(inputs, not) {
			t.Errorf("a companion for %s in %s", not, inputs)
		}
	}
	m = readbackManifest()
	m.Tags = append(m.Tags, Binding{Name: "N1_SP__Reported", Node: "N1", Metric: "X", Type: "Double"})
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), `the companion of written tag "N1_SP"`) {
		t.Errorf("a binding with a companion's name: %v", err)
	}
}
