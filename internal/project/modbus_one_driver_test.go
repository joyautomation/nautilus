//go:build !js

package project

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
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
	return fmt.Sprintf("sources:\n  - {id: %s, host: %s%s, unitid: %d}\ntags:\n  - {name: %s, source: %s, table: coil, address: 0, writable: true}\n", id, host, p, unit, tag, id)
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

// The error a's source on 192.0.2.10:502 unit 1 and b's source give.
func twoDriversErr(aSrc, bSrc string) string {
	return "drivers: modbus device 192.0.2.10:502 unit 1 is polled by driver a (source " + aSrc + ") and driver b (source " + bSrc + "): one device, two connections, and both may write it (the device keeps whichever write came last). Poll each device from one drivers: entry: move source " + bSrc + " into driver a (its manifest:, or driver: a on the wiring instance or I/O list module), or give it its own unit-id if a gateway fronts two devices"
}

func TestOneModbusDeviceTwoDriversRefused(t *testing.T) {
	for _, c := range []struct {
		name     string
		manifest string
		a, b     string
		want     string
	}{
		// The issue's repro: two manifest files, one coil, two writers.
		{"manifest and manifest", twoDriversManifest,
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"),
			mbFile("Skid2", "192.0.2.10", "", 1, "SkidRunB"),
			twoDriversErr("Skid", "Skid2")},
		// One device spelled two ways: an explicit 502, and host case.
		{"one device, explicit port", twoDriversManifest,
			mbFile("Skid", "192.0.2.10", "502", 1, "SkidRunA"),
			mbFile("Skid2", "192.0.2.10", "", 1, "SkidRunB"),
			twoDriversErr("Skid", "Skid2")},
		{"one device, host case", twoDriversManifest,
			mbFile("Skid", "Skid-GW.example", "", 1, "SkidRunA"),
			mbFile("Skid2", "skid-gw.EXAMPLE", "", 1, "SkidRunB"),
			strings.Replace(twoDriversErr("Skid", "Skid2"), "192.0.2.10", "skid-gw.example", 1)},
		// Entries with no name: are named after their type, and a wiring
		// instance cannot name one while there are two: the fix says so.
		{"unnamed entries", strings.NewReplacer(", name: a", "", ", name: b", "").Replace(twoDriversManifest),
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"),
			mbFile("Skid2", "192.0.2.10", "", 1, "SkidRunB"),
			"drivers: modbus device 192.0.2.10:502 unit 1 is polled by driver modbus (source Skid) and driver modbus-2 (source Skid2): one device, two connections, and both may write it (the device keeps whichever write came last). Poll each device from one drivers: entry: move source Skid2 into driver modbus (its manifest:, or give that entry a name: and name it in driver: on the wiring instance or I/O list module), or give it its own unit-id if a gateway fronts two devices"},
		// Reads alone are refused too: two connections to one device.
		{"read only on both", twoDriversManifest,
			strings.Replace(mbFile("Skid", "192.0.2.10", "", 1, "SkidRunA"), ", writable: true", "", 1),
			strings.Replace(mbFile("Skid2", "192.0.2.10", "", 1, "SkidRunB"), ", writable: true", "", 1),
			twoDriversErr("Skid", "Skid2")},
		// A wiring instance on driver b, on the device a's manifest polls.
		{"wiring instance and manifest", strings.Replace(twoDriversManifest, ", manifest: b.yaml", "", 1) +
			strings.Replace(pumpWiring, "driver: modbus", "driver: b", 1) +
			"instances:\n  - { name: P101, type: Pump, params: { endpoint: \"192.0.2.10\" } }\n",
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRun"), "",
			twoDriversErr("Skid", "P101")},
		// The I/O list module on driver b, on the device a's manifest polls.
		{"I/O list module and manifest", strings.Replace(twoDriversManifest, ", manifest: b.yaml", "", 1) +
			"plant: plant.yaml\nio-list: io.yaml\n",
			mbFile("Skid", "192.0.2.10", "", 1, "SkidRun"), "",
			twoDriversErr("Skid", "P101")},
	} {
		t.Run(c.name, func(t *testing.T) {
			fsys := twoDriversProject(c.manifest, c.a, c.b)
			if strings.Contains(c.manifest, "io-list:") {
				fsys["plant.yaml"] = &fstest.MapFile{Data: []byte(ioPlant)}
				fsys["io.yaml"] = &fstest.MapFile{Data: []byte(`modules:
  - { id: P101, driver: b, endpoint: "192.0.2.10", unit-id: 1 }
signals:
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0" }
  - { signal: P101.SpeedCmd, kind: AO, at: P101, table: holding, address: 2101, format: int16 }
`)}
				fsys["asset-types/Tank.asset.yaml"] = &fstest.MapFile{Data: []byte("type: Tank\ncomponent: Tank\n")}
			}
			_, err := Load(fsys, "")
			if err == nil || err.Error() != c.want {
				t.Fatalf("got  %v\nwant %s", err, c.want)
			}
		})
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
	want := fmt.Sprintf("modbus device 127.0.0.1:%d unit 1 is polled by driver a (source DEV_A) and driver b (source DEV_B)", pa)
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
