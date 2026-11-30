package sparkplug

import (
	"bytes"
	"log/slog"
	"regexp"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// Template definition version, parameters and member properties (#1458
// slice 13a, design §11.1, templatemeta.go).

const metaLib = `
TYPE
  Mode : (Idle, Run := 10, Fault);
  Valve : STRUCT
    Pos : REAL;
    Open : BOOL;
  END_STRUCT;
  Skid : STRUCT
    Count   : DINT;
    Small   : INT;
    Ratio   : REAL;
    Big     : LREAL;
    Lag     : TIME;
    State   : Mode;
    Levels  : ARRAY[2..4] OF REAL;
    Name    : STRING;
    Feed    : Valve;
  END_STRUCT;
END_TYPE
`

func skidDef(speed runtime.MemberKind) runtime.InstanceDef {
	return runtime.InstanceDef{Members: map[string]runtime.MemberDef{
		"Count":    {Kind: runtime.MemberFrom},
		"Ratio":    {Kind: speed},
		"Lag":      {Kind: runtime.MemberMemory},
		"Feed":     {Kind: runtime.MemberTo},
		"Feed.Pos": {Kind: runtime.MemberFrom},
		"Levels":   {Kind: runtime.MemberFrom},
	}}
}

// metaNode is a node over the given Skid instances, its NBIRTH taken.
func metaNode(t *testing.T, defs map[string]runtime.InstanceDef, meta TemplateMeta) (*Node, *fakeClient) {
	t.Helper()
	var tags []runtime.TagDef
	decl := "PROGRAM Main\nVAR_EXTERNAL"
	for _, name := range []string{"S1", "S2"} {
		if d, ok := defs[name]; ok {
			tags = append(tags, runtime.InstanceTag(name, "Skid", d))
			decl += " " + name + " : Skid;"
		}
	}
	rt, err := runtime.New(runtime.Options{
		Program: decl + " END_VAR\nEND_PROGRAM", Libraries: []string{metaLib},
		Driver: nio.NewMemory(), Scan: 50 * time.Millisecond, Tags: tags,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E"}, WithTemplateMeta(meta))
	if err != nil {
		t.Fatal(err)
	}
	fc := &fakeClient{open: true}
	n.cli = fc
	if err := n.birth(); err != nil {
		t.Fatal(err)
	}
	return n, fc
}

// birthDefs decodes the NBIRTH's definitions by type name.
func birthDefs(t *testing.T, fc *fakeClient) map[string]*Template {
	t.Helper()
	p, err := DecodePayload(fc.published("NBIRTH")[0].payload)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*Template{}
	for _, m := range p.Metrics {
		if tm, ok := m.Value.(*Template); ok && tm.IsDefinition {
			out[m.Name] = tm
		}
	}
	return out
}

func birthInstance(t *testing.T, fc *fakeClient, name string) *Template {
	t.Helper()
	p, err := DecodePayload(fc.published("NBIRTH")[0].payload)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range p.Metrics {
		if tm, ok := m.Value.(*Template); ok && !tm.IsDefinition && m.Name == name {
			return tm
		}
	}
	t.Fatalf("no instance %s in the NBIRTH", name)
	return nil
}

func propOf(m Metric, key string) (any, bool) {
	for _, p := range m.Properties {
		if p.Key == key {
			return p.Value, true
		}
	}
	return nil, false
}

func defMember(t *testing.T, d *Template, name string) Metric {
	t.Helper()
	for _, m := range d.Metrics {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("definition has no member %s", name)
	return Metric{}
}

var hash8 = regexp.MustCompile(`^[0-9a-f]{8}$`)

// A definition carries a short content hash as its version; a kind or a
// member change moves it, a nothing change does not, and a wiring's own
// version replaces it.
func TestDefinitionVersionIsAContentHash(t *testing.T) {
	ver := func(defs map[string]runtime.InstanceDef, meta TemplateMeta) string {
		_, fc := metaNode(t, defs, meta)
		return birthDefs(t, fc)["Skid"].Version
	}
	a := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, TemplateMeta{})
	if !hash8.MatchString(a) {
		t.Fatalf("version = %q, want 8 hex digits", a)
	}
	if again := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, TemplateMeta{}); again != a {
		t.Errorf("the same type hashed %q then %q", a, again)
	}
	if b := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberTo)}, TemplateMeta{}); b == a {
		t.Errorf("a member's kind changed and the version stayed %q", a)
	}
	withParam := TemplateMeta{Types: map[string]TypeMeta{ir.NameKey("Skid"): {Params: []TemplateParam{{Name: "site"}}}}}
	if c := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, withParam); c == a {
		t.Errorf("a published param was added and the version stayed %q", a)
	}
	// A param's default or datatype is part of what a host caches by version.
	withDef := func(d any) TemplateMeta {
		return TemplateMeta{Types: map[string]TypeMeta{ir.NameKey("Skid"): {Params: []TemplateParam{{Name: "site", Default: d}}}}}
	}
	d1 := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, withDef(5))
	if d2 := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, withDef(6)); d2 == d1 {
		t.Errorf("a param default changed and the version stayed %q", d1)
	}
	if d3 := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, withDef(5.5)); d3 == d1 {
		t.Errorf("a param went Int64 to Double and the version stayed %q", d1)
	}
	own := TemplateMeta{Types: map[string]TypeMeta{ir.NameKey("Skid"): {Version: "2.1"}}}
	if d := ver(map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, own); d != "2.1" {
		t.Errorf("a wiring's version: gave %q, want 2.1", d)
	}
	// The nested type has a version of its own.
	_, fc := metaNode(t, map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, TemplateMeta{})
	if v := birthDefs(t, fc)["Valve"].Version; !hash8.MatchString(v) {
		t.Errorf("Valve version = %q", v)
	}
}

