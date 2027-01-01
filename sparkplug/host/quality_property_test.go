package host

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// The host reads the edge's Quality property (#1458 slice 14), as Sparkplug
// hosts such as Ignition do and as our own edge writes it since slice 13b.

const (
	qBad          int32 = -2147483136 // 0x80000000 | 512
	qStale        int32 = -2147483132 // 0x80000000 | 516
	qNotConnected int32 = -2147483126 // 0x80000000 | 522
	qSubstituted  int32 = 1073742080  // 0x40000000 | 256
	qUncertain    int32 = 1073741829  // 0x40000000 | 5
)

func withQ(m sparkplug.Metric, code int32) sparkplug.Metric {
	m.Properties = append(m.Properties, sparkplug.Property{Key: sparkplug.PropQuality, Value: code})
	return m
}

// A scalar metric's property is its tag's quality; the next message without
// it puts the tag back to Good.
func TestQualityPropertyOnAScalarMetric(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)
	seq := uint64(1)
	for _, tc := range []struct {
		code int32
		want nio.Quality
	}{{qStale, nio.Stale}, {qSubstituted, nio.Substituted}, {qUncertain, nio.Bad}, {qBad, nio.Bad}} {
		seq++
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(seq, withQ(dbl("Well/Level", 3), tc.code))))
		if q := d.Quality(); len(q) != 1 || q["W6_Well_Level"] != tc.want {
			t.Fatalf("code %#x: Quality() = %v, want {W6_Well_Level: %v}", uint32(tc.code), q, tc.want)
		}
		if v := level(d); v != 3.0 {
			t.Fatalf("code %#x: the value %v, want 3 (a quality never drops it)", uint32(tc.code), v)
		}
		seq++
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(seq, dbl("Well/Level", 4))))
		if q := d.Quality(); len(q) != 0 {
			t.Fatalf("code %#x: after a message without the property, Quality() = %v, want all Good", uint32(tc.code), q)
		}
	}
	// Never read, as the edge sends it: is_null with Bad_NotConnected.
	nc := withQ(nullDbl("Well/Level"), qNotConnected)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(seq+1, nc)))
	if q := d.Quality(); q["W6_Well_Level"] != nio.NotConnected {
		t.Fatalf("null with Bad_NotConnected: %v, want NotConnected", q["W6_Well_Level"])
	}
}

// A template member's property rolls up into its struct tag (one never
// read, in a value that has the rest, as Bad); an omitted member keeps its
// word; the property on the instance metric, or on a nested instance's
// metric, means nothing.
func TestQualityPropertyOnTemplateMembersRollsUp(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)

	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1", withQ(dbl("Speed", 1), qSubstituted)))))
	if q := readQuality(d); len(q) != 1 || q["W6_Pump1"] != nio.Substituted {
		t.Fatalf("Speed Substituted: Quality() = %v, want {W6_Pump1: Substituted}", q)
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, motorInstance("Pump1", boolean("Run", false)))))
	if q := readQuality(d); q["W6_Pump1"] != nio.Substituted {
		t.Fatalf("an update without Speed: W6_Pump1 = %v, want still Substituted", q["W6_Pump1"])
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(4, motorInstance("Pump1",
		withQ(dbl("Speed", 1), qStale), withQ(sparkplug.Metric{Name: "Label", Datatype: spb.DataType_String, IsNull: true}, qNotConnected)))))
	if q := readQuality(d); q["W6_Pump1"] != nio.Bad {
		t.Fatalf("Speed Stale and Label never read: W6_Pump1 = %v, want Bad", q["W6_Pump1"])
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(5, motorInstance("Pump1", dbl("Speed", 2), str("Label", "M1")))))
	if q := readQuality(d); len(q) != 0 {
		t.Fatalf("both back without the property: Quality() = %v, want all Good", q)
	}

	// The instance metric's own property, and a nested instance's.
	inst := withQ(motorInstance("Pump1", dbl("Speed", 3)), qBad)
	nested := sparkplug.Metric{Name: "Skid1", Datatype: spb.DataType_Template,
		Value: &sparkplug.Template{TemplateRef: "Skid", Metrics: []sparkplug.Metric{
			withQ(motorInstance("Drive", dbl("Speed", 4)), qBad),
		}}}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(6, inst, withQ(nested, qBad))))
	if q := readQuality(d); len(q) != 0 {
		t.Fatalf("a property on instance metrics only: Quality() = %v, want all Good", q)
	}
}

