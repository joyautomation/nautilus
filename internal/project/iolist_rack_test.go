package project

import (
	"strings"
	"testing"
	"testing/fstest"
)

const rackList = `modules:
  - { id: S3, part: 1756-IB16, slot: 3, kind: DI, channels: 16, alias: "Local:3:I.Data.{ch}" }
  - { id: S4, part: 1756-OB16E, slot: 4, kind: DO, channels: 16, alias: "Local:4:O.Data.{ch}" }
signals:
  - { signal: WetWell.HiHi, tag: LSHH101, at: S3.2 }
  - { signal: WetWell.Horn, at: S4.0 }
`

const rackField = `name: s
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
io-list: io.yaml
target:
  logix:
    controller: Station
    processor: 1756-L85E
    revision: "38.11"
`

const rackBench = `name: s
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
io-list: { file: io.yaml, bind: false }
`

func tagByName(m *Manifest, name string) *TagConfig {
	for i := range m.Tags {
		if m.Tags[i].Name == name {
			return &m.Tags[i]
		}
	}
	return nil
}

// The field and bench manifests over one io.yaml (§3.5, §12): the Logix
// build declares each rack row's tag as an alias of its card's channel,
// which the writer reads from TagConfig.Alias; the bench declares the same
// names as plain tags, inputs as state, with no alias. A bound list with
// rack rows and no target.logix is IO009.
func TestIOListRackSharedList(t *testing.T) {
	fsys := ioProject(rackField, rackList)
	fsys["bench.yaml"] = &fstest.MapFile{Data: []byte(rackBench)}

	field := mustManifest(t, fsys)
	for name, want := range map[string]string{"LSHH101": "Local:3:I.Data.2", "WetWell_Horn": "Local:4:O.Data.0"} {
		tg := tagByName(field, name)
		if tg == nil || tg.Alias != want {
			t.Errorf("field %s: %+v, want alias %s", name, tg, want)
		}
	}
	if err := WiredOnTarget(field, "logix"); err != nil {
		t.Errorf("rack cards on Logix are what the writer carries: %v", err)
	}

	bench, err := ReadManifest(fsys, "bench.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"LSHH101", "WetWell_Horn"} {
		tg := tagByName(bench, name)
		if tg == nil || tg.Alias != "" {
			t.Errorf("bench %s: %+v, want a plain tag", name, tg)
		}
	}
	if tg := tagByName(bench, "LSHH101"); tg == nil || tg.Role != "state" {
		t.Errorf("bench input: %+v, want role state", tg)
	}

	noTarget := strings.Replace(rackField, "target:\n  logix:\n    controller: Station\n    processor: 1756-L85E\n    revision: \"38.11\"\n", "", 1)
	_, err = ReadManifest(ioProject(noTarget, rackList), "nautilus.yaml")
	if err == nil || !strings.Contains(err.Error(), "io.yaml:2: IO009: module S3 is a rack card") {
		t.Errorf("bound, no target.logix: %v", err)
	}
	benchLogix := strings.Replace(rackBench, "io-list: { file: io.yaml, bind: false }\n", "io-list: { file: io.yaml, bind: false }\ntarget:\n  logix:\n    controller: Station\n    processor: 1756-L85E\n    revision: \"38.11\"\n", 1)
	_, err = ReadManifest(ioProject(benchLogix, rackList), "nautilus.yaml")
	if err == nil || !strings.Contains(err.Error(), "nautilus.yaml: IO009: io-list: bind: false, and the project names target.logix") {
		t.Errorf("bindings off on a Logix build: %v", err)
	}
}

// A list's module bound to a driver reaches no controller: on a vendor
// target it is refused as a wired instance is, and bindings off is not.
func TestWiredOnTargetIOListModule(t *testing.T) {
	m := mustManifest(t, ioProject(ioManifest, ioList("192.168.20.20")))
	err := WiredOnTarget(m, "logix")
	if err == nil || !strings.Contains(err.Error(), "module RIO of the I/O list (io.yaml) is bound to driver modbus; the Logix writer does not carry driver bindings") || !strings.Contains(err.Error(), "make it a rack card (alias:, no driver:)") || !strings.Contains(err.Error(), "module P101 of the I/O list") {
		t.Errorf("logix: %v", err)
	}
	err = WiredOnTarget(m, "siemens")
	if err == nil || !strings.Contains(err.Error(), "the Siemens writer does not carry driver bindings") || strings.Contains(err.Error(), "rack card") {
		t.Errorf("siemens: %v", err)
	}
	off := strings.Replace(ioManifest, "drivers: [{ type: modbus, scan-rate: 20ms }]\nio-list: io.yaml\n", "io-list: { file: io.yaml, bind: false }\n", 1)
	if err := WiredOnTarget(mustManifest(t, ioProject(off, ioList("192.168.20.20"))), "logix"); err != nil {
		t.Errorf("bindings off binds nothing: %v", err)
	}
}

// A rack row on the point a tag's alias: already names is IO004 at the
// row: the manifest hands its aliases to iobind.
func TestIOListRackRowOnAHandAlias(t *testing.T) {
	fsys := ioProject(strings.Replace(rackField, "io-list: io.yaml\n", "io-list: io.yaml\ntags:\n  - { name: Horn2, role: output, type: BOOL, alias: \"LOCAL:4:O.Data.0\" }\n", 1), rackList)
	_, err := ReadManifest(fsys, "nautilus.yaml")
	if err == nil || !strings.Contains(err.Error(), "io.yaml:6: IO004: signal WetWell.Horn is Local:4:O.Data.0, which the tag Horn2 already aliases") {
		t.Errorf("got %v", err)
	}
}

// Rack rows reach a controller only as the Logix writer's aliases: with
// bindings off (the bench's manifest) a Logix build refuses them, and a
// Siemens build refuses them bound or not. The bench run itself, with no
// vendor target, is the shared list Q1 allows.
func TestWiredOnTargetRackRows(t *testing.T) {
	fsys := ioProject(rackField, rackList)
	fsys["bench.yaml"] = &fstest.MapFile{Data: []byte(rackBench)}
	bench, err := ReadManifest(fsys, "bench.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := WiredOnTarget(bench, "logix"); err == nil || !strings.Contains(err.Error(), "the I/O list (io.yaml) has rack rows and bindings off (io-list: bind: false), so it carries no aliases") {
		t.Errorf("bench on logix: %v", err)
	}
	for name, m := range map[string]*Manifest{"field": mustManifest(t, fsys), "bench": bench} {
		if err := WiredOnTarget(m, "siemens"); err == nil || !strings.Contains(err.Error(), "the I/O list (io.yaml) has Logix rack cards (alias:); the Siemens writer does not carry them") {
			t.Errorf("%s on siemens: %v", name, err)
		}
	}
	if err := WiredOnTarget(bench, "nautilus"); err != nil {
		t.Errorf("no vendor target: %v", err)
	}
}
