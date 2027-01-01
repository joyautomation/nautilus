// quality_test.go exercises Quality() across the Sparkplug lifecycle. It
// reuses state_test.go's fixtures (testManifest, newTestDriver, nbirth/data/
// ndeath, the metric-value helpers) — no broker, no MQTT, just
// handleMessage and Quality().

package host

import (
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// dataBindingNames is every tag testManifest() binds as a DATA (read-only)
// metric.
func dataBindingNames() []string {
	return []string{"W6_Well_Level", "W6_Site", "W6_Pump1", "W6_Skid1", "W6_PLC1_Pump_Run"}
}

// writableNames is every tag testManifest() binds writable.
func writableNames() []string {
	return []string{"W6_PLC1_Pump_SpeedSP", "W6_Pump1_Speed", "W6_Skid1_Drive_Run", "W6_Skid1_Drive_Speed"}
}

// readQuality is Quality() for the read-only bindings: what the node says of
// its own metrics, without the written tags' verdicts (readback_test.go).
func readQuality(d *Driver) map[string]nio.Quality {
	q := d.Quality()
	for name := range d.byName {
		delete(q, name)
		delete(q, name+suffixReported)
	}
	return q
}

// fullBirth births W6 and PLC1 with every manifest metric present, so a
// fresh driver reaches "every binding delivered and online", and hands the
// driver outputs that hold what the node reports.
func fullBirth(t *testing.T, d *Driver) {
	t.Helper()
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1,
		dbl("Well/Level", 12.5),
		str("Site", "W6"),
		motorInstance("Pump1", boolean("Run", true), dbl("Speed", 58.25), str("Label", "M1")),
		sparkplug.Metric{Name: "Skid1", Datatype: spb.DataType_Template,
			Value: &sparkplug.Template{TemplateRef: "Skid", Metrics: []sparkplug.Metric{
				{Name: "Hours", Datatype: spb.DataType_Int64, Value: int64(1)},
				motorInstance("Drive", boolean("Run", true), dbl("Speed", 1), str("Label", "D1")),
			}}},
	)))
	d.handleMessage("spBv1.0/G/DBIRTH/W6/PLC1", enc(t, data(1, boolean("Pump/Run", true), dbl("Pump/SpeedSP", 30))))
	if err := d.WriteOutputs(outputSnapshot(d, map[string]any{
		"W6_PLC1_Pump_SpeedSP": 30.0, "W6_Pump1_Speed": 58.25, "W6_Skid1_Drive_Run": true, "W6_Skid1_Drive_Speed": 1.0,
	})); err != nil {
		t.Fatal(err)
	}
}

// TestQualityPreBirthNotConnected — before any traffic, no binding has a
// value from its node, writable ones (plain and member) included:
// NotConnected. The synthesized companions never appear at all.
func TestQualityPreBirthNotConnected(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})

	q := d.Quality()
	names := append(dataBindingNames(), writableNames()...)
	for _, name := range writableNames() {
		names = append(names, name+suffixReported)
	}
	if len(q) != len(names) {
		t.Fatalf("Quality() = %v, want NotConnected for exactly %v", q, names)
	}
	for _, name := range names {
		if q[name] != nio.NotConnected {
			t.Errorf("%s = %v, want NotConnected", name, q[name])
		}
	}
	for _, name := range []string{
		"W6__Online", "W6__LastBirthMs", "W6_PLC1__Online", "W6__Rebirth",
	} {
		if _, ok := q[name]; ok {
			t.Errorf("%s must never appear in Quality(): companions are always Good", name)
		}
	}
}

// TestQualityBirthEmptyMap — once every manifest metric has been birthed and
// the node/device are online, every data binding is Good: the map is empty.
func TestQualityBirthEmptyMap(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)

	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("Quality() after a full birth = %v, want empty", q)
	}
}

// TestQualityNDeathStaleScopedToNode — an NDEATH marks Stale only the
// bindings of the node that died, leaving a sibling node's bindings Good.
func TestQualityNDeathStaleScopedToNode(t *testing.T) {
	m := Manifest{
		Group: "G",
		Nodes: []Node{{EdgeNode: "W6", Prefix: "W6"}, {EdgeNode: "W7", Prefix: "W7"}},
		Tags: []Binding{
			{Name: "W6_Well_Level", Node: "W6", Metric: "Well/Level", Type: "Double"},
			{Name: "W7_Well_Level", Node: "W7", Metric: "Well/Level", Type: "Double"},
		},
	}
	d, _ := newTestDriver(t, m, Config{})
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, dbl("Well/Level", 1))))
	d.handleMessage("spBv1.0/G/NBIRTH/W7", enc(t, nbirth(1, dbl("Well/Level", 2))))
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("Quality() after both births = %v, want empty", q)
	}

	d.handleMessage("spBv1.0/G/NDEATH/W6", enc(t, ndeath(1)))

	q := d.Quality()
	if len(q) != 1 || q["W6_Well_Level"] != nio.Stale {
		t.Fatalf("Quality() after W6's NDEATH = %v, want {W6_Well_Level: Stale}", q)
	}
	if _, ok := q["W7_Well_Level"]; ok {
		t.Errorf("W7's binding must stay Good: W6's death must not leak, got %v", q)
	}
}

