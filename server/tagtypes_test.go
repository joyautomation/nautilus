package server

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
)

// #246: /api/meta carries each tag's declared type, and an enumeration's
// members, so a client can render an enumerated value (which streams as
// its member's name) unquoted instead of as a STRING — for a tag a program
// binds, a manifest tag typed only by its type:, a STRING tag, a struct
// member, and a program local. The stream itself stays type-free.
func TestMetaTagTypes(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program: `PROGRAM P
VAR_EXTERNAL Cmd : Mode; Label : STRING; Speed : REAL; P101 : Pump; END_VAR
VAR last : Mode; n : INT; END_VAR
last := Cmd;
IF Cmd = Run THEN Speed := 1.0; END_IF;
END_PROGRAM`,
		Libraries: []string{`
TYPE Mode : (Idle, Run := 10, Fault) := Idle; END_TYPE
TYPE Pump : STRUCT State : Mode; Hz : REAL; END_STRUCT; END_TYPE
`},
		Tags: []runtime.TagDef{
			runtime.Typed("Cmd", runtime.RoleSetpoint, "Mode", runtime.Desc("Operating mode")),
			runtime.Typed("Spare", runtime.RoleSetpoint, "Mode"), // no program binds it
			runtime.Typed("P101", runtime.RoleState, "Pump"),
		},
		Seed: map[string]any{"Label": "hello", "Speed": 0.0},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(rt)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost/api/meta", nil))
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	var m metaResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	wantEnum := []enumMember{{"Idle", 0}, {"Run", 10}, {"Fault", 11}}
	sameEnum := func(what string, got []enumMember) {
		t.Helper()
		if len(got) != len(wantEnum) {
			t.Fatalf("%s enum = %v, want %v", what, got, wantEnum)
		}
		for i := range got {
			if got[i] != wantEnum[i] {
				t.Errorf("%s enum[%d] = %v, want %v", what, i, got[i], wantEnum[i])
			}
		}
	}
	cmd := m.Tags["Cmd"]
	if cmd.Type != "Mode" || cmd.Desc != "Operating mode" {
		t.Errorf("Cmd = %+v; want type Mode with its desc", cmd)
	}
	sameEnum("Cmd", cmd.Enum)
	if sp := m.Tags["Spare"]; sp.Type != "Mode" {
		t.Errorf("Spare (manifest-typed, unbound) = %+v; want type Mode", sp)
	} else {
		sameEnum("Spare", sp.Enum)
	}
	if l := m.Tags["Label"]; l.Type != "STRING" || l.Enum != nil {
		t.Errorf("Label = %+v; want a STRING with no members", l)
	}
	if s := m.Tags["Speed"]; s.Type != "REAL" {
		t.Errorf("Speed = %+v; want REAL", s)
	}
	p := m.Tags["P101"]
	if p.Type != "Pump" || p.Members["State"] == nil || p.Members["State"].Type != "Mode" {
		t.Fatalf("P101 = %+v; want Pump with its enumerated State member", p)
	}
	sameEnum("P101.State", p.Members["State"].Enum)
	if _, ok := p.Members["Hz"]; ok {
		t.Errorf("P101.Hz is listed; members are only where an enumeration or a TIME sits beneath")
	}
	if l := m.Locals["last"]; l.Type != "Mode" {
		t.Errorf("local last = %+v; want Mode", l)
	} else {
		sameEnum("last", l.Enum)
	}
	if n := m.Locals["n"]; n.Type != "INT" {
		t.Errorf("local n = %+v; want INT", n)
	}
	// The stream stays lean: a frame carries the member's name, no type.
	rt.Scan()
	if got := rt.Tags().All()["Cmd"]; got != "Idle" {
		t.Errorf("Cmd streams as %v, want Idle", got)
	}
}

// #1458 slice 9c: an instance's entry in /api/meta says what each of its
// member entries is (kind, readback, event), beside its desc and type in the
// one entry; a member with no entry is left out (its nearest listed
// ancestor's kind, else memory); a tag that is no instance has no instance
// key at all.
func TestMetaInstanceMembers(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program: "PROGRAM P\nVAR_EXTERNAL P101 : Pump; END_VAR\nEND_PROGRAM",
		Libraries: []string{`TYPE PumpCmd : STRUCT Start : BOOL; SpeedRef : REAL; END_STRUCT; END_TYPE
TYPE Pump : STRUCT Speed : REAL; Reset : BOOL; Cmd : PumpCmd; Note : STRING; Ok : BOOL; END_STRUCT; END_TYPE`},
		Tags: []runtime.TagDef{
			runtime.InstanceTag("P101", "Pump", runtime.InstanceDef{Members: map[string]runtime.MemberDef{
				"Speed":        {Kind: runtime.MemberFrom},
				"Cmd":          {Kind: runtime.MemberTo},
				"Cmd.SpeedRef": {Kind: runtime.MemberTo, Readback: "Speed"},
				"Reset":        {Kind: runtime.MemberTo, Event: true},
				"Ok":           {Kind: runtime.MemberExpr, Expr: "Speed > 1.0"},
			}}, runtime.Desc("Lift pump 1")),
			runtime.Setpoint("Level", 0.0, runtime.Desc("Wet well")),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	New(rt).Handler().ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost/api/meta", nil))
	var raw struct {
		Tags map[string]map[string]json.RawMessage `json:"tags"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	p := raw.Tags["P101"]
	if string(p["desc"]) != `"Lift pump 1"` || string(p["type"]) != `"Pump"` {
		t.Errorf("P101's one entry = %s; want its desc and type beside instance", rec.Body.String())
	}
	var im struct {
		Members map[string]map[string]any `json:"members"`
	}
	if err := json.Unmarshal(p["instance"], &im); err != nil {
		t.Fatalf("P101 instance = %s: %v", p["instance"], err)
	}
	want := map[string]map[string]any{
		"Speed":        {"kind": "from"},
		"Cmd":          {"kind": "to"},
		"Cmd.SpeedRef": {"kind": "to", "readback": "Speed"},
		"Reset":        {"kind": "to", "event": true},
		"Ok":           {"kind": "expr"},
	}
	if !reflect.DeepEqual(im.Members, want) {
		t.Errorf("P101 members = %v\nwant           %v", im.Members, want)
	}
	level, ok := raw.Tags["Level"]
	if !ok {
		t.Fatalf("no Level entry: %s", rec.Body.String())
	}
	if _, has := level["instance"]; has {
		t.Errorf("Level is no instance, yet its entry has one: %s", rec.Body.String())
	}
}