// A dead source is Stale whatever its members last said, as for is_null
// (#941): the link's verdict comes first for a plain binding.
func TestQualityPropertyUnderADeadNodeIsStale(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1", withQ(dbl("Speed", 1), qBad)))))
	d.handleMessage("spBv1.0/G/NDEATH/W6", enc(t, ndeath(1)))
	if q := d.Quality(); q["W6_Pump1"] != nio.Stale {
		t.Fatalf("after NDEATH: W6_Pump1 = %v, want Stale", q["W6_Pump1"])
	}
}

// A binding with MemberQuality (a struct wiring fill) reports each member's
// word under its own path, whatever the link, and its own quality without
// them: the runtime folds the two (the worse of each member's and the
// binding's).
func TestQualityPropertyPerMemberForAFill(t *testing.T) {
	m := testManifest()
	for i := range m.Tags {
		if m.Tags[i].Name == "W6_Skid1" {
			m.Tags[i].MemberQuality = true
		}
	}
	d, _ := newTestDriver(t, m, Config{})
	fullBirth(t, d)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, sparkplug.Metric{Name: "Skid1", Datatype: spb.DataType_Template,
		Value: &sparkplug.Template{TemplateRef: "Skid", Metrics: []sparkplug.Metric{
			withQ(sparkplug.Metric{Name: "Hours", Datatype: spb.DataType_Int64, IsNull: true}, qNotConnected),
			motorInstance("Drive", withQ(dbl("Speed", 4), qBad), boolean("Run", true)),
		}}})))
	want := map[string]nio.Quality{"W6_Skid1.Hours": nio.NotConnected, "W6_Skid1.Drive.Speed": nio.Bad}
	q := readQuality(d)
	if len(q) != len(want) {
		t.Fatalf("Quality() = %v, want %v (and W6_Skid1 itself Good)", q, want)
	}
	for k, w := range want {
		if q[k] != w {
			t.Errorf("Quality()[%s] = %v, want %v", k, q[k], w)
		}
	}

	d.handleMessage("spBv1.0/G/NDEATH/W6", enc(t, ndeath(1)))
	q = readQuality(d)
	if q["W6_Skid1"] != nio.Stale || q["W6_Skid1.Drive.Speed"] != nio.Bad {
		t.Fatalf("after NDEATH: Quality() = %v, want W6_Skid1 Stale beside the members' own words", q)
	}
}

// A null keeps its last value, so it is never better than Bad unless its
// property says why there is no reading (Stale, NotConnected); a null
// Template instance metric's own property means nothing (Fable's review of
// #1542).
func TestQualityPropertyOverANull(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)
	for i, tc := range []struct {
		m    sparkplug.Metric
		tag  string
		want nio.Quality
	}{
		{withQ(nullDbl("Well/Level"), qSubstituted), "W6_Well_Level", nio.Bad},
		{withQ(nullDbl("Well/Level"), 192), "W6_Well_Level", nio.Bad},
		{withQ(nullDbl("Well/Level"), qStale), "W6_Well_Level", nio.Stale},
		{withQ(sparkplug.Metric{Name: "Pump1", Datatype: spb.DataType_Template, IsNull: true}, qSubstituted), "W6_Pump1", nio.Bad},
		{withQ(sparkplug.Metric{Name: "Pump1", Datatype: spb.DataType_Template, IsNull: true}, qStale), "W6_Pump1", nio.Bad},
	} {
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(uint64(2*i+2), tc.m)))
		if q := readQuality(d); q[tc.tag] != tc.want {
			t.Errorf("case %d: %s = %v, want %v", i, tc.tag, q[tc.tag], tc.want)
		}
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(uint64(2*i+3),
			dbl("Well/Level", 1), motorInstance("Pump1", boolean("Run", true), dbl("Speed", 1), str("Label", "M1")))))
		if q := readQuality(d); len(q) != 0 {
			t.Fatalf("case %d: after real values Quality() = %v, want all Good", i, q)
		}
	}
}

// A member the manifest's type lacks says nothing about the tag: its word
// would stick with nothing to clear it.
func TestQualityPropertyOnAnUnknownMemberIsIgnored(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1",
		dbl("Speed", 2), withQ(dbl("Extra", 1), qBad)))))
	if q := readQuality(d); len(q) != 0 {
		t.Fatalf("an unknown member said Bad: Quality() = %v, want all Good", q)
	}
}
