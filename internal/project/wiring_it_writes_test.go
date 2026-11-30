//go:build !js

package project

import (
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/hw"
	"github.com/joyautomation/nautilus/redfish"
	"github.com/joyautomation/nautilus/redfish/mockup"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/snmp"
)

// IT-hardware commands as wiring members (#1458 slice 15b), end to end
// through the real drivers against their simulators: a to: member names a
// manifest write (write:), and the driver sends it under the member's key.
// An action (a Redfish reset) is an event: member, sent once per press; a
// setting (an SNMP ifAdminStatus) a level, sent on change.

const rfWritesManifest = `sources:
  - id: NODE1
    host: %s
    user: admin
    password-env: RF_WRITES_PASSWORD
    interval: 30ms
    stale-after: 400ms
    timeout: 1s
tags:
  - name: NODE1
    type: Server
    source: NODE1
    resource: /redfish/v1/Systems/1
    members:
      Online: {path: Id, exists: true}
      PowerOn: {path: PowerState, eq: "On"}
%s`

const rfPowerWrites = `writes:
  - name: NODE1_PowerCmd
    tag: NODE1
    member: PowerOn
    target: /redfish/v1/Systems/1/Actions/ComputerSystem.Reset
  - name: NODE1_Spare
    tag: NODE1
    member: PowerOn
    target: /redfish/v1/Systems/1/Actions/ComputerSystem.Reset
`

const rfNodeTypes = `TYPE NodeCmd : STRUCT
  Restart : BOOL;
  ForceOff : BOOL;
END_STRUCT; END_TYPE
TYPE Node : STRUCT EXTENDS Server
  Cmd : NodeCmd;
END_STRUCT; END_TYPE
`

const rfNodeWiring = `drivers:
  - { name: bmc, type: redfish, manifest: redfish_manifest.yaml }
tags:
  - { name: Demand, role: setpoint, type: BOOL, init: false }
  - { name: Both, role: setpoint, type: BOOL, init: false }
wirings:
  - type: Node
    sources: { b: { driver: bmc } }
    fill: { from: b, tag: NODE1 }
    members:
      Cmd.Restart:  { to: b, write: NODE1_PowerCmd, value: 4, event: true, readback: PowerOn }
      Cmd.ForceOff: { to: b, write: NODE1_PowerCmd, value: 3, event: true }
instances:
  - { name: Node1, type: Node }
`

const rfNodeProgram = `PROGRAM Main
Node1.Cmd.Restart := Demand OR Both;
Node1.Cmd.ForceOff := Both;
END_PROGRAM
`

// itRedfishProject is the Node project against a fresh mockup BMC, with
// the given yaml, program and manifest writes.
func itRedfishProject(t *testing.T, yaml, program, writes string) (fstest.MapFS, *mockup.Server) {
	t.Helper()
	tree, err := mockup.LoadDir("../../redfish/testdata/subsystem-1u")
	if err != nil {
		t.Fatal(err)
	}
	srv := mockup.New(tree, mockup.Options{Auth: mockup.AuthSession, User: "admin", Password: "pw"})
	if err := srv.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	t.Setenv("RF_WRITES_PASSWORD", "pw")
	types, err := hw.TypesST("redfish")
	if err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{
		"nautilus.yaml":         {Data: []byte("name: w\ntasks: [{ program: main.st, scan: 20ms }]\n" + yaml)},
		"main.st":               {Data: []byte(program)},
		"hw_types.st":           {Data: types},
		"types.st":              {Data: []byte(rfNodeTypes)},
		"redfish_manifest.yaml": {Data: []byte(fmt.Sprintf(rfWritesManifest, srv.URL(), writes))},
	}, srv
}

// resets lists the ResetTypes the mockup was posted, in order.
func resets(srv *mockup.Server) string {
	var out []string
	for _, a := range srv.Actions() {
		out = append(out, fmt.Sprint(a.Body["ResetType"]))
	}
	return strings.Join(out, ",")
}

