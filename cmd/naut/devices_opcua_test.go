package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/virtdev"
)

// opcuaProject writes a project with an OPC UA IO-Link master declared by
// profile, the row's endpoint being endpoint, and a program that reads the
// device's struct and its driver's companion and writes a command tag.
func opcuaProject(t *testing.T, dir, endpoint string) { opcuaProjectIn(t, dir, endpoint, false) }

// opcuaProjectIn is opcuaProject in device-commands: members mode when
// members is set. An IO-Link master's port points are no master commands
// there (#1458 slice 16, rulings A and B of #1549: a port's process data out
// is written by its port device alone), and the ice3 has no other writable
// point, so the members program reads the port's PdoU32 back instead (a
// from: member, into Cmd) of writing it.
func opcuaProjectIn(t *testing.T, dir, endpoint string, members bool) {
	t.Helper()
	key, command := "", "PF1_Port1_PdoU32 := Cmd"
	if members {
		key, command = "device-commands: members\n", "Cmd := PF1.Port1_PdoU32"
	}
	if err := os.WriteFile(filepath.Join(dir, project.ManifestName), []byte(`name: iolm
tasks: [{ program: main.st, scan: 20ms }]
`+key+`devices:
  - { name: PF1, profile: pepperl-fuchs-ice3, endpoint: "`+endpoint+`", points: [Port1_PdiU32, Port1_PdoU32] }
tags:
  - { name: Seen, role: state, type: UDINT }
  - { name: Up,   role: state, type: BOOL }
  - { name: Cmd,  role: setpoint, type: UDINT, init: 0 }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.st"), []byte(`PROGRAM Main
Seen := PF1.Port1_PdiU32;
Up := PF1__Online;
`+command+`;
END_PROGRAM
`), 0o644); err != nil {
		t.Fatal(err)
	}
}

// An OPC UA devices: row end to end: naut check passes and says the
// device is bound by namespace index (the profile's URI is a stand-in),
// and the project's own driver, built by Load from the row, reads the
// device's struct from its virtual twin on the wire and writes a command
// tag through to it.
func TestDevicesOPCUARowOnTheWire(t *testing.T) {
	dir := t.TempDir()
	opcuaProject(t, dir, "10.0.0.21")
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatalf("naut devices add exited %d", code)
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{dir}); return code })
	if code != 0 {
		t.Fatalf("naut check exited %d:\n%s", code, out)
	}
	if !strings.Contains(out, "warning: device PF1 binds by namespace index 1") {
		t.Errorf("naut check does not warn of the index-only binding:\n%s", out)
	}
	// The driver a row makes is the profiles' documented security None,
	// which needs no certificate store, and naut check says so: a row
	// cannot set its own security yet, and a device that offers more is
	// not downgraded without a word.
	if strings.Contains(out, "pki-dir") {
		t.Errorf("naut check warns of a certificate store:\n%s", out)
	}
	if !strings.Contains(out, "warning: device PF1 connects with security None, anonymous") {
		t.Errorf("naut check does not warn that the device connects unsecured:\n%s", out)
	}

	var b strings.Builder
	if code := runDevicesRender([]string{dir}, &b); code != 0 {
		t.Fatalf("naut devices render exited %d", code)
	}
	for _, want := range []string{"# opcua PF1 (driver PF1, opc.tcp://10.0.0.21:4840, security None, anonymous)", "PF1.Port1_PdiU32  read", "PF1_Port1_PdoU32  write", "(by index)"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("render lacks %q:\n%s", want, b.String())
		}
	}
	if strings.Contains(b.String(), "# modbus") {
		t.Errorf("render shows a Modbus driver for an OPC UA device:\n%s", b.String())
	}

	set, err := loadVirtualDevices(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, err := virtdev.Start(ctx, set, virtdev.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer run.Stop()
	if len(run.Endpoints) != 1 || run.Endpoints[0].Endpoint != "opc.tcp://10.0.0.21:4840" {
		t.Fatalf("endpoints %+v, want PF1 standing in for opc.tcp://10.0.0.21:4840", run.Endpoints)
	}
	if err := run.Runtime.Tags().SetPath("PF1_Port1_PdiU32", int64(4242)); err != nil {
		t.Fatal(err)
	}

	opcuaProject(t, dir, run.Endpoints[0].Listen) // the project's driver, dialling the wire face
	proj, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("the program does not compile against the device: %v", err)
	}
	drv := proj.Runtime.Driver
	drv.(interface{ Start(context.Context) }).Start(ctx)
	done := make(chan struct{})
	rctx, stop := context.WithCancel(ctx)
	go func() { rt.Run(rctx); close(done) }()
	defer func() {
		stop()
		<-done
		drv.(interface{ Stop() }).Stop()
	}()
	waitFor(t, "the program reads the device's struct and its driver's companion", func() bool {
		v, _ := rt.Tags().ReadPath("Seen")
		iv, isIR := v.(ir.Value)
		return rt.Tags().Bool("Up") && ((isIR && iv.I == 4242) || v == int64(4242))
	})
	q := drv.(interface{ Quality() map[string]nio.Quality }).Quality()
	if q["PF1"] != nio.Good && q["PF1"] != 0 {
		t.Errorf("PF1's quality %v, want Good: %v", q["PF1"], q)
	}
	for name, qv := range q {
		if strings.HasPrefix(name, "PF1.") || (name == "PF1_Port1_PdoU32" && qv != nio.Good) {
			t.Errorf("quality reports %s (%v): a member, or a command as not Good", name, qv)
		}
	}
	// The first push is the driver's start-up baseline, recorded and not
	// sent, so the command is a change made after it.
	if err := rt.Tags().SetPath("Cmd", int64(777)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the command tag's write reaches the device", func() bool {
		v, ok := run.Runtime.Tags().ReadPath("PF1_Port1_PdoU32")
		iv, isIR := v.(ir.Value)
		return ok && ((isIR && iv.I == 777) || v == int64(777))
	})
}

// An OPC UA row in members mode, end to end through the virtual device on
// the wire: the same struct and companion, and a port's process data out
// read back as a member (not written: rulings A and B of #1549).
func TestDevicesOPCUARowOnTheWireMembers(t *testing.T) {
	dir := t.TempDir()
	opcuaProjectIn(t, dir, "10.0.0.21", true)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatalf("naut devices add exited %d", code)
	}
	var code int
	out := captureStdout(t, func() int { code = runCheck([]string{dir}); return code })
	if code != 0 {
		t.Fatalf("naut check exited %d:\n%s", code, out)
	}
	set, err := loadVirtualDevices(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, err := virtdev.Start(ctx, set, virtdev.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer run.Stop()
	if err := run.Runtime.Tags().SetPath("PF1_Port1_PdiU32", int64(4242)); err != nil {
		t.Fatal(err)
	}
	opcuaProjectIn(t, dir, run.Endpoints[0].Listen, true)
	proj, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("the program does not compile against the device: %v", err)
	}
	drv := proj.Runtime.Driver
	drv.(interface{ Start(context.Context) }).Start(ctx)
	done := make(chan struct{})
	rctx, stop := context.WithCancel(ctx)
	go func() { rt.Run(rctx); close(done) }()
	defer func() {
		stop()
		<-done
		drv.(interface{ Stop() }).Stop()
	}()
	waitFor(t, "the program reads the device's struct and its companion", func() bool {
		v, _ := rt.Tags().ReadPath("Seen")
		iv, isIR := v.(ir.Value)
		return rt.Tags().Bool("Up") && ((isIR && iv.I == 4242) || v == int64(4242))
	})
	if err := run.Runtime.Tags().SetPath("PF1_Port1_PdoU32", int64(777)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the port's PdoU32 is read back as a member", func() bool {
		v, _ := rt.Tags().ReadPath("Cmd")
		iv, isIR := v.(ir.Value)
		return (isIR && iv.I == 777) || v == int64(777)
	})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("never: %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// An OPC UA devices: row is a virtual device in naut test: the project's
// own driver for the row is answered in process, the device arriving as
// its struct and the command tag reaching the plant, where the process
// model loops the master's output back to its input. A wrong expectation
// fails.
func TestDevicesOPCUARowInNautTest(t *testing.T) {
	dir := t.TempDir()
	opcuaProject(t, dir, "10.0.0.21")
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatalf("naut devices add exited %d", code)
	}
	for name, body := range map[string]string{
		virtdev.FileName: "model: { program: plant.st }\n",
		"plant.st":       "PROGRAM Process\nPF1_Port1_PdiU32 := PF1_Port1_PdoU32 + 100;\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	suite := func(seen int) string {
		return `devices: true
tests:
  - name: the master's output comes back through the sensor
    steps:
      - given: { Cmd: 0 }
        advance: 1s
      - given: { Cmd: 7 }
        advance: 1s
        expect: { Seen: ` + strconv.Itoa(seen) + `, Up: true }
`
	}
	if err := os.WriteFile(filepath.Join(dir, "main_test.yaml"), []byte(suite(107)), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runTest([]string{dir}); code != 0 {
		t.Fatalf("naut test exited %d", code)
	}
	for name, run := range map[string]func([]string) int{"check": runCheck, "devices check": runDevicesCheck} {
		if code := run([]string{dir}); code != 0 {
			t.Errorf("naut %s exited %d", name, code)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "main_test.yaml"), []byte(suite(999)), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runTest([]string{dir}); code == 0 {
		t.Error("naut test passed a wrong expectation")
	}
}

// The same in members mode: the plant's tags are the virtual device's own;
// the port's PdoU32 is read back (rulings A and B of #1549).
func TestDevicesOPCUARowInNautTestMembers(t *testing.T) {
	dir := t.TempDir()
	opcuaProjectIn(t, dir, "10.0.0.21", true)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatalf("naut devices add exited %d", code)
	}
	for name, body := range map[string]string{
		virtdev.FileName: "model: { program: plant.st }\n",
		"plant.st":       "PROGRAM Process\nPF1_Port1_PdoU32 := 7;\nPF1_Port1_PdiU32 := PF1_Port1_PdoU32 + 100;\nEND_PROGRAM\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	suite := func(seen int) string {
		return `devices: true
tests:
  - name: the port's points come back through the master
    steps:
      - advance: 1s
        expect: { Seen: ` + strconv.Itoa(seen) + `, Cmd: 7, Up: true }
`
	}
	if err := os.WriteFile(filepath.Join(dir, "main_test.yaml"), []byte(suite(107)), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runTest([]string{dir}); code != 0 {
		t.Fatalf("naut test exited %d", code)
	}
	for name, run := range map[string]func([]string) int{"check": runCheck, "devices check": runDevicesCheck} {
		if code := run([]string{dir}); code != 0 {
			t.Errorf("naut %s exited %d", name, code)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "main_test.yaml"), []byte(suite(999)), 0o644); err != nil {
		t.Fatal(err)
	}
	if code := runTest([]string{dir}); code == 0 {
		t.Error("naut test passed a wrong expectation")
	}
}

// naut check says the same about an OPC UA row in both modes: the device's
// words, once, not a line per member.
func TestDevicesOPCUARowCheckSaysTheSameInMembersMode(t *testing.T) {
	check := func(members bool) string {
		dir := t.TempDir()
		opcuaProjectIn(t, dir, "10.0.0.21", members)
		if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
			t.Fatalf("naut devices add exited %d", code)
		}
		var code int
		out := captureStdout(t, func() int { code = runCheck([]string{dir}); return code })
		if code != 0 {
			t.Fatalf("naut check exited %d:\n%s", code, out)
		}
		return strings.ReplaceAll(out, dir, "DIR")
	}
	tags, members := check(false), check(true)
	if !strings.Contains(tags, "binds by namespace index 1") || strings.Count(tags, "warning") < 3 {
		t.Fatalf("the premise: tags mode warns of the index and the security:\n%s", tags)
	}
	// Tags mode also says once that Cmd members are the way forward; members
	// mode has nothing to say of the kind.
	var kept []string
	for _, l := range strings.Split(tags, "\n") {
		if !strings.Contains(l, "naut devices migrate") {
			kept = append(kept, l)
		}
	}
	tags = strings.Join(kept, "\n")
	tags = strings.Replace(tags, "4 warning(s)", "3 warning(s)", 1)
	if tags != members {
		t.Errorf("naut check differs:\n tags:\n%s\n members:\n%s", tags, members)
	}
}

// A device no program reads is not a dead tag in members mode, as it was not
// in tags mode (an input): naut check does not say "declares state ... no
// program binds" of the device's own struct tag.
func TestCheckDoesNotCallAnUnreadDeviceDead(t *testing.T) {
	for _, members := range []bool{false, true} {
		dir := t.TempDir()
		opcuaProjectIn(t, dir, "10.0.0.21", members)
		if err := os.WriteFile(filepath.Join(dir, "main.st"), []byte("PROGRAM Main\nEND_PROGRAM\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
			t.Fatalf("naut devices add exited %d", code)
		}
		out := captureStdout(t, func() int { runCheck([]string{dir}); return 0 })
		if strings.Contains(out, `declares state "PF1"`) || strings.Contains(out, `declares input "PF1"`) {
			t.Errorf("members %v: check calls the device dead:\n%s", members, out)
		}
	}
}
