package devbind

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/wiring"
)

// A profile with every shape the producer maps: a polled word, a derived
// bit and code, a command (a level one and an event one) and an alarm whose
// name uses the alarm engine's own placeholders.
const wiringProfile = `profile: wp
title: Wiring probe
protocol: modbus
docs: [{ id: d, title: t }]
modbus: { unit-id: 4, word-order: little }
params: { loc: "x" }
points:
  - { name: Status, type: WORD, table: holding, address: 3, doc: d }
  - { name: Speed,  type: REAL, table: holding, address: 4, format: int16, scale: 0.1, offset: 2, unit: "%", doc: d }
  - { name: Run,    type: BOOL, table: coil, address: 0, writable: true, doc: d }
  - { name: Reset,  type: BOOL, table: coil, address: 1, writable: true, event: true, doc: d }
  - { name: Ref,    type: INT, table: holding, address: 9, writable: true, doc: d }
derived:
  - { name: Tripped, from: Status, bit: 3, doc: d }
  - { name: Overload, from: Status, eq: 39, doc: d }
alarms:
  - { point: Tripped, name: "{desc} {member} on {tag} ({type}, {path})", priority: high, on-delay: 2s, class: drive, notes: "{tag} is down" }
`

func wiringSet(t *testing.T, rows ...Device) *Set {
	t.Helper()
	fsys := fstest.MapFS{"profiles/wp.yaml": {Data: []byte(wiringProfile)}}
	s, err := Resolve(fsys, rows)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// A profile plus a row is a wiring and an instance, member by member.
func TestWiringProducesMembers(t *testing.T) {
	s := wiringSet(t, Device{Name: "P1", Profile: "wp", Endpoint: "10.0.0.9", UnitID: intp(7), Desc: "Pump one",
		OfflineAlarm: &OfflineAlarm{Priority: "low", OnDelay: "30s"}})
	f, err := s.Wiring()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Wirings) != 1 || len(f.Instances) != 1 {
		t.Fatalf("%d wirings and %d instances, want 1 and 1", len(f.Wirings), len(f.Instances))
	}
	w, in := f.Wirings[0], f.Instances[0]
	if w.Name != "wp" || w.Type != "WP" || in.Wiring != "wp" || in.Type != "WP" || in.Name != "P1" || in.Desc != "Pump one" {
		t.Errorf("names: wiring %q type %q, instance %q of %q (%q) wiring %q", w.Name, w.Type, in.Name, in.Type, in.Desc, in.Wiring)
	}
	if in.Params["endpoint"] != "10.0.0.9:502" || in.Params["unit-id"] != 7 {
		t.Errorf("instance params = %v: the endpoint takes the port and the row's unit id", in.Params)
	}
	if p := w.Params["unit-id"]; p.Default != 4 {
		t.Errorf("the wiring's unit-id default = %v, want the profile's 4", p.Default)
	}
	if src := w.Sources["dev"]; src.Driver != "modbus" || src.Keys["word-order"] != "little" || src.Keys["endpoint"] != "{endpoint}" {
		t.Errorf("source = %+v", src)
	}
	from := func(name string, kind wiring.Kind) wiring.Member {
		m, ok := w.Members[name]
		if !ok || m.Kind != kind {
			t.Fatalf("member %s = %+v, want a %s", name, m, kind)
		}
		return m
	}
	sp := from("Speed", wiring.From)
	if sp.Addr["scale"] != 0.1 || sp.Addr["offset"] != 2.0 || sp.Addr["format"] != "int16" || sp.Unit != "%" {
		t.Errorf("Speed = %+v", sp)
	}
	if m := from("Cmd.Run", wiring.To); m.Event || m.Readback != "Run" || m.Addr["table"] != "coil" {
		t.Errorf("Cmd.Run = %+v: a level command reads back its point", m)
	}
	if m := from("Cmd.Reset", wiring.To); !m.Event || m.Readback != "Reset" {
		t.Errorf("Cmd.Reset = %+v: event: true on the point is event: on the command", m)
	}
	if _, ok := w.Members["Cmd.Status"]; ok {
		t.Error("a read-only point got a command")
	}
	if m := from("Tripped", wiring.Expr); m.Expr != "Status.3" {
		t.Errorf("Tripped expr = %q", m.Expr)
	}
	if m := from("Overload", wiring.Expr); m.Expr != "Status = 39" {
		t.Errorf("Overload expr = %q", m.Expr)
	}
	if len(w.Alarms) != 1 {
		t.Fatalf("alarms = %+v", w.Alarms)
	}
	a := w.Alarms[0]
	if a.Member != "Tripped" || a.Priority != "high" || a.OnDelay != "2s" || a.Class != "drive" {
		t.Errorf("alarm = %+v", a)
	}
	// The alarm engine's {tag}, {member}, {type} and {path} are spelled for
	// the wiring layer ({name}) or filled in; {desc} stays for it.
	if a.Name != "{desc} Tripped on {name} (WP, {name}.Tripped)" || a.Notes != "{name} is down" {
		t.Errorf("alarm text = %q / %q", a.Name, a.Notes)
	}
	if o := in.OfflineAlarm; o == nil || o.All == nil || o.All.Priority != "low" || o.All.OnDelay != "30s" {
		t.Errorf("offline alarm = %+v", o)
	}
}