// holdsResets waits for want, then long enough for a stray post to show.
func holdsResets(t *testing.T, srv *mockup.Server, want string) {
	t.Helper()
	eventually(t, "resets "+want, func() bool { return resets(srv) == want })
	time.Sleep(300 * time.Millisecond)
	if got := resets(srv); got != want {
		t.Fatalf("resets %q, want %q", got, want)
	}
}

func startRedfishNode(t *testing.T, fsys fstest.MapFS, lead runtime.Coordinator) (*Project, *runtime.Runtime) {
	t.Helper()
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	if lead != nil {
		proj.Runtime.Coordinator = lead
	}
	rt := startWired(t, proj)
	eventually(t, "the BMC answers", func() bool { return rt.Tags().Bool("NODE1__Online") })
	pastFirstScans(t, rt)
	return proj, rt
}

func set(t *testing.T, rt *runtime.Runtime, tag string, v any) {
	t.Helper()
	if err := rt.Tags().SetPath(tag, v); err != nil {
		t.Fatal(err)
	}
}

// A reset fires once per press: held for many scans it is not sent again,
// its release sends nothing, and the next press sends it again. The driver
// sends it under the member's key, and the member's value: picks the reset.
func TestITRedfishResetFiresOncePerPress(t *testing.T) {
	fsys, srv := itRedfishProject(t, rfNodeWiring, rfNodeProgram, rfPowerWrites)
	proj, rt := startRedfishNode(t, fsys, nil)
	set(t, rt, "Demand", true)
	holdsResets(t, srv, "GracefulRestart")
	set(t, rt, "Demand", false)
	holdsResets(t, srv, "GracefulRestart")
	set(t, rt, "Demand", true)
	holdsResets(t, srv, "GracefulRestart,GracefulRestart")
	if h := proj.Runtime.Driver.(*redfish.Driver).Health(); h.Writes != 2 || h.Conflicts != 0 {
		t.Fatalf("health: writes %d conflicts %d", h.Writes, h.Conflicts)
	}
}

// CONDITION 1: two actions of one write pressed in the same scan send
// nothing (no winner is picked), and the conflict is counted and named.
func TestITRedfishTwoActionsInOneScanSendNothing(t *testing.T) {
	fsys, srv := itRedfishProject(t, rfNodeWiring, rfNodeProgram, rfPowerWrites)
	proj, rt := startRedfishNode(t, fsys, nil)
	drv := proj.Runtime.Driver.(*redfish.Driver)
	set(t, rt, "Both", true)
	eventually(t, "the conflict is counted", func() bool { return drv.Health().Conflicts == 1 })
	holdsResets(t, srv, "")
	if row := drv.Health().Sources[0].LastWriteError; !strings.Contains(row, "Node1.Cmd.ForceOff and Node1.Cmd.Restart rose in the same scan") {
		t.Fatalf("row %q", row)
	}
	set(t, rt, "Both", false)
	pastFirstScans(t, rt) // released first: a press in the same scan is no edge
	set(t, rt, "Demand", true)
	holdsResets(t, srv, "GracefulRestart")
}

// A press held while the write gate is shut, or while this controller
// stands by, is never sent when the gate reopens or it takes over: only a
// press made after goes out.
func TestITRedfishResetNeverOnReopenOrTakeover(t *testing.T) {
	for _, how := range []string{"gate", "takeover"} {
		t.Run(how, func(t *testing.T) {
			fsys, srv := itRedfishProject(t, rfNodeWiring, rfNodeProgram, rfPowerWrites)
			proj, err := Load(fsys, "")
			if err != nil {
				t.Fatal(err)
			}
			lead := &flipLead{}
			lead.lead.Store(how != "takeover")
			proj.Runtime.Coordinator = lead
			var open atomic.Bool
			open.Store(how != "gate")
			proj.Runtime.Driver.(*redfish.Driver).SetWriteGate(open.Load)
			rt := startWired(t, proj)
			eventually(t, "the BMC answers", func() bool { return proj.Runtime.Driver.(*redfish.Driver).Health().Sources[0].Fresh })
			if how == "gate" {
				pastFirstScans(t, rt) // a standby runs no scans
			}
			set(t, rt, "Demand", true)
			time.Sleep(200 * time.Millisecond)
			lead.lead.Store(true)
			open.Store(true)
			pastFirstScans(t, rt)
			holdsResets(t, srv, "")
			// Another member moving re-hands the whole push, the held press
			// in it: still not sent; the other's own press is.
			if err := rt.Tags().Force("Node1.Cmd.ForceOff", true); err != nil {
				t.Fatal(err)
			}
			holdsResets(t, srv, "ForceOff")
			rt.Tags().Unforce("Node1.Cmd.ForceOff")
			// ...and on the re-hands after it, the press still held.
			pastFirstScans(t, rt)
			holdsResets(t, srv, "ForceOff")
			set(t, rt, "Demand", false)
			pastFirstScans(t, rt)
			set(t, rt, "Demand", true)
			holdsResets(t, srv, "ForceOff,GracefulRestart")
		})
	}
}

