package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/virtdev"
	"github.com/joyautomation/nautilus/wiring"
)

// #1458 slice 16: an IO-Link master's port device in device-commands:
// members, end to end on the wire against the master's virtual twin, beside
// the same project in tags mode. The port decodes, checks its identity and
// gates its process data out the same in both; members mode spells it
// LEVEL1.Cmd.<item> and LEVEL1.Cmd.Rearm (event:), and nothing else reaches
// the gate.

const levelIODD = "acme-level100-20261118-IODD1.1.xml"

// Level100's identity and process data in (Level -12.5).
const (
	portVendor, portDevice = 65261, 1048577
	portImage              = "fe0dffd1"
)

func portsProjectIn(t *testing.T, dir, endpoint string, members bool) {
	t.Helper()
	key, cmd := "", func(item string) string { return "LEVEL1_" + item }
	if members {
		key, cmd = "device-commands: members\n", func(item string) string { return "LEVEL1.Cmd." + item }
	}
	files := map[string]string{
		project.ManifestName: `name: ports
tasks: [{ program: main.st, scan: 20ms }]
` + key + `devices:
  - { name: PF1, profile: pepperl-fuchs-ice3, endpoint: "` + endpoint + `", points: ["Port1_*"], ports: { 1: { name: LEVEL1, iodd: ` + levelIODD + ` } } }
tags:
  - { name: Teach, role: setpoint, type: BOOL, init: false }
  - { name: Mode,  role: setpoint, type: USINT, init: 0 }
  - { name: Lock,  role: setpoint, type: BOOL, init: false }
  - { name: Seen,  role: state, type: REAL }
`,
		// Seen reads the port's struct: naut check must know its type in both
		// modes (stproject.DeviceTypes).
		"main.st": fmt.Sprintf("PROGRAM Main\nSeen := LEVEL1.Level;\n%s := Teach;\n%s := Mode;\n%s := Lock;\nEND_PROGRAM\n", cmd("Teach"), cmd("Mode"), cmd("Lock")),
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile("../../iolink/iodd/testdata/" + levelIODD)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "iodd"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "iodd", levelIODD), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// portsObservation is what one mode showed.
type portsObservation struct {
	connections int
	steps       []string // the device's process data out at each step
}

func runPortsOnTheWire(t *testing.T, members bool) portsObservation {
	t.Helper()
	mode := map[bool]string{false: "tags", true: "members"}[members]
	identity, rearm := "LEVEL1__Identity", "LEVEL1__Rearm"
	if members {
		identity, rearm = "LEVEL1.Identity", "LEVEL1.Cmd.Rearm"
	}
	dir := t.TempDir()
	portsProjectIn(t, dir, "10.0.0.21", members)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatalf("%s: naut devices add exited %d", mode, code)
	}
	var code int
	if out := captureStdout(t, func() int { code = runCheck([]string{dir}); return code }); code != 0 {
		t.Fatalf("%s: naut check exited %d:\n%s", mode, code, out)
	}
	set, err := loadVirtualDevices(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	run, err := virtdev.Start(ctx, set, virtdev.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(run.Stop)
	dev := run.Runtime.Tags()
	setDev := func(path string, v any) {
		t.Helper()
		if err := dev.SetPath(path, v); err != nil {
			t.Fatalf("%s: device %s: %v", mode, path, err)
		}
	}
	setDev("PF1_Port1_PdiBytes", portImage)
	setDev("PF1_Port1_VendorID", int64(portVendor))
	setDev("PF1_Port1_DeviceID", int64(portDevice))
	setDev("PF1_Port1_PdiValid", true)
	pdo := func() string {
		v, _ := dev.ReadPath("PF1_Port1_PdoBytes")
		if s, ok := v.(string); ok {
			return s
		}
		if iv, ok := v.(ir.Value); ok {
			return iv.S
		}
		return fmt.Sprint(v)
	}
	pdoValid := func() bool { return dev.Bool("PF1_Port1_PdoValid") }

	portsProjectIn(t, dir, run.Endpoints[0].Listen, members)
	proj, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatalf("%s: %v", mode, err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("%s: the program does not compile: %v", mode, err)
	}
	drv := proj.Runtime.Driver
	drv.(interface{ Start(context.Context) }).Start(ctx)
	done := make(chan struct{})
	rctx, stop := context.WithCancel(ctx)
	go func() { rt.Run(rctx); close(done) }()
	t.Cleanup(func() {
		stop()
		<-done
		drv.(interface{ Stop() }).Stop()
	})
	var obs portsObservation
	obs.connections = len(proj.Drivers()) // one session each: a port has none of its own
	tags := rt.Tags()
	num := func(path string) int64 {
		v, _ := tags.ReadPath(path)
		switch x := v.(type) {
		case int64:
			return x
		case ir.Value:
			return x.I
		}
		return -1
	}
	real := func(path string) float64 {
		v, _ := tags.ReadPath(path)
		switch x := v.(type) {
		case float64:
			return x
		case ir.Value:
			return x.F
		}
		return 0
	}
	settle := func() { time.Sleep(400 * time.Millisecond) }
	step := func(name string) {
		obs.steps = append(obs.steps, fmt.Sprintf("%s: pdo %s valid %v identity %d", name, pdo(), pdoValid(), num(identity)))
	}

	// The right device at power-up: decoded, identity Ok, armed, the program's
	// values out (Teach, Mode 5, Lock = 8b), then the valid flag.
	waitFor(t, mode+": the port decodes the master's bytes", func() bool { return real("LEVEL1.Level") == -12.5 && num(identity) == 0 })
	for k, v := range map[string]any{"Teach": true, "Mode": int64(5), "Lock": true} {
		if err := tags.SetPath(k, v); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, mode+": the program's values reach the device through the gate", func() bool { return pdo() == "8b" && pdoValid() })
	step("armed")

	// A swapped sensor: the fault, the items Bad (Identity is the check's own
	// answer), the flag taken away.
	setDev("PF1_Port1_DeviceID", int64(portDevice+100))
	waitFor(t, mode+": the identity fault", func() bool { return num(identity) == 2 })
	waitFor(t, mode+": the flag goes down", func() bool { return !pdoValid() })
	if q := rt.TagQuality("LEVEL1.Level"); q != nio.Bad {
		t.Errorf("%s: wrong device: LEVEL1.Level quality %v, want Bad as tags mode gives", mode, q)
	}
	if members {
		mq := rt.InstanceMemberQualities()["LEVEL1"]
		if mq["LEVEL1.Level"] != nio.Bad || mq["LEVEL1.Temperature"] != nio.Bad {
			t.Errorf("members: the Sparkplug per-member quality %v, want Level and Temperature Bad", mq)
		}
		if q, said := mq["LEVEL1.Identity"]; said && q != nio.Good {
			t.Errorf("members: Identity quality %v, want Good: the check's own answer", q)
		}
	}
	step("wrong device")

	// P1: Rearm forced TRUE through the fault, and a forced level, never get
	// past the gate: the right device back waits for a press.
	waitFor(t, mode+": the Rearm force is taken", func() bool { return tags.Force(rearm, true) == nil })
	forcedMode := "LEVEL1_Mode"
	if members {
		forcedMode = "LEVEL1.Cmd.Mode"
	}
	if err := tags.Force(forcedMode, int64(7)); err != nil {
		t.Fatalf("%s: force %s: %v", mode, forcedMode, err)
	}
	settle()
	if pdo() != "8b" || pdoValid() {
		t.Errorf("%s: a forced level reached a wrong device: pdo %s valid %v", mode, pdo(), pdoValid())
	}
	setDev("PF1_Port1_DeviceID", int64(portDevice))
	waitFor(t, mode+": the right device back, awaiting a re-arm", func() bool { return num(identity) == 4 })
	settle()
	if num(identity) != 4 || pdo() != "8b" || pdoValid() {
		t.Errorf("%s: a held Rearm TRUE re-armed the port by itself: identity %d pdo %s valid %v", mode, num(identity), pdo(), pdoValid())
	}
	step("right device, Rearm forced TRUE")

	// P2: the release sends no press.
	tags.Unforce(rearm)
	tags.Unforce(forcedMode)
	settle()
	if num(identity) != 4 || pdoValid() {
		t.Errorf("%s: releasing the Rearm force pressed it: identity %d valid %v", mode, num(identity), pdoValid())
	}
	step("released")

	// A press: the program's CURRENT values (Mode 2, nothing else = 04).
	for k, v := range map[string]any{"Teach": false, "Mode": int64(2), "Lock": false} {
		if err := tags.SetPath(k, v); err != nil {
			t.Fatal(err)
		}
	}
	settle()
	if members {
		if errs := tags.Write([]runtime.WriteOp{{Path: rearm, Value: true}}); errs[0] != nil {
			t.Fatalf("members: press: %v", errs[0])
		}
	} else {
		if errs := tags.Write([]runtime.WriteOp{{Path: rearm, Value: false}}); errs[0] != nil {
			t.Fatalf("tags: release: %v", errs[0])
		}
		settle()
		if errs := tags.Write([]runtime.WriteOp{{Path: rearm, Value: true}}); errs[0] != nil {
			t.Fatalf("tags: press: %v", errs[0])
		}
	}
	waitFor(t, mode+": a press re-arms with the current values", func() bool { return num(identity) == 0 && pdo() == "04" && pdoValid() })
	step("pressed")

	if members {
		// Ruling 1: the tags mode's names and the master's hidden bindings
		// are nothing an outside write reaches.
		for _, path := range []string{"LEVEL1_Teach", "LEVEL1__Rearm", "PF1.Cmd.Port1_PdoBytes", "PF1.Cmd.Port1_PdoValid", "PF1_Port1_PdoBytes"} {
			if errs := tags.Write([]runtime.WriteOp{{Path: path, Value: "ff"}}); errs[0] == nil {
				t.Errorf("members: a write to %s was taken", path)
			}
		}
		settle()
		if pdo() != "04" {
			t.Errorf("members: the device's process data out moved to %s after writes to other names", pdo())
		}
		for _, td := range proj.Runtime.Tags {
			if strings.Contains(td.Name, "Pdo") || strings.HasPrefix(td.Name, "LEVEL1_") || td.Name == "LEVEL1__Online" {
				t.Errorf("members: tag %s is declared", td.Name)
			}
		}
	}
	return obs
}

func TestPortDevicesOnTheWireBothModes(t *testing.T) {
	tags := runPortsOnTheWire(t, false)
	members := runPortsOnTheWire(t, true)
	if tags.connections != members.connections || members.connections == 0 {
		t.Errorf("connections: tags %d, members %d: a port must ride its master's session", tags.connections, members.connections)
	}
	if strings.Join(tags.steps, "\n") != strings.Join(members.steps, "\n") {
		t.Errorf("the modes differ:\n tags:\n  %s\n members:\n  %s", strings.Join(tags.steps, "\n  "), strings.Join(members.steps, "\n  "))
	}
}

// Until slice 16b renames port names, naut devices migrate refuses a
// project with ports, naming what to rename by hand, and writes nothing;
// naut check does not suggest it there.
func TestMigrateRefusesPortsUntil16b(t *testing.T) {
	dir := t.TempDir()
	portsProjectIn(t, dir, "10.0.0.21", false)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatal("devices add")
	}
	before, _ := os.ReadFile(filepath.Join(dir, project.ManifestName))
	errOut, code := captureStderr(t, func() int { return runDevicesMigrate([]string{dir}, io.Discard) })
	if code == 0 {
		t.Fatal("migrate ran on a project with ports")
	}
	for _, want := range []string{"slice 16b", "LEVEL1_<item> to LEVEL1.Cmd.<item>", "LEVEL1__Rearm to LEVEL1.Cmd.Rearm"} {
		if !strings.Contains(errOut, want) {
			t.Errorf("migrate's refusal lacks %q:\n%s", want, errOut)
		}
	}
	after, _ := os.ReadFile(filepath.Join(dir, project.ManifestName))
	if string(after) != string(before) {
		t.Error("migrate changed the manifest before refusing")
	}
	out := captureStdout(t, func() int { runCheck([]string{dir}); return 0 })
	if strings.Contains(out, "naut devices migrate") {
		t.Errorf("check suggests migrate for a project with ports:\n%s", out)
	}
}

// naut devices render -wiring shows a master's ports, with the note that
// devices: rows produce them, as comments: what it offers to paste passes
// wiring.Check on its own, never an iolink-port source written by hand.
func TestRenderShowsPortsAndWhatItPastesChecks(t *testing.T) {
	for _, members := range []bool{false, true} {
		dir := t.TempDir()
		portsProjectIn(t, dir, "10.0.0.21", members)
		if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
			t.Fatal("devices add")
		}
		var out strings.Builder
		if code := runDevicesRender([]string{"-wiring", dir}, &out); code != 0 {
			t.Fatalf("members %v: render exited %d", members, code)
		}
		text := out.String()
		k := strings.Index(text, "\nwirings:\n")
		n := strings.Index(text, "\n# IO-Link port devices and their masters: produced by devices: rows with ports:")
		if k < 0 || n < k {
			t.Fatalf("members %v: no wiring or no ports note:\n%s", members, text)
		}
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "iolink-port") && !strings.HasPrefix(line, "#") {
				t.Errorf("members %v: an iolink-port line is offered to paste: %q", members, line)
			}
		}
		if !strings.Contains(text[n:], "driver: iolink-port") || !strings.Contains(text[n:], "name: LEVEL1") || !strings.Contains(text[n:], "name: PF1") {
			t.Errorf("members %v: the ports block does not show the port, its source and its master:\n%s", members, text[n:])
		}
		f, err := wiring.Decode("pasted.yaml", []byte(text[k+1:n+1]))
		if err != nil {
			t.Fatalf("members %v: the pasteable part does not decode: %v", members, err)
		}
		if ps := wiring.Check([]*wiring.File{f}, wiring.Env{}); len(ps) != 0 {
			t.Errorf("members %v: the pasteable part fails wiring.Check: %v", members, ps)
		}
		// And the ports block, pasted as written (uncommented), is refused,
		// naming the fix.
		var portsYAML strings.Builder
		for _, line := range strings.Split(text[n+1:], "\n")[1:] {
			portsYAML.WriteString(strings.TrimPrefix(line, "#   ") + "\n")
		}
		g, err := wiring.Decode("ports.yaml", []byte(portsYAML.String()))
		if err != nil {
			t.Fatalf("members %v: the ports block does not decode: %v\n%s", members, err, portsYAML.String())
		}
		ps := wiring.Check([]*wiring.File{g}, wiring.Env{})
		if len(ps) == 0 || !strings.Contains(fmt.Sprint(ps), "devices: row's ports: entry") {
			t.Errorf("members %v: the ports block pasted by hand: %v", members, ps)
		}
	}
}

