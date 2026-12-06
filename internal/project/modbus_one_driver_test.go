//go:build !js

package project

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	nio "github.com/joyautomation/nautilus/io"
)

// #1721: one Modbus device (host:port and unit id) polled by two drivers:
// entries is refused, whatever each source is made from and whether or not
// either writes: two connections to one device both may write it, and the
// device keeps whichever write came last.

// twoDriversManifest is a project with two Modbus drivers, a and b, each
// polling the manifest file named after it.
const twoDriversManifest = `name: d
tasks: [{ program: main.st }]
drivers:
  - { type: modbus, name: a, manifest: a.yaml }
  - { type: modbus, name: b, manifest: b.yaml }
`

// mbFile is a Modbus manifest file with one source id on host:port unit,
// with a writable binding tag on coil 0.
func mbFile(id, host, port string, unit int, tag string) string {
	p := ""
	if port != "" {
		p = ", port: " + port
	}
	return fmt.Sprintf("sources:\n  - {id: %s, host: \"%s\"%s, unitid: %d}\ntags:\n  - {name: %s, source: %s, table: coil, address: 0, writable: true}\n", id, host, p, unit, tag, id)
}

func twoDriversProject(manifest, a, b string) fstest.MapFS {
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(manifest)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(pumpTypes)},
	}
	if a != "" {
		fsys["a.yaml"] = &fstest.MapFile{Data: []byte(a)}
	}
	if b != "" {
		fsys["b.yaml"] = &fstest.MapFile{Data: []byte(b)}
	}
	return fsys
}

// The error two drivers polling 192.0.2.10:502 unit 1 give, after the
// "drivers: " prefix: what names each poller, and the fix.
func twoDriversErr(dev, a, first, b, second, fix string) string {
	return "drivers: modbus device " + dev + " is polled by driver " + a + " (" + first + ") and driver " + b + " (" + second + "): one device, two connections, and both may write it (the device keeps whichever write came last). " + fix + ", or give one its own unit-id if a gateway fronts two devices"
}

// manifestFix is the fix for two manifest files' sources: one source.
func manifestFix(second, first string) string {
	return "Poll it from one source: move the tags of source " + second + " into source " + first + " in a.yaml and remove " + second + " from b.yaml (a second source on one device belongs in the same manifest only for a different word or byte order, and never with two writable tags on one address)"
}

const dev10 = "192.0.2.10:502 unit 1"

// pump2 is a second wired type, whose wiring puts its instances on driver b.
const pump2 = `TYPE Pump2 : STRUCT
  Running  : BOOL;
  Speed    : REAL;
  SpeedSP  : REAL := 50.0;
  Cmd      : PumpCmd;
END_STRUCT; END_TYPE
`

