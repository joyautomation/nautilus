package sparkplug

import (
	"slices"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug/spb"
	"google.golang.org/protobuf/proto"
)

// Member quality for wired instances (#1458 slice 13b, quality.go). The
// codes and rules were checked against a running Ignition 8.3 with MQTT
// Engine before this was written; these tests pin them.

// The six mappings: the exact code, is_null only for NotConnected, and no
// property only for Good. A quality this build does not know is Bad.
func TestWireQualityMapsEveryRuntimeQuality(t *testing.T) {
	for _, tc := range []struct {
		q          nio.Quality
		code       int32
		null, sent bool
	}{
		{nio.Good, 0, false, false},
		{nio.Stale, -2147483132, false, true},       // 0x80000000|516 Bad_Stale
		{nio.NotConnected, -2147483126, true, true}, // 0x80000000|522 Bad_NotConnected
		{nio.Bad, -2147483136, false, true},         // 0x80000000|512 Bad
		{nio.Substituted, 1073742080, false, true},  // 0x40000000|256 Uncertain
		{nio.Quality(200), -2147483136, false, true},
	} {
		code, null, sent := wireQuality(tc.q)
		if code != tc.code || null != tc.null || sent != tc.sent {
			t.Errorf("wireQuality(%v) = (%d, null %v, sent %v), want (%d, %v, %v)", tc.q, code, null, sent, tc.code, tc.null, tc.sent)
		}
	}
	// Every quality the runtime has is covered, and only Good is unsent.
	for _, q := range nio.AllQualities() {
		if _, _, sent := wireQuality(q); sent == (q == nio.Good) {
			t.Errorf("wireQuality(%v): sent = %v", q, sent)
		}
	}
}

// The level is in the top bits: a Bad code is 0x80000000 plus the code, and
// Uncertain is 0x40000000 plus it. A bare 516 would read as Good on Ignition.
func TestWireQualityCodesCarryTheLevelBits(t *testing.T) {
	for _, tc := range []struct {
		code       int32
		level, low uint32
	}{
		{qualityStale, 0x80000000, 516},
		{qualityNotConnected, 0x80000000, 522},
		{qualityBad, 0x80000000, 512},
		{qualityUncertain, 0x40000000, 256},
	} {
		if got := uint32(tc.code); got&0xC0000000 != tc.level || got&0xFFFF != tc.low {
			t.Errorf("code %d = %#x, want level %#x and code %d", tc.code, got, tc.level, tc.low)
		}
	}
}

