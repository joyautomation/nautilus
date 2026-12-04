package project

import (
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/internal/assetpages"
	"github.com/joyautomation/nautilus/modbus/slave"
	"github.com/joyautomation/nautilus/runtime"
)

const ioPlant = `areas: [{ id: Station }]
equipment:
  - { id: WetWell, area: Station, type: Tank }
  - { id: P101, area: Station }
`

func ioList(endpoint string) string {
	return `modules:
  - id: RIO
    driver: modbus
    endpoint: "` + endpoint + `"
    unit-id: 3
    groups:
      DI: { channels: 8, table: discrete }
      AI: { channels: 2, table: input, format: int16, raw: [0, 10000] }
      DO: { channels: 4, table: coil }
  - { id: P101, driver: modbus, endpoint: "` + endpoint + `", unit-id: 1 }
signals:
  - { signal: WetWell.Level, tag: LIT101_Level, at: RIO.AI0, range: [0, 100], unit: "%" }
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }
  - { signal: WetWell.Horn, at: RIO.DO1 }
  - { signal: P101.Running, kind: DI, at: P101, table: holding, address: 2000, format: "bit:0" }
  - { signal: P101.SpeedCmd, kind: AO, at: P101, table: holding, address: 2101, format: int16, scale: 0.01 }
  - { at: RIO.DI7, spare: true }
`
}

func ioProject(manifest, list string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml": {Data: []byte(manifest)},
		"main.st":       {Data: []byte("PROGRAM Main\nWetWell_Horn := LSHH101;\nEND_PROGRAM\n")},
		"plant.yaml":    {Data: []byte(ioPlant)},
		"io.yaml":       {Data: []byte(list)},
		// A type with no {tag}: what signal-only equipment may name.
		"asset-types/Tank.asset.yaml": {Data: []byte("type: Tank\ncomponent: Tank\n")},
	}
}

const ioManifest = `name: s
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
drivers: [{ type: modbus, scan-rate: 20ms }]
io-list: io.yaml
`

// A field build driven by the list: the rows' tags read and write the
// device at the channels and addresses the list gives, under the names the
// program uses, with no glue program and no manifest file.
func TestIOListEndToEnd(t *testing.T) {
	srv := slave.NewServer("127.0.0.1:0", nil)
	rio, vfd := srv.Unit(3), srv.Unit(1)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	rio.SetDiscrete(0, true)
	rio.SetInput(0, 2500) // 25.0 %
	vfd.SetHolding(2000, 1)

	// The module is a Modbus source named by its id, so its companion is
	// RIO__Online, declared where a program needs it, as for a manifest file.
	proj, err := Load(ioProject(ioManifest+"tags:\n  - { name: RIO__Online, role: input, type: BOOL }\n", ioList(srv.Addr())), "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	eventually(t, "the rows read the device", func() bool {
		lvl, _ := rt.Tags().ReadPath("LIT101_Level")
		f, _ := lvl.(float64)
		run, _ := rt.Tags().ReadPath("P101_Running")
		return f > 24.99 && f < 25.01 && run == true
	})
	eventually(t, "the program's output reaches channel DO1", func() bool { return rio.Coil(1) })
	eventually(t, "the module's companion says it answers", func() bool { return rt.Tags().Bool("RIO__Online") })
	if err := rt.Tags().SetPath("P101_SpeedCmd", 42.5); err != nil {
		t.Fatal(err)
	}
	eventually(t, "a written AO reaches its register", func() bool { return vfd.Holding(2101) == 4250 })
}

func TestIOListBindingsOff(t *testing.T) {
	proj, err := Load(ioProject(`name: s
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
io-list: { file: io.yaml, bind: false }
`, ioList("192.0.2.1")), "")
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]runtime.TagRole{}
	for _, d := range proj.Runtime.Tags {
		roles[d.Name] = d.Role
	}
	for name, want := range map[string]runtime.TagRole{"LIT101_Level": runtime.RoleState, "LSHH101": runtime.RoleState, "P101_Running": runtime.RoleState, "WetWell_Horn": runtime.RoleOutput, "P101_SpeedCmd": runtime.RoleOutput} {
		if roles[name] != want {
			t.Errorf("%s: role %v, want %v", name, roles[name], want)
		}
	}
	if l := proj.IOList(); l == nil || l.Bind || len(l.Tags) != 5 {
		t.Fatalf("IOList: %+v", l)
	}
	cfgs, err := composeDriverConfigs(mustManifest(t, ioProject(`name: s
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
io-list: { file: io.yaml, bind: false }
`, ioList("192.0.2.1"))))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cfgs {
		if strings.EqualFold(c.Type, "modbus") || c.ioList != nil {
			t.Errorf("bindings off adds no driver: %+v", c)
		}
	}
}

