package project

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/devbind"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// Struct wiring slice 9b: the wirings' alarms on each instance, and a
// comms-loss alarm per connection. The drivers are stubs that deliver what
// the test says under the names the project bound, so a connection goes
// down by its companion turning FALSE, as a real driver's does.

const alarmTypes = `TYPE Pump : STRUCT
  Running : BOOL;
  Fault   : BOOL;
  Hot     : BOOL;
  Speed   : REAL;
END_STRUCT; END_TYPE
TYPE Skid : STRUCT
  FaultA : BOOL;
  FaultB : BOOL;
  Either : BOOL;
  OnlyA  : BOOL;
  Note   : BOOL;
END_STRUCT; END_TYPE
`

// stubDriver delivers vals for the names it claims, or fails the read.
type stubDriver struct {
	mu      sync.Mutex
	in, out []string
	vals    nio.Values
	err     error
}

func (s *stubDriver) InputNames() []string  { return s.in }
func (s *stubDriver) OutputNames() []string { return s.out }
func (s *stubDriver) WriteOutputs(nio.Values) error {
	return nil
}

func (s *stubDriver) ReadInputs() (nio.Values, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return nil, s.err
	}
	out := nio.Values{}
	for _, n := range s.in {
		if v, ok := s.vals[n]; ok {
			out[n] = v
		}
	}
	return out, nil
}

func (s *stubDriver) set(k string, v any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.vals[k] = v
}

func (s *stubDriver) fail(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

// stubFor claims the names the loaded project's driver claims whose name
// keep says (every name for keep nil).
func stubFor(t *testing.T, proj *Project, keep func(string) bool) *stubDriver {
	t.Helper()
	d, ok := proj.Runtime.Driver.(interface {
		InputNames() []string
		OutputNames() []string
	})
	if !ok {
		t.Fatalf("driver %T names no tags", proj.Runtime.Driver)
	}
	s := &stubDriver{vals: nio.Values{}}
	for _, n := range d.InputNames() {
		if keep == nil || keep(n) {
			s.in = append(s.in, n)
		}
	}
	for _, n := range d.OutputNames() {
		if keep == nil || keep(n) {
			s.out = append(s.out, n)
		}
	}
	return s
}

type alarmRig struct {
	t   *testing.T
	rt  *runtime.Runtime
	eng *alarm.Engine
	clk *testClock
}

func (r *alarmRig) step(n int) {
	for range n {
		r.clk.t = r.clk.t.Add(time.Second)
		r.rt.Scan()
	}
}

func (r *alarmRig) active() map[string]bool {
	out := map[string]bool{}
	for _, rec := range r.eng.Active() {
		if rec.Cond {
			out[rec.ID] = true
		}
	}
	return out
}

func (r *alarmRig) want(what string, on, off []string) {
	r.t.Helper()
	a := r.active()
	for _, id := range on {
		if !a[id] {
			r.t.Errorf("%s: %s not active (active %v)", what, id, a)
		}
	}
	for _, id := range off {
		if a[id] {
			r.t.Errorf("%s: %s active (active %v)", what, id, a)
		}
	}
}

// rig loads the project, puts drv in place of its driver and builds the
// engine naut test builds, on a clock the test walks.
func rig(t *testing.T, proj *Project, drv nio.Driver) *alarmRig {
	t.Helper()
	clk := &testClock{t: time.Unix(1_800_000_000, 0)}
	proj.Runtime.Clock = clk
	proj.Runtime.Driver = drv
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	eng, err := proj.AlarmEngine(rt)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { eng.Close() })
	return &alarmRig{t: t, rt: rt, eng: eng, clk: clk}
}

func loadAlarmProject(t *testing.T, manifest string) *Project {
	t.Helper()
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(manifest)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(alarmTypes)},
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	return proj
}

const ownWiring = `name: w
tasks: [{ program: main.st }]
wirings:
  - type: Pump
    params: { endpoint: null }
    sources:
      drive: { driver: modbus, endpoint: "{endpoint}" }
    members:
      Running: { from: drive, table: coil, address: 0 }
      Fault:   { from: drive, table: coil, address: 1 }
      Hot:     { memory: initial }
    alarms:
      - { member: Fault, name: "{desc} fault", priority: high, class: drive, notes: "{name}: check the {desc}" }
      - { member: Hot, name: "{desc} hot" }
instances:
  - { name: P101, type: Pump, desc: Inlet pump, params: { endpoint: 192.0.2.1 } }
  - { name: P102, type: Pump, params: { endpoint: 192.0.2.2 }, alarms: { Fault: { priority: low, on-delay: 2s, name: "{name} second fault" } } }
alarms: {}
`

