package host

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

func typedMetric(name string, dt spb.DataType, v any) sparkplug.Metric {
	return sparkplug.Metric{Name: name, Datatype: dt, Value: v}
}

// oneNode is a driver over one node's tags, with its log.
func oneNode(t *testing.T, types []TypeDef, tags ...Binding) (*Driver, *bytes.Buffer) {
	t.Helper()
	log := &bytes.Buffer{}
	d, _ := newTestDriver(t, Manifest{Group: "G", Types: types, Nodes: []Node{{EdgeNode: "W6", Devices: []Device{{Device: "PLC1"}}}}, Tags: tags},
		Config{})
	d.log = slog.New(slog.NewTextHandler(log, nil))
	return d, log
}

func birth(t *testing.T, d *Driver, ms ...sparkplug.Metric) {
	t.Helper()
	d.handleMessage("spBv1.0/G/NBIRTH/W6", enc(t, nbirth(1, ms...)))
}

// A metric born as another type than the manifest declares is not applied:
// a level of 20.0 does not read TRUE, then or on later data, and a birth
// with the right type heals the tag.
func TestMetricOfAnotherTypeIsNotGood(t *testing.T) {
	d, log := oneNode(t, nil, Binding{Name: "Full", Node: "W6", Metric: "Level", Type: "Boolean"})
	birth(t, d, dbl("Level", 20))
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, dbl("Level", 21))))
	if v, ok := d.snapshot()["Full"]; ok {
		t.Errorf("Full = %v, want no value", v)
	}
	if q := d.Quality()["Full"]; q != nio.NotConnected {
		t.Errorf("never delivered: quality %v, want NotConnected", q)
	}
	line := `tag=Full node=W6 metric=Level manifest=Boolean born=Double`
	if n := strings.Count(log.String(), line); n != 1 {
		t.Errorf("%d log lines %q, want 1:\n%s", n, line, log)
	}

	birth(t, d, boolean("Level", true))
	if v := d.snapshot()["Full"]; v != true || d.Quality()["Full"] != nio.Good {
		t.Errorf("after a matching birth: %v, %v", v, d.Quality()["Full"])
	}
	// A later birth of the wrong type keeps the value and marks it Bad.
	birth(t, d, dbl("Level", 0))
	if v := d.snapshot()["Full"]; v != true || d.Quality()["Full"] != nio.Bad {
		t.Errorf("after a mistyped rebirth: %v, %v; want the last value, Bad", v, d.Quality()["Full"])
	}
}

func TestDatatypeFits(t *testing.T) {
	type dt = spb.DataType
	for _, c := range []struct {
		born, want dt
		fits       bool
	}{
		{spb.DataType_Int64, spb.DataType_Int32, true},
		{spb.DataType_Int16, spb.DataType_Int32, true},
		{spb.DataType_Double, spb.DataType_Float, true},
		{spb.DataType_Int32, spb.DataType_Double, true},
		{spb.DataType_UInt32, spb.DataType_Float, true},
		{spb.DataType_Int64, spb.DataType_Double, true},
		{spb.DataType_UInt64, spb.DataType_Float, true},
		{spb.DataType_Double, spb.DataType_Int64, false},
		{spb.DataType_Boolean, spb.DataType_Int32, false},
		{spb.DataType_Int32, spb.DataType_Boolean, false},
		{spb.DataType_String, spb.DataType_Double, false},
		{spb.DataType_Text, spb.DataType_String, true},
		{spb.DataType_Bytes, spb.DataType_Bytes, false},
	} {
		if got := datatypeFits(c.born, c.want); got != c.fits {
			t.Errorf("born %v into %v: %v, want %v", c.born, c.want, got, c.fits)
		}
	}
}