// TestQualityDeviceDeathStaleJustThatDevice — a DDEATH on one device is
// Stale for that device's own bindings while the node itself (and its
// node-level bindings) stay Good.
func TestQualityDeviceDeathStaleJustThatDevice(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)

	d.handleMessage("spBv1.0/G/DDEATH/W6/PLC1", enc(t, data(2)))

	q := d.Quality()
	if len(q) != 3 || q["W6_PLC1_Pump_Run"] != nio.Stale || q["W6_PLC1_Pump_SpeedSP"] != nio.Stale ||
		q["W6_PLC1_Pump_SpeedSP__Reported"] != nio.Stale {
		t.Fatalf("Quality() after PLC1's DDEATH = %v, want PLC1's two bindings and the written one's report Stale", q)
	}
}

// TestQualityStaleSweepMarksStale — sweepStale flags a silent node, and
// Quality() reflects it for every binding under that node, without
// disturbing its values.
func TestQualityStaleSweepMarksStale(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{StaleAfter: time.Minute})
	fullBirth(t, d)

	d.sweepStale(time.Now())
	if q := readQuality(d); len(q) != 0 {
		t.Fatalf("Quality() right after birth = %v, want empty (not stale yet)", q)
	}

	d.sweepStale(time.Now().Add(2 * time.Minute))
	q := readQuality(d)
	if len(q) != len(dataBindingNames()) {
		t.Fatalf("Quality() after a stale sweep = %v, want Stale for every data binding", q)
	}
	for _, name := range dataBindingNames() {
		if q[name] != nio.Stale {
			t.Errorf("%s = %v, want Stale", name, q[name])
		}
	}
	if v := d.snapshot()["W6_Well_Level"]; v != 12.5 {
		t.Errorf("staleness must not disturb the value: %#v", v)
	}

	// Any traffic from the node clears staleness for the whole node (staleness
	// is a per-node flag, not per-metric — see state.go's handleMessage).
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, dbl("Well/Level", 8))))
	if q := readQuality(d); len(q) != 0 {
		t.Fatalf("Quality() after traffic clears staleness = %v, want empty", q)
	}
}

// TestQualityMissingMetricFromBirth — a manifest-bound metric a birth simply
// never carries reads the same as "never birthed": NotConnected, and only
// for that one binding. This is the "manifest metric missing from birth"
// case: the driver cannot tell "hasn't happened yet" from "will never
// happen", so it reports the honest thing — nothing to show — rather than
// inventing a Bad it cannot justify.
func TestQualityMissingMetricFromBirth(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	// Birth W6 without ever mentioning "Site" (W6_Site's metric).
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1,
		dbl("Well/Level", 1),
		motorInstance("Pump1", boolean("Run", true), dbl("Speed", 1), str("Label", "M")),
		sparkplug.Metric{Name: "Skid1", Datatype: spb.DataType_Template,
			Value: &sparkplug.Template{TemplateRef: "Skid", Metrics: []sparkplug.Metric{
				{Name: "Hours", Datatype: spb.DataType_Int64, Value: int64(1)},
				motorInstance("Drive", boolean("Run", true), dbl("Speed", 1), str("Label", "D")),
			}}},
	)))
	d.handleMessage("spBv1.0/G/DBIRTH/W6/PLC1", enc(t, data(1, boolean("Pump/Run", true))))

	q := readQuality(d)
	if len(q) != 1 || q["W6_Site"] != nio.NotConnected {
		t.Fatalf("Quality() with Site missing from the birth = %v, want {W6_Site: NotConnected}", q)
	}
}

// nullDbl is a Double metric the edge publishes as null: it has no value
// for it (its own read failed).
func nullDbl(name string) sparkplug.Metric {
	return sparkplug.Metric{Name: name, Datatype: spb.DataType_Double, IsNull: true}
}