// A wiring alarm is a rule over each instance's member: named from the
// instance, tuned by it, enabled while the member's connection answers; a
// memory: member's alarm has no enable.
func TestWiringAlarmIsARulePerInstance(t *testing.T) {
	proj := loadAlarmProject(t, ownWiring)
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := proj.AlarmDefs(rt)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]alarm.Def{}
	for _, d := range defs {
		by[d.ID] = d
	}
	f1, f2, hot := by["P101.Fault"], by["P102.Fault"], by["P101.Hot"]
	if f1.Name != "Inlet pump fault" || f1.Priority != alarm.High || f1.Class != "drive" || f1.Enable != "P101__Online" || f1.Notes != "P101: check the Inlet pump" || f1.Equipment != "P101" || !strings.Contains(f1.Source, "wiring:") {
		t.Errorf("P101.Fault %+v", f1)
	}
	if f2.Name != "P102 second fault" || f2.Priority != alarm.Low || f2.OnDelay != 2*time.Second || f2.Enable != "P102__Online" || f2.Class != "drive" {
		t.Errorf("P102.Fault (tuned) %+v", f2)
	}
	if h2 := by["P102.Hot"]; h2.Name != "P102 hot" || hot.Name != "Inlet pump hot" {
		t.Errorf("{desc}: P101.Hot %q, P102.Hot %q, want the desc, else the instance's name", hot.Name, h2.Name)
	}
	if hot.ID == "" || hot.Enable != "" {
		t.Errorf("P101.Hot (memory) %+v, want no enable", hot)
	}
	if len(defs) != 4 {
		t.Errorf("%d defs, want Fault and Hot on each of two instances: %v", len(defs), by)
	}
	// and naut check passes it
	if _, errs, _, err := proj.CheckAlarms(rt); err != nil || len(errs) != 0 {
		t.Errorf("check: %v %v", errs, err)
	}
}

// The manifest's own rule on the member comes first, and an instance's
// alarms: M: false makes no rule; a tuning row for that id is a warning.
func TestProjectRuleBeatsTheWiringsAndATurnedOffAlarmIsGone(t *testing.T) {
	m := strings.Replace(ownWiring, "alarms: {}\n", "alarms:\n  tuning: tuning.yaml\n  rules:\n    - { match: { type: Pump, member: Fault }, priority: low, name: \"project fault\" }\n", 1)
	m = strings.Replace(m, "alarms: { Fault: { priority: low, on-delay: 2s, name: \"{name} second fault\" } }", "alarms: { Hot: false }", 1)
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(m)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(alarmTypes)},
		"tuning.yaml":   {Data: []byte("tuning:\n  - { id: P102.Hot, on-delay: 20s, why: \"slow to cool down after a stop\" }\n")},
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, errs, warns, err := proj.CheckAlarms(rt)
	if err != nil || len(errs) != 0 {
		t.Fatalf("check: %v %v", errs, err)
	}
	by := map[string]alarm.Def{}
	for _, d := range defs {
		by[d.ID] = d
	}
	if d := by["P101.Fault"]; d.Name != "project fault" || d.Priority != alarm.Low || strings.Contains(d.Source, "wiring:") {
		t.Errorf("P101.Fault %+v, want the project's rule", d)
	}
	if _, ok := by["P102.Hot"]; ok {
		t.Errorf("P102.Hot is turned off but has an alarm")
	}
	if _, ok := by["P101.Hot"]; !ok {
		t.Errorf("P101.Hot (not turned off) has no alarm")
	}
	if !strings.Contains(strings.Join(warns, "\n"), "P102.Hot is turned off in the wiring, so its row tunes nothing") {
		t.Errorf("warnings %q, want the turned-off tuning row named", warns)
	}
}