// Any integer width is taken, but not a value outside the tag's range: it
// neither wraps nor clamps, the tag is Bad until a value fits, and the log
// says so once.
func TestIntegerOutOfRangeIsNotGood(t *testing.T) {
	d, log := oneNode(t, nil,
		Binding{Name: "Count", Node: "W6", Metric: "Count", Type: "Int16"},
		Binding{Name: "Speed", Node: "W6", Metric: "Speed", Type: "UInt8"},
		Binding{Name: "Big", Node: "W6", Metric: "Big", Type: "UInt64"},
		Binding{Name: "Hist", Node: "W6", Metric: "Hist", Type: "Int8", ArrayLen: 2})
	birth(t, d, i64("Count", 7), i64("Speed", 200), typedMetric("Big", spb.DataType_UInt64, int64(-1)),
		typedMetric("Hist", spb.DataType_Int64Array, []int64{1, 2}))
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("in range: %v", q)
	}
	for i, v := range []struct{ count, speed int64 }{{40000, -1}, {-40000, 256}} {
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(uint64(i+1), i64("Count", v.count), i64("Speed", v.speed),
			typedMetric("Hist", spb.DataType_Int64Array, []int64{1, 128}))))
	}
	got, q := d.snapshot(), d.Quality()
	for name, want := range map[string]any{"Count": int64(7), "Speed": int64(200)} {
		if got[name] != want || q[name] != nio.Bad {
			t.Errorf("%s = %v, %v; want %v held, Bad", name, got[name], q[name], want)
		}
	}
	if q["Hist"] != nio.Bad {
		t.Errorf("an element out of range: %v", q["Hist"])
	}
	for _, tag := range []string{"Count", "Speed", "Hist"} {
		if n := strings.Count(log.String(), "tag="+tag+" "); n != 1 {
			t.Errorf("%s: %d log lines, want 1:\n%s", tag, n, log)
		}
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, i64("Count", -32768), i64("Speed", 255),
		typedMetric("Hist", spb.DataType_Int64Array, []int64{-128, 127}))))
	if got, q := d.snapshot(), d.Quality(); len(q) != 0 || got["Count"] != int64(-32768) || got["Speed"] != int64(255) {
		t.Errorf("back in range: %v %v", got, q)
	}
}

// A member of a template is held to its own declaration: the others still
// arrive, the tag (or with MemberQuality the member) is Bad.
func TestTemplateMemberOfAnotherTypeIsNotGood(t *testing.T) {
	types := []TypeDef{{Name: "Motor", Fields: []FieldDef{
		{Name: "Run", Type: "Boolean"}, {Name: "Starts", Type: "Int64", IECType: "INT"}}}}
	for _, perMember := range []bool{false, true} {
		d, log := oneNode(t, types, Binding{Name: "M1", Node: "W6", Metric: "M", Type: "Motor", MemberQuality: perMember},
			Binding{Name: "M1_Run", Node: "W6", Metric: "M", Type: "Motor", Member: "Run", Writable: true})
		birth(t, d, motorInstance("M", dbl("Run", 20), i64("Starts", 3)))
		want := map[string]nio.Quality{"M1": nio.Bad}
		if perMember {
			want = map[string]nio.Quality{"M1.Run": nio.Bad}
		}
		if q := readQuality(d); len(q) != len(want) || q["M1"] != want["M1"] || q["M1.Run"] != want["M1.Run"] {
			t.Errorf("perMember=%v: %v, want %v", perMember, q, want)
		}
		// Its value is in neither the tag nor the output's baseline.
		if v, ok := d.snapshot()["M1"].(ir.Value); !ok || v.Fld[0].B || v.Fld[1].I != 3 {
			t.Errorf("perMember=%v: M1 = %+v", perMember, v)
		}
		if v, ok := d.remote["M1_Run"]; ok {
			t.Errorf("adopted a baseline from a member that does not fit: %v", v)
		}
		if !strings.Contains(log.String(), "tag=M1.Run node=W6 metric=M.Run manifest=Boolean born=Double") {
			t.Errorf("log:\n%s", log)
		}
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, motorInstance("M", i64("Starts", 40000)))))
		if !strings.Contains(log.String(), "tag=M1.Starts ") || readQuality(d)["M1"] == nio.Good && !perMember {
			t.Errorf("a member out of its IEC range: %v\n%s", readQuality(d), log)
		}
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, motorInstance("M", boolean("Run", true), i64("Starts", 4)))))
		if q := readQuality(d); len(q) != 0 {
			t.Errorf("perMember=%v healed: %v", perMember, q)
		}
	}
}