// TestQualityNullMetricIsBadUntilAValue — a metric that arrives is_null on
// a live node reads Bad, its last value held, until a real value arrives
// (#941); its siblings stay Good. It used to stay Good.
func TestQualityNullMetricIsBadUntilAValue(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)

	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, nullDbl("Well/Level"))))
	if q := d.Quality(); len(q) != 1 || q["W6_Well_Level"] != nio.Bad {
		t.Fatalf("Quality() after Well/Level arrived null = %v, want {W6_Well_Level: Bad}", q)
	}
	if v := level(d); v != 12.5 {
		t.Fatalf("W6_Well_Level = %v, want the last value 12.5 held", v)
	}

	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, dbl("Well/Level", 13))))
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("Quality() after a real Well/Level = %v, want all Good", q)
	}
	if v := level(d); v != 13.0 {
		t.Fatalf("W6_Well_Level = %v, want 13", v)
	}
}

// level is W6_Well_Level as the driver holds it (ReadInputs errors on a
// driver that was never started).
func level(d *Driver) any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.values["W6_Well_Level"]
}

// TestQualityNullFirstIsNotConnected — a metric whose first message is
// null has delivered nothing: NotConnected, not Bad.
func TestQualityNullFirstIsNotConnected(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, nullDbl("Well/Level"))))
	if q := d.Quality(); q["W6_Well_Level"] != nio.NotConnected {
		t.Fatalf("W6_Well_Level quality = %v, want NotConnected (nothing delivered)", q["W6_Well_Level"])
	}
}

// TestQualityNullThenDeathIsStale — a dead source is Stale whatever its
// metrics last said; the rebirth with a real value clears the null.
func TestQualityNullThenDeathIsStale(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, nullDbl("Well/Level"))))
	d.handleMessage("spBv1.0/G/NDEATH/W6", enc(t, ndeath(1)))
	if q := d.Quality(); q["W6_Well_Level"] != nio.Stale {
		t.Fatalf("W6_Well_Level quality after NDEATH = %v, want Stale", q["W6_Well_Level"])
	}
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(2, dbl("Well/Level", 14))))
	if _, said := d.Quality()["W6_Well_Level"]; said {
		t.Fatalf("W6_Well_Level quality after a rebirth with a value = %v, want Good", d.Quality()["W6_Well_Level"])
	}
}

// TestQualityNullTemplateMemberIsBad — a template member that arrives null
// makes the whole struct tag Bad, its last members held; a partial update
// that omits that member leaves it Bad; the member's real value clears it.
func TestQualityNullTemplateMemberIsBad(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)

	nullSpeed := sparkplug.Metric{Name: "Speed", Datatype: spb.DataType_Double, IsNull: true}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("Pump1", boolean("Run", true), nullSpeed))))
	if q := readQuality(d); len(q) != 1 || q["W6_Pump1"] != nio.Bad {
		t.Fatalf("Quality() after Pump1.Speed arrived null = %v, want {W6_Pump1: Bad}", q)
	}

	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, motorInstance("Pump1", boolean("Run", false)))))
	if q := readQuality(d); q["W6_Pump1"] != nio.Bad {
		t.Fatalf("W6_Pump1 quality after an update without Speed = %v, want still Bad", q["W6_Pump1"])
	}

	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(4, motorInstance("Pump1", dbl("Speed", 60)))))
	if q := readQuality(d); len(q) != 0 {
		t.Fatalf("Quality() after a real Pump1.Speed = %v, want all Good", q)
	}
}

// TestQualityNullDeviceMetricIsBad — the device path: DDATA null on a live
// device reads Bad.
func TestQualityNullDeviceMetricIsBad(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)
	d.handleMessage("spBv1.0/G/DDATA/W6/PLC1", enc(t, data(2,
		sparkplug.Metric{Name: "Pump/Run", Datatype: spb.DataType_Boolean, IsNull: true})))
	if q := d.Quality(); len(q) != 1 || q["W6_PLC1_Pump_Run"] != nio.Bad {
		t.Fatalf("Quality() after PLC1's Pump/Run arrived null = %v, want {W6_PLC1_Pump_Run: Bad}", q)
	}
}

// TestQualityRebirthCarryingNullIsBad — a rebirth that carries a metric
// null after it had a value: the value is held and reads Bad.
func TestQualityRebirthCarryingNullIsBad(t *testing.T) {
	d, _ := newTestDriver(t, testManifest(), Config{})
	fullBirth(t, d)
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(2, nullDbl("Well/Level"))))
	if q := d.Quality(); q["W6_Well_Level"] != nio.Bad {
		t.Fatalf("W6_Well_Level quality after a rebirth carrying it null = %v, want Bad", q["W6_Well_Level"])
	}
	if v := level(d); v != 12.5 {
		t.Fatalf("W6_Well_Level = %v, want the last value 12.5 held", v)
	}
}