// Own connection: while it is down the instance's alarms are suppressed and
// its comms-loss alarm is raised after its 5 s; both come back when it
// answers. The other instance is untouched.
func TestOwnConnectionDownSuppressesItsAlarmsAndRaisesOne(t *testing.T) {
	proj := loadAlarmProject(t, ownWiring)
	drv := stubFor(t, proj, nil)
	for _, k := range []string{"P101__Online", "P102__Online"} {
		drv.set(k, true)
	}
	drv.set("P101.Fault", true)
	drv.set("P102.Fault", true)
	r := rig(t, proj, drv)
	r.step(3)
	r.want("both answering", []string{"P101.Fault", "P102.Fault"}, []string{"P101__Offline", "P102__Offline"})

	drv.set("P101__Online", false)
	r.step(2)
	r.want("P101 down 2s", []string{"P102.Fault"}, []string{"P101.Fault", "P101__Offline"})
	r.step(5)
	r.want("P101 down 7s", []string{"P101__Offline", "P102.Fault"}, []string{"P101.Fault", "P102__Offline"})

	drv.set("P101__Online", true)
	r.step(1)
	r.want("P101 back", []string{"P101.Fault", "P102.Fault"}, []string{"P101__Offline"})
	if rec, ok := r.eng.Lookup("P101__Offline"); !ok || rec.Priority != alarm.High || rec.Class != "comms" || rec.Equipment != "P101" || !rec.AckRequired || !rec.AutoClear || !rec.Shelvable {
		t.Errorf("P101__Offline %+v", rec)
	}
}

// A connection never heard from (its companion never delivered) is not
// known to answer: its comms-loss alarm raises.
func TestConnectionNeverHeardFromRaisesItsAlarm(t *testing.T) {
	proj := loadAlarmProject(t, ownWiring)
	drv := stubFor(t, proj, nil)
	drv.set("P102__Online", true)
	r := rig(t, proj, drv)
	r.step(8)
	r.want("P101 never answered", []string{"P101__Offline"}, []string{"P102__Offline"})
}

const multiWiring = `name: w
tasks: [{ program: main.st }]
wirings:
  - type: Skid
    params: { a: null, b: null }
    sources:
      a: { driver: modbus, endpoint: "{a}" }
      b: { driver: modbus, endpoint: "{b}" }
    members:
      FaultA: { from: a, table: coil, address: 0 }
      FaultB: { from: b, table: coil, address: 0 }
      Either: { expr: "FaultA OR FaultB" }
      OnlyA:  { expr: "NOT FaultA" }
      Note:   { expr: "OnlyA" }
    alarms:
      - { member: FaultA }
      - { member: Either }
      - { member: OnlyA }
      - { member: Note }
instances:
  - { name: S1, type: Skid, params: { a: 192.0.2.1, b: 192.0.2.2 }, offline-alarm: { b: { priority: low } } }
alarms: {}
`