func TestOneModbusDeviceTwoDriversRefused(t *testing.T) {
	both := func(m string) string { return strings.Replace(twoDriversManifest, ", manifest: b.yaml", "", 1) + m }
	pumpOnB := strings.Replace(pumpWiring, "driver: modbus", "driver: b", 1)
	io := func(modules string) string {
		return "modules:\n" + modules + `signals:
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0" }
  - { signal: P101.SpeedCmd, kind: AO, at: P101, table: holding, address: 2101, format: int16 }
`
	}
	for _, c := range []struct {
		name     string
		manifest string
		a, b     string
		extra    map[string]string
		want     string
	}{
		// The issue's repro: two manifest files, one coil, two writers.
		{"manifest and manifest", twoDriversManifest,
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"), mbFile("Skid2", "192.0.2.10", "", 1, "SkidRunB"), nil,
			twoDriversErr(dev10, "a", "source Skid in a.yaml", "b", "source Skid2 in b.yaml", manifestFix("Skid2", "Skid"))},
		// Reads alone are refused too: two connections to one device.
		{"read only on both", twoDriversManifest,
			strings.Replace(mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"), ", writable: true", "", 1),
			strings.Replace(mbFile("Skid2", "192.0.2.10", "", 1, "SkidRunB"), ", writable: true", "", 1), nil,
			twoDriversErr(dev10, "a", "source Skid in a.yaml", "b", "source Skid2 in b.yaml", manifestFix("Skid2", "Skid"))},
		// Entries with no name: are named after their type.
		{"unnamed entries", strings.NewReplacer(", name: a", "", ", name: b", "").Replace(twoDriversManifest),
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"), mbFile("Skid2", "192.0.2.10", "", 1, "SkidRunB"), nil,
			twoDriversErr(dev10, "modbus", "source Skid in a.yaml", "modbus-2", "source Skid2 in b.yaml", manifestFix("Skid2", "Skid"))},
		// The first and the third of three drivers.
		{"three drivers", twoDriversManifest + "  - { type: modbus, name: c, manifest: c.yaml }\n",
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"), mbFile("Other", "192.0.2.11", "", 1, "OtherRun"),
			map[string]string{"c.yaml": mbFile("Skid3", "192.0.2.10", "", 1, "SkidRunC")},
			strings.Replace(twoDriversErr(dev10, "a", "source Skid in a.yaml", "c", "source Skid3 in c.yaml", manifestFix("Skid3", "Skid")), "from b.yaml", "from c.yaml", 1)},
		// A wiring instance on driver b, on the device a's manifest polls:
		// moving it to driver a would meet a's own one-device rule, so the
		// fix is one poller.
		{"wiring instance and manifest", both(pumpOnB + "instances:\n  - { name: P101, type: Pump, params: { endpoint: \"192.0.2.10\" } }\n"),
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRun"), "", nil,
			twoDriversErr(dev10, "a", "source Skid in a.yaml", "b", "wiring instance P101",
				"Poll it from one of them: remove wiring instance P101 and carry its points as tags of source Skid in a.yaml, or remove source Skid in a.yaml and carry its points as members of instance P101")},
		{"wiring instance and wiring instance", both(strings.Replace(pumpWiring, "driver: modbus", "driver: a", 1) + strings.Replace(strings.Replace(pumpOnB, "wirings:\n", "", 1), "type: Pump", "type: Pump2", 1) +
			"instances:\n  - { name: P101, type: Pump, params: { endpoint: \"192.0.2.10\" } }\n  - { name: P102, type: Pump2, params: { endpoint: \"192.0.2.10\" } }\n"),
			"", "", map[string]string{"types.st": pumpTypes + pump2},
			twoDriversErr(dev10, "a", "wiring instance P101", "b", "wiring instance P102",
				"Poll it from one of them: remove wiring instance P102 and carry its points as members of instance P101, or remove wiring instance P101 and carry its points as members of instance P102")},
		// The I/O list module on driver b, on the device a's manifest polls.
		{"I/O list module and manifest", both("plant: plant.yaml\nio-list: io.yaml\n"),
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRun"), "",
			map[string]string{"io.yaml": io("  - { id: P101, driver: b, endpoint: \"192.0.2.10\", unit-id: 1 }\n")},
			twoDriversErr(dev10, "a", "source Skid in a.yaml", "b", "I/O list module P101 in io.yaml",
				"Poll it from one of them: remove I/O list module P101 in io.yaml and carry its points as tags of source Skid in a.yaml, or remove source Skid in a.yaml and carry its points as signals of module P101 in io.yaml")},
		{"I/O list module and I/O list module", both("plant: plant.yaml\nio-list: io.yaml\n"), "", "",
			map[string]string{"io.yaml": io("  - { id: P101, driver: a, endpoint: \"192.0.2.10\", unit-id: 1 }\n  - { id: RIO, driver: b, endpoint: \"192.0.2.10\", unit-id: 1 }\n")},
			twoDriversErr(dev10, "a", "I/O list module P101 in io.yaml", "b", "I/O list module RIO in io.yaml",
				"Poll it from one of them: remove I/O list module RIO in io.yaml and carry its points as signals of module P101 in io.yaml, or remove I/O list module P101 in io.yaml and carry its points as signals of module RIO in io.yaml")},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(c.manifest, "a.yaml") || c.a == "" {
				c.manifest = strings.Replace(c.manifest, ", manifest: a.yaml", "", 1)
			}
			fsys := twoDriversProject(c.manifest, c.a, c.b)
			if strings.Contains(c.manifest, "io-list:") {
				fsys["plant.yaml"] = &fstest.MapFile{Data: []byte(ioPlant)}
				fsys["asset-types/Tank.asset.yaml"] = &fstest.MapFile{Data: []byte("type: Tank\ncomponent: Tank\n")}
			}
			for k, v := range c.extra {
				fsys[k] = &fstest.MapFile{Data: []byte(v)}
			}
			_, err := Load(fsys, "")
			if err == nil || err.Error() != c.want {
				t.Fatalf("got  %v\nwant %s", err, c.want)
			}
		})
	}
}