// The force rules (#1537) hold for an action member: a forced press is sent
// once and never re-fires while held; its release sends nothing; a member
// pressed by the program, forced FALSE and released is not pressed again.
func TestITRedfishResetForceRules(t *testing.T) {
	fsys, srv := itRedfishProject(t, rfNodeWiring, rfNodeProgram, rfPowerWrites)
	_, rt := startRedfishNode(t, fsys, nil)
	if err := rt.Tags().Force("Node1.Cmd.Restart", true); err != nil {
		t.Fatal(err)
	}
	holdsResets(t, srv, "GracefulRestart")
	rt.Tags().Unforce("Node1.Cmd.Restart")
	holdsResets(t, srv, "GracefulRestart")

	set(t, rt, "Demand", true)
	holdsResets(t, srv, "GracefulRestart,GracefulRestart")
	if err := rt.Tags().Force("Node1.Cmd.Restart", false); err != nil {
		t.Fatal(err)
	}
	pastFirstScans(t, rt)
	rt.Tags().Unforce("Node1.Cmd.Restart") // own TRUE over a forced FALSE: re-baselined, not pressed
	holdsResets(t, srv, "GracefulRestart,GracefulRestart")
}

// The lead's ruling on 15b: a write a member claims is the member's alone.
// Its scalar command tag is bound to nothing, so a write to it sends
// nothing, and naut check says so and names the member. A write no member
// claims is still its scalar, as in tags mode.
func TestITClaimedScalarSendsNothing(t *testing.T) {
	both := "  - { name: Both, role: setpoint, type: BOOL, init: false }\n"
	yaml := strings.Replace(rfNodeWiring, both, both+
		"  - { name: NODE1_PowerCmd, role: output, type: INT, init: 0 }\n"+
		"  - { name: NODE1_Spare, role: output, type: INT, init: 0 }\n"+
		"  - { name: Old, role: setpoint, type: INT, init: 0 }\n"+
		"  - { name: Spare, role: setpoint, type: INT, init: 0 }\n", 1)
	program := strings.Replace(rfNodeProgram, "END_PROGRAM", "NODE1_PowerCmd := Old;\nNODE1_Spare := Spare;\nEND_PROGRAM", 1)
	fsys, srv := itRedfishProject(t, yaml, program, rfPowerWrites)
	proj, rt := startRedfishNode(t, fsys, nil)
	ws := strings.Join(proj.WiringWarnings(), "\n")
	if !strings.Contains(ws, "tag NODE1_PowerCmd: struct wiring took its manifest write over (Node1.Cmd.ForceOff, Node1.Cmd.Restart)") ||
		!strings.Contains(ws, "write Node1.Cmd.ForceOff or Node1.Cmd.Restart instead") {
		t.Fatalf("warnings:\n%s", ws)
	}
	if strings.Contains(ws, "NODE1_Spare") {
		t.Fatalf("an unclaimed write was warned of:\n%s", ws)
	}
	set(t, rt, "Old", int64(4))
	holdsResets(t, srv, "")
	set(t, rt, "Spare", int64(1))
	holdsResets(t, srv, "On")
}