// A row's offline-alarm: false is the instance's.
func TestWiringOfflineAlarmOff(t *testing.T) {
	s := wiringSet(t, Device{Name: "P1", Profile: "wp", Endpoint: "10.0.0.9", OfflineAlarm: &OfflineAlarm{Off: true}})
	f, _ := s.Wiring()
	if o := f.Instances[0].OfflineAlarm; o == nil || !o.Off {
		t.Errorf("offline alarm = %+v, want off", o)
	}
}

// Members mode: the type gets a Cmd struct, and what the tags mode declared
// stands down.
func TestMembersModeTypesAndTags(t *testing.T) {
	s := wiringSet(t, Device{Name: "P1", Profile: "wp", Endpoint: "10.0.0.9"})
	if err := s.UseMembers(); err != nil {
		t.Fatal(err)
	}
	src, _ := s.TypesST()
	for _, want := range []string{"WP_Cmd : STRUCT", "Run : BOOL;", "Cmd : WP_Cmd;"} {
		if !strings.Contains(src, want) {
			t.Errorf("types lack %q:\n%s", want, src)
		}
	}
	if len(s.Tags()) != 0 || len(s.AlarmRows()) != 0 || s.IsCommand("P1_Run") {
		t.Error("members mode still declares tags, type alarms or command tags")
	}
}