// A birth without a tag's metric leaves the tag not Good, also when an
// earlier birth carried it, and the log names it once. A device's tags are
// judged by its own DBIRTH.
func TestBirthWithoutTheMetricIsNotGood(t *testing.T) {
	d, log := oneNode(t, nil,
		Binding{Name: "Level", Node: "W6", Metric: "Level", Type: "Double"},
		Binding{Name: "Run", Node: "W6", Device: "PLC1", Metric: "Run", Type: "Boolean"})
	birth(t, d)
	if !strings.Contains(log.String(), "tag=Level node=W6 metric=Level manifest=Double born=none") {
		t.Errorf("log:\n%s", log)
	}
	if strings.Contains(log.String(), "tag=Run ") {
		t.Errorf("the NBIRTH judged a device's tag:\n%s", log)
	}
	birth(t, d, dbl("Level", 2))
	d.handleMessage("spBv1.0/G/DBIRTH/W6/PLC1", enc(t, data(1, boolean("Run", true))))
	if q := d.Quality(); len(q) != 0 {
		t.Fatalf("all born: %v", q)
	}
	birth(t, d)
	d.handleMessage("spBv1.0/G/DBIRTH/W6/PLC1", enc(t, data(1)))
	q := d.Quality()
	if q["Level"] != nio.Bad || q["Run"] != nio.Bad || d.snapshot()["Level"] != 2.0 {
		t.Errorf("born without them: %v, Level = %v", q, d.snapshot()["Level"])
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, dbl("Level", 3))))
	if q := d.Quality()["Level"]; q != nio.Good {
		t.Errorf("data for it arrived: %v", q)
	}
}

func i64(name string, v int64) sparkplug.Metric {
	return typedMetric(name, spb.DataType_Int64, v)
}

// A nautilus edge sends a ULINT above 2^63 as an Int64 with the same bits:
// an unsigned 64-bit tag takes them. A narrower metric's negative, and a
// UInt64 that large for a signed tag, do not fit.
func TestIntFitsUnsigned64(t *testing.T) {
	const big = int64(-9223372036854775803) // 2^63+5
	for _, c := range []struct {
		n        int64
		born     spb.DataType
		typ, iec string
		fits     bool
	}{
		{big, spb.DataType_Int64, "Int64", "ULINT", true},
		{big, spb.DataType_Int64, "Int64", "LWORD", true},
		{big, spb.DataType_Int64, "UInt64", "", true},
		{big, spb.DataType_UInt64, "UInt64", "", true},
		{big, spb.DataType_UInt64, "Int64", "", false},
		{big, spb.DataType_UInt64, "Int64", "LINT", false},
		{big, spb.DataType_Int64, "Int64", "", true},
		{-1, spb.DataType_Int32, "UInt64", "", false},
		{-1, spb.DataType_Int16, "Int64", "ULINT", false},
		{-1, spb.DataType_Int64, "UInt32", "", false},
		{-1, spb.DataType_Int64, "Int64", "UDINT", false},
		{-1, spb.DataType_Int64, "Int64", "UINT", false},
		{-1, spb.DataType_Int64, "Int64", "USINT", false},
		{4294967295, spb.DataType_Int64, "Int64", "UDINT", true},
		{4294967296, spb.DataType_Int64, "Int64", "UDINT", false},
	} {
		if got := intFits(c.n, c.born, c.typ, c.iec); got != c.fits {
			t.Errorf("%d born %v into %s/%s: %v, want %v", c.n, c.born, c.typ, c.iec, got, c.fits)
		}
	}
}

// An integer fills a real while a double holds it exactly: a nautilus edge
// sends a REAL tag holding an integer as Int64.
func TestIntegerIntoRealIsExactOrNotGood(t *testing.T) {
	d, _ := oneNode(t, nil, Binding{Name: "L", Node: "W6", Metric: "L", Type: "Double"},
		Binding{Name: "A", Node: "W6", Metric: "A", Type: "Float", ArrayLen: 1})
	birth(t, d, i64("L", 1<<53), typedMetric("A", spb.DataType_Int64Array, []int64{-(1 << 53)}))
	if q := d.Quality(); len(q) != 0 || d.snapshot()["L"] != float64(1<<53) {
		t.Fatalf("exact: %v, %v", q, d.snapshot()["L"])
	}
	for i, m := range []sparkplug.Metric{i64("L", 1<<53+1), i64("L", -(1<<53)-1),
		typedMetric("L", spb.DataType_UInt64, int64(-1))} {
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(uint64(i+1), m)))
		if d.Quality()["L"] != nio.Bad || d.snapshot()["L"] != float64(1<<53) {
			t.Errorf("%v: %v, %v", m.Value, d.Quality(), d.snapshot()["L"])
		}
	}
}