// One device spelled two ways is one device: an explicit 502, host name
// case and a trailing dot, an IPv6 address in long and short form, and an
// IPv4 address and its IPv4-mapped IPv6 form.
func TestOneModbusDeviceSpellings(t *testing.T) {
	for _, c := range []struct{ a, b, port, dev string }{
		{"192.0.2.10", "192.0.2.10", "502", dev10},
		{"Skid-GW.example", "skid-gw.EXAMPLE.", "", "skid-gw.example:502 unit 1"},
		{"::1", "0:0:0:0:0:0:0:1", "", "[::1]:502 unit 1"},
		{"192.0.2.10", "::ffff:192.0.2.10", "", dev10},
	} {
		t.Run(c.a+" "+c.b, func(t *testing.T) {
			fsys := twoDriversProject(twoDriversManifest,
				mbFile("Skid", c.a, c.port, 1, "SkidRunA"), mbFile("Skid2", c.b, "", 1, "SkidRunB"))
			want := twoDriversErr(c.dev, "a", "source Skid in a.yaml", "b", "source Skid2 in b.yaml", manifestFix("Skid2", "Skid"))
			if _, err := Load(fsys, ""); err == nil || err.Error() != want {
				t.Fatalf("got  %v\nwant %s", err, want)
			}
		})
	}
}

// A modbus entry whose built driver does not report its sources fails
// closed: the check cannot see what it polls.
func TestOneModbusDeviceFailsClosed(t *testing.T) {
	type opaque struct{ nio.Driver }
	named := []nio.NamedDriver{{Name: "a", Driver: opaque{nio.NewMemory()}}, {Name: "b", Driver: nio.NewMemory()}}
	configs := []DriverConfig{{Type: "modbus", Name: "a"}, {Type: "memory", Name: "b"}}
	err := oneDriverPerModbusDevice(fstest.MapFS{}, named, configs)
	if err == nil || !strings.Contains(err.Error(), "driver a: a modbus driver that does not report its sources") {
		t.Fatalf("got %v", err)
	}
}