// Several connections: each has its own comms-loss alarm, a from: alarm is
// held off by its own connection, and an expr: over both by the combined
// <Instance>__Online; an expr: over one connection by that one's.
func TestOneOfSeveralConnectionsDown(t *testing.T) {
	proj := loadAlarmProject(t, multiWiring)
	rt0, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := proj.AlarmDefs(rt0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range defs {
		// Note reads OnlyA reads FaultA: through the expression, connection a.
		want := map[string]string{"S1.FaultA": "S1_a__Online", "S1.Either": "S1__Online", "S1.OnlyA": "S1_a__Online", "S1.Note": "S1_a__Online"}[d.ID]
		if d.Enable != want {
			t.Errorf("%s enable %q, want %q", d.ID, d.Enable, want)
		}
	}

	if len(defs) != 4 {
		t.Fatalf("%d defs, want FaultA, Either, OnlyA and Note: %+v", len(defs), defs)
	}

	drv := stubFor(t, proj, nil)
	drv.set("S1_a__Online", true)
	drv.set("S1_b__Online", true)
	drv.set("S1.FaultA", false)
	drv.set("S1.FaultB", false)
	r0 := rig(t, proj, drv)
	r0.step(3)
	r0.want("FaultA clear", []string{"S1.OnlyA", "S1.Note"}, []string{"S1.FaultA", "S1.Either"})
	drv.set("S1_a__Online", false)
	r0.step(1)
	r0.want("a down", nil, []string{"S1.OnlyA", "S1.Note"})
	drv.set("S1_a__Online", true)

	proj = loadAlarmProject(t, multiWiring)
	drv = stubFor(t, proj, nil)
	drv.set("S1_a__Online", true)
	drv.set("S1_b__Online", true)
	drv.set("S1.FaultA", true)
	drv.set("S1.FaultB", false)
	r := rig(t, proj, drv)
	r.step(3)
	r.want("both answering", []string{"S1.FaultA", "S1.Either"}, []string{"S1_a__Offline", "S1_b__Offline", "S1.OnlyA"})

	drv.set("S1_b__Online", false)
	r.step(7)
	// b is down: the expr over both is held off, FaultA (a only) is not.
	r.want("b down", []string{"S1.FaultA", "S1_b__Offline"}, []string{"S1.Either", "S1_a__Offline"})
	if rec, ok := r.eng.Lookup("S1_b__Offline"); !ok || rec.Priority != alarm.Low || !strings.Contains(rec.Name, "S1 (source b): not answering (its alarms, and those over several of S1's connections, are suppressed") {
		t.Errorf("S1_b__Offline %+v, want the instance's low tuning", rec)
	}
	drv.set("S1_b__Online", true)
	r.step(1)
	r.want("b back", []string{"S1.FaultA", "S1.Either"}, []string{"S1_b__Offline"})
}

const sharedWiring = `name: w
tasks: [{ program: main.st }]
drivers:
  - { name: plant-ua, type: opcua-client, endpoint: "opc.tcp://192.0.2.50:4840" }
wirings:
  - type: Pump
    sources:
      ua: { driver: plant-ua, offline-alarm: { on-delay: 3s } }
    members:
      Fault: { from: ua, node: "ns=1;s={name}/Fault", namespace: "urn:test:plant" }
    alarms:
      - { member: Fault }
instances:
  - { name: P101, type: Pump }
  - { name: P102, type: Pump }
  - { name: P103, type: Pump }
alarms: {}
`

// A shared OPC UA session: one comms-loss alarm for every instance on it,
// tuned by the wiring's source, and each instance's alarm held off by the
// session's companion.
func TestSharedSessionDownRaisesOneAlarmForAllItsInstances(t *testing.T) {
	proj := loadAlarmProject(t, sharedWiring)
	drv := stubFor(t, proj, nil)
	drv.set("plant_ua__Online", true)
	for _, p := range []string{"P101", "P102", "P103"} {
		drv.set(p+".Fault", true)
	}
	r := rig(t, proj, drv)
	r.step(2)
	r.want("answering", []string{"P101.Fault", "P102.Fault", "P103.Fault"}, []string{"plant_ua__Offline"})

	drv.set("plant_ua__Online", false)
	r.step(4)
	r.want("down", []string{"plant_ua__Offline"}, []string{"P101.Fault", "P102.Fault", "P103.Fault"})
	n := 0
	for _, rec := range r.eng.Active() {
		if strings.HasSuffix(rec.ID, "__Offline") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d comms-loss alarms, want one for the session", n)
	}
	if rec, ok := r.eng.Lookup("plant_ua__Offline"); !ok || rec.Equipment != "plant-ua" || rec.OnDelay != 3*time.Second {
		t.Errorf("plant_ua__Offline %+v", rec)
	}
}

// Two wirings that tune one shared session differently are refused.
func TestSharedSessionTunedTwoWaysIsRefused(t *testing.T) {
	m := strings.Replace(sharedWiring, "instances:", `  - name: Other
    type: Pump
    sources:
      ua: { driver: plant-ua, offline-alarm: false }
    members:
      Fault: { from: ua, node: "ns=1;s={name}/Fault", namespace: "urn:test:plant" }
instances:`, 1)
	m = strings.Replace(m, "  - { name: P103, type: Pump }", "  - { name: P103, type: Pump, wiring: Other }", 1)
	m = strings.Replace(m, "  - type: Pump\n    sources:", "  - type: Pump\n    name: Main\n    sources:", 1)
	m = strings.Replace(m, "  - { name: P101, type: Pump }\n  - { name: P102, type: Pump }", "  - { name: P101, type: Pump, wiring: Main }\n  - { name: P102, type: Pump, wiring: Main }", 1)
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(m)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(alarmTypes)},
	}
	_, err := Load(fsys, "")
	if err == nil || !strings.Contains(err.Error(), "driver plant-ua: wirings Main and Other tune its shared session's offline-alarm differently") {
		t.Errorf("err %v", err)
	}
}