// SNMP: a setting (kind: setting, ifAdminStatus) is a level, sent on
// change and once however many scans assign it; an action (the default)
// sends its press once and its release never, even with a set: entry for
// FALSE.
func TestITSNMPSettingAndAction(t *testing.T) {
	yaml := `drivers:
  - { name: net, type: snmp, manifest: snmp_manifest.yaml }
tags:
  - { name: Want, role: setpoint, type: BOOL, init: true }
  - { name: Kick, role: setpoint, type: BOOL, init: false }
wirings:
  - type: Port
    sources: { sw: { driver: net } }
    fill: { from: sw, tag: SW1_Port01 }
    members:
      Cmd.AdminUp: { to: sw, write: SW1_Port01_Admin, readback: AdminUp }
      Cmd.Bounce:  { to: sw, write: SW1_Port01_Bounce, event: true }
instances:
  - { name: Uplink, type: Port }
`
	fsys, ag := itSNMPProject(t, yaml)
	fsys["types.st"] = &fstest.MapFile{Data: []byte("TYPE PortCmd : STRUCT\n  AdminUp : BOOL;\n  Bounce : BOOL;\nEND_STRUCT; END_TYPE\nTYPE Port : STRUCT EXTENDS SwitchPort\n  Cmd : PortCmd;\nEND_STRUCT; END_TYPE\n")}
	fsys["main.st"] = &fstest.MapFile{Data: []byte("PROGRAM Main\nUplink.Cmd.AdminUp := Want;\nUplink.Cmd.Bounce := Kick;\nEND_PROGRAM\n")}
	fsys["snmp_manifest.yaml"].Data = append(fsys["snmp_manifest.yaml"].Data, []byte(`writes:
  - { name: SW1_Port01_Admin, tag: SW1_Port01, member: AdminUp, oid: .1.3.6.1.2.1.2.2.1.7.1, set: {true: 1, false: 2}, kind: setting }
  - { name: SW1_Port01_Bounce, tag: SW1_Port01, member: AdminUp, oid: .1.3.6.1.2.1.2.2.1.7.1, set: {true: 3, false: 2} }
`)...)
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	sets := func() string {
		var out []string
		for _, v := range ag.Sets() {
			out = append(out, fmt.Sprint(v.Int))
		}
		return strings.Join(out, ",")
	}
	holds := func(want string) {
		t.Helper()
		eventually(t, "sets "+want, func() bool { return sets() == want })
		time.Sleep(300 * time.Millisecond)
		if got := sets(); got != want {
			t.Fatalf("sets %q, want %q", got, want)
		}
	}
	holds("1") // the program assigns TRUE every scan: one SET
	set(t, rt, "Want", false)
	holds("1,2")
	set(t, rt, "Kick", true)
	holds("1,2,3")
	set(t, rt, "Kick", false) // the release: nothing, though set: has false
	holds("1,2,3")
	if h := proj.Runtime.Driver.(*snmp.Driver).Health(); h.Conflicts != 0 {
		t.Fatalf("conflicts %d", h.Conflicts)
	}
}

