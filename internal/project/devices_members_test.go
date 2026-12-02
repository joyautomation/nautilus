package project

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/devbind"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/modbus/slave"
	"github.com/joyautomation/nautilus/runtime"
)

// Slice 10 of #1458 (docs/design/one-struct-model.md §12): a devices: row
// is a TYPE, a wiring and an instance. The acceptance rule: a profile
// project's struct, alarms and writes are the same before and after
// `device-commands: members`, apart from the names of the commands.

func relay16(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../devprofile/profiles/waveshare-relay-16ch.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// membersObservation is what a mode shows of a running project.
type membersObservation struct {
	conv   map[string]string // CONV's struct, member by member
	relay  map[string]string
	alarms []string // the alarm defs and system alarms, one line each
	// written is what the drive and the board hold after the program wrote
	// its commands.
	written map[string]string
	// tags are the project's tags by name, with their role and type: the
	// instances, companions and (in tags mode) the command tags.
	tags map[string]string
	// connections are the driver's connections: two rows on one gateway
	// (one host:port, two unit ids) are exactly as many in either mode, so
	// migrating never raises what a gateway that allows a few must carry.
	connections []string
}

// runDevicesMode loads the same project in one mode, runs it against Modbus
// slaves standing in for the drive and the relay board, and reports what it
// shows. cmd spells a command's name in the mode.
func runDevicesMode(t *testing.T, mode string) membersObservation {
	t.Helper()
	srv := slave.NewServer("", nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	drive := srv.Unit(1)
	drive.SetHolding(3, 0x0227|0x0008) // status word: READY …, bit 3 set (tripped), bit 4 clear
	drive.SetHolding(103, 125)         // 12.5 A
	board := srv.Unit(2)

	cmd := func(dev, pt string) string { return dev + "_" + pt }
	key := ""
	if mode == "members" {
		cmd = func(dev, pt string) string { return dev + ".Cmd." + pt }
		key = "device-commands: members\n"
	}
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: d
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
alarms: {}
` + key + `devices:
  - { name: CONV, profile: abb-acs355-fmbt21, endpoint: "` + srv.Addr() + `", desc: Conveyor drive }
  - { name: RELAY, profile: waveshare-relay-16ch, endpoint: "` + srv.Addr() + `", unit-id: 2, points: [Relay1] }
tags:
  - { name: Word, role: setpoint, type: WORD, init: 0 }
  - { name: On,   role: setpoint, type: BOOL, init: false }
`)},
		"main.st": {Data: []byte(fmt.Sprintf(`PROGRAM Main
%s := Word;
%s := On;
END_PROGRAM
`, cmd("CONV", "ControlWord"), cmd("RELAY", "Relay1")))},
		"profiles/abb-acs355-fmbt21.yaml":    {Data: acs355(t)},
		"profiles/abb-drives.st":             {Data: []byte("(* the simulator; not the controller's *)\n")},
		"profiles/waveshare-relay-16ch.yaml": {Data: relay16(t)},
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
	obs := membersObservation{written: map[string]string{}, tags: map[string]string{}}
	for _, td := range proj.Runtime.Tags {
		obs.tags[td.Name] = fmt.Sprintf("%v %s", td.Role, td.Type)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	drv := proj.Runtime.Driver
	drv.(interface{ Start(context.Context) }).Start(ctx)
	go func() { rt.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		drv.(interface{ Stop() }).Stop()
	})

	for _, c := range drv.(nio.ConnectionReporter).Connections() {
		obs.connections = append(obs.connections, c.ID)
	}
	sort.Strings(obs.connections)

	eventually(t, mode+": the drive's struct reads back", func() bool {
		v, err := rt.Tags().ReadGlobal("CONV")
		return err == nil && v.Kind == ir.TypeStruct && v.Fld[v.Struct.FieldIndex["StatusWord"]].I == 0x022F
	})
	// The first push is the driver's start-up baseline; the writes are
	// changes made after it.
	if err := rt.Tags().SetPath("Word", int64(0x047F)); err != nil {
		t.Fatal(err)
	}
	if err := rt.Tags().SetPath("On", true); err != nil {
		t.Fatal(err)
	}
	eventually(t, mode+": the control word reaches the drive", func() bool { return drive.Holding(0) == 0x047F })
	eventually(t, mode+": the relay reaches the board", func() bool { return board.Coil(0) })
	obs.written["drive holding 0"] = fmt.Sprint(drive.Holding(0))
	obs.written["board coil 0"] = fmt.Sprint(board.Coil(0))
	eventually(t, mode+": the read-back shows it", func() bool {
		v, _ := rt.Tags().ReadGlobal("CONV")
		return v.Fld[v.Struct.FieldIndex["ControlWord"]].I == 0x047F
	})
	// The board's struct is read back by its own poll, apart from the
	// drive's: the snapshot below must wait for it, or it can still show
	// Relay1 as it was before the write (flaked under load, #1569).
	eventually(t, mode+": the board's read-back shows the relay", func() bool {
		v, err := rt.Tags().ReadGlobal("RELAY")
		return err == nil && v.Kind == ir.TypeStruct && v.Fld[v.Struct.FieldIndex["Relay1"]].B
	})

	snap := func(name string) map[string]string {
		v, err := rt.Tags().ReadGlobal(name)
		if err != nil || v.Kind != ir.TypeStruct {
			t.Fatalf("%s: %s: %v", mode, name, err)
		}
		out := map[string]string{}
		for fname, i := range v.Struct.FieldIndex {
			if fname == "Cmd" {
				continue // the members mode's own member; the commands' names differ
			}
			out[fname] = fmt.Sprint(v.Fld[i].Kind, ":", v.Fld[i].I, v.Fld[i].B, v.Fld[i].F)
		}
		return out
	}
	obs.conv, obs.relay = snap("CONV"), snap("RELAY")

	defs, sys, _, _, err := proj.alarmDefsTuned(rt)
	if err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
	for _, d := range defs {
		obs.alarms = append(obs.alarms, alarmLine(d))
	}
	for _, s := range sys {
		// A system alarm's pseudo-tag and its notes are the producer's own
		// wording (__device-offline.X, __wired-offline.X__Offline); what
		// an operator and the journal see is the id, name, priority, delay,
		// class and equipment.
		obs.alarms = append(obs.alarms, fmt.Sprintf("system id=%s name=%q prio=%v delay=%v class=%s equipment=%s",
			s.Def.ID, s.Def.Name, s.Def.Priority, s.Def.OnDelay, s.Def.Class, s.Def.Equipment))
	}
	sort.Strings(obs.alarms)
	return obs
}

func alarmLine(d alarm.Def) string {
	return fmt.Sprintf("id=%s tag=%s name=%q prio=%v delay=%v class=%s enable=%q equipment=%s notes=%q",
		d.ID, d.Tag, d.Name, d.Priority, d.OnDelay, d.Class, d.Enable, d.Equipment, d.Notes)
}

// The same project, in both modes, shows the same struct, the same alarms
// and the same writes at the devices; only the command names differ.
func TestDeviceCommandsMembersMatchTags(t *testing.T) {
	tags := runDevicesMode(t, "tags")
	members := runDevicesMode(t, "members")
	for _, c := range []struct {
		what string
		a, b any
	}{
		{"the drive's struct", tags.conv, members.conv},
		{"the board's struct", tags.relay, members.relay},
		{"what the devices hold after the writes", tags.written, members.written},
		{"the alarms and the comms-loss alarms", tags.alarms, members.alarms},
		{"the connections to the one gateway", tags.connections, members.connections},
	} {
		if !reflect.DeepEqual(c.a, c.b) {
			t.Errorf("%s differs between tags and members:\n tags:    %v\n members: %v", c.what, c.a, c.b)
		}
	}
	if len(tags.connections) != 2 {
		t.Errorf("two rows on one gateway are %v connections in tags mode, want 2 (the test's premise)", tags.connections)
	}
	// Tags: the instance and companions are the same tags with the same
	// roles, except the instance's own role (a struct with commands is
	// state, not an input) and the command tags, which the members mode
	// does not declare.
	for name, v := range members.tags {
		if _, ok := tags.tags[name]; !ok {
			t.Errorf("members mode declares %s (%s), which tags mode does not", name, v)
		}
	}
	for name := range tags.tags {
		if strings.Contains(name, "_") && !strings.Contains(name, "__") {
			if _, ok := members.tags[name]; ok {
				t.Errorf("members mode still declares the command tag %s", name)
			}
			continue
		}
		if _, ok := members.tags[name]; !ok {
			t.Errorf("tags mode declares %s, which members mode lacks", name)
		}
	}
}

// Every built-in profile, as a row of its own, binds the same addresses in
// both modes: the driver manifests the two derive carry the same bindings
// (table, address, format, scale, offset, node, type, namespace), the
// commands under their new names. A profile the wiring layer would refuse,
// or bind differently, fails here, by name.
func TestDeviceCommandsMembersBindAsTags(t *testing.T) {
	files, err := os.ReadDir("../../devprofile/profiles")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".yaml")
		if !ok {
			continue
		}
		t.Run(id, func(t *testing.T) {
			fsys := fstest.MapFS{
				"nautilus.yaml": {Data: []byte("name: d\ntasks: [{ program: main.st }]\ndevices:\n  - { name: DEV, profile: " + id + ", endpoint: 192.0.2.5 }\n")},
				"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
			}
			entries, _ := os.ReadDir("../../devprofile/profiles")
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), id+".") || strings.HasSuffix(e.Name(), ".st") {
					raw, _ := os.ReadFile("../../devprofile/profiles/" + e.Name())
					fsys["profiles/"+e.Name()] = &fstest.MapFile{Data: raw}
				}
			}
			var portOut []devbind.PortOutPath
			bindings := func(mode string) []string {
				src := fsys["nautilus.yaml"].Data
				fs2 := fstest.MapFS{}
				for k, v := range fsys {
					fs2[k] = v
				}
				if mode == "members" {
					fs2["nautilus.yaml"] = &fstest.MapFile{Data: append([]byte("device-commands: members\n"), src...)}
				}
				m, err := ReadManifest(fs2, "")
				if err != nil {
					t.Fatalf("%s: %v", mode, err)
				}
				if mode == "members" {
					portOut = m.DeviceSet().PortOutPaths()
				}
				return bindingLines(t, fs2, m)
			}
			members := bindings("members")
			tags := withoutPortOutCommands(bindings("tags"), portOut)
			if len(tags) < 2 {
				t.Fatalf("the test sees no bindings: %q", tags)
			}
			if !reflect.DeepEqual(tags, members) {
				t.Errorf("bindings differ\n tags:    %q\n members: %q", tags, members)
			}
		})
	}
}

// withoutPortOutCommands drops from tags mode's lines the writable bindings
// of an IO-Link master's ports' process data out and valid flag: members
// mode has no such master command (#1458 slice 16, ruling A), a port with a
// device writes them through its gate. Everything else binds the same.
func withoutPortOutCommands(lines []string, paths []devbind.PortOutPath) []string {
	drop := map[string]bool{}
	for _, p := range paths {
		drop[strings.ReplaceAll(p.Path, ".Cmd.", "_")] = true
	}
	var out []string
	for _, l := range lines {
		f := strings.Fields(l)
		if len(f) > 1 && f[0] == "opcua" && drop[f[1]] && strings.Contains(l, " w=true ") {
			continue
		}
		out = append(out, l)
	}
	return out
}

// bindingLines are the bindings the manifest's drivers would poll and
// write, one line each, with a command's name normalised (DEV_X and
// DEV.Cmd.X are one command).
func bindingLines(t *testing.T, fsys fs.FS, m *Manifest) []string {
	t.Helper()
	configs, err := composeDriverConfigs(m)
	if err != nil {
		t.Fatal(err)
	}
	norm := func(s string) string {
		s = strings.ReplaceAll(s, ".Cmd.", "_")
		return s
	}
	var out []string
	for _, c := range configs {
		switch strings.ToLower(c.Type) {
		case "modbus":
			mm, err := modbusManifest(fsys, c)
			if err != nil {
				t.Fatal(err)
			}
			for _, s := range mm.Sources {
				out = append(out, fmt.Sprintf("modbus source %s %s:%d unit %d word %q byte %q", s.ID, s.Host, s.Port, s.UnitID, s.WordOrder, s.ByteOrder))
			}
			for _, b := range mm.Tags {
				out = append(out, fmt.Sprintf("modbus %s src=%s %s %d %s scale=%v off=%v w=%v wo=%v ev=%v class=%q", norm(b.Name), b.Source, b.Table, b.Address, b.Format, b.Scale, b.Offset, b.Writable, b.WriteOnly, b.Event, b.ScanClass))
			}
		case "opcua-client":
			om, err := opcuaManifest(fsys, c)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("opcua driver %s %s %s/%s", c.Name, c.Endpoint, c.Security, c.SecurityMode))
			for _, b := range om.Tags {
				out = append(out, fmt.Sprintf("opcua %s %s type=%s ns=%q w=%v class=%q", norm(b.Name), b.NodeID, b.Type, b.Namespace, b.Writable, b.ScanClass))
			}
		}
	}
	sort.Strings(out)
	return out
}

// device-commands: takes tags or members, and needs devices.
func TestDeviceCommandsKey(t *testing.T) {
	base := func(key string) fstest.MapFS {
		return fstest.MapFS{
			"nautilus.yaml":                   {Data: []byte("name: d\ntasks: [{ program: main.st }]\n" + key + "devices:\n  - { name: DEV, profile: abb-acs355-fmbt21, endpoint: 192.0.2.5 }\n")},
			"main.st":                         {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
			"profiles/abb-acs355-fmbt21.yaml": {Data: acs355(t)},
			"profiles/abb-drives.st":          {Data: []byte("(* sim *)\n")},
		}
	}
	for _, ok := range []string{"", "device-commands: tags\n", "device-commands: members\n"} {
		if _, err := ReadManifest(base(ok), ""); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	if _, err := ReadManifest(base("device-commands: member\n"), ""); err == nil || !strings.Contains(err.Error(), "tags, members") {
		t.Errorf("a misspelt value: err = %v, want one naming tags and members", err)
	}
	none := fstest.MapFS{"nautilus.yaml": {Data: []byte("name: d\ntasks: [{ program: main.st }]\ndevice-commands: members\n")}, "main.st": {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")}}
	if _, err := ReadManifest(none, ""); err == nil || !strings.Contains(err.Error(), "no devices") {
		t.Errorf("a key with no devices: err = %v", err)
	}
	// The same project in members mode declares no command tags, and its
	// program that still writes one is refused naming it.
	fsys := base("device-commands: members\n")
	fsys["main.st"] = &fstest.MapFile{Data: []byte("PROGRAM Main\nDEV_ControlWord := 1;\nEND_PROGRAM\n")}
	proj, err := Load(fsys, "")
	if err == nil {
		_, err = runtime.New(proj.Runtime)
	}
	if err == nil || !strings.Contains(err.Error(), "DEV_ControlWord") {
		t.Errorf("a program writing the old command tag in members mode: err = %v", err)
	}
	fsys["main.st"] = &fstest.MapFile{Data: []byte("PROGRAM Main\nDEV.Cmd.ControlWord := 1;\nEND_PROGRAM\n")}
	if proj, err = Load(fsys, ""); err == nil {
		_, err = runtime.New(proj.Runtime)
	}
	if err != nil {
		t.Errorf("the member form: %v", err)
	}
}

// Two rows on one gateway (one host:port, two unit ids) are exactly as many
// connections in members mode as in tags mode: migrating never raises what
// a gateway that allows a few connections must carry. (A gateway's rows
// share no connection in either mode today: #1531.) The relay rows raise no
// alarms, so what this pins is the sources, not the alarm enables.
func TestDeviceCommandsMembersKeepTheConnectionCount(t *testing.T) {
	sources := func(mode string) []string {
		key := ""
		if mode == "members" {
			key = "device-commands: members\n"
		}
		fsys := fstest.MapFS{
			"nautilus.yaml": {Data: []byte("name: d\ntasks: [{ program: main.st }]\n" + key + `devices:
  - { name: A, profile: waveshare-relay-16ch, endpoint: "192.0.2.5:502", unit-id: 1, points: [Relay1] }
  - { name: B, profile: waveshare-relay-16ch, endpoint: "192.0.2.5:502", unit-id: 2, points: [Relay1] }
`)},
			"main.st":                            {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
			"profiles/waveshare-relay-16ch.yaml": {Data: relay16(t)},
		}
		m, err := ReadManifest(fsys, "")
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		var out []string
		for _, l := range bindingLines(t, fsys, m) {
			if strings.HasPrefix(l, "modbus source ") {
				out = append(out, l)
			}
		}
		return out
	}
	tags, members := sources("tags"), sources("members")
	if len(tags) != 2 {
		t.Fatalf("tags mode: %q, want one source per row (the test's premise)", tags)
	}
	if !reflect.DeepEqual(tags, members) {
		t.Errorf("sources differ between modes:\n tags:    %q\n members: %q", tags, members)
	}
}

// The write path's safety rule holds in members mode: a command no program
// has written never reaches the device (not at start, not when a standby
// whose gate was closed from boot takes over), and the one the program
// does write lands once after the takeover. Reference2, which nothing
// writes, keeps what the drive holds.
func TestMembersUnwrittenCommandNeverReachesTheDevice(t *testing.T) {
	srv := slave.NewServer("", nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	drive := srv.Unit(1)
	drive.SetHolding(2, 777) // Reference2: the program never writes it
	fsys := devicesProject(t, `name: d
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
device-commands: members
devices:
  - { name: CONV, profile: abb-acs355-fmbt21, endpoint: "`+srv.Addr()+`" }
`, "PROGRAM Main\nCONV.Cmd.ControlWord := 16#0476;\nEND_PROGRAM\n")
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	var open atomic.Bool // a standby: the gate is closed from boot
	drv := proj.Runtime.Driver
	drv.(interface{ SetWriteGate(func() bool) }).SetWriteGate(open.Load)
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	drv.(interface{ Start(context.Context) }).Start(ctx)
	go func() { rt.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		drv.(interface{ Stop() }).Stop()
	})
	eventually(t, "the standby reads the drive", func() bool {
		v, err := rt.Tags().ReadGlobal("CONV")
		return err == nil && v.Kind == ir.TypeStruct
	})
	time.Sleep(200 * time.Millisecond) // several scans, pushes refused by the closed gate
	open.Store(true)                   // takeover
	eventually(t, "the written command lands after the takeover", func() bool { return drive.Holding(0) == 0x0476 })
	time.Sleep(200 * time.Millisecond)
	if got := drive.Holding(2); got != 777 {
		t.Fatalf("Reference2, which no program writes, was commanded to %d on takeover", got)
	}
}

// A driver's validate: live over a device whose profile documents one
// Modbus connection is refused at load in both modes: a live check's
// connection would be the controller's.
func TestDeviceCommandsMembersKeepTheOneConnectionRule(t *testing.T) {
	raw := strings.Replace(string(acs355(t)), "modbus:\n  port: 502\n", "modbus:\n  port: 502\n  max-connections: 1\n  max-connections-doc: \"fena §7.1\"\n", 1)
	if !strings.Contains(raw, "max-connections: 1") {
		t.Fatal("the fixture edit did not apply")
	}
	for _, key := range []string{"", "device-commands: members\n"} {
		fsys := fstest.MapFS{
			"nautilus.yaml": {Data: []byte("name: d\ntasks: [{ program: main.st }]\ndrivers: [{ type: modbus, validate: live }]\n" + key +
				"devices:\n  - { name: CONV, profile: abb-acs355-fmbt21, endpoint: 192.0.2.5 }\n")},
			"main.st":                         {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
			"profiles/abb-acs355-fmbt21.yaml": {Data: []byte(raw)},
			"profiles/abb-drives.st":          {Data: []byte("(* sim *)\n")},
		}
		m, err := ReadManifest(fsys, "")
		if err == nil {
			_, err = composeDriverConfigs(m)
		}
		if err == nil || !strings.Contains(err.Error(), "documents max-connections 1") {
			t.Errorf("%q: err = %v, want the one-connection refusal", key, err)
		}
	}
}

// Rows of one profile keep what is theirs: the driver: section each names
// (its security and mode) and the params: each overrides (the node ids
// they prefix), in both modes.
func TestDeviceCommandsMembersKeepEachRowsOwn(t *testing.T) {
	lines := func(key string) []string {
		fsys := fstest.MapFS{
			"nautilus.yaml": {Data: []byte("name: d\ntasks: [{ program: main.st }]\n" + key + `drivers:
  - { type: opcua-client, name: signed, security: Basic256Sha256, security-mode: Sign, pki-dir: pki }
  - { type: opcua-client, name: sealed, security: Basic256Sha256, security-mode: SignAndEncrypt, pki-dir: pki }
devices:
  - { name: A, profile: ifm-al1590, endpoint: "192.0.2.5", driver: signed, validate: static, points: [Port1_Pdin, Port1_Pdout] }
  - { name: B, profile: ifm-al1590, endpoint: "192.0.2.6", driver: sealed, validate: static, params: { location: Second }, points: [Port1_Pdin, Port1_Pdout] }
`)},
			"main.st": {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		}
		raw, err := os.ReadFile("../../devprofile/profiles/ifm-al1590.yaml")
		if err != nil {
			t.Fatal(err)
		}
		fsys["profiles/ifm-al1590.yaml"] = &fstest.MapFile{Data: raw}
		m, err := ReadManifest(fsys, "")
		if err != nil {
			t.Fatal(err)
		}
		return bindingLines(t, fsys, m)
	}
	tags, members := lines(""), lines("device-commands: members\n")
	joined := strings.Join(tags, "\n")
	// Ruling A of slice 16: no port's process data out is a master command
	// in members mode.
	tags = withoutPortOutCommands(tags, []devbind.PortOutPath{{Path: "A.Cmd.Port1_Pdout"}, {Path: "B.Cmd.Port1_Pdout"}})
	if !strings.Contains(joined, "Sign") || !strings.Contains(joined, "SignAndEncrypt") || !strings.Contains(joined, "Second") {
		t.Fatalf("the premise: tags mode shows both sections and the param:\n%s", joined)
	}
	if !reflect.DeepEqual(tags, members) {
		t.Errorf("differ:\n tags:    %q\n members: %q", tags, members)
	}
}

// scenario runs one project in a mode against a drive and reports what the
// scenario observed.
func scenario(t *testing.T, mode, program string, run func(rt *runtime.Runtime, drive *slave.Unit, srv *slave.Server, cmd func(string) string) map[string]string) map[string]string {
	t.Helper()
	return scenarioWith(t, mode, program, nil, run)
}

// scenarioWith is scenario with the project's files changed by tweak first.
func scenarioWith(t *testing.T, mode, program string, tweak func(fstest.MapFS), run func(rt *runtime.Runtime, drive *slave.Unit, srv *slave.Server, cmd func(string) string) map[string]string) map[string]string {
	t.Helper()
	srv := slave.NewServer("", nil)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	drive := srv.Unit(1)
	drive.SetHolding(3, 0x022F)
	drive.SetHolding(103, 125)
	key, cmd := "", func(pt string) string { return "CONV_" + pt }
	if mode == "members" {
		key, cmd = "device-commands: members\n", func(pt string) string { return "CONV.Cmd." + pt }
	}
	prog := strings.ReplaceAll(program, "{ControlWord}", cmd("ControlWord"))
	fsys := devicesProject(t, `name: d
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
`+key+`devices:
  - { name: CONV, profile: abb-acs355-fmbt21, endpoint: "`+srv.Addr()+`" }
`, prog)
	if tweak != nil {
		tweak(fsys)
	}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	drv := proj.Runtime.Driver
	drv.(interface{ Start(context.Context) }).Start(ctx)
	go func() { rt.Run(ctx); close(done) }()
	t.Cleanup(func() {
		cancel()
		<-done
		drv.(interface{ Stop() }).Stop()
	})
	eventually(t, mode+": the drive's struct reads back", func() bool {
		v, err := rt.Tags().ReadGlobal("CONV")
		return err == nil && v.Kind == ir.TypeStruct && v.Fld[v.Struct.FieldIndex["StatusWord"]].I == 0x022F
	})
	return run(rt, drive, srv, cmd)
}

// The same program, written the same way, reaches the device the same way
// in both modes: a command assigned a constant from the first scan (the
// driver keeps a project's first push as its baseline), one the program
// changes after, and one an outside client writes (the API). A write the
// two modes answer differently is a difference the migrate report names.
// (Members mode also reports each member's own quality, which the device's
// one root quality in tags mode does not; the root's is compared.)
func TestDeviceCommandsMembersWriteLikeTags(t *testing.T) {
	observe := func(mode string) map[string]string {
		out := map[string]string{}
		for name, c := range map[string]struct {
			program string
			run     func(rt *runtime.Runtime, drive *slave.Unit, srv *slave.Server, cmd func(string) string) map[string]string
		}{
			"first-scan constant": {"PROGRAM Main\n{ControlWord} := 16#0476;\nEND_PROGRAM\n", func(rt *runtime.Runtime, drive *slave.Unit, _ *slave.Server, _ func(string) string) map[string]string {
				time.Sleep(300 * time.Millisecond)
				return map[string]string{"held": fmt.Sprint(drive.Holding(0))}
			}},
			"changed after": {"PROGRAM Main\nVAR_EXTERNAL Word : WORD; END_VAR\nEND_PROGRAM\n", nil},
			"outside write": {"PROGRAM Main\nEND_PROGRAM\n", func(rt *runtime.Runtime, drive *slave.Unit, _ *slave.Server, cmd func(string) string) map[string]string {
				errs := rt.Tags().Write([]runtime.WriteOp{{Path: cmd("ControlWord"), Value: int64(0x047F)}})
				time.Sleep(300 * time.Millisecond)
				return map[string]string{"error": fmt.Sprint(errs), "held": fmt.Sprint(drive.Holding(0))}
			}},
			// A command nothing writes, forced and then released: the
			// device gets the forced value, then the command's own value
			// (0) back, in both modes (naut-lead's ruling, 11-29).
			"force then release": {"PROGRAM Main\nEND_PROGRAM\n", func(rt *runtime.Runtime, drive *slave.Unit, _ *slave.Server, cmd func(string) string) map[string]string {
				ferr := rt.Tags().Force(cmd("ControlWord"), int64(0x047F))
				eventually(t, mode+": the forced command reaches the device", func() bool { return drive.Holding(0) == 0x047F })
				forced := drive.Holding(0)
				rt.Tags().Unforce(cmd("ControlWord"))
				eventually(t, mode+": the released command's own value reaches the device", func() bool { return drive.Holding(0) == 0 })
				return map[string]string{"error": fmt.Sprint(ferr), "forced": fmt.Sprint(forced), "released": fmt.Sprint(drive.Holding(0))}
			}},
			"device stops answering": {"PROGRAM Main\nEND_PROGRAM\n", func(rt *runtime.Runtime, _ *slave.Unit, srv *slave.Server, _ func(string) string) map[string]string {
				srv.Stop()
				eventually(t, mode+": the device is reported down", func() bool { return !rt.Tags().Bool("CONV__Online") })
				return map[string]string{
					"root quality": fmt.Sprint(rt.TagQuality("CONV")),
					"online":       fmt.Sprint(rt.Tags().Bool("CONV__Online")),
				}
			}},
		} {
			if c.run == nil {
				continue
			}
			for k, v := range scenario(t, mode, c.program, c.run) {
				out[name+": "+k] = v
			}
		}
		return out
	}
	tags, members := observe("tags"), observe("members")
	if len(tags) < 4 {
		t.Fatalf("the test observes too little: %v", tags)
	}
	if !reflect.DeepEqual(tags, members) {
		t.Errorf("the modes differ:\n tags:    %v\n members: %v", tags, members)
	}
	for _, m := range []map[string]string{tags, members} {
		if m["force then release: forced"] != fmt.Sprint(0x047F) || m["force then release: released"] != "0" {
			t.Errorf("force then release: forced %s, released %s; want %d then 0", m["force then release: forced"], m["force then release: released"], 0x047F)
		}
	}
}

// A row that names no driver: section is its own session with security
// None, whatever opcua-client sections the project has (Fable's review of
// #1532: it took the only section's security and credentials). And two
// sections whose names spell alike keep each row's own.
func TestDeviceCommandsMembersRowWithoutDriverStaysNone(t *testing.T) {
	raw, err := os.ReadFile("../../devprofile/profiles/ifm-al1590.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"one section, one row naming it, one naming none": `drivers:
  - { type: opcua-client, name: signed, security: Basic256Sha256, security-mode: Sign, pki-dir: pki, username: operator }
devices:
  - { name: A, profile: ifm-al1590, endpoint: "192.0.2.5", driver: signed, validate: static, points: [Port1_Pdin] }
  - { name: B, profile: ifm-al1590, endpoint: "192.0.2.6", validate: static, points: [Port1_Pdin] }
`,
		"an ordinary opcua-client entry beside a row naming none": `drivers:
  - { type: opcua-client, name: plant, endpoint: "opc.tcp://192.0.2.9:4840", manifest: m.yaml }
devices:
  - { name: B, profile: ifm-al1590, endpoint: "192.0.2.6", validate: static, points: [Port1_Pdin] }
`,
		"two sections and a row naming none": `drivers:
  - { type: opcua-client, name: one, security: Basic256Sha256, security-mode: Sign, pki-dir: pki }
  - { type: opcua-client, name: two, security: Basic256Sha256, security-mode: SignAndEncrypt, pki-dir: pki }
devices:
  - { name: A, profile: ifm-al1590, endpoint: "192.0.2.5", driver: one, validate: static, points: [Port1_Pdin] }
  - { name: B, profile: ifm-al1590, endpoint: "192.0.2.6", validate: static, points: [Port1_Pdin] }
`,
		"a section named like the driver type, which a row names": `drivers:
  - { type: opcua-client, name: opcua-client, security: Basic256Sha256, security-mode: Sign, pki-dir: pki, username: operator }
devices:
  - { name: A, profile: ifm-al1590, endpoint: "192.0.2.5", driver: opcua-client, validate: static, points: [Port1_Pdin] }
  - { name: B, profile: ifm-al1590, endpoint: "192.0.2.6", validate: static, points: [Port1_Pdin] }
`,
		"sections that spell alike": `drivers:
  - { type: opcua-client, name: a-b, security: Basic256Sha256, security-mode: Sign, pki-dir: pki }
  - { type: opcua-client, name: a_b, security: Basic256Sha256, security-mode: SignAndEncrypt, pki-dir: pki }
devices:
  - { name: A, profile: ifm-al1590, endpoint: "192.0.2.5", driver: a-b, validate: static, points: [Port1_Pdin] }
  - { name: B, profile: ifm-al1590, endpoint: "192.0.2.6", driver: a_b, validate: static, points: [Port1_Pdin] }
`,
	}
	for what, body := range cases {
		t.Run(what, func(t *testing.T) {
			lines := func(key string) ([]string, error) {
				fsys := fstest.MapFS{
					"nautilus.yaml":            {Data: []byte("name: d\ntasks: [{ program: main.st }]\n" + key + body)},
					"main.st":                  {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
					"m.yaml":                   {Data: []byte("tags: []\n")},
					"profiles/ifm-al1590.yaml": {Data: raw},
				}
				m, err := ReadManifest(fsys, "")
				if err != nil {
					return nil, err
				}
				cfgs, err := composeDriverConfigs(m)
				if err != nil {
					return nil, err
				}
				var out []string
				for _, c := range cfgs {
					if strings.EqualFold(c.Type, "opcua-client") && (c.opcuaDevice != "" || c.wiredConn != "") {
						out = append(out, fmt.Sprintf("%s %s %s/%s user=%q", c.Name, c.Endpoint, c.Security, c.SecurityMode, c.Username))
					}
				}
				sort.Strings(out)
				return out, nil
			}
			tags, terr := lines("")
			members, merr := lines("device-commands: members\n")
			if (terr == nil) != (merr == nil) {
				t.Fatalf("tags: %v / members: %v", terr, merr)
			}
			if terr != nil {
				return // both refuse it
			}
			if len(tags) == 0 {
				t.Fatal("the premise: the rows make drivers")
			}
			if !reflect.DeepEqual(tags, members) {
				t.Errorf("sessions differ:\n tags:    %q\n members: %q", tags, members)
			}
		})
	}
}

// An event: command forced and released, in both modes, both ways
// (naut-lead's rulings, 11-29). Members mode: released, the device never
// keeps a forced TRUE, and the member's own TRUE is never sent (no press
// nobody made). Tags mode is recorded beside it: a difference here is on
// purpose, and the migrate report names it.
func TestDeviceEventForceReleaseBothModes(t *testing.T) {
	withTrip := func(fs fstest.MapFS) {
		raw := string(fs["profiles/abb-acs355-fmbt21.yaml"].Data)
		anchor := "  - { name: ControlWord,"
		i := strings.Index(raw, anchor)
		if i < 0 {
			t.Fatal("no ControlWord point in the profile")
		}
		trip := `  - { name: Trip, type: BOOL, table: coil, address: 0, writable: true, event: true, desc: "a pulse, for the test", unverified: true }` + "\n"
		fs["profiles/abb-acs355-fmbt21.yaml"] = &fstest.MapFile{Data: []byte(raw[:i] + trip + raw[i:])}
	}
	settle := func() { time.Sleep(250 * time.Millisecond) }
	observe := func(mode string) map[string]string {
		return scenarioWith(t, mode, "PROGRAM Main\nEND_PROGRAM\n", withTrip, func(rt *runtime.Runtime, drive *slave.Unit, _ *slave.Server, cmd func(string) string) map[string]string {
			out := map[string]string{}
			tr := cmd("Trip")
			// Way 1: own FALSE, forced TRUE, released.
			// A force is refused until a scan has shown the event member in
			// this leadership (its base): wait for that, never a sleep.
			var ferr error
			eventually(t, mode+": a scan has shown the member, so a force is taken", func() bool {
				ferr = rt.Tags().Force(tr, true)
				return ferr == nil
			})
			eventually(t, mode+": the forced TRUE reaches the device", func() bool { return drive.Coil(0) })
			rt.Tags().Unforce(tr)
			settle()
			out["way 1 released"] = fmt.Sprint(drive.Coil(0))
			// Way 2: pressed TRUE by the API, forced FALSE, released.
			if errs := rt.Tags().Write([]runtime.WriteOp{{Path: tr, Value: true}}); errs[0] != nil {
				t.Fatalf("%s: press: %v", mode, errs[0])
			}
			eventually(t, mode+": the press reaches the device", func() bool { return drive.Coil(0) })
			if err := rt.Tags().Force(tr, false); err != nil {
				t.Fatalf("%s: force: %v", mode, err)
			}
			eventually(t, mode+": the forced FALSE reaches the device", func() bool { return !drive.Coil(0) })
			rt.Tags().Unforce(tr)
			settle()
			out["way 2 released"] = fmt.Sprint(drive.Coil(0))
			return out
		})
	}
	tags, members := observe("tags"), observe("members")
	t.Logf("tags mode: %v; members mode: %v", tags, members)
	if members["way 1 released"] != "false" {
		t.Errorf("members: forced TRUE then released left the device %s, want false (no latched force)", members["way 1 released"])
	}
	if members["way 2 released"] != "false" {
		t.Errorf("members: pressed, forced FALSE, released: the device holds %s, want false (no unpressed event)", members["way 2 released"])
	}
	if tags["way 1 released"] != members["way 1 released"] {
		t.Errorf("way 1 differs: tags %s, members %s", tags["way 1 released"], members["way 1 released"])
	}
}

// Two rows on one gateway that allows ONE connection, in either mode: the
// driver reads both over the one connection the gateway serves, and the
// gateway refuses nothing (#1531). The sibling of
// TestDeviceCommandsMembersKeepTheConnectionCount, which counts sources.
func TestDeviceRowsShareOneConnectionInBothModes(t *testing.T) {
	raw := strings.Replace(string(acs355(t)), "modbus:\n  port: 502\n", "modbus:\n  port: 502\n  max-connections: 1\n  max-connections-doc: \"fena §7.1\"\n", 1)
	if !strings.Contains(raw, "max-connections: 1") {
		t.Fatal("the fixture edit did not apply")
	}
	for _, key := range []string{"", "device-commands: members\n"} {
		srv := slave.NewServer("", nil)
		srv.SetMaxConnections(1)
		if err := srv.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(srv.Stop)
		srv.Unit(1)
		srv.Unit(2)
		fsys := devicesProject(t, "name: d\ntasks: [{ program: main.st, scan: 20ms }]\ndrivers: [{ type: modbus, scan-rate: 20ms, validate: static }]\n"+key+
			"devices:\n"+
			"  - { name: A, profile: abb-acs355-fmbt21, endpoint: \""+srv.Addr()+"\", unit-id: 1 }\n"+
			"  - { name: B, profile: abb-acs355-fmbt21, endpoint: \""+srv.Addr()+"\", unit-id: 2 }\n",
			"PROGRAM Main\nEND_PROGRAM\n")
		fsys["profiles/abb-acs355-fmbt21.yaml"] = &fstest.MapFile{Data: []byte(raw)}
		proj, err := Load(fsys, "")
		if err != nil {
			t.Fatalf("%q: %v", key, err)
		}
		drv := proj.Runtime.Driver
		ctx, cancel := context.WithCancel(context.Background())
		drv.(interface{ Start(context.Context) }).Start(ctx)
		eventually(t, "both rows online over the one connection ("+key+")", func() bool {
			vals, err := drv.ReadInputs()
			return err == nil && vals["A__Online"] == true && vals["B__Online"] == true
		})
		time.Sleep(150 * time.Millisecond)
		if n := srv.Refused(); n != 0 {
			t.Errorf("%q: the gateway refused %d connections", key, n)
		}
		cancel()
		drv.(interface{ Stop() }).Stop()
	}
}
