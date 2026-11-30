//go:build !js

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
)

// The importers' -wiring (#1458 slice 15c): the wiring an import writes is
// what the project loads, an instance per struct tag, and the writes: the
// manifest already declares are the command members, no more.

func itImport(t *testing.T, run func([]string) int, dir string, args ...string) (string, int) {
	t.Helper()
	return captureRun(t, func() int { return run(append([]string{"import"}, append(args, "--out", dir)...)) })
}

func itImportOK(t *testing.T, run func([]string) int, dir string, args ...string) string {
	t.Helper()
	out, code := itImport(t, run, dir, args...)
	if code != 0 {
		t.Fatalf("import %v failed (%d):\n%s", args, code, out)
	}
	return out
}

// loadIT loads the imported directory as a project: the drivers: entry, the
// wiring and its types, and the contract types.
func loadIT(t *testing.T, dir, driverLine, wiringFile string, extra ...string) *project.Project {
	t.Helper()
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte("name: w\ntasks: [{ program: main.st, scan: 20ms }]\ndrivers:\n  - " + driverLine + "\nwiring-files: [" + wiringFile + "]\n")},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
	}
	for _, f := range append([]string{"hw_types.st", wiringFile}, extra...) {
		fsys[f] = &fstest.MapFile{Data: []byte(read(t, filepath.Join(dir, f)))}
	}
	for _, m := range []string{"snmp_manifest.yaml", "redfish_manifest.yaml", "prometheus_manifest.yaml"} {
		if raw, err := os.ReadFile(filepath.Join(dir, m)); err == nil {
			fsys[m] = &fstest.MapFile{Data: raw}
		}
	}
	proj, err := project.Load(fsys, "")
	if err != nil {
		t.Fatalf("the imported wiring does not load: %v", err)
	}
	return proj
}

func appendTo(t *testing.T, path, more string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(read(t, path)+more), 0o644); err != nil {
		t.Fatal(err)
	}
}

func exists(path string) bool { _, err := os.Stat(path); return err == nil }

var pduArgs = []string{"--tag", "PDU1", "--host", "192.0.2.5", "--walk", "../../snmp/testdata/pdu.snmpwalk"}

const pduWrites = `writes:
  - {name: PDU1_Outlet03_Cmd, tag: PDU1_Outlet03, member: On, oid: 1.3.6.1.4.1.3808.1.1.3.3.3.1.1.4.3, set: {true: 1, false: 2}}
  - {name: PDU1_Outlet04_Level, tag: PDU1_Outlet04, member: On, oid: 1.3.6.1.4.1.3808.1.1.3.3.3.1.1.4.4, set: {true: 1, false: 2}, kind: setting}
`

func TestSNMPImportWiringWithoutWritesHasNoCommands(t *testing.T) {
	dir := t.TempDir()
	out := itImportOK(t, runSnmp, dir, append(pduArgs, "--wiring")...)
	w := read(t, filepath.Join(dir, "snmp_wiring.yaml"))
	if strings.Contains(w, "to:") || strings.Contains(w, "Cmd.") {
		t.Errorf("a manifest with no writes: must wire no command:\n%s", w)
	}
	if exists(filepath.Join(dir, "tags", "snmp.yaml")) {
		t.Error("-wiring wrote the tag file the instances replace")
	}
	if ty := read(t, filepath.Join(dir, "snmp_wiring_types.st")); strings.Contains(ty, "Cmd :") {
		t.Errorf("no writes: in the manifest, so no Cmd group:\n%s", ty)
	}
	if !strings.Contains(out, "no writes: in the manifest") {
		t.Errorf("the report does not say writes stay off:\n%s", out)
	}
	if !strings.Contains(w, "{ name: PDU1_Outlet03, type: PDUOutletWired, params: { tag: PDU1_Outlet03 } }") {
		t.Errorf("an instance per tag, named after it:\n%s", w)
	}
	loadIT(t, dir, "{ type: snmp, manifest: snmp_manifest.yaml }", "snmp_wiring.yaml", "snmp_wiring_types.st")
}