// A verdict is cleared by a value that is applied, not by one that passes the
// type check and then fails to decode, which itself leaves the tag Bad.
func TestOnlyAnAppliedValueHeals(t *testing.T) {
	types := []TypeDef{{Name: "M", Fields: []FieldDef{
		{Name: "Run", Type: "Boolean"}, {Name: "H", Type: "Int32", ArrayLen: 2}}}}
	arr := func(name string, v ...int64) sparkplug.Metric {
		return typedMetric(name, spb.DataType_Int32Array, v)
	}
	d, _ := oneNode(t, types, Binding{Name: "A", Node: "W6", Metric: "A", Type: "Int32", ArrayLen: 2},
		Binding{Name: "M1", Node: "W6", Metric: "M", Type: "M"})
	good := []sparkplug.Metric{arr("A", 1, 2), motorInstance("M", boolean("Run", false), arr("H", 1, 2))}
	birth(t, d, good...)
	seq := uint64(0)
	send := func(ms ...sparkplug.Metric) {
		seq++
		d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(seq, ms...)))
	}
	// A wrong length alone, after a good value.
	send(arr("A", 1, 2, 3))
	if q := d.Quality()["A"]; q != nio.Bad {
		t.Errorf("wrong length: %v", q)
	}
	send(typedMetric("A", spb.DataType_DoubleArray, []float64{1, 2}), motorInstance("M", dbl("Run", 1)))
	send(arr("A", 1, 2, 3), motorInstance("M", boolean("Run", true), arr("H", 1)))
	if q := d.Quality(); q["A"] != nio.Bad || q["M1"] != nio.Bad {
		t.Errorf("healed by values that were not applied: %v", q)
	}
	// Nor does it clear the member's own verdict.
	if !d.misfits["M1"]["Run"] {
		t.Errorf("Run's verdict cleared by a value that was not applied: %v", d.misfits)
	}
	send(good...)
	if q := d.Quality(); len(q) != 0 {
		t.Errorf("after good values: %v", q)
	}
	// Born without it: a metric that fails to decode does not heal that.
	birth(t, d)
	seq = 0
	send(arr("A", 1, 2, 3))
	if !d.absent["A"] || d.Quality()["A"] != nio.Bad {
		t.Errorf("absent, then undecodable: %v", d.Quality())
	}
}

// With MemberQuality, a member that does not fit is Bad over the edge's older
// word on it.
func TestMisfitMemberOutranksTheEdgesWord(t *testing.T) {
	types := []TypeDef{{Name: "M", Fields: []FieldDef{{Name: "Run", Type: "Boolean"}}}}
	d, _ := oneNode(t, types, Binding{Name: "M1", Node: "W6", Metric: "M", Type: "M", MemberQuality: true})
	said := boolean("Run", true)
	said.Properties = []sparkplug.Property{{Key: sparkplug.PropQuality, Value: int32(1073742080)}}
	birth(t, d, motorInstance("M", said))
	if q := d.Quality()["M1.Run"]; q != nio.Substituted {
		t.Fatalf("the edge's word: %v", d.Quality())
	}
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, motorInstance("M", dbl("Run", 1)))))
	if q := d.Quality()["M1.Run"]; q != nio.Bad {
		t.Errorf("mistyped over substituted: %v", q)
	}
}

// One cause on one tag is logged again after a while, not for every sample.
func TestMisfitLogIsRateLimited(t *testing.T) {
	d, log := oneNode(t, nil, Binding{Name: "C", Node: "W6", Metric: "C", Type: "Int8"})
	birth(t, d, i64("C", 200))
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(1, i64("C", 1))))
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(2, i64("C", 200))))
	if n := strings.Count(log.String(), "tag=C "); n != 1 {
		t.Fatalf("%d lines:\n%s", n, log)
	}
	d.warnedAt["range:C"] = time.Now().Add(-misfitLogEvery)
	d.handleMessage("spBv1.0/G/NDATA/W6", enc(t, data(3, i64("C", 200))))
	if n := strings.Count(log.String(), "tag=C "); n != 2 {
		t.Errorf("%d lines after the interval:\n%s", n, log)
	}
}