// An instance's offline-alarm: may not name a shared session, and false
// turns its own connection's alarm off (check says so).
func TestInstanceOfflineAlarm(t *testing.T) {
	m := strings.Replace(sharedWiring, "  - { name: P101, type: Pump }", "  - { name: P101, type: Pump, offline-alarm: { ua: false } }", 1)
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(m)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(alarmTypes)},
	}
	if _, err := Load(fsys, ""); err == nil || !strings.Contains(err.Error(), "instance P101: offline-alarm: ua is a shared OPC UA session (driver plant-ua)") {
		t.Errorf("err %v", err)
	}

	proj := loadAlarmProject(t, strings.Replace(ownWiring, "params: { endpoint: 192.0.2.1 } }", "params: { endpoint: 192.0.2.1 }, offline-alarm: false }", 1))
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	_, errs, warns, err := proj.CheckAlarms(rt)
	if err != nil || len(errs) != 0 {
		t.Fatalf("check: %v %v", errs, err)
	}
	if !strings.Contains(strings.Join(warns, "\n"), "instance P101: offline-alarm is off for P101") {
		t.Errorf("warnings %q", warns)
	}
	eng, err := proj.AlarmEngine(rt)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, ok := eng.Lookup("P101__Offline"); ok {
		t.Errorf("P101__Offline is turned off but exists")
	}
	if _, ok := eng.Lookup("P102__Offline"); !ok {
		t.Errorf("P102__Offline missing")
	}
}

// A comms-loss id another alarm has is refused by check and by the engine.
func TestCommsLossIDTakenIsRefused(t *testing.T) {
	proj := loadAlarmProject(t, strings.Replace(ownWiring, "alarms: {}\n", "tags:\n  - { name: Spare, role: state, type: BOOL }\nalarms:\n  defs:\n    - { id: P101__Offline, tag: Spare }\n", 1))
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := proj.CheckAlarms(rt); err == nil || !strings.Contains(err.Error(), `alarm "P101__Offline" is both`) {
		t.Errorf("check: %v", err)
	}
	if _, err := proj.AlarmEngine(rt); err == nil || !strings.Contains(err.Error(), `alarm "P101__Offline" is both`) {
		t.Errorf("engine: %v", err)
	}
}

// The input read: while one driver of several cannot read, the system alarm
// raises after 5 s; the healthy driver's values keep arriving (#1502), the
// failed driver's companion reads FALSE so its comms-loss alarm raises too,
// and both clear on the next good read.
func TestInputReadFailingRaisesTheSystemAlarm(t *testing.T) {
	proj := loadAlarmProject(t, ownWiring)
	a := stubFor(t, proj, func(n string) bool { return strings.HasPrefix(n, "P101") })
	b := stubFor(t, proj, func(n string) bool { return strings.HasPrefix(n, "P102") })
	a.set("P101__Online", true)
	a.set("P101.Running", true)
	b.set("P102__Online", true)
	multi, err := nio.NewMulti(nio.NamedDriver{Name: "a", Driver: a}, nio.NamedDriver{Name: "b", Driver: b})
	if err != nil {
		t.Fatal(err)
	}
	r := rig(t, proj, multi)
	r.step(3)
	r.want("reading", nil, []string{InputReadAlarmID})

	b.fail(errors.New("connection refused"))
	a.set("P101.Running", false) // the healthy child's new value is delivered
	r.step(3)
	r.want("failing 3s", nil, []string{InputReadAlarmID, "P102__Offline"})
	r.step(3)
	r.want("failing 6s", []string{InputReadAlarmID, "P102__Offline"}, []string{"P101__Offline"})
	if v, _ := r.rt.Tags().ReadPath("P101.Running"); v != false {
		t.Errorf("P101.Running %v, want the healthy driver's new reading (FALSE)", v)
	}
	if r.rt.Tags().Bool("P102__Online") {
		t.Error("P102__Online is TRUE while its driver cannot read")
	}
	rec, _ := r.eng.Lookup(InputReadAlarmID)
	if rec.Priority != alarm.High || rec.Class != "comms" || !strings.Contains(rec.Name, "held at their last reading") || !rec.AckRequired || !rec.AutoClear {
		t.Errorf("input-read alarm %+v", rec)
	}

	b.fail(nil)
	r.step(1)
	r.want("read again", nil, []string{InputReadAlarmID, "P102__Offline"})
}

