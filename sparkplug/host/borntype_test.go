package host

import (
	"encoding/binary"
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// The untyped metrics are built as protobuf: Payload.Encode always states a
// datatype.
type wireMetric = spb.Payload_Metric

func uBool(name string, v bool) *wireMetric {
	return &wireMetric{Name: proto.String(name), Value: &spb.Payload_Metric_BooleanValue{BooleanValue: v}}
}
func uInt(name string, v uint32) *wireMetric {
	return &wireMetric{Name: proto.String(name), Value: &spb.Payload_Metric_IntValue{IntValue: v}}
}
func uDbl(name string, v float64) *wireMetric {
	return &wireMetric{Name: proto.String(name), Value: &spb.Payload_Metric_DoubleValue{DoubleValue: v}}
}
func uStr(name, v string) *wireMetric {
	return &wireMetric{Name: proto.String(name), Value: &spb.Payload_Metric_StringValue{StringValue: v}}
}

// untyped sends one data message of metrics that state no datatype.
func untyped(t *testing.T, d *Driver, topic string, seq uint64, ms ...*wireMetric) {
	t.Helper()
	b, err := proto.Marshal(&spb.Payload{Timestamp: proto.Uint64(3_000), Seq: proto.Uint64(seq), Metrics: ms})
	if err != nil {
		t.Fatal(err)
	}
	d.handleMessage("spBv1.0/G/"+topic, b)
}

func wantTag(t *testing.T, d *Driver, name string, v any, q nio.Quality) {
	t.Helper()
	if got := d.snapshot()[name]; got != v {
		t.Errorf("%s = %v (%T), want %v (%T)", name, got, got, v, v)
	}
	if got := d.Quality()[name]; got != q {
		t.Errorf("%s quality %v, want %v", name, got, q)
	}
}

func tagOf(name, typ string) Binding { return Binding{Name: name, Node: "W6", Metric: name, Type: typ} }

func TestDataWithoutDatatypeIsReadAsBorn(t *testing.T) {
	d, _ := oneNode(t, nil, tagOf("Full", "Boolean"), tagOf("Count", "Int32"), tagOf("Level", "Double"),
		tagOf("Name", "String"), tagOf("Total", "UInt32"), tagOf("Down", "Int16"), tagOf("Wide", "UInt64"))
	birth(t, d, boolean("Full", false), typedMetric("Count", spb.DataType_Int32, int64(7)), dbl("Level", 2),
		str("Name", "a"), typedMetric("Total", spb.DataType_UInt32, int64(1)), typedMetric("Down", spb.DataType_Int16, int64(0)),
		typedMetric("Wide", spb.DataType_UInt64, int64(0)))
	untyped(t, d, "NDATA/W6", 1, uBool("Full", true), uInt("Count", 9), uDbl("Level", 20), uStr("Name", "b"),
		uInt("Total", 3_000_000_000), uInt("Down", uint32(0xFFFFFFFF)),
		uInt("Wide", 3_000_000_000))
	wantTag(t, d, "Full", true, nio.Good)
	wantTag(t, d, "Count", int64(9), nio.Good)
	wantTag(t, d, "Level", 20.0, nio.Good)
	wantTag(t, d, "Name", "b", nio.Good)
	wantTag(t, d, "Total", int64(3_000_000_000), nio.Good)
	wantTag(t, d, "Down", int64(-1), nio.Good)
	wantTag(t, d, "Wide", int64(3_000_000_000), nio.Good)
}

// The manifest's range and kind are still held against the value.
func TestDataWithoutDatatypeIsStillChecked(t *testing.T) {
	d, log := oneNode(t, nil, tagOf("Count", "Int16"), tagOf("Level", "Int32"), tagOf("Full", "Boolean"), tagOf("Ghost", "Double"))
	birth(t, d, typedMetric("Count", spb.DataType_Int16, int64(7)), typedMetric("Level", spb.DataType_Int32, int64(2)),
		dbl("Full", 20))
	untyped(t, d, "NDATA/W6", 1,
		uInt("Count", 70_000),   // outside Int16
		uDbl("Level", 70_000.7), // not what an Int32 is sent as
		uDbl("Full", 1),         // born another type than the manifest's
		uDbl("Ghost", 5))        // never born
	wantTag(t, d, "Count", int64(7), nio.Bad)
	wantTag(t, d, "Level", int64(2), nio.Bad)
	wantTag(t, d, "Full", nil, nio.NotConnected)
	wantTag(t, d, "Ghost", nil, nio.NotConnected)
	for _, line := range []string{"tag=Count node=W6 metric=Count manifest=Int16 born=Int16 value=70000",
		"birth gives none that reads its value; the tag is not updated\" tag=Level",
		"tag=Full node=W6 metric=Full manifest=Boolean born=Double"} {
		if !strings.Contains(log.String(), line) {
			t.Errorf("no log line %q:\n%s", line, log)
		}
	}
	birth(t, d, dbl("Ghost", 1))
	untyped(t, d, "NDATA/W6", 1, uInt("Ghost", 7)) // an integer for a metric born a Double
	wantTag(t, d, "Ghost", 1.0, nio.Bad)
	birth(t, d, typedMetric("Count", spb.DataType_Int16, int64(7)), typedMetric("Level", spb.DataType_Int32, int64(2)))
	untyped(t, d, "NDATA/W6", 1, uInt("Count", 8), uInt("Level", 3))
	wantTag(t, d, "Count", int64(8), nio.Good)
	wantTag(t, d, "Level", int64(3), nio.Good)
}

// An Int64 is sent in long_value. An int_value with its top bit set is a
// negative number or one past 2^31, so it is not read as either.
func TestInt64IntValueWithTopBitSetIsNotGood(t *testing.T) {
	d, _ := oneNode(t, nil, tagOf("Wide", "Int64"))
	birth(t, d, typedMetric("Wide", spb.DataType_Int64, int64(7)))
	untyped(t, d, "NDATA/W6", 1, uInt("Wide", 8))
	wantTag(t, d, "Wide", int64(8), nio.Good)
	untyped(t, d, "NDATA/W6", 2, uInt("Wide", 3_000_000_000))
	wantTag(t, d, "Wide", int64(8), nio.Bad)
}

// A birth replaces the types of its own scope: a node's forgets every
// device's, and aliases find them.
func TestBornTypesFollowTheBirths(t *testing.T) {
	d, _ := oneNode(t, nil, tagOf("N", "Int32"),
		Binding{Name: "P", Node: "W6", Device: "PLC1", Metric: "P", Type: "Double"})
	birth(t, d, typedMetric("N", spb.DataType_Int32, int64(1)))
	p := dbl("P", 1)
	p.Alias = 4
	dbirth := func(seq uint64) {
		d.handleMessage("spBv1.0/G/DBIRTH/W6/PLC1", enc(t, data(seq, p)))
	}
	dbirth(1)
	untyped(t, d, "DDATA/W6/PLC1", 2, &wireMetric{Alias: proto.Uint64(4), Value: &spb.Payload_Metric_DoubleValue{DoubleValue: 2}})
	untyped(t, d, "NDATA/W6", 3, uInt("N", 2))
	wantTag(t, d, "P", 2.0, nio.Good)
	wantTag(t, d, "N", int64(2), nio.Good)

	// A DBIRTH that drops the metric forgets its type.
	d.handleMessage("spBv1.0/G/DBIRTH/W6/PLC1", enc(t, data(4, dbl("Other", 0))))
	untyped(t, d, "DDATA/W6/PLC1", 5, uDbl("P", 9))
	wantTag(t, d, "P", 2.0, nio.Bad)

	// Born again as a Double: the type the manifest does not take.
	birth(t, d, dbl("N", 3))
	untyped(t, d, "NDATA/W6", 1, uInt("N", 4))
	wantTag(t, d, "N", int64(2), nio.Bad)
	// The device has not been born since: its type is not kept.
	untyped(t, d, "DDATA/W6/PLC1", 2, uDbl("P", 9))
	if v := d.snapshot()["P"]; v != 2.0 {
		t.Errorf("P = %v after a node birth and no DBIRTH, want the old 2", v)
	}
}

func TestArrayWithoutDatatype(t *testing.T) {
	d, _ := oneNode(t, nil, Binding{Name: "H", Node: "W6", Metric: "H", Type: "Int32", ArrayLen: 2})
	birth(t, d, typedMetric("H", spb.DataType_Int32Array, []int64{1, 2}))
	b := binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 3), 0xFFFFFFFC)
	untyped(t, d, "NDATA/W6", 1, &wireMetric{Name: proto.String("H"), Value: &spb.Payload_Metric_BytesValue{BytesValue: b}})
	v, _ := d.snapshot()["H"].(ir.Value)
	if len(v.Arr) != 2 || v.Arr[0].I != 3 || v.Arr[1].I != -4 || d.Quality()["H"] != nio.Good {
		t.Errorf("H = %v, %v", v, d.Quality()["H"])
	}
}