func TestSNMPImportWiringWiresTheWritesTheManifestDeclares(t *testing.T) {
	dir := t.TempDir()
	itImportOK(t, runSnmp, dir, pduArgs...)
	mp := filepath.Join(dir, "snmp_manifest.yaml")
	appendTo(t, mp, pduWrites) // a person adds the writes in a reviewed diff
	hand := read(t, mp)
	out := itImportOK(t, runSnmp, dir, append(pduArgs, "--wiring")...)

	if m := read(t, mp); m != hand {
		t.Errorf("a -wiring import rewrote the manifest a person added writes to:\n%s", m)
	}
	w := read(t, filepath.Join(dir, "snmp_wiring.yaml"))
	for _, want := range []string{
		`Cmd.On: { to: snmp, write: "{write_On}", event: true, readback: On }`, // the action: a press
		`Cmd.On: { to: snmp, write: "{write_On}", readback: On }`,              // the setting: a level
		"write_On: PDU1_Outlet03_Cmd",
		"write_On: PDU1_Outlet04_Level",
	} {
		if !strings.Contains(w, want) {
			t.Errorf("wiring lacks %q:\n%s", want, w)
		}
	}
	for _, want := range []string{"PDU1_Outlet03.Cmd.On takes over write PDU1_Outlet03_Cmd", "its scalar command tag PDU1_Outlet03_Cmd stops sending"} {
		if !strings.Contains(out, want) {
			t.Errorf("the report lacks %q:\n%s", want, out)
		}
	}
	types := read(t, filepath.Join(dir, "snmp_wiring_types.st"))
	if !strings.Contains(types, "EXTENDS PDUOutlet") || !strings.Contains(types, "Cmd : PDUOutletCmd") {
		t.Errorf("the Cmd extension:\n%s", types)
	}
	// Outlets with no write, an action and a setting differ in shape: three wirings.
	if !strings.Contains(types, "PDUOutletWired1") || !strings.Contains(types, "PDUOutletWired3") {
		t.Errorf("an action and a setting on one hw type are two types:\n%s", types)
	}
	loadIT(t, dir, "{ type: snmp, manifest: snmp_manifest.yaml }", "snmp_wiring.yaml", "snmp_wiring_types.st")

	// Same bytes on a re-run from the same manifest.
	again := t.TempDir()
	if err := os.WriteFile(filepath.Join(again, "snmp_manifest.yaml"), []byte(read(t, mp)), 0o644); err != nil {
		t.Fatal(err)
	}
	itImportOK(t, runSnmp, again, append(pduArgs, "--wiring")...)
	if read(t, filepath.Join(again, "snmp_wiring.yaml")) != w || read(t, filepath.Join(again, "snmp_wiring_types.st")) != types {
		t.Error("a second import differs from the first")
	}
}

func TestSNMPImportWiringRefusesAWriteOnATagItDoesNotMake(t *testing.T) {
	dir := t.TempDir()
	itImportOK(t, runSnmp, dir, pduArgs...)
	mp := filepath.Join(dir, "snmp_manifest.yaml")
	appendTo(t, mp, "writes:\n  - {name: GONE_Cmd, tag: GONE_Outlet01, member: On, oid: 1.3.6.1.4.1.3808.1.1.3.3.3.1.1.4.1, set: {true: 1, false: 2}}\n")
	before := read(t, mp)
	out, code := itImport(t, runSnmp, dir, append(pduArgs, "--wiring")...)
	if code == 0 {
		t.Fatalf("a write on a tag the import does not make was accepted:\n%s", out)
	}
	if read(t, mp) != before || exists(filepath.Join(dir, "snmp_wiring.yaml")) {
		t.Error("a refused import wrote files")
	}
}

// Without -wiring nothing changes: the tag file is written and a manifest
// holding writes is refused as a hand edit, as before.
func TestSNMPImportWithoutWiringIsAsItWas(t *testing.T) {
	dir := t.TempDir()
	itImportOK(t, runSnmp, dir, pduArgs...)
	if !exists(filepath.Join(dir, "tags", "snmp.yaml")) || exists(filepath.Join(dir, "snmp_wiring.yaml")) {
		t.Error("a plain import wrote wiring, or no tag file")
	}
	appendTo(t, filepath.Join(dir, "snmp_manifest.yaml"), pduWrites)
	if _, code := itImport(t, runSnmp, dir, pduArgs...); code == 0 {
		t.Error("a plain import replaced a hand-edited manifest")
	}
}