func mustManifest(t *testing.T, fsys fstest.MapFS) *Manifest {
	t.Helper()
	m, err := ReadManifest(fsys, "nautilus.yaml")
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// The list's bindings join the driver as a manifest file's would, with
// no manifest: file on the driver (the gate accepts a list-only driver),
// and with no drivers: entry at all (driver: modbus adds the one).
func TestIOListModbusManifest(t *testing.T) {
	for _, manifest := range []string{ioManifest, strings.Replace(ioManifest, "drivers: [{ type: modbus, scan-rate: 20ms }]\n", "", 1)} {
		m := mustManifest(t, ioProject(manifest, ioList("192.0.2.1")))
		cfgs, err := driverConfigs(m)
		if err != nil {
			t.Fatal(err)
		}
		if len(cfgs) != 1 || cfgs[0].ioList == nil {
			t.Fatalf("configs: %+v", cfgs)
		}
		mm, err := modbusManifest(nil, cfgs[0])
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, b := range mm.Tags {
			got = append(got, b.Name+" "+b.Source+" "+b.Table)
		}
		if len(mm.Sources) != 2 || strings.Join(got, ",") != "LIT101_Level RIO input,LSHH101 RIO discrete,WetWell_Horn RIO coil,P101_Running P101 holding,P101_SpeedCmd P101 holding" {
			t.Fatalf("sources %+v, bindings %v", mm.Sources, got)
		}
	}
}

func TestIOListLoadRefusals(t *testing.T) {
	base := ioManifest
	for _, c := range []struct {
		name, manifest, list string
		extra                map[string]string
		want                 string
	}{
		{"bind typo", strings.Replace(base, "io-list: io.yaml", "io-list: { file: io.yaml, bnd: false }", 1), ioList("192.0.2.1"), nil,
			`io-list: unknown key "bnd" (it takes file and bind)`},
		{"bind not a bool", strings.Replace(base, "io-list: io.yaml", "io-list: { file: io.yaml, bind: no-thanks }", 1), ioList("192.0.2.1"), nil,
			"io-list: bind: is true or false"},
		{"no file", strings.Replace(base, "io-list: io.yaml", "io-list: { bind: false }", 1), ioList("192.0.2.1"), nil,
			"io-list: needs file:"},
		{"missing file", strings.Replace(base, "io-list: io.yaml", "io-list: nope.yaml", 1), ioList("192.0.2.1"), nil,
			"io-list: open nope.yaml"},
		{"bind off on a field driver", strings.Replace(base, "io-list: io.yaml", "io-list: { file: io.yaml, bind: false }", 1), ioList("192.0.2.1"), nil,
			"nautilus.yaml: IO009: io-list: bind: false, and the project configures a field driver (modbus)"},
		{"no plant", strings.Replace(base, "plant: plant.yaml\n", "", 1), ioList("192.0.2.1"), nil,
			"io.yaml:12: IO001: signal WetWell.Level: the manifest names no plant:"},
		{"tag declared twice", base + "tags:\n  - { name: lshh101, role: input, type: BOOL }\n", ioList("192.0.2.1"), nil,
			"io.yaml:13: IO005: signal WetWell.HiHi declares the tag LSHH101, which tags: (or a tag file) declares too"},
		{"bad type", base, strings.Replace(ioList("192.0.2.1"), "kind: AO, at: P101", "kind: AO, type: FLOAT, at: P101", 1), nil,
			"io.yaml:16: IO003: signal P101.SpeedCmd: type FLOAT is not an IEC elementary type a signal can have"},
		{"DI type", base, strings.Replace(ioList("192.0.2.1"), "tag: LSHH101, at: RIO.DI0", "tag: LSHH101, at: RIO.DI0, type: INT", 1), nil,
			"io.yaml:13: IO003: signal WetWell.HiHi: type INT, and a DI is BOOL"},
		{"write overlaps a read", base, strings.Replace(ioList("192.0.2.1"), "address: 2101", "address: 2000", 1), nil,
			"io.yaml:16: IO004: signal P101.SpeedCmd and signal P101.Running (line 15) are both on P101 holding 2000"},
		{"two modbus drivers", strings.Replace(base, "drivers: [{ type: modbus, scan-rate: 20ms }]", "drivers: [{ type: modbus, name: a }, { type: modbus, name: b }]", 1), ioList("192.0.2.1"), nil,
			"module RIO names driver: modbus, and the project has more than one modbus driver"},
		{"unknown column", base, strings.Replace(ioList("192.0.2.1"), "address: 2000", "adress: 2000", 1), nil,
			`io.yaml:15: signal P101.Running: unknown key "adress" (did you mean address?)`},
		{"module on a device a wiring instance polls", base + pumpWiring + "instances:\n  - { name: Pump1, type: Pump, params: { endpoint: \"192.0.2.1\", unit-id: 3 } }\n", ioList("192.0.2.1"),
			map[string]string{"types.st": pumpTypes},
			"I/O list module RIO is on 192.0.2.1:502 unit 3, which the Modbus driver already polls as Pump1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fsys := ioProject(c.manifest, c.list)
			for k, v := range c.extra {
				fsys[k] = &fstest.MapFile{Data: []byte(v)}
			}
			_, err := Load(fsys, "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v\nwant %q", err, c.want)
			}
		})
	}
}