// A runtime that has never read (fails active) raises it; one with no
// driver never does.
func TestInputReadAlarmFailsActiveAndNeedsADriver(t *testing.T) {
	proj := loadAlarmProject(t, ownWiring)
	drv := stubFor(t, proj, nil)
	drv.fail(errors.New("no route to host"))
	r := rig(t, proj, drv)
	r.step(7)
	r.want("never read", []string{InputReadAlarmID}, nil)

	proj2, err := Load(alarmFS(alarmTags+"alarms: {}\n", nil), "")
	if err != nil {
		t.Fatal(err)
	}
	proj2.Runtime.Driver = nil
	rt2, err := runtime.New(proj2.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt2.Scan()
	eng, err := proj2.AlarmEngine(rt2)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, ok := eng.Lookup(InputReadAlarmID); ok || rt2.InputReadFailing() {
		t.Errorf("a runtime with no driver has the input-read alarm (%v) or a failing read (%v)", ok, rt2.InputReadFailing())
	}
}

// An alarmed expr: that reads another instance's connection as well as its
// own has no one tag that says both answer: refused at load, naming them.
func TestAlarmedExprOverTwoInstancesConnectionsIsRefused(t *testing.T) {
	m := strings.Replace(ownWiring, "      Running: { from: drive, table: coil, address: 0 }\n", "      Running: { expr: \"Fault OR P102.Fault\" }\n", 1)
	m = strings.Replace(m, "      - { member: Hot, name: \"{desc} hot\" }\n", "      - { member: Hot }\n      - { member: Running }\n", 1)
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(m)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(alarmTypes)},
	}
	_, err := Load(fsys, "")
	if err == nil || !strings.Contains(err.Error(), "instance P101: the alarm on P101.Running: its expression reads the connections of more than one instance or device (P101__Online, P102__Online)") {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), "instance P102") {
		t.Errorf("P102's expression reads only its own connection, but is refused too: %v", err)
	}
}

// An expression over another instance's several connections is held by that
// instance's combined companion; one over a devices: row by the row's.
func TestExprEnablesAcrossInstancesAndDevices(t *testing.T) {
	m := strings.Replace(multiWiring, "instances:", `  - type: Pump
    members:
      Hot: { expr: "S1.Either" }
    alarms:
      - { member: Hot }
instances:
  - { name: P1, type: Pump }`, 1)
	proj := loadAlarmProject(t, m)
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := proj.AlarmDefs(rt)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, d := range defs {
		if d.ID == "P1.Hot" {
			found = true
			if d.Enable != "S1__Online" {
				t.Errorf("P1.Hot enable %q, want S1__Online", d.Enable)
			}
		}
	}
	if !found {
		t.Fatal("no P1.Hot")
	}

	prog, err := st.Parse(alarmTypes + "PROGRAM p\nEND_PROGRAM\n")
	if err != nil {
		t.Fatal(err)
	}
	types, err := st.Types(prog)
	if err != nil {
		t.Fatal(err)
	}
	set := func(expr string) *wirebind.Set {
		return &wirebind.Set{Instances: []*wirebind.Instance{{
			Name: "P1", Type: "Pump",
			Members: []wirebind.Member{{Path: "Fault", Kind: wiring.From, Source: "s"}, {Path: "Hot", Kind: wiring.Expr, Expr: expr}},
			Conns:   []wirebind.Conn{{Source: "s", ID: "P1"}},
			Alarms:  []wirebind.Alarm{{Member: "Hot"}},
		}}}
	}
	devs := []devbind.Device{{Name: "CHL"}}
	comp := func(c wirebind.Conn) string { return c.Online() }
	en, err := memberEnables(set("CHL.Trip"), types, devs, comp)
	if err != nil || en[ir.NameKey("P1.Hot")] != "CHL__Online" {
		t.Errorf("over a device: %v %v, want CHL__Online", en, err)
	}
	if _, err := memberEnables(set("Fault OR CHL.Trip"), types, devs, comp); err == nil || !strings.Contains(err.Error(), "(CHL__Online, P1__Online)") {
		t.Errorf("over a device and its own connection: %v, want refused", err)
	}
}