// Each definition member carries its kind; two instances that wire a member
// differently leave it with none, since one definition cannot say both.
func TestDefinitionMembersCarryTheirKind(t *testing.T) {
	_, fc := metaNode(t, map[string]runtime.InstanceDef{
		"S1": skidDef(runtime.MemberFrom), "S2": skidDef(runtime.MemberTo),
	}, TemplateMeta{})
	defs := birthDefs(t, fc)
	skid := defs["Skid"]
	for name, want := range map[string]string{"Count": "from", "Lag": "memory", "Levels": "from", "Name": "memory"} {
		if got, _ := propOf(defMember(t, skid, name), PropKind); got != want {
			t.Errorf("Skid.%s kind = %v, want %s", name, got, want)
		}
	}
	if got, ok := propOf(defMember(t, skid, "Ratio"), PropKind); ok {
		t.Errorf("Skid.Ratio kind = %v: S1 and S2 wire it apart, so it carries none", got)
	}
	// The nested struct member carries none itself; its own type does.
	if _, ok := propOf(defMember(t, skid, "Feed"), PropKind); ok {
		t.Error("a nested struct member carries a kind")
	}
	valve := defs["Valve"]
	if got, _ := propOf(defMember(t, valve, "Pos"), PropKind); got != "from" {
		t.Errorf("Valve.Pos kind = %v, want from", got)
	}
	if got, _ := propOf(defMember(t, valve, "Open"), PropKind); got != "to" {
		t.Errorf("Valve.Open kind = %v, want to (Feed: to is inherited)", got)
	}
}

// What Int64 and Double lose rides as properties: the IEC type, an
// enumeration's members, an array's bounds. LINT, LREAL, BOOL and STRING say
// themselves.
func TestDefinitionMembersCarryWhatTheDatatypeLoses(t *testing.T) {
	_, fc := metaNode(t, map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, TemplateMeta{})
	skid := birthDefs(t, fc)["Skid"]
	for _, tc := range []struct{ member, key, want string }{
		{"Count", PropIECType, "DINT"},
		{"Small", PropIECType, "INT"},
		{"Ratio", PropIECType, "REAL"},
		{"Lag", PropIECType, "TIME"},
		{"State", PropIECType, "Mode"},
		{"State", PropEnum, "Idle=0,Run=10,Fault=11"},
		{"Levels", PropBounds, "2..4"},
		{"Levels", PropIECType, "REAL"},
	} {
		got, ok := propOf(defMember(t, skid, tc.member), tc.key)
		if !ok || got != tc.want {
			t.Errorf("Skid.%s %s = %v (set %v), want %s", tc.member, tc.key, got, ok, tc.want)
		}
	}
	for _, tc := range []struct{ member, key string }{
		{"Big", PropIECType}, {"Name", PropIECType}, {"Count", PropBounds}, {"Count", PropEnum},
	} {
		if got, ok := propOf(defMember(t, skid, tc.member), tc.key); ok {
			t.Errorf("Skid.%s carries %s = %v, want none", tc.member, tc.key, got)
		}
	}
	// The wire datatypes do not change.
	if dt := defMember(t, skid, "Count").Datatype; dt != spb.DataType_Int64 {
		t.Errorf("Count datatype = %v, want Int64", dt)
	}
}