// Under naut test the master's virtual twin answers in process, in both
// modes: the port decodes and checks its identity as on the wire, and the
// in-process face takes its commands (what reaches the device is pinned on
// the wire, TestPortDevicesOnTheWireBothModes).
func TestPortDevicesInNautTestBothModes(t *testing.T) {
	for _, members := range []bool{false, true} {
		dir := t.TempDir()
		portsProjectIn(t, dir, "10.0.0.21", members)
		if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
			t.Fatal("devices add")
		}
		identity := "LEVEL1__Identity"
		if members {
			identity = "LEVEL1.Identity"
		}
		files := map[string]string{
			virtdev.FileName: "model: { program: plant.st }\n",
			"plant.st":       "PROGRAM Plant\nPF1_Port1_PdiBytes := '" + portImage + "';\nPF1_Port1_VendorID := 65261;\nPF1_Port1_DeviceID := 1048577;\nPF1_Port1_PdiValid := TRUE;\nEND_PROGRAM\n",
			"main_test.yaml": `devices: true
tests:
  - name: the port reads, arms and sends
    steps:
      - advance: 1s
        expect: { "LEVEL1.Level": -12.5, "` + identity + `": 0 }
      - given: { Teach: true, Mode: 5, Lock: true }
        advance: 1s
`,
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if code := runTest([]string{dir}); code != 0 {
			t.Errorf("members %v: naut test exited %d", members, code)
		}
	}
}