const mixedWiring = `name: w
tasks: [{ program: main.st }]
drivers:
  - { name: plant-ua, type: opcua-client, endpoint: "opc.tcp://192.0.2.50:4840" }
wirings:
  - type: Pump
    sources:
      ua: { driver: plant-ua, offline-alarm: false }
      drive: { driver: modbus, endpoint: 192.0.2.1 }
    members:
      Fault:   { from: ua, node: "ns=1;s={name}/Fault", namespace: "urn:test:plant" }
      Running: { from: drive, table: coil, address: 0 }
instances:
  - { name: P101, type: Pump, offline-alarm: { priority: low } }
alarms:
  tuning: tuning.yaml
`

// A shared source's false removes the session's alarm (check says so, and
// an overlay row for it is a warning); an instance's whole-instance tuning
// reaches only the connection it owns.
func TestSharedOffAndMixedInstanceTuning(t *testing.T) {
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(mixedWiring)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(alarmTypes)},
		"tuning.yaml":   {Data: []byte("tuning:\n  - { id: plant_ua__Offline, on-delay: 20s, why: \"the server restarts slowly after an update\" }\n")},
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	_, errs, warns, err := proj.CheckAlarms(rt)
	if err != nil || len(errs) != 0 {
		t.Fatalf("check: %v %v", errs, err)
	}
	w := strings.Join(warns, "\n")
	if !strings.Contains(w, "driver plant-ua: offline-alarm is off") || !strings.Contains(w, "plant_ua__Offline is turned off in the wiring") {
		t.Errorf("warnings %q", warns)
	}
	eng, err := proj.AlarmEngine(rt)
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, ok := eng.Lookup("plant_ua__Offline"); ok {
		t.Error("plant_ua__Offline is turned off but exists")
	}
	if rec, ok := eng.Lookup("P101_drive__Offline"); !ok || rec.Priority != alarm.Low {
		t.Errorf("P101_drive__Offline %+v (%v), want the instance's low tuning", rec, ok)
	}
}

// An empty offline-alarm (a value deleted) is refused, never read as false;
// so is one on an instance that owns no connection.
func TestEmptyOrOrphanOfflineAlarmIsRefused(t *testing.T) {
	for name, tc := range map[string]struct{ from, to, want string }{
		"null on a source":        {"ua: { driver: plant-ua, offline-alarm: false }", "ua: { driver: plant-ua, offline-alarm: }", "an alarm tuning is empty: write false"},
		"empty on a source":       {"ua: { driver: plant-ua, offline-alarm: false }", "ua: { driver: plant-ua, offline-alarm: {} }", "offline-alarm is empty"},
		"null by source":          {"offline-alarm: { priority: low }", "offline-alarm: { drive: }", "an alarm tuning is empty: write false"},
		"empty on an instance":    {"offline-alarm: { priority: low }", "offline-alarm: {}", "offline-alarm is empty"},
		"an instance owning none": {"      Running: { from: drive, table: coil, address: 0 }\n", "", "instance P101: offline-alarm: tunes the connections the instance owns, and it owns none"},
	} {
		m := strings.Replace(mixedWiring, tc.from, tc.to, 1)
		fsys := fstest.MapFS{
			"nautilus.yaml": {Data: []byte(m)},
			"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
			"types.st":      {Data: []byte(alarmTypes)},
			"tuning.yaml":   {Data: []byte("tuning: []\n")},
		}
		if _, err := Load(fsys, ""); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
}

// An overlay row for an own connection's comms-loss alarm the instance
// turned off is a warning, not an error.
func TestOverlayRowForATurnedOffConnectionWarns(t *testing.T) {
	m := strings.Replace(ownWiring, "params: { endpoint: 192.0.2.1 } }", "params: { endpoint: 192.0.2.1 }, offline-alarm: false }", 1)
	m = strings.Replace(m, "alarms: {}\n", "alarms:\n  tuning: tuning.yaml\n", 1)
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(m)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(alarmTypes)},
		"tuning.yaml":   {Data: []byte("tuning:\n  - { id: P101__Offline, on-delay: 20s, why: \"the drive is slow to come up after a power cycle\" }\n")},
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	_, errs, warns, err := proj.CheckAlarms(rt)
	if err != nil || len(errs) != 0 || !strings.Contains(strings.Join(warns, "\n"), "P101__Offline is turned off in the wiring") {
		t.Errorf("errs %v warns %v err %v", errs, warns, err)
	}
}