// Two drivers on one host at different unit ids (a gateway fronting two
// devices) load: the connection count is naut check's driver/shared-host
// warning, not this error. And two sources of ONE driver on one device stay
// allowed: word order is per source, so a meter with mixed word order is
// read as two sources, which share the driver's one connection.
func TestOneModbusDeviceAllowed(t *testing.T) {
	t.Run("two drivers, two unit ids", func(t *testing.T) {
		fsys := twoDriversProject(twoDriversManifest,
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"),
			mbFile("Skid2", "192.0.2.10", "", 2, "SkidRunB"))
		if _, err := Load(fsys, ""); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("one driver, two sources on one device", func(t *testing.T) {
		fsys := twoDriversProject(`name: d
tasks: [{ program: main.st }]
drivers:
  - { type: modbus, name: a, manifest: a.yaml }
  - { type: modbus, name: b, manifest: b.yaml }
`, `sources:
  - {id: MeterHi, host: 192.0.2.10, unitid: 1, wordorder: big}
  - {id: MeterLo, host: 192.0.2.10, unitid: 1, wordorder: little}
tags:
  - {name: KWh, source: MeterHi, table: holding, address: 0, format: float32}
  - {name: KVarh, source: MeterLo, table: holding, address: 2, format: float32}
`, mbFile("Other", "192.0.2.11", "", 1, "OtherRun"))
		if _, err := Load(fsys, ""); err != nil {
			t.Fatal(err)
		}
	})
}

// A live I/O apply builds its candidate through buildDrivers too: moving
// driver b's device onto the one driver a polls is refused before it runs.
func TestOneModbusDeviceTwoDriversLiveApply(t *testing.T) {
	s1, s2 := newSlave(t, 4), newSlave(t, 7)
	pa, pb := slavePort(s1), slavePort(s2)
	manifest := `name: io
tasks:
  - program: main.st
    scan: 5ms
tags:
  - { name: A_In, role: input, type: DINT }
  - { name: A_Cmd, role: output, type: DINT }
  - { name: B_In, role: input, type: DINT }
  - { name: B_Cmd, role: output, type: DINT }
drivers:
  - { type: modbus, name: a, manifest: a.yaml, scan-rate: 10ms }
  - { type: modbus, name: b, manifest: b.yaml, scan-rate: 10ms }
`
	files := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(manifest)},
		"main.st": {Data: []byte(`PROGRAM Main
VAR_EXTERNAL A_In : DINT; A_Cmd : DINT; B_In : DINT; B_Cmd : DINT; END_VAR
A_Cmd := A_In + 1;
B_Cmd := B_In + 1;
END_PROGRAM
`)},
		"a.yaml": {Data: []byte("sources:\n" + mbSource("DEV_A", pa) + "tags:\n" + mbTags("DEV_A", "A"))},
		"b.yaml": {Data: []byte("sources:\n" + mbSource("DEV_B", pb) + "tags:\n" + mbTags("DEV_B", "B"))},
	}
	r := startIORig(t, files, false)
	moved := withFile(files, "b.yaml", "sources:\n"+mbSource("DEV_B", pa)+"tags:\n"+mbTags("DEV_B", "B"))
	c := r.io.Stage(moved, "upload", "tester")
	v := r.io.Validate(c)
	want := fmt.Sprintf("modbus device 127.0.0.1:%d unit 1 is polled by driver a (source DEV_A in a.yaml) and driver b (source DEV_B in b.yaml)", pa)
	if v.Valid || !strings.Contains(fmt.Sprint(v.Checks), want) {
		t.Fatalf("valid %v, checks %+v\nwant a check naming %q", v.Valid, v.Checks, want)
	}
	if v.NeedsRestart {
		// A restart would refuse it too: the screen must not offer to save
		// it for one.
		t.Fatalf("NeedsRestart for a candidate no restart would run: %+v", v.Checks)
	}
	if _, err := r.io.Apply(r.ctx, c, "tester"); err == nil {
		t.Fatal("the candidate was applied")
	}
	if d := r.io.Differs(); len(d) != 0 {
		t.Fatalf("a refused candidate changed what runs: %+v", d)
	}
}

// A devices: row cannot land on a second Modbus driver at all, in either
// mode: a row joins the project's one Modbus driver, so a project with two
// is refused before the rows could poll a device another driver polls.
// Pinned here so that letting a row name its driver revisits #1721.
func TestOneModbusDeviceRowsHaveOneDriver(t *testing.T) {
	for mode, want := range map[string]string{
		"":                           "devices: the project has more than one modbus driver; devices go to one, so keep one",
		"device-commands: members\n": "instance CONV: source dev names driver: modbus, and the project has more than one modbus driver",
	} {
		fsys := devicesProject(t, `name: d
tasks: [{ program: main.st }]
`+mode+`drivers:
  - { type: modbus, name: a, manifest: a.yaml }
  - { type: modbus, name: b }
devices: [{ name: CONV, profile: abb-acs355-fmbt21, endpoint: 192.0.2.10, unit-id: 1 }]
`, "PROGRAM Main\nEND_PROGRAM\n")
		fsys["a.yaml"] = &fstest.MapFile{Data: []byte(mbFile("Skid", "192.0.2.10", "", 1, "SkidRun"))}
		if _, err := Load(fsys, ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("mode %q: got %v, want %q", mode, err, want)
		}
	}
}