// An int32 property goes on the wire typed Int32 with the two's complement
// in int_value. Typed Int64 a host drops the whole metric.
func TestInt32PropertyIsTypedInt32OnTheWire(t *testing.T) {
	b, err := Payload{Timestamp: 1, Metrics: []Metric{{
		Name: "X", Datatype: spb.DataType_Double, Timestamp: 1, Value: 1.0,
		Properties: []Property{{PropQuality, qualityStale}},
	}}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	var pb spb.Payload
	if err := proto.Unmarshal(b, &pb); err != nil {
		t.Fatal(err)
	}
	ps := pb.GetMetrics()[0].GetProperties()
	if len(ps.GetKeys()) != 1 || ps.GetKeys()[0] != "Quality" {
		t.Fatalf("keys = %v", ps.GetKeys())
	}
	pv := ps.GetValues()[0]
	if spb.DataType(pv.GetType()) != spb.DataType_Int32 {
		t.Errorf("Quality typed %v, want Int32", spb.DataType(pv.GetType()))
	}
	iv, ok := pv.GetValue().(*spb.Payload_PropertyValue_IntValue)
	if !ok || iv.IntValue != 0x80000204 {
		t.Errorf("Quality value = %#v, want int_value 0x80000204", pv.GetValue())
	}
}

// ── a node publishing a wired instance ─────────────────────────────────

const qualityLib = `
TYPE
  Inner : STRUCT
    Code : INT;
  END_STRUCT;
  Pump : STRUCT
    Speed    : REAL;
    Running  : BOOL;
    RunHours : REAL;
    Levels   : ARRAY[1..3] OF REAL;
    St       : Inner;
  END_STRUCT;
END_TYPE
`

func qualityPumpDef() runtime.InstanceDef {
	return runtime.InstanceDef{Members: map[string]runtime.MemberDef{
		"Speed":    {Kind: runtime.MemberFrom},
		"Running":  {Kind: runtime.MemberFrom},
		"RunHours": {Kind: runtime.MemberMemory},
		"St.Code":  {Kind: runtime.MemberFrom},
		// An array element is a key: the Levels metric (one leaf) carries
		// its quality, though no key is named Levels.
		"Levels[2]": {Kind: runtime.MemberFrom},
	}}
}

// qDriver delivers what in holds and reports q (the runtime's instance
// test driver, again).
type qDriver struct {
	mu sync.Mutex
	in nio.Values
	q  map[string]nio.Quality
}

func (d *qDriver) ReadInputs() (nio.Values, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(nio.Values, len(d.in))
	for k, v := range d.in {
		out[k] = v
	}
	return out, nil
}

func (d *qDriver) WriteOutputs(nio.Values) error { return nil }

func (d *qDriver) Quality() map[string]nio.Quality {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]nio.Quality, len(d.q))
	for k, q := range d.q {
		out[k] = q
	}
	return out
}

func (d *qDriver) deliver(inst string, speed float64, running bool, code int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.in == nil {
		d.in = nio.Values{}
	}
	d.in[inst+".Speed"], d.in[inst+".Running"], d.in[inst+".St.Code"] = speed, running, code
	d.in[inst+".Levels[2]"] = speed / 2
}

// drop marks every delivered member of inst q, as a driver does when the
// connection behind them goes (Good clears it).
func (d *qDriver) drop(inst string, q nio.Quality) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.q == nil {
		d.q = map[string]nio.Quality{}
	}
	for _, m := range []string{".Speed", ".Running", ".St.Code", ".Levels[2]"} {
		if q == nio.Good {
			delete(d.q, inst+m)
		} else {
			d.q[inst+m] = q
		}
	}
}