// Two shared sessions read by two instances, one of which also owns a
// device: an expression of the other over both sessions is held by its own
// __Online, never by the wider instance's (whose device it does not read).
func TestExprOverSharedSessionsPrefersItsOwnInstance(t *testing.T) {
	proj := loadAlarmProject(t, `name: w
tasks: [{ program: main.st }]
drivers:
  - { name: ua-x, type: opcua-client, endpoint: "opc.tcp://192.0.2.50:4840" }
  - { name: ua-y, type: opcua-client, endpoint: "opc.tcp://192.0.2.51:4840" }
wirings:
  - type: Pump
    sources:
      x: { driver: ua-x }
      y: { driver: ua-y }
      c: { driver: modbus, endpoint: 192.0.2.1 }
    members:
      Running: { from: x, node: "ns=1;s={name}/A", namespace: "urn:test:plant" }
      Fault:   { from: y, node: "ns=1;s={name}/B", namespace: "urn:test:plant" }
      Hot:     { from: c, table: coil, address: 0 }
  - type: Skid
    sources:
      x: { driver: ua-x }
      y: { driver: ua-y }
    members:
      FaultA: { from: x, node: "ns=1;s={name}/A", namespace: "urn:test:plant" }
      FaultB: { from: y, node: "ns=1;s={name}/B", namespace: "urn:test:plant" }
      Either: { expr: "FaultA OR FaultB" }
    alarms:
      - { member: Either }
instances:
  - { name: A1, type: Pump }
  - { name: B1, type: Skid }
alarms: {}
`)
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := proj.AlarmDefs(rt)
	if err != nil {
		t.Fatal(err)
	}
	if len(defs) != 1 || defs[0].ID != "B1.Either" || defs[0].Enable != "B1__Online" {
		t.Errorf("defs %+v, want B1.Either enabled by B1__Online", defs)
	}

	// Another instance's expression over exactly the narrow instance's
	// sessions takes the narrow one's __Online over the wider one's.
	set := &wirebind.Set{Instances: []*wirebind.Instance{
		{Name: "A1", Conns: []wirebind.Conn{{Source: "x", Shared: true, Driver: "x"}, {Source: "y", Shared: true, Driver: "y"}, {Source: "c", ID: "A1_c"}}},
		{Name: "B1", Conns: []wirebind.Conn{{Source: "x", Shared: true, Driver: "x"}, {Source: "y", Shared: true, Driver: "y"}},
			Members: []wirebind.Member{{Path: "FaultA", Kind: wiring.From, Source: "x"}, {Path: "FaultB", Kind: wiring.From, Source: "y"}}},
		{Name: "P1", Type: "Pump", Members: []wirebind.Member{{Path: "Hot", Kind: wiring.Expr, Expr: "B1.FaultA OR B1.FaultB"}}, Alarms: []wirebind.Alarm{{Member: "Hot"}}},
	}}
	comp := func(c wirebind.Conn) string {
		if c.Shared {
			return c.Driver + "__Online"
		}
		return c.Online()
	}
	prog, _ := st.Parse(alarmTypes + "PROGRAM p\nEND_PROGRAM\n")
	types, _ := st.Types(prog)
	en, err := memberEnables(set, types, nil, comp)
	if err != nil || en[ir.NameKey("P1.Hot")] != "B1__Online" {
		t.Errorf("P1.Hot enable %q (%v), want B1__Online", en[ir.NameKey("P1.Hot")], err)
	}

	// No instance is exactly those sessions: the expression's own instance,
	// which also owns a device, holds it by a subset companion over just
	// those two (#1458 slice 9d), never by the wider instance declared
	// before it, nor by its own whole __Online (which d would hold off).
	set.Instances[1].Conns = append(set.Instances[1].Conns, wirebind.Conn{Source: "d", ID: "B1_d"})
	set.Instances[1].Members = append(set.Instances[1].Members, wirebind.Member{Path: "Either", Kind: wiring.Expr, Expr: "FaultA OR FaultB"})
	set.Instances[1].Type = "Skid"
	set.Instances[1].Alarms = []wirebind.Alarm{{Member: "Either"}}
	en, err = memberEnables(set, types, nil, comp)
	if err != nil || en[ir.NameKey("B1.Either")] != "B1_x_y__Online" {
		t.Errorf("B1.Either enable %q (%v), want its own subset companion B1_x_y__Online", en[ir.NameKey("B1.Either")], err)
	}
}
