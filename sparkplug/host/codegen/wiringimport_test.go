package codegen

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/host"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// What an import reads of a definition member's properties and of the
// instances (#1458 slice 14b): IEC types, enumerations, array bounds, the
// definition's version and parameters, and -wiring's instances.

func prop(k string, v any) sparkplug.Property { return sparkplug.Property{Key: k, Value: v} }

func pumpBirths(t *testing.T) []host.Birth {
	t.Helper()
	def := &sparkplug.Template{IsDefinition: true, Version: "v7",
		Parameters: []sparkplug.Parameter{{Name: "Area", Datatype: spb.DataType_String, Value: "North"}},
		Metrics: []sparkplug.Metric{
			{Name: "Count", Datatype: spb.DataType_Int32, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "INT"), prop(sparkplug.PropKind, "from")}},
			{Name: "Flow", Datatype: spb.DataType_Double, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "REAL")}},
			{Name: "Held", Datatype: spb.DataType_Int64, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "TIME")}},
			{Name: "State", Datatype: spb.DataType_Int32, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "Mode"), prop(sparkplug.PropEnum, "Idle=0,Run=10")}},
			{Name: "Taps", Datatype: spb.DataType_DoubleArray, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "REAL"), prop(sparkplug.PropBounds, "2..4")}},
			{Name: "Setpoint", Datatype: spb.DataType_Double, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropKind, "both")}},
			// What a hostile or foreign edge may say: each degrades, none fails.
			{Name: "Clash", Datatype: spb.DataType_Int32, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "REAL")}},
			{Name: "BadEnum", Datatype: spb.DataType_Int32, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "Bad Name"), prop(sparkplug.PropEnum, "a b=1")}},
			{Name: "BadBounds", Datatype: spb.DataType_DoubleArray, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropBounds, "0..9")}},
			{Name: "Garbled", Datatype: spb.DataType_Int32, IsNull: true, Properties: []sparkplug.Property{prop(sparkplug.PropIECType, "Mode2"), prop(sparkplug.PropEnum, "Idle:0")}},
		}}
	inst := func(area string) *sparkplug.Template {
		ms := []sparkplug.Metric{
			{Name: "Count", Datatype: spb.DataType_Int32, Value: int64(1)},
			{Name: "Taps", Datatype: spb.DataType_DoubleArray, Value: []float64{1, 2, 3}},
			{Name: "BadBounds", Datatype: spb.DataType_DoubleArray, Value: []float64{1, 2}},
		}
		return &sparkplug.Template{TemplateRef: "Pump", Metrics: ms, Parameters: []sparkplug.Parameter{{Name: "Area", Datatype: spb.DataType_String, Value: area}}}
	}
	return []host.Birth{{Group: "G", EdgeNode: "W6", Payload: wire(t, sparkplug.Payload{Metrics: []sparkplug.Metric{
		{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: int64(0)},
		{Name: "Pump", Datatype: spb.DataType_Template, Value: def},
		{Name: "Pump1", Datatype: spb.DataType_Template, Value: inst("South")},
		{Name: "Pump2", Datatype: spb.DataType_Template, Value: inst("North")},
		{Name: "Well/Level", Datatype: spb.DataType_Double, Value: 1.0},
	}})}}
}

func fieldOf(t *testing.T, m host.Manifest, typ, name string) host.FieldDef {
	t.Helper()
	for _, td := range m.Types {
		if td.Name == typ {
			for _, f := range td.Fields {
				if f.Name == name {
					return f
				}
			}
		}
	}
	t.Fatalf("no %s.%s in %+v", typ, name, m.Types)
	return host.FieldDef{}
}

func TestImportReadsMemberProperties(t *testing.T) {
	var skips []string
	m, err := FromBirths(pumpBirths(t), Options{OnSkip: func(s string) { skips = append(skips, s) }})
	if err != nil {
		t.Fatal(err)
	}
	if f := fieldOf(t, m, "Pump", "Count"); f.IECType != "INT" {
		t.Errorf("Count = %+v, want INT", f)
	}
	if f := fieldOf(t, m, "Pump", "Held"); f.IECType != "TIME" {
		t.Errorf("Held = %+v, want TIME", f)
	}
	if f := fieldOf(t, m, "Pump", "State"); f.IECType != "Mode" || len(f.Enum) != 2 || f.Enum[1].Value != 10 {
		t.Errorf("State = %+v, want the enumeration Mode", f)
	}
	if f := fieldOf(t, m, "Pump", "Taps"); f.IECType != "REAL" || f.Lower != 2 || f.ArrayLen != 3 {
		t.Errorf("Taps = %+v, want REAL ARRAY[2..4]", f)
	}
	// A hostile property degrades to the wire type, with a word, and never
	// fails the import.
	for _, name := range []string{"Clash", "BadEnum", "Garbled"} {
		if f := fieldOf(t, m, "Pump", name); f.IECType != "" || len(f.Enum) != 0 || f.Type != "Int32" {
			t.Errorf("%s = %+v, want the wire type Int32 alone", name, f)
		}
	}
	if f := fieldOf(t, m, "Pump", "BadBounds"); f.Lower != 0 {
		t.Errorf("BadBounds = %+v, want zero-based (the bounds do not fit the 2 elements)", f)
	}
	joined := strings.Join(skips, "\n")
	for _, want := range []string{"Clash", "BadEnum", "Garbled", "BadBounds"} {
		if !strings.Contains(joined, want) {
			t.Errorf("no word about %s in the skips:\n%s", want, joined)
		}
	}
}