// An unscaled integer row is declared with its integer type and starts
// at an integer zero, bound or not.
func TestIOListIntegerRow(t *testing.T) {
	list := ioList("192.0.2.1") + "  - { signal: P101.Status, kind: AI, at: P101, table: holding, address: 2003, format: uint16 }\n"
	for _, manifest := range []string{ioManifest, strings.Replace(strings.Replace(ioManifest, "io-list: io.yaml", "io-list: { file: io.yaml, bind: false }", 1), "drivers: [{ type: modbus, scan-rate: 20ms }]\n", "", 1)} {
		proj, err := Load(ioProject(manifest, list), "")
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, d := range proj.Runtime.Tags {
			if d.Name == "P101_Status" {
				found = true
				if d.Type != "UINT" || d.Init != 0 {
					t.Errorf("P101_Status: type %q, init %#v", d.Type, d.Init)
				}
			}
		}
		if !found {
			t.Error("P101_Status is not declared")
		}
	}
}

func TestIOListConfigForms(t *testing.T) {
	for src, want := range map[string]IOListConfig{
		"io-list: io.yaml":                        {File: "io.yaml", Bind: true},
		"io-list: { file: io.yaml }":              {File: "io.yaml", Bind: true},
		"io-list: { file: io.yaml, bind: false }": {File: "io.yaml", Bind: false},
		"io-list: { file: io.yaml, bind: true }":  {File: "io.yaml", Bind: true},
	} {
		var m struct {
			IOList IOListConfig `yaml:"io-list"`
		}
		if err := yaml.Unmarshal([]byte(src), &m); err != nil || m.IOList != want {
			t.Errorf("%s: got %+v, %v", src, m.IOList, err)
		}
	}
}

// The plant's equipment WetWell and P101 have neither tag nor device: the
// list's signals are what they are (§9). naut check's plant rules accept
// them, and they get no generated asset page until slice 3.
func TestIOListSignalOnlyPlant(t *testing.T) {
	fsys := ioProject(ioManifest, ioList("192.0.2.1"))
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, errs, warns := proj.CheckPlant(fsys, nil, nil); len(errs)+len(warns) != 0 {
		t.Fatalf("errors %v, warnings %v", errs, warns)
	}
	if pages := assetpages.PlantAssets(proj.Plant, nil); len(pages) != 0 {
		t.Errorf("signal-only equipment has no page yet: %s", pages)
	}
	if proj.HMIPlant {
		t.Error("a plant of signal-only equipment gives no pages, so it is no HMI to build (naut check would say: nothing to build)")
	}
}

// A running project's I/O list is not edited live (Fable on #1720): a
// staged io.yaml that moves an output to another coil is refused by the
// io-list check alone, so it is applied by a restart and never by
// replacing a running source's bindings under a live program.
func TestIOListLiveEditIsRefused(t *testing.T) {
	srv := slave.NewServer("127.0.0.1:0", nil)
	srv.Unit(3)
	srv.Unit(1)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	list := ioList(srv.Addr())
	files := ioProject(ioManifest, list)
	r := startIORig(t, files, false)

	moved := withFile(files, "io.yaml", strings.Replace(list, "DO: { channels: 4, table: coil }", "DO: { channels: 4, base: 8, table: coil }", 1))
	v := r.io.Validate(r.io.Stage(moved, "upload", "test"))
	if v.Valid || !slices.Equal(failed(v), []string{"io-list"}) {
		t.Fatalf("an I/O list edit must be refused by the io-list check alone: valid %v, failed %v", v.Valid, failed(v))
	}
	if v := r.io.Validate(r.io.Stage(files, "upload", "test")); slices.Contains(failed(v), "io-list") {
		t.Errorf("an unchanged I/O list fails the io-list check: %v", failed(v))
	}
}