// A template's members state no datatype either, and one that cannot be typed
// does not stop the others.
func TestTemplateMembersWithoutDatatype(t *testing.T) {
	d, _ := oneNode(t, []TypeDef{{Name: "Motor", Fields: []FieldDef{
		{Name: "Speed", Type: "Double"}, {Name: "Starts", Type: "Int32"}}}}, tagOf("M", "Motor"))
	birth(t, d, typedMetric("M", spb.DataType_Template, &sparkplug.Template{TemplateRef: "Motor", Metrics: []sparkplug.Metric{
		dbl("Speed", 1), typedMetric("Starts", spb.DataType_Int32, int64(1))}}))
	send := func(seq uint64, ms ...*wireMetric) {
		untyped(t, d, "NDATA/W6", seq, &wireMetric{Name: proto.String("M"), Value: &spb.Payload_Metric_TemplateValue{
			TemplateValue: &spb.Payload_Template{TemplateRef: proto.String("Motor"), Metrics: ms}}})
	}
	fields := func() (float64, int64) {
		v, _ := d.snapshot()["M"].(ir.Value)
		return v.Fld[v.Struct.FieldIndex["Speed"]].F, v.Fld[v.Struct.FieldIndex["Starts"]].I
	}
	send(1, uDbl("Speed", 2), uInt("Starts", 5))
	if s, n := fields(); s != 2 || n != 5 || len(d.Quality()) != 0 {
		t.Errorf("Speed %v, Starts %v, quality %v", s, n, d.Quality())
	}
	send(2, uDbl("Speed", 3), uStr("Starts", "x"))
	if s, n := fields(); s != 3 || n != 5 || d.Quality()["M"] != nio.Bad {
		t.Errorf("Speed %v, Starts %v, quality %v", s, n, d.Quality())
	}
}