// What an IT-hardware command refuses, each naming the fix. R1: a member
// never widens what the manifest lets the project write.
func TestITWriteRefusals(t *testing.T) {
	member := func(m string) string {
		return strings.Replace(rfNodeWiring, "      Cmd.Restart:  { to: b, write: NODE1_PowerCmd, value: 4, event: true, readback: PowerOn }\n      Cmd.ForceOff: { to: b, write: NODE1_PowerCmd, value: 3, event: true }\n", m, 1)
	}
	cases := map[string]struct{ yaml, writes, want string }{
		"not in writes":  {member("      Cmd.Restart: { to: b, write: NODE1_Reboot, value: 4, event: true }\n"), rfPowerWrites, "write NODE1_Reboot is not in the writes: of the manifest of drivers: bmc (it has NODE1_PowerCmd, NODE1_Spare)"},
		"writes off":     {member("      Cmd.Restart: { to: b, write: NODE1_PowerCmd, value: 4, event: true }\n"), "", "the manifest of drivers: bmc declares no writes: (writes are off until a person adds one, in a reviewed diff): add NODE1_PowerCmd to its writes:"},
		"no event":       {member("      Cmd.Restart: { to: b, write: NODE1_PowerCmd, value: 4 }\n"), rfPowerWrites, "write NODE1_PowerCmd is an action (a ComputerSystem.Reset): make the member a BOOL with event: true"},
		"no value":       {member("      Cmd.Restart: { to: b, write: NODE1_PowerCmd, event: true }\n"), rfPowerWrites, "give value: the reset it sends"},
		"bad value":      {member("      Cmd.Restart: { to: b, write: NODE1_PowerCmd, value: 7, event: true }\n"), rfPowerWrites, "value: 7: a reset is 1 On"},
		"value clash":    {member("      Cmd.Restart: { to: b, write: NODE1_PowerCmd, value: 4, event: true }\n"), strings.Replace(rfPowerWrites, "    target: /redfish/v1/Systems/1/Actions/ComputerSystem.Reset\n  - name: NODE1_Spare", "    target: /redfish/v1/Systems/1/Actions/ComputerSystem.Reset\n    value: 3\n  - name: NODE1_Spare", 1), "value: 4, and write NODE1_PowerCmd fixes value: 3 in the manifest: give one"},
		"same value":     {member("      Cmd.Restart:  { to: b, write: NODE1_PowerCmd, value: 4, event: true }\n      Cmd.ForceOff: { to: b, write: NODE1_PowerCmd, value: 4, event: true }\n"), rfPowerWrites, "already sends write NODE1_PowerCmd with value 4: one member per write and value"},
		"extra key":      {member("      Cmd.Restart: { to: b, write: NODE1_PowerCmd, value: 4, event: true, target: /x }\n"), rfPowerWrites, "target: is no key of an IT-hardware command"},
		"address map":    {member("      Cmd.Restart: { to: b, write: { target: /x }, value: 4, event: true }\n"), rfPowerWrites, "names one of the manifest's writes: (write: <name>)"},
		"another tag":    {member("      Cmd.Restart: { to: b, write: NODE1_PowerCmd, value: 4, event: true }\n"), strings.Replace(rfPowerWrites, "tag: NODE1\n", "tag: NODE2\n", 1), "write NODE1_PowerCmd acts on tag NODE2, and the instance fills NODE1"},
		"kind setting":   {rfNodeWiring, strings.Replace(rfPowerWrites, "    member: PowerOn\n", "    member: PowerOn\n    kind: setting\n", 1), "kind: setting: a ComputerSystem.Reset is an action"},
		"from outside":   {member("      Cmd.Restart: { from: b }\n"), rfPowerWrites, "outside the fill"},
		"to: not a fill": {strings.Replace(member("      Cmd.Restart: { to: c, write: NODE1_PowerCmd, value: 4, event: true }\n"), "sources: { b: { driver: bmc } }", "sources: { b: { driver: bmc }, c: { driver: bmc } }", 1), rfPowerWrites, "which the instance does not fill from"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if name == "another tag" {
				c.writes = strings.Replace(rfPowerWrites, "  - name: NODE1_PowerCmd\n    tag: NODE1\n", "  - name: NODE1_PowerCmd\n    tag: NODE2\n", 1)
			}
			fsys, _ := itRedfishProject(t, c.yaml, rfNodeProgram, c.writes)
			if name == "another tag" {
				f := fsys["redfish_manifest.yaml"]
				f.Data = []byte(strings.Replace(string(f.Data), "tags:\n", "tags:\n  - name: NODE2\n    type: Server\n    source: NODE1\n    resource: /redfish/v1/Systems/1\n    members:\n      PowerOn: {path: PowerState, eq: \"On\"}\n", 1))
			}
			_, err := Load(fsys, "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
}

// SNMP's own refusals: a setting with event:, an action without it, a
// value: on a setting or outside set:, a BOOL setting without true: and
// false:, and a to: on a Prometheus exporter.
func TestITSNMPWriteRefusals(t *testing.T) {
	writes := `writes:
  - { name: SW1_Port01_Admin, tag: SW1_Port01, member: AdminUp, oid: .1.3.6.1.2.1.2.2.1.7.1, set: {true: 1, false: 2}, kind: setting }
  - { name: SW1_Port01_Bounce, tag: SW1_Port01, member: AdminUp, oid: .1.3.6.1.2.1.2.2.1.7.1, set: {true: 3, false: 2, 7: 3} }
  - { name: SW1_Port01_Half, tag: SW1_Port01, member: AdminUp, oid: .1.3.6.1.2.1.2.2.1.7.1, set: {true: 1}, kind: setting }
  - { name: SW1_Port01_Pvid, tag: SW1_Port01, member: Pvid, oid: .1.3.6.1.2.1.17.7.1.4.5.1.1.1 }
`
	cases := map[string]struct{ member, want string }{
		"setting event":       {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Admin, event: true }", "write SW1_Port01_Admin is a setting (kind: setting), a level the device holds: drop event:"},
		"action level":        {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Bounce }", "write SW1_Port01_Bounce is an action (kind: action, the SNMP default)"},
		"setting value":       {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Admin, value: 1 }", "value: on a setting"},
		"value outside":       {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Bounce, value: 9, event: true }", "value: 9 has no entry in write SW1_Port01_Bounce's set: (7, false, true)"},
		"bool half set":       {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Half }", "is a BOOL, and write SW1_Port01_Half's set: does not name both true: and false:"},
		"same write":          {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Admin }\n      Cmd.Again: { to: sw, write: SW1_Port01_Admin }", "already sends write SW1_Port01_Admin: one member per write and value"},
		"press sends nothing": {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Pvid, event: true }", "write SW1_Port01_Pvid has no set:, so a press has no integer to send: give value:"},
		"setting type":        {"Cmd.Level: { to: sw, write: SW1_Port01_Admin }", "is INT, and write SW1_Port01_Admin acts on a BOOL member of the tag: make the member a BOOL"},
		"same wire value":     {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Bounce, event: true }\n      Cmd.Again: { to: sw, write: SW1_Port01_Bounce, value: 7, event: true }", "already sends write SW1_Port01_Bounce with value 3: one member per write and value"},
		"kind misspelt":       {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Admin }", `kind: is action or setting, not "level"`},
		"modbus write":        {"Cmd.AdminUp: { to: mb, write: X, table: coil, address: 1 }", `write: on a to: member names an IT-hardware manifest write (snmp, redfish); a modbus command takes its address keys directly`},
		"read on a to:":       {"Cmd.AdminUp: { to: sw, write: SW1_Port01_Admin, read: X }", "read: and write: give a both: member"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			yaml := "drivers:\n  - { name: net, type: snmp, manifest: snmp_manifest.yaml }\n  - { type: modbus }\nwirings:\n  - type: Port\n    sources: { sw: { driver: net }, mb: { driver: modbus, endpoint: \"127.0.0.1:1\", unit-id: 1 } }\n    fill: { from: sw, tag: SW1_Port01 }\n    members:\n      " + c.member + "\ninstances:\n  - { name: Uplink, type: Port }\n"
			fsys, _ := itSNMPProject(t, yaml)
			fsys["types.st"] = &fstest.MapFile{Data: []byte("TYPE PortCmd : STRUCT\n  AdminUp : BOOL;\n  Again : BOOL;\n  Level : INT;\nEND_STRUCT; END_TYPE\nTYPE Port : STRUCT EXTENDS SwitchPort\n  Cmd : PortCmd;\nEND_STRUCT; END_TYPE\n")}
			w := writes
			if name == "kind misspelt" {
				w = strings.Replace(w, "kind: setting }", "kind: level }", 1)
			}
			fsys["snmp_manifest.yaml"].Data = append(fsys["snmp_manifest.yaml"].Data, []byte(w)...)
			_, err := Load(fsys, "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
}