// The published params become the definition's Template parameters, typed by
// their values and holding the default; an instance carries the same names
// with its own values, its default where it gave none, and none a type does
// not publish.
func TestTemplateParametersOnDefinitionAndInstances(t *testing.T) {
	meta := TemplateMeta{
		Types: map[string]TypeMeta{ir.NameKey("Skid"): {Params: []TemplateParam{
			{Name: "area", Default: "North"},
			{Name: "cap", Default: nil},
			{Name: "gain", Default: 1.5},
			{Name: "on", Default: true},
		}}},
		Instances: map[string]map[string]any{
			ir.NameKey("S1"): {"area": "South", "cap": 40, "secret": "10.0.0.1"},
			ir.NameKey("S2"): {"cap": 55, "gain": 2},
		},
	}
	_, fc := metaNode(t, map[string]runtime.InstanceDef{
		"S1": skidDef(runtime.MemberFrom), "S2": skidDef(runtime.MemberFrom),
	}, meta)
	def := birthDefs(t, fc)["Skid"]
	want := []Parameter{
		{"area", spb.DataType_String, "North"},
		{"cap", spb.DataType_Int64, nil},
		{"gain", spb.DataType_Double, 1.5},
		{"on", spb.DataType_Boolean, true},
	}
	if len(def.Parameters) != len(want) {
		t.Fatalf("definition parameters = %+v, want %+v", def.Parameters, want)
	}
	for i, w := range want {
		if def.Parameters[i] != w {
			t.Errorf("definition parameter %d = %+v, want %+v", i, def.Parameters[i], w)
		}
	}
	s1 := birthInstance(t, fc, "S1").Parameters
	w1 := []Parameter{
		{"area", spb.DataType_String, "South"},
		{"cap", spb.DataType_Int64, int64(40)},
		{"gain", spb.DataType_Double, 1.5},
		{"on", spb.DataType_Boolean, true},
	}
	s2 := birthInstance(t, fc, "S2").Parameters
	w2 := []Parameter{
		{"area", spb.DataType_String, "North"},
		{"cap", spb.DataType_Int64, int64(55)},
		{"gain", spb.DataType_Double, 2.0}, // an integer given to a real param
		{"on", spb.DataType_Boolean, true},
	}
	for _, tc := range []struct {
		name      string
		got, want []Parameter
	}{{"S1", s1, w1}, {"S2", s2, w2}} {
		if len(tc.got) != len(tc.want) {
			t.Errorf("%s parameters = %+v, want %+v", tc.name, tc.got, tc.want)
			continue
		}
		for i, w := range tc.want {
			if tc.got[i] != w {
				t.Errorf("%s parameter %d = %+v, want %+v", tc.name, i, tc.got[i], w)
			}
		}
	}
}

// A data message does not repeat an instance's parameters.
func TestInstanceParametersOnlyInTheBirth(t *testing.T) {
	meta := TemplateMeta{Types: map[string]TypeMeta{ir.NameKey("Skid"): {Params: []TemplateParam{{Name: "area", Default: "N"}}}}}
	n, _ := metaNode(t, map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)}, meta)
	m, err := n.metricFor("S1", n.rt.Tags().Snapshot()["S1"])
	if err != nil {
		t.Fatal(err)
	}
	if ps := m.Value.(*Template).Parameters; len(ps) != 0 {
		t.Errorf("a data-path instance metric carries parameters %+v", ps)
	}
}

// A type with no params publishes none, and an instance of it neither.
func TestNoParametersWithoutPublishedParams(t *testing.T) {
	_, fc := metaNode(t, map[string]runtime.InstanceDef{"S1": skidDef(runtime.MemberFrom)},
		TemplateMeta{Instances: map[string]map[string]any{ir.NameKey("S1"): {"secret": "x"}}})
	if p := birthDefs(t, fc)["Skid"].Parameters; len(p) != 0 {
		t.Errorf("definition parameters = %+v", p)
	}
	if p := birthInstance(t, fc, "S1").Parameters; len(p) != 0 {
		t.Errorf("instance parameters = %+v", p)
	}
}