func TestUseMembersRefusals(t *testing.T) {
	fsys := fstest.MapFS{"profiles/wp.yaml": {Data: []byte(strings.Replace(wiringProfile, "name: Ref,", "name: Cmd,", 1))}}
	s, err := Resolve(fsys, []Device{{Name: "P1", Profile: "wp", Endpoint: "10.0.0.9"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseMembers(); err == nil || !strings.Contains(err.Error(), "Cmd") {
		t.Errorf("a point named Cmd next to commands: err = %v", err)
	}
}

// An IO-Link master's ports: have no wiring yet (slice 16): members mode
// refuses them, naming the device and the way out.
func TestUseMembersRefusesPorts(t *testing.T) {
	s := pfMaster(t, nil)
	err := s.UseMembers()
	if err == nil || !strings.Contains(err.Error(), "device M") || !strings.Contains(err.Error(), "device-commands: tags") {
		t.Errorf("err = %v, want one naming the device and device-commands: tags", err)
	}
	if s.Members() {
		t.Error("the set is in members mode after a refusal")
	}
}

// An IPv6 endpoint keeps its brackets in the instance's param.
func TestWiringIPv6(t *testing.T) {
	s := wiringSet(t, Device{Name: "P1", Profile: "wp", Endpoint: "[2001:db8::5]:1502"})
	f, err := s.Wiring()
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Instances[0].Params["endpoint"]; got != "[2001:db8::5]:1502" {
		t.Errorf("endpoint param = %v", got)
	}
}

// DevicePoints says the mode, so a screen binds the right command.
func TestDevicePointsCommandNames(t *testing.T) {
	s := wiringSet(t, Device{Name: "P1", Profile: "wp", Endpoint: "10.0.0.9"})
	if got := s.DevicePoints()[0].Command("Run"); got != "P1_Run" {
		t.Errorf("tags mode: %s", got)
	}
	if err := s.UseMembers(); err != nil {
		t.Fatal(err)
	}
	if got := s.DevicePoints()[0].Command("Run"); got != "P1.Cmd.Run" {
		t.Errorf("members mode: %s", got)
	}
}

// A bracketed IPv6 host with no port keeps one pair of brackets.
func TestWiringIPv6NoPort(t *testing.T) {
	s := wiringSet(t, Device{Name: "P1", Profile: "wp", Endpoint: "[2001:db8::5]"})
	f, err := s.Wiring()
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Instances[0].Params["endpoint"]; got != "[2001:db8::5]:502" {
		t.Errorf("endpoint param = %v", got)
	}
}

// Two (profile, driver:) keys whose names spell alike get wirings of their
// own, never one another's.
func TestWiringNamesNeverCollide(t *testing.T) {
	fsys := fstest.MapFS{
		"profiles/wp.yaml":   {Data: []byte(wiringProfile)},
		"profiles/wp-2.yaml": {Data: []byte(strings.Replace(strings.Replace(wiringProfile, "profile: wp", "profile: wp-2", 1), "address: 3", "address: 30", 1))},
		"profiles/wp_2.yaml": {Data: []byte(strings.Replace(strings.Replace(strings.Replace(wiringProfile, "profile: wp", "profile: wp_2", 1), "address: 3", "address: 31", 1), "udt: x", "udt: x", 1))},
	}
	// Profiles of one type share a udt; give each its own so the rows resolve.
	for id, udt := range map[string]string{"wp-2": "WPTWO", "wp_2": "WPTWOB"} {
		fsys["profiles/"+id+".yaml"].Data = []byte(strings.Replace(string(fsys["profiles/"+id+".yaml"].Data), "protocol: modbus", "udt: "+udt+"\nprotocol: modbus", 1))
	}
	s, err := Resolve(fsys, []Device{
		{Name: "A", Profile: "wp-2", Endpoint: "10.0.0.1"},
		{Name: "B", Profile: "wp_2", Endpoint: "10.0.0.2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f, err := s.Wiring()
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Wirings) != 2 || f.Wirings[0].Name == f.Wirings[1].Name {
		t.Fatalf("wirings %q and %q: two profiles that spell alike must not share one", f.Wirings[0].Name, f.Wirings[len(f.Wirings)-1].Name)
	}
	if f.Instances[0].Wiring == f.Instances[1].Wiring {
		t.Errorf("both instances use wiring %q", f.Instances[0].Wiring)
	}
	if got := f.Wirings[0].Members["Status"].Addr["address"]; got != 30 {
		t.Errorf("first wiring addresses Status at %v, want its profile's 30", got)
	}
	if got := f.Wirings[1].Members["Status"].Addr["address"]; got != 31 {
		t.Errorf("second wiring addresses Status at %v, want its profile's 31", got)
	}
}

// A param named like one the wiring layer fills in, and a derived point
// named Cmd, are refused naming the way out.
func TestMembersModeRefusesNameClashes(t *testing.T) {
	for what, c := range map[string]struct{ from, to, want string }{
		"param name":  {"params: { loc: \"x\" }", "params: { name: \"x\" }", "name"},
		"derived Cmd": {"- { name: Tripped, from: Status, bit: 3, doc: d }", "- { name: Cmd, from: Status, bit: 3, doc: d }", "Cmd"},
	} {
		raw := strings.Replace(wiringProfile, c.from, c.to, 1)
		if raw == wiringProfile {
			t.Fatalf("%s: the fixture edit did not apply", what)
		}
		raw = strings.Replace(raw, "{ point: Tripped,", "{ point: Run,", 1)
		s, err := Resolve(fstest.MapFS{"profiles/wp.yaml": {Data: []byte(raw)}}, []Device{{Name: "P1", Profile: "wp", Endpoint: "10.0.0.9"}})
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		err = s.UseMembers()
		if err == nil {
			_, err = s.Wiring()
		}
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v", what, err)
		}
	}
}

// A profile's event: point in tags mode is warned about, naming the device,
// the point and the way to the event rules; members mode says nothing, and
// a level command is no event (#1538).
func TestTagsModeWarnsOfEventPoints(t *testing.T) {
	s := wiringSet(t, Device{Name: "P1", Profile: "wp", Endpoint: "10.0.0.9"})
	got := s.TagsModeWarnings()
	want := "P1.Reset is event: in its profile, but device-commands: tags sends commands as levels; event rules apply only with device-commands: members (naut devices migrate)"
	if len(got) != 1 || got[0] != want {
		t.Errorf("tags mode warnings = %q, want [%q]", got, want)
	}
	if err := s.UseMembers(); err != nil {
		t.Fatal(err)
	}
	if got := s.TagsModeWarnings(); got != nil {
		t.Errorf("members mode warns: %q", got)
	}
}