// qualityRig is a born node over two Pump instances (P101, P102), neither
// delivered yet, and a plain tag (Level) that is.
func qualityRig(t *testing.T, opts ...Option) (*Node, *fakeClient, *runtime.Runtime, *qDriver) {
	t.Helper()
	d := &qDriver{in: nio.Values{"Level": 1.0}}
	rt, err := runtime.New(runtime.Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL P101 : Pump; P102 : Pump; Level : REAL; END_VAR\nEND_PROGRAM",
		Libraries: []string{qualityLib},
		Driver:    d,
		Scan:      50 * time.Millisecond,
		Tags: []runtime.TagDef{
			runtime.InstanceTag("P101", "Pump", qualityPumpDef()),
			runtime.InstanceTag("P102", "Pump", qualityPumpDef()),
			runtime.Input("Level"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E"}, opts...)
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeClient{open: true}
	n.cli = fc
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	return n, fc, rt, d
}

// wireQ is one metric's Quality as it went on the wire: its datatype and
// int_value, from the raw protobuf, so a test sees the width a host sees.
type wireQ struct {
	set  bool
	typ  spb.DataType
	code int32
	null bool
}

// wireMetrics indexes a payload's metrics by path: "P101" for the instance,
// "P101.St" for a nested one, "P101.St.Code" for a member.
func wireMetrics(t *testing.T, payload []byte) map[string]wireQ {
	t.Helper()
	var pb spb.Payload
	if err := proto.Unmarshal(payload, &pb); err != nil {
		t.Fatal(err)
	}
	out := map[string]wireQ{}
	var walk func(prefix string, ms []*spb.Payload_Metric)
	walk = func(prefix string, ms []*spb.Payload_Metric) {
		for _, m := range ms {
			path := prefix + m.GetName()
			w := wireQ{null: m.GetIsNull()}
			ps := m.GetProperties()
			for i, k := range ps.GetKeys() {
				if k != PropQuality {
					continue
				}
				pv := ps.GetValues()[i]
				w.set, w.typ = true, spb.DataType(pv.GetType())
				if iv, ok := pv.GetValue().(*spb.Payload_PropertyValue_IntValue); ok {
					w.code = int32(iv.IntValue)
				}
			}
			out[path] = w
			if tv := m.GetTemplateValue(); tv != nil && !tv.GetIsDefinition() {
				walk(path+".", tv.GetMetrics())
			}
		}
	}
	walk("", pb.GetMetrics())
	return out
}

// wantQ checks one path's Quality: code 0 means no property at all.
func wantQ(t *testing.T, label string, ms map[string]wireQ, path string, code int32, null bool) {
	t.Helper()
	w, ok := ms[path]
	if !ok {
		t.Errorf("%s: no metric %s", label, path)
		return
	}
	switch {
	case code == 0 && w.set:
		t.Errorf("%s: %s carries Quality %d, want none", label, path, w.code)
	case code != 0 && !w.set:
		t.Errorf("%s: %s carries no Quality, want %d", label, path, code)
	case code != 0 && w.typ != spb.DataType_Int32:
		t.Errorf("%s: %s Quality typed %v, want Int32", label, path, w.typ)
	case code != 0 && w.code != code:
		t.Errorf("%s: %s Quality = %d, want %d", label, path, w.code, code)
	}
	if w.null != null {
		t.Errorf("%s: %s is_null = %v, want %v", label, path, w.null, null)
	}
}

// lastNDATA is the newest NDATA's metrics, after exactly want NDATAs.
func lastNDATA(t *testing.T, fc *fakeClient, want int) map[string]wireQ {
	t.Helper()
	got := fc.published("NDATA")
	if len(got) != want {
		t.Fatalf("%d NDATA published, want %d", len(got), want)
	}
	return wireMetrics(t, got[want-1].payload)
}

// Born before anything was delivered: each delivered member goes is_null
// with Bad_NotConnected; memory, the instance and the nested instance carry
// nothing. Delivered, the next NDATA carries no Quality at all: recovery is
// the value without the property.
func TestInstanceBornNotConnectedThenRecovers(t *testing.T) {
	n, fc, rt, d := qualityRig(t)
	birth := wireMetrics(t, fc.published("NBIRTH")[0].payload)
	for _, p := range []string{"P101", "P102"} {
		wantQ(t, "NBIRTH", birth, p, 0, false)
		wantQ(t, "NBIRTH", birth, p+".St", 0, false)
		wantQ(t, "NBIRTH", birth, p+".Speed", qualityNotConnected, true)
		wantQ(t, "NBIRTH", birth, p+".Running", qualityNotConnected, true)
		wantQ(t, "NBIRTH", birth, p+".St.Code", qualityNotConnected, true)
		wantQ(t, "NBIRTH", birth, p+".Levels", qualityNotConnected, true)
		wantQ(t, "NBIRTH", birth, p+".RunHours", 0, false)
	}
	wantQ(t, "NBIRTH", birth, "Level", 0, false) // a plain tag: device birth/death, as before

	d.deliver("P101", 42, true, 7)
	d.deliver("P102", 43, true, 8)
	rt.Scan()
	tickWithin(t, n, 2*time.Second)
	ms := lastNDATA(t, fc, 1)
	for _, p := range []string{"P101", "P102"} {
		for _, m := range []string{"", ".St", ".Speed", ".Running", ".St.Code", ".RunHours", ".Levels"} {
			wantQ(t, "delivered", ms, p+m, 0, false)
		}
	}
}

// A connection drop with no value change publishes, one NDATA for the
// node with each instance once, every delivered member Bad_Stale and the
// rest without the property. A sibling's change while stale republishes
// with the stale members' Quality again; recovery sends them without it.
func TestConnectionDropPublishesStaleMembers(t *testing.T) {
	n, fc, rt, d := qualityRig(t)
	d.deliver("P101", 42, true, 7)
	d.deliver("P102", 43, true, 8)
	rt.Scan()
	tickWithin(t, n, 2*time.Second)
	tickWithin(t, n, 2*time.Second)
	before := len(fc.published("NDATA"))

	d.drop("P101", nio.Stale)
	d.drop("P102", nio.Stale)
	tickWithin(t, n, 2*time.Second) // no scan: no value moved
	got := fc.published("NDATA")
	if len(got) != before+1 {
		t.Fatalf("the drop published %d NDATA, want 1 for both instances", len(got)-before)
	}
	pl, err := DecodePayload(got[len(got)-1].payload)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, m := range pl.Metrics {
		names = append(names, m.Name)
	}
	if !slices.Equal(names, []string{"P101", "P102"}) {
		t.Errorf("the drop's NDATA carries %v, want each instance once: [P101 P102]", names)
	}
	ms := wireMetrics(t, got[len(got)-1].payload)
	for _, p := range []string{"P101", "P102"} {
		wantQ(t, "drop", ms, p, 0, false)
		wantQ(t, "drop", ms, p+".St", 0, false)
		wantQ(t, "drop", ms, p+".Speed", qualityStale, false)
		wantQ(t, "drop", ms, p+".Running", qualityStale, false)
		wantQ(t, "drop", ms, p+".St.Code", qualityStale, false)
		wantQ(t, "drop", ms, p+".Levels", qualityStale, false)
		wantQ(t, "drop", ms, p+".RunHours", 0, false)
	}

	// Nothing moved since: nothing to say.
	tickWithin(t, n, 2*time.Second)
	if now := len(fc.published("NDATA")); now != before+1 {
		t.Fatalf("an unchanged stale instance republished (%d NDATA)", now-before-1)
	}

	// A sibling (memory) changes while P101 is stale: the republish keeps
	// Bad_Stale on every stale member, or the host would read them Good.
	if errs := rt.Tags().Write([]runtime.WriteOp{{Path: "P101.RunHours", Value: 5.0}}); errs[0] != nil {
		t.Fatal(errs[0])
	}
	tickWithin(t, n, 2*time.Second)
	ms = lastNDATA(t, fc, before+2)
	wantQ(t, "sibling", ms, "P101.Speed", qualityStale, false)
	wantQ(t, "sibling", ms, "P101.Running", qualityStale, false)
	wantQ(t, "sibling", ms, "P101.St.Code", qualityStale, false)
	wantQ(t, "sibling", ms, "P101.Levels", qualityStale, false)
	wantQ(t, "sibling", ms, "P101.RunHours", 0, false)
	if _, ok := ms["P102"]; ok {
		t.Errorf("P102 republished on P101's change")
	}

	// Recovery: the same values, the property gone.
	d.drop("P101", nio.Good)
	tickWithin(t, n, 2*time.Second)
	ms = lastNDATA(t, fc, before+3)
	for _, m := range []string{".Speed", ".Running", ".St.Code", ".Levels"} {
		wantQ(t, "recovery", ms, "P101"+m, 0, false)
	}
}

// Bad and Substituted members reach the wire as Bad and Uncertain.
func TestBadAndSubstitutedMembers(t *testing.T) {
	n, fc, rt, d := qualityRig(t)
	d.deliver("P101", 42, true, 7)
	d.deliver("P102", 43, true, 8)
	rt.Scan()
	tickWithin(t, n, 2*time.Second)
	d.mu.Lock()
	d.q = map[string]nio.Quality{"P101.Speed": nio.Bad, "P101.St.Code": nio.Substituted}
	d.mu.Unlock()
	tickWithin(t, n, 2*time.Second)
	ms := lastNDATA(t, fc, 2)
	wantQ(t, "bad", ms, "P101.Speed", qualityBad, false)
	wantQ(t, "substituted", ms, "P101.St.Code", qualityUncertain, false)
	wantQ(t, "good sibling", ms, "P101.Running", 0, false)
}

// Flattened, each member is its own metric: the drop publishes the members
// that went stale with their Quality, and recovery the same members without.
func TestFlattenedMembersCarryQuality(t *testing.T) {
	n, fc, rt, d := qualityRig(t, WithFlattenUDTs())
	birth := wireMetrics(t, fc.published("NBIRTH")[0].payload)
	wantQ(t, "NBIRTH", birth, "P101/Speed", qualityNotConnected, true)
	wantQ(t, "NBIRTH", birth, "P101/St/Code", qualityNotConnected, true)
	wantQ(t, "NBIRTH", birth, "P101/RunHours", 0, false)

	d.deliver("P101", 42, true, 7)
	d.deliver("P102", 43, true, 8)
	rt.Scan()
	tickWithin(t, n, 2*time.Second)
	tickWithin(t, n, 2*time.Second)
	before := len(fc.published("NDATA"))

	d.drop("P101", nio.Stale)
	tickWithin(t, n, 2*time.Second)
	ms := lastNDATA(t, fc, before+1)
	for _, m := range []string{"P101/Speed", "P101/Running", "P101/St/Code", "P101/Levels"} {
		wantQ(t, "flat drop", ms, m, qualityStale, false)
	}
	for _, m := range []string{"P101/RunHours", "P102/Speed"} {
		if _, ok := ms[m]; ok {
			t.Errorf("flat drop: %s sent, but nothing about it changed", m)
		}
	}

	d.drop("P101", nio.Good)
	tickWithin(t, n, 2*time.Second)
	ms = lastNDATA(t, fc, before+2)
	for _, m := range []string{"P101/Speed", "P101/Running", "P101/St/Code"} {
		wantQ(t, "flat recovery", ms, m, 0, false)
	}
	if _, ok := ms["P101/RunHours"]; ok {
		t.Errorf("flat recovery: P101/RunHours sent, but nothing about it changed")
	}
}

// An instance tag publishes at node level even when a device lists it
// (an EtherNet/IP fill delivers under the instance's own name), so its
// memory and command members survive a DDEATH; the device keeps its other
// tags.
func TestInstanceTagsPublishAtNodeLevel(t *testing.T) {
	d := &qDriver{}
	rt, err := runtime.New(runtime.Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL P101 : Pump; Level : REAL; END_VAR\nEND_PROGRAM",
		Libraries: []string{qualityLib},
		Driver:    d,
		Tags: []runtime.TagDef{
			runtime.InstanceTag("P101", "Pump", qualityPumpDef()),
			runtime.Input("Level"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.in = nio.Values{"Level": 1.5}
	d.mu.Unlock()
	rt.Scan()
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E"},
		WithDevice(Device{ID: "plc", Tags: []string{"p101", "Level"}}))
	if err != nil {
		t.Fatal(err)
	}
	if dev, owned := n.ownerOf("P101"); owned {
		t.Errorf("P101 rides device %q, want node level", dev)
	}
	fc := &fakeClient{open: true}
	n.cli = fc
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	if _, ok := wireMetrics(t, fc.published("NBIRTH")[0].payload)["P101"]; !ok {
		t.Errorf("P101 is not in the NBIRTH")
	}
	dbirths := fc.published("DBIRTH")
	if len(dbirths) != 1 {
		t.Fatalf("%d DBIRTH, want 1 (plc)", len(dbirths))
	}
	dm := wireMetrics(t, dbirths[0].payload)
	if _, ok := dm["P101"]; ok {
		t.Errorf("P101 is in plc's DBIRTH")
	}
	if _, ok := dm["Level"]; !ok {
		t.Errorf("Level left plc's DBIRTH")
	}
}

// A plain tag the driver calls Stale carries no Quality: plain tags keep
// their device's birth and death (scope of design §11.1).
func TestPlainTagsCarryNoQuality(t *testing.T) {
	n, fc, rt, d := qualityRig(t)
	d.mu.Lock()
	d.in["Level"] = 2.5
	d.q = map[string]nio.Quality{"Level": nio.Stale}
	d.mu.Unlock()
	rt.Scan()
	tickWithin(t, n, 2*time.Second)
	ms := lastNDATA(t, fc, 1)
	wantQ(t, "plain", ms, "Level", 0, false)
}

// A record the store-and-forward file journals and reloads after a restart
// replays with Quality still typed Int32: the decoder keeps an Int32
// property an int32, so decoding and re-encoding never turns it into the
// Int64 a host drops the metric for.
func TestJournalledQualityStaysInt32(t *testing.T) {
	pump := &Template{TemplateRef: "Pump", Metrics: []Metric{
		{Name: "Speed", Datatype: spb.DataType_Double, Value: 42.0, Properties: []Property{{PropQuality, qualityStale}}},
	}}
	body, err := encodeRecord(sfRecord{topic: "spBv1.0/G/NDATA/E", ts: 1, metrics: []Metric{
		{Name: "P101", Datatype: spb.DataType_Template, Timestamp: 1, Value: pump},
	}})
	if err != nil {
		t.Fatal(err)
	}
	var next uint64
	recs, err := applyFrame(nil, body, &next)
	if err != nil || len(recs) != 1 {
		t.Fatalf("reload: %v, %d records", err, len(recs))
	}
	replay, err := Payload{Timestamp: 2, Seq: 1, Metrics: recs[0].metrics}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	wantQ(t, "replayed", wireMetrics(t, replay), "P101.Speed", qualityStale, false)
}

// A device whose only listed tag is an instance (an EtherNet/IP driver with
// one fill) keeps its life on its connection's health: it is born, empty,
// while healthy and dies when not, as a device that delivers no tags does.
func TestDeviceLeftWithoutTagsKeepsItsHealth(t *testing.T) {
	d := &qDriver{}
	rt, err := runtime.New(runtime.Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL P101 : Pump; END_VAR\nEND_PROGRAM",
		Libraries: []string{qualityLib},
		Driver:    d,
		Tags:      []runtime.TagDef{runtime.InstanceTag("P101", "Pump", qualityPumpDef())},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	healthy := true
	var mu sync.Mutex
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E"}, WithDevice(Device{ID: "plc", Tags: []string{"P101"},
		Health: func() bool { mu.Lock(); defer mu.Unlock(); return healthy }}))
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeClient{open: true}
	n.cli = fc
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	if got := lifecycle(fc); got != "DBIRTH" {
		t.Fatalf("healthy: %q, want an empty DBIRTH", got)
	}
	if ms := wireMetrics(t, fc.published("DBIRTH")[0].payload); len(ms) != 0 {
		t.Errorf("plc's DBIRTH carries %d metrics, want none", len(ms))
	}
	mu.Lock()
	healthy = false
	mu.Unlock()
	tickWithin(t, n, 2*time.Second)
	if got := lifecycle(fc); got != "DBIRTH DDEATH" {
		t.Errorf("unhealthy: %q, want the DDEATH", got)
	}
}

// ── a quality change that did not go out live (Fable review of #1533) ──

func deliverBoth(t *testing.T, n *Node, rt *runtime.Runtime, d *qDriver) {
	t.Helper()
	d.deliver("P101", 10, true, 1)
	d.deliver("P102", 10, true, 1)
	rt.Scan()
	rt.Scan()
	tickWithin(t, n, 2*time.Second)
	tickWithin(t, n, 2*time.Second)
}

// liveNDATA is the NDATAs after base that went out live (not historical).
func liveNDATA(t *testing.T, fc *fakeClient, base int) []fakePub {
	t.Helper()
	var out []fakePub
	for _, p := range fc.published("NDATA")[base:] {
		if _, hist := decodeSeq(t, p); !hist {
			out = append(out, p)
		}
	}
	return out
}

func wantStaleP101(t *testing.T, label string, p fakePub) {
	t.Helper()
	ms := wireMetrics(t, p.payload)
	for _, m := range []string{".Speed", ".Running", ".St.Code", ".Levels"} {
		wantQ(t, label, ms, "P101"+m, qualityStale, false)
	}
}

// The NDATA carrying the drop times out: the next tick that can deliver
// sends the instance again with its Quality, though no value moved.
func TestALostQualityPublishIsSentAgain(t *testing.T) {
	n, fc, rt, d := qualityRig(t)
	n.tokenTimeout = 50 * time.Millisecond
	deliverBoth(t, n, rt, d)
	base := len(fc.published("NDATA"))
	d.drop("P101", nio.Stale)
	fc.set(true, true) // the publish hangs
	tickWithin(t, n, 2*time.Second)
	fc.set(true, false)
	tickWithin(t, n, 2*time.Second)
	got := fc.published("NDATA")
	if len(got) != base+2 {
		t.Fatalf("%d NDATA after the lost one, want 1 sent again", len(got)-base-1)
	}
	wantStaleP101(t, "sent again", got[base+1])
	tickWithin(t, n, 2*time.Second)
	if now := len(fc.published("NDATA")); now != base+2 {
		t.Errorf("delivered, it was sent %d more times", now-base-2)
	}
}

// The primary host is offline when a connection drops: nothing goes out
// live (store-and-forward or not), the buffer takes the change once rather
// than every tick, and once the host is back the instance is stated live
// with its Quality. With store-and-forward the history replays first and
// the live statement comes after it.
func TestQualityChangedWhileTheHostIsOfflineReachesItLive(t *testing.T) {
	for _, sf := range []bool{false, true} {
		var opts []Option
		if sf {
			opts = append(opts, WithStoreForward(100))
		}
		n, fc, rt, d := qualityRig(t, opts...)
		deliverBoth(t, n, rt, d)
		n.mu.Lock()
		n.cfg.PrimaryHostID = "host"
		n.hostOnline = false
		n.mu.Unlock()
		base := len(fc.published("NDATA"))
		d.drop("P101", nio.Stale)
		for range 4 {
			tickWithin(t, n, 2*time.Second)
		}
		if got := len(fc.published("NDATA")) - base; got != 0 {
			t.Fatalf("sf=%v: %d NDATA while the host is offline", sf, got)
		}
		if sf {
			if l := n.sf.len(); l != 1 {
				t.Errorf("sf=%v: the buffer holds %d records after 4 offline ticks, want the change once", sf, l)
			}
		}
		n.mu.Lock()
		n.hostOnline = true
		n.mu.Unlock()
		for range 3 {
			tickWithin(t, n, 2*time.Second)
		}
		live := liveNDATA(t, fc, base)
		if len(live) == 0 {
			t.Fatalf("sf=%v: the host was never told live that P101 is stale", sf)
		}
		wantStaleP101(t, "live after the host returned", live[len(live)-1])
		all := fc.published("NDATA")[base:]
		if _, hist := decodeSeq(t, all[len(all)-1]); hist {
			t.Errorf("sf=%v: history replayed after the last live statement", sf)
		}
	}
}

// A backlog longer than one drain batch replays over several ticks, after
// the first live statement. Once it is out, the instance is stated live
// again, so the last thing the host saw is the live quality, not history.
func TestQualityIsStatedAgainAfterALongReplay(t *testing.T) {
	n, fc, rt, d := qualityRig(t, WithStoreForward(500))
	deliverBoth(t, n, rt, d)
	n.mu.Lock()
	n.cfg.PrimaryHostID = "host"
	n.hostOnline = false
	n.mu.Unlock()
	base := len(fc.published("NDATA"))
	d.drop("P101", nio.Stale)
	for i := range 70 { // a sibling moves every tick: 70 records buffered
		if errs := rt.Tags().Write([]runtime.WriteOp{{Path: "P102.RunHours", Value: float64(i)}}); errs[0] != nil {
			t.Fatal(errs[0])
		}
		tickWithin(t, n, 2*time.Second)
	}
	if l := n.sf.len(); l < 60 {
		t.Fatalf("setup: %d records buffered, want a backlog past one batch", l)
	}
	n.mu.Lock()
	n.hostOnline = true
	n.mu.Unlock()
	for range 5 {
		tickWithin(t, n, 2*time.Second)
	}
	if l := n.sf.len(); l != 0 {
		t.Fatalf("%d records still buffered", l)
	}
	all := fc.published("NDATA")[base:]
	last := all[len(all)-1]
	if _, hist := decodeSeq(t, last); hist {
		t.Fatalf("the last NDATA is history: the replay ended after the live statement")
	}
	wantStaleP101(t, "after the replay", last)
}

// Flattened, a lost publish of a member's quality is sent again too: the
// member metric names its instance before the first "/".
func TestALostFlattenedQualityPublishIsSentAgain(t *testing.T) {
	n, fc, rt, d := qualityRig(t, WithFlattenUDTs())
	n.tokenTimeout = 50 * time.Millisecond
	deliverBoth(t, n, rt, d)
	base := len(fc.published("NDATA"))
	d.drop("P101", nio.Stale)
	fc.set(true, true)
	tickWithin(t, n, 2*time.Second)
	fc.set(true, false)
	tickWithin(t, n, 2*time.Second)
	got := fc.published("NDATA")
	if len(got) != base+2 {
		t.Fatalf("%d NDATA after the lost one, want 1 sent again", len(got)-base-1)
	}
	ms := wireMetrics(t, got[base+1].payload)
	for _, m := range []string{"P101/Speed", "P101/Running", "P101/St/Code", "P101/Levels"} {
		wantQ(t, "flat sent again", ms, m, qualityStale, false)
	}
}

// Flattened, the statement that follows an undelivered change sends every
// member, not only those that moved since: a sibling that changed while the
// host was away must not be the only member the host hears about.
func TestFlattenedRestatementSendsEveryMember(t *testing.T) {
	n, fc, rt, d := qualityRig(t, WithFlattenUDTs())
	deliverBoth(t, n, rt, d)
	n.mu.Lock()
	n.cfg.PrimaryHostID = "host"
	n.hostOnline = false
	n.mu.Unlock()
	base := len(fc.published("NDATA"))
	d.drop("P101", nio.Stale)
	tickWithin(t, n, 2*time.Second)
	if errs := rt.Tags().Write([]runtime.WriteOp{{Path: "P101.RunHours", Value: 9.0}}); errs[0] != nil {
		t.Fatal(errs[0])
	}
	n.mu.Lock()
	n.hostOnline = true
	n.mu.Unlock()
	tickWithin(t, n, 2*time.Second)
	live := liveNDATA(t, fc, base)
	if len(live) != 1 {
		t.Fatalf("%d live NDATA after the host returned, want 1", len(live))
	}
	ms := wireMetrics(t, live[0].payload)
	for _, m := range []string{"P101/Speed", "P101/Running", "P101/St/Code", "P101/Levels"} {
		wantQ(t, "restated", ms, m, qualityStale, false)
	}
	wantQ(t, "restated", ms, "P101/RunHours", 0, false)
}
