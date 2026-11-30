package host

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
	"gopkg.in/yaml.v3"
)

// IEC typing of a template field (#1458 slice 14b): the host decodes straight
// into the project's TYPE, so a field says INT, REAL, TIME, an enumeration or
// an array's lower bound beside its Sparkplug datatype.

func iecManifest() Manifest {
	return Manifest{
		Group: "G",
		Types: []TypeDef{{Name: "Pump", Fields: []FieldDef{
			{Name: "Count", Type: "Int32", IECType: "INT"},
			{Name: "Flow", Type: "Double", IECType: "REAL"},
			{Name: "Total", Type: "Double", IECType: "LREAL"},
			{Name: "Held", Type: "Int64", IECType: "TIME"},
			{Name: "Mode", Type: "Int32", IECType: "Mode", Enum: []EnumMember{{"Idle", 0}, {"Run", 10}}},
			{Name: "Taps", Type: "Double", ArrayLen: 3, IECType: "REAL", Lower: 2},
		}}},
		Nodes: []Node{{EdgeNode: "N"}},
		Tags:  []Binding{{Name: "P1", Node: "N", Metric: "P1", Type: "Pump"}},
	}
}

func TestIECFieldsBuildTheTypeTheProjectDeclares(t *testing.T) {
	defs, err := iecManifest().structDefs()
	if err != nil {
		t.Fatal(err)
	}
	f := map[string]*ir.Type{}
	for _, fl := range defs["Pump"].Fields {
		f[fl.Name] = fl.Type
	}
	if f["Count"].Name != "INT" || f["Count"].Kind != ir.TypeInt {
		t.Errorf("Count = %+v, want INT", f["Count"])
	}
	if f["Flow"].Kind != ir.TypeReal || f["Flow"].Name != "" {
		t.Errorf("Flow = %+v, want the canonical REAL", f["Flow"])
	}
	if f["Total"].Name != "LREAL" {
		t.Errorf("Total = %+v, want LREAL", f["Total"])
	}
	if f["Held"].Kind != ir.TypeTime {
		t.Errorf("Held = %+v, want TIME (a TIME member is another leaf kind than the Int64 it travels as)", f["Held"])
	}
	if f["Mode"].Enum == nil || f["Mode"].Enum.Name != "Mode" || len(f["Mode"].Enum.Members) != 2 {
		t.Errorf("Mode = %+v, want the enumeration Mode", f["Mode"])
	}
	if a := f["Taps"]; a.Kind != ir.TypeArray || a.ArrLen != 3 || a.ArrLoBound != 2 {
		t.Errorf("Taps = %+v, want ARRAY[2..4]", a)
	}
}

func TestIECValueDecodesIntoTheTypedFields(t *testing.T) {
	d, _ := newTestDriver(t, iecManifest(), Config{})
	i32 := func(n string, v int32) sparkplug.Metric {
		return sparkplug.Metric{Name: n, Datatype: spb.DataType_Int32, Value: int64(v)}
	}
	d.handleMessage("spBv1.0/G/NBIRTH/N", enc(t, nbirth(1, sparkplug.Metric{Name: "P1", Datatype: spb.DataType_Template,
		Value: &sparkplug.Template{TemplateRef: "Pump", Metrics: []sparkplug.Metric{
			i32("Count", 7),
			{Name: "Held", Datatype: spb.DataType_Int64, Value: int64(1500)},
			i32("Mode", 10),
		}}})))
	v, ok := mustValue(t, d.snapshot(), "P1").(ir.Value)
	if !ok {
		t.Fatalf("P1 = %#v", d.snapshot()["P1"])
	}
	if v.Fld[3].Kind != ir.TypeTime || v.Fld[3].I != 1500 {
		t.Errorf("Held = %+v, want TIME 1500", v.Fld[3])
	}
	if v.Fld[4].I != 10 || v.Fld[4].S != "Run" {
		t.Errorf("Mode = %+v, want 10 named Run (the name rides with the value)", v.Fld[4])
	}
	if v.Fld[5].Kind != ir.TypeArray || len(v.Fld[5].Arr) != 3 {
		t.Errorf("Taps = %+v, want 3 elements", v.Fld[5])
	}
}

func TestIECTypingRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		f    FieldDef
		want string
	}{
		"real on an integer": {FieldDef{Name: "A", Type: "Int32", IECType: "REAL"}, "travels as a real"},
		"int on a double":    {FieldDef{Name: "A", Type: "Double", IECType: "DINT"}, "travels as an integer"},
		"unknown name":       {FieldDef{Name: "A", Type: "Int32", IECType: "Mode"}, "lists no enum"},
		"enum on a string":   {FieldDef{Name: "A", Type: "String", IECType: "Mode", Enum: []EnumMember{{"X", 1}}}, "travels as an integer"},
		"enum named a type":  {FieldDef{Name: "A", Type: "Int32", IECType: "DINT", Enum: []EnumMember{{"X", 1}}}, "is no identifier"},
		"bad member":         {FieldDef{Name: "A", Type: "Int32", IECType: "Mode", Enum: []EnumMember{{"a b", 1}}}, "is no identifier"},
		"repeated member":    {FieldDef{Name: "A", Type: "Int32", IECType: "Mode", Enum: []EnumMember{{"X", 1}, {"x", 2}}}, "listed twice"},
		"enum without name":  {FieldDef{Name: "A", Type: "Int32", Enum: []EnumMember{{"X", 1}}}, "without iectype"},
		"lower without arr":  {FieldDef{Name: "A", Type: "Int32", IECType: "INT", Lower: 2}, "no array"},
	} {
		t.Run(name, func(t *testing.T) {
			m := Manifest{Group: "G", Types: []TypeDef{{Name: "T", Fields: []FieldDef{tc.f}}}}
			err := m.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want an error naming %q", err, tc.want)
			}
		})
	}
	m := Manifest{Group: "G", Types: []TypeDef{{Name: "T", Fields: []FieldDef{
		{Name: "A", Type: "Int32", IECType: "Mode", Enum: []EnumMember{{"X", 1}}},
		{Name: "B", Type: "Int32", IECType: "Mode", Enum: []EnumMember{{"X", 2}}},
	}}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "one name is one enumeration") {
		t.Fatalf("two enumerations of one name: Validate() = %v", err)
	}
}

func TestIECFieldsAreAbsentFromAnUntypedManifest(t *testing.T) {
	// A manifest written before slice 14b reads and writes unchanged: the
	// new keys are omitted when empty.
	m := Manifest{Group: "G", Types: []TypeDef{{Name: "T", Fields: []FieldDef{{Name: "A", Type: "Int32"}}}}}
	b, err := yaml.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	out := string(b)
	for _, k := range []string{"iectype", "enum", "lower"} {
		if strings.Contains(out, k) {
			t.Errorf("an untyped field wrote %q:\n%s", k, out)
		}
	}
}

func TestIECManifestRoundTrips(t *testing.T) {
	b, err := yaml.Marshal(iecManifest())
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParseManifest(b)
	if err != nil {
		t.Fatalf("ParseManifest: %v\n%s", err, b)
	}
	if got := back.Types[0].Fields[4]; got.IECType != "Mode" || len(got.Enum) != 2 || got.Enum[1].Value != 10 {
		t.Errorf("Mode came back %+v", got)
	}
	if got := back.Types[0].Fields[5]; got.Lower != 2 {
		t.Errorf("Taps came back %+v", got)
	}
}
