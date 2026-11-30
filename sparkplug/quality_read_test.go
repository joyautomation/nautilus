package sparkplug

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// What the edge writes, a host reads back (#1458 slice 14): every runtime
// quality through wireQuality, the payload codec and QualityOf comes back
// the same, Good as no property at all.
func TestQualityRoundTripsThroughTheWire(t *testing.T) {
	for _, q := range nio.AllQualities() {
		m := Metric{Name: "X", Datatype: spb.DataType_Double, Timestamp: 1, Value: 1.0}
		if code, null, ok := wireQuality(q); ok {
			m.Properties = []Property{{PropQuality, code}}
			if null {
				m.IsNull, m.Value = true, nil
			}
		}
		b, err := Payload{Timestamp: 1, Metrics: []Metric{m}}.Encode()
		if err != nil {
			t.Fatal(err)
		}
		pl, err := DecodePayload(b)
		if err != nil {
			t.Fatal(err)
		}
		got, said := QualityOf(pl.Metrics[0])
		if got != q {
			t.Errorf("%v: read back as %v", q, got)
		}
		if said != (q != nio.Good) {
			t.Errorf("%v: property present = %v", q, said)
		}
	}
}

// The level decides; a code is read only below the level it belongs to.
// Nothing but a Good level is Good.
func TestQualityOfReadsTheLevelBits(t *testing.T) {
	for _, tc := range []struct {
		name string
		v    any
		want nio.Quality
	}{
		{"Good", int32(192), nio.Good},
		{"a bare 516 has level Good", int32(516), nio.Good},
		{"Bad_Stale, negative Int32", int32(-2147483132), nio.Stale},
		{"Bad_NotConnected", int32(-2147483126), nio.NotConnected},
		{"Bad", int32(-2147483136), nio.Bad},
		{"Bad with a code we do not map", int32(-2147483648 + 600), nio.Bad},
		{"Uncertain_SubstituteValue", int32(0x40000000 + 256), nio.Substituted},
		{"Uncertain, another code", int32(0x40000000 + 5), nio.Bad},
		{"Uncertain, no code", int32(0x40000000), nio.Bad},
		{"the fourth level", int32(-1073741824 + 516), nio.Bad},
		{"typed Int64 (another edge)", int64(0x80000204), nio.Stale},
		{"typed UInt32", uint32(0x80000000 + 522), nio.NotConnected},
		{"not an integer", "Good", nio.Bad},
		{"Int64 past 32 bits, low word Good", int64(1) << 32, nio.Bad},
		{"Int64 under the Int32 range", int64(-1) << 40, nio.Bad},
		{"UInt64 past 32 bits", uint64(1)<<33 | 192, nio.Bad},
		{"a float", 0.0, nio.Bad},
	} {
		m := Metric{Properties: []Property{{PropQuality, tc.v}}}
		if got, ok := QualityOf(m); !ok || got != tc.want {
			t.Errorf("%s (%#v) = %v (said %v), want %v", tc.name, tc.v, got, ok, tc.want)
		}
	}
	if got, ok := QualityOf(Metric{Properties: []Property{{PropEngUnit, "gpm"}}}); ok || got != nio.Good {
		t.Errorf("no Quality property = %v (said %v), want Good, unsaid", got, ok)
	}
}