// twoDriverIOFiles is a project with driver a polling DEV_A (on portA) and
// driver b polling DEV_B (on portB), each a source with an input at holding
// 0 and a command (In + 1): a's at holding 10, b's at holding 11, so no
// two commands share a register wherever the devices are. timeoutA is
// DEV_A's request timeout.
func twoDriverIOFiles(portA, portB int, timeoutA string) fstest.MapFS {
	src := func(id string, port int, timeout string) string {
		return fmt.Sprintf("sources:\n  - {id: %s, host: 127.0.0.1, port: %d, unitid: 1, timeout: %s, retrymin: 20ms, retrymax: 80ms}\n", id, port, timeout)
	}
	return fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: io
tasks:
  - program: main.st
    scan: 5ms
tags:
  - { name: A_In, role: input, type: DINT }
  - { name: A_Cmd, role: output, type: DINT }
  - { name: B_In, role: input, type: DINT }
  - { name: B_Cmd, role: output, type: DINT }
drivers:
  - { type: modbus, name: a, manifest: a.yaml, scan-rate: 10ms }
  - { type: modbus, name: b, manifest: b.yaml, scan-rate: 10ms }
`)},
		"main.st": {Data: []byte(`PROGRAM Main
VAR_EXTERNAL A_In : DINT; A_Cmd : DINT; B_In : DINT; B_Cmd : DINT; END_VAR
A_Cmd := A_In + 1;
B_Cmd := B_In + 1;
END_PROGRAM
`)},
		"a.yaml": {Data: []byte(src("DEV_A", portA, timeoutA) + "tags:\n" +
			"  - {name: A_In, source: DEV_A, table: holding, address: 0, format: int16}\n" +
			"  - {name: A_Cmd, source: DEV_A, table: holding, address: 10, format: int16, writable: true}\n")},
		"b.yaml": {Data: []byte(src("DEV_B", portB, "500ms") + "tags:\n" +
			"  - {name: B_In, source: DEV_B, table: holding, address: 0, format: int16}\n" +
			"  - {name: B_Cmd, source: DEV_B, table: holding, address: 11, format: int16, writable: true}\n")},
	}
}

// A kept configuration's restore mixes kept units with the deployed
// manifest's for the rest, a set no load built. A kept apply swaps the two
// drivers' devices (a: X -> Y, b: Y -> X); a deploy then edits DEV_A, so
// DEV_A comes back on X from the deployed manifest while the kept DEV_B is
// on X too. The kept DEV_B does not come back: X is polled by a alone.
func TestOneModbusDeviceKeptRestore(t *testing.T) {
	sx, sy := newSlave(t, 4), newSlave(t, 7)
	x, y := slavePort(sx), slavePort(sy)
	files := twoDriverIOFiles(x, y, "500ms")
	store := &memStore{}
	r := startKeepRig(t, files, keepOpts{store: store})
	r.leading(t)
	swapped := twoDriverIOFiles(y, x, "500ms")
	c := r.io.Stage(swapped, "upload", "tester")
	if v := r.io.Validate(c); !v.Valid {
		t.Fatalf("the swap: %v %+v", failed(v), v.Checks)
	}
	if res, err := r.io.Apply(r.ctx, c, "tester"); err != nil || !res.Kept {
		t.Fatalf("the swap: %v, %+v", err, res)
	}
	eventually(t, "the swap runs", func() bool { return r.value("A_In") == "7" && r.value("B_In") == "4" })
	r.stop()

	r2 := startKeepRig(t, twoDriverIOFiles(x, y, "400ms"), keepOpts{store: store})
	r2.leading(t)
	why := map[string]string{}
	for _, d := range r2.io.Discarded() {
		why[d.Driver+"/"+d.Device] = d.Why
	}
	want := fmt.Sprintf("it would poll modbus device 127.0.0.1:%d unit 1, which a/DEV_A polls too: one device, two connections", x)
	if !strings.Contains(why["b/DEV_B"], want) || !strings.Contains(why["a/DEV_A"], "deployed manifest changed it") {
		t.Fatalf("discarded %+v\nwant a/DEV_A (the deploy changed it) and b/DEV_B (%s)", r2.io.Discarded(), want)
	}
	if d := r2.io.Differs(); len(d) != 0 {
		t.Fatalf("differs = %+v, want the deployed manifest alone", d)
	}
	eventually(t, "the deployed devices", func() bool { return r2.value("A_In") == "4" && r2.value("B_In") == "7" })
}