// Parameters survive the wire in every datatype, and a parameter with no
// value stays without one.
func TestTemplateParametersRoundTrip(t *testing.T) {
	in := []Parameter{
		{"b", spb.DataType_Boolean, true},
		{"i32", spb.DataType_Int32, int32(-5)},
		{"i64", spb.DataType_Int64, int64(1 << 40)},
		{"d", spb.DataType_Double, 2.25},
		{"s", spb.DataType_String, "x"},
		{"none", spb.DataType_String, nil},
	}
	b, err := Payload{Timestamp: 1, Metrics: []Metric{{Name: "T", Datatype: spb.DataType_Template, Value: &Template{
		IsDefinition: true, Version: "v", Parameters: in,
	}}}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	p, err := DecodePayload(b)
	if err != nil {
		t.Fatal(err)
	}
	out := p.Metrics[0].Value.(*Template).Parameters
	if len(out) != len(in) {
		t.Fatalf("decoded %+v", out)
	}
	for i := range in {
		if out[i] != in[i] {
			t.Errorf("parameter %d = %+v, want %+v", i, out[i], in[i])
		}
	}
	if _, err := (Payload{Metrics: []Metric{{Name: "T", Datatype: spb.DataType_Template, Value: &Template{
		Parameters: []Parameter{{"x", spb.DataType_Int64, "not an int"}},
	}}}}).Encode(); err == nil {
		t.Error("a parameter whose value does not match its datatype encoded")
	}
}

// fixedDriver delivers the same values every scan.
type fixedDriver struct{ in nio.Values }

func (d fixedDriver) ReadInputs() (nio.Values, error) { return d.in, nil }
func (d fixedDriver) WriteOutputs(nio.Values) error   { return nil }

// An NCMD writes to:, both: and memory: members and is refused for from: and
// expr: ones, counted once each (design §11.1).
func TestCommandRefusalByKind(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL P : Dev; END_VAR\nEND_PROGRAM",
		Libraries: []string{"TYPE Dev : STRUCT A : REAL; B : REAL; C : REAL; D : REAL; E : REAL; END_STRUCT; END_TYPE"},
		Driver:    fixedDriver{nio.Values{"P.A": 1.0, "P.C": 1.0}}, Scan: 50 * time.Millisecond,
		Tags: []runtime.TagDef{runtime.InstanceTag("P", "Dev", runtime.InstanceDef{Members: map[string]runtime.MemberDef{
			"A": {Kind: runtime.MemberFrom},
			"B": {Kind: runtime.MemberTo},
			"C": {Kind: runtime.MemberBoth},
			"D": {Kind: runtime.MemberMemory},
			"E": {Kind: runtime.MemberExpr, Expr: "A * 2.0"},
		}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan() // the driver delivers A and C: a both: member takes a write once read
	var buf bytes.Buffer
	n, err := New(rt, Config{GroupID: "G", EdgeNode: "E", Log: slog.New(slog.NewTextHandler(&buf, nil))}, WithWritable("*"))
	if err != nil {
		t.Fatal(err)
	}
	var ms []Metric
	for _, m := range []string{"A", "B", "C", "D", "E"} {
		ms = append(ms, Metric{Name: m, Datatype: spb.DataType_Double, Value: 9.0})
	}
	n.applyCommand("", Payload{Metrics: []Metric{{Name: "P", Datatype: spb.DataType_Template, Value: &Template{TemplateRef: "Dev", Metrics: ms}}}})
	for m, wrote := range map[string]bool{"A": false, "B": true, "C": true, "D": true, "E": false} {
		v, _ := rt.Tags().ReadPath("P." + m)
		if got := v == 9.0; got != wrote {
			t.Errorf("P.%s = %v after a command: written = %v, want %v", m, v, got, wrote)
		}
	}
	if got := n.Status().CommandsRefused; got != 2 {
		t.Errorf("CommandsRefused = %d, want 2 (P.A, P.E)\n%s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "P.A") || !strings.Contains(buf.String(), "P.E") {
		t.Errorf("the refusals are not logged by name:\n%s", buf.String())
	}
}