func TestImportTypesSTCompilesWithIECTypes(t *testing.T) {
	m, err := FromBirths(pumpBirths(t), Options{})
	if err != nil {
		t.Fatal(err)
	}
	st, err := TypesST(m)
	if err != nil {
		t.Fatalf("TypesST: %v", err)
	}
	for _, want := range []string{"Mode : (Idle := 0, Run := 10)", "Count : INT", "Flow : REAL", "Held : TIME", "State : Mode", "Taps : ARRAY [2..4] OF REAL"} {
		if !strings.Contains(string(st), want) {
			t.Errorf("types missing %q:\n%s", want, st)
		}
	}
}

func TestImportWiringEmitsInstancesNotTags(t *testing.T) {
	var got []Instance
	m, err := FromBirths(pumpBirths(t), Options{Wiring: true, OnInstance: func(i Instance) { got = append(got, i) }})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range m.Tags {
		if b.Type == "Pump" {
			t.Errorf("a tag binding %+v for a Template instance under -wiring", b)
		}
	}
	if len(got) != 2 || got[0].Metric != "Pump1" || got[0].Version != "v7" || got[0].Params[0].Value != "South" || got[0].Params[0].Default != "North" {
		t.Fatalf("instances = %+v", got)
	}
	var plain bool
	for _, b := range m.Tags {
		plain = plain || b.Metric == "Well/Level"
	}
	if !plain {
		t.Error("a plain metric lost its tag under -wiring")
	}
	wrap, y, err := WiringFiles(m, got, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Pump_Inst : STRUCT", "Data : Pump;"} {
		if !strings.Contains(wrap, want) {
			t.Errorf("wrappers missing %q:\n%s", want, wrap)
		}
	}
	for _, want := range []string{"type: Pump_Inst", "member: Data", "Area: North", "{ name: W6_Pump1, type: Pump_Inst, params: { node: W6, metric: Pump1, Area: South } }", "the edge's version of Pump: v7"} {
		if !strings.Contains(string(y), want) {
			t.Errorf("wiring missing %q:\n%s", want, y)
		}
	}
}

func TestImportWiringRefusesAWritableMember(t *testing.T) {
	_, err := FromBirths(pumpBirths(t), Options{Wiring: true, Writable: []string{"Pump1.Count"}})
	if err == nil || !strings.Contains(err.Error(), "Pump1.Count: the edge says its kind is from") {
		t.Fatalf("err = %v, want the member the edge reads refused, named", err)
	}
	// Without -wiring the same glob still makes the member a tag.
	if _, err := FromBirths(pumpBirths(t), Options{Writable: []string{"Pump1.Setpoint"}}); err != nil {
		t.Errorf("without -wiring: %v", err)
	}
}

// --writable under -wiring makes the selected members both: members of the
// Template's wiring (#1458 slice 14c), and refuses a selection that differs
// between instances of one Template: a wiring's members are every
// instance's.
func TestImportWiringWritableIsBoth(t *testing.T) {
	var got []Instance
	m, err := FromBirths(pumpBirths(t), Options{Wiring: true, Writable: []string{"Pump*.Setpoint", "Pump*.Flow"},
		OnInstance: func(i Instance) { got = append(got, i) }})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || strings.Join(got[0].Both, ",") != "Flow,Setpoint" {
		t.Fatalf("instances = %+v", got)
	}
	_, y, err := WiringFiles(m, got, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(y), "    members:\n      Data.Flow: { both: edge }\n      Data.Setpoint: { both: edge }\n") {
		t.Errorf("wiring has no both: members:\n%s", y)
	}
	for _, b := range m.Tags {
		if b.Writable && b.Member != "" {
			t.Errorf("a member tag binding %+v beside the wiring's both:", b)
		}
	}

	got = nil
	m, err = FromBirths(pumpBirths(t), Options{Wiring: true, Writable: []string{"Pump1.Setpoint"},
		OnInstance: func(i Instance) { got = append(got, i) }})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := WiringFiles(m, got, ""); err == nil || !strings.Contains(err.Error(), "selects Setpoint of W6_Pump1 but no member of W6_Pump2") {
		t.Errorf("a selection on one instance of two: %v", err)
	}
}