func TestRedfishImportWiring(t *testing.T) {
	args := []string{"--tag", "NODE1", "--user", "admin", "--password-env", "NODE1_BMC_PASSWORD", "--mockup", redfishFixture("supermicro-x14"), "--host", "https://bmc1", "--insecure"}
	dir := t.TempDir()
	itImportOK(t, runRedfish, dir, args...)
	w := read(t, filepath.Join(dir, "redfish_manifest.yaml"))
	if strings.Contains(w, "\nwrites:") {
		t.Fatalf("the importer generated a write:\n%s", w)
	}
	// Writes off: no command.
	itImportOK(t, runRedfish, dir, append(args, "--wiring")...)
	if y := read(t, filepath.Join(dir, "redfish_wiring.yaml")); strings.Contains(y, "to:") {
		t.Errorf("no writes: in the manifest, but the wiring has a command:\n%s", y)
	}
	loadIT(t, dir, "{ type: redfish, manifest: redfish_manifest.yaml }", "redfish_wiring.yaml", "redfish_wiring_types.st")

	// The write a person declares: one press member per reset.
	appendTo(t, filepath.Join(dir, "redfish_manifest.yaml"), "writes:\n  - name: NODE1_PowerCmd\n    tag: NODE1\n    member: PowerOn\n    target: /redfish/v1/Systems/1/Actions/ComputerSystem.Reset\n")
	out := itImportOK(t, runRedfish, dir, append(args, "--wiring")...)
	y := read(t, filepath.Join(dir, "redfish_wiring.yaml"))
	for _, want := range []string{"Cmd.PowerOn:", "Cmd.GracefulOff:", "Cmd.ForceOff:", "Cmd.Restart:", "value: 4, event: true, readback: PowerOn", "write_Restart: NODE1_PowerCmd"} {
		if !strings.Contains(y, want) {
			t.Errorf("wiring lacks %q:\n%s", want, y)
		}
	}
	if !strings.Contains(out, "its scalar command tag NODE1_PowerCmd stops sending") {
		t.Errorf("the report does not name the claimed write:\n%s", out)
	}
	loadIT(t, dir, "{ type: redfish, manifest: redfish_manifest.yaml }", "redfish_wiring.yaml", "redfish_wiring_types.st")

	// A write that fixes the reset makes that one member, and the value
	// survives the import.
	dir2 := t.TempDir()
	itImportOK(t, runRedfish, dir2, args...)
	appendTo(t, filepath.Join(dir2, "redfish_manifest.yaml"), "writes:\n  - name: NODE1_PowerCmd\n    tag: NODE1\n    member: PowerOn\n    target: /redfish/v1/Systems/1/Actions/ComputerSystem.Reset\n    value: 3\n")
	itImportOK(t, runRedfish, dir2, append(args, "--wiring")...)
	y2 := read(t, filepath.Join(dir2, "redfish_wiring.yaml"))
	if !strings.Contains(y2, "Cmd.ForceOff:") || strings.Contains(y2, "Cmd.Restart:") {
		t.Errorf("value: 3 is the one reset ForceOff:\n%s", y2)
	}
	if !strings.Contains(read(t, filepath.Join(dir2, "redfish_manifest.yaml")), "value: 3") {
		t.Error("the import dropped the write's fixed value")
	}
	loadIT(t, dir2, "{ type: redfish, manifest: redfish_manifest.yaml }", "redfish_wiring.yaml", "redfish_wiring_types.st")
}

func TestPrometheusImportWiring(t *testing.T) {
	dir := t.TempDir()
	itImportOK(t, runPrometheus, dir, "--tag", "HOST1", "--url", "http://127.0.0.1:9100/metrics", "--file", "../../prom/testdata/workstation.prom", "--wiring")
	y := read(t, filepath.Join(dir, "prometheus_wiring.yaml"))
	if strings.Contains(y, "to:") || !strings.Contains(y, "{ name: HOST1") {
		t.Errorf("an exporter is read-only: instances, no command:\n%s", y)
	}
	if exists(filepath.Join(dir, "tags", "prometheus.yaml")) {
		t.Error("-wiring wrote the tag file")
	}
	loadIT(t, dir, "{ type: prometheus, manifest: prometheus_manifest.yaml }", "prometheus_wiring.yaml", "prometheus_wiring_types.st")
}

// --force rewrites a manifest whose generated part changed (here the host a
// person edited), and the writes it carries keep their kind and fixed
// value. Without --force that is the refusal a hand edit always gave.
func TestImportWiringForceKeepsWritesKindAndValue(t *testing.T) {
	dir := t.TempDir()
	itImportOK(t, runSnmp, dir, pduArgs...)
	mp := filepath.Join(dir, "snmp_manifest.yaml")
	appendTo(t, mp, pduWrites)
	if err := os.WriteFile(mp, []byte(strings.Replace(read(t, mp), "192.0.2.5", "192.0.2.9", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, code := itImport(t, runSnmp, dir, append(pduArgs, "--wiring")...); code == 0 {
		t.Fatal("a manifest with a changed generated part was replaced without --force")
	}
	itImportOK(t, runSnmp, dir, append(pduArgs, "--wiring", "--force")...)
	m := read(t, mp)
	if !strings.Contains(m, "writes:") || !strings.Contains(m, "PDU1_Outlet04_Level") || !strings.Contains(m, "set: {false: 2, true: 1}, kind: setting}") {
		t.Errorf("a forced import dropped a write or its kind:\n%s", m)
	}
	// And what it rewrote is what a plain re-import keeps.
	itImportOK(t, runSnmp, dir, append(pduArgs, "--wiring")...)

	args := []string{"--tag", "NODE1", "--user", "admin", "--password-env", "NODE1_BMC_PASSWORD", "--mockup", redfishFixture("supermicro-x14"), "--host", "https://bmc1", "--insecure"}
	rd := t.TempDir()
	itImportOK(t, runRedfish, rd, args...)
	rp := filepath.Join(rd, "redfish_manifest.yaml")
	appendTo(t, rp, "writes:\n  - name: NODE1_PowerCmd\n    tag: NODE1\n    member: PowerOn\n    target: /redfish/v1/Systems/1/Actions/ComputerSystem.Reset\n    value: 3\n")
	if err := os.WriteFile(rp, []byte(strings.Replace(read(t, rp), "Supermicro SYS-112B-WR", "edited", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	itImportOK(t, runRedfish, rd, append(args, "--wiring", "--force")...)
	if r := read(t, rp); !strings.Contains(r, "value: 3") || !strings.Contains(r, "NODE1_PowerCmd") {
		t.Errorf("a forced import dropped the fixed value:\n%s", r)
	}
}
