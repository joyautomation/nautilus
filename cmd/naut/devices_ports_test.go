package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/virtdev"
)

// An IO-Link master's port device end to end on the wire against the
// master's virtual twin.

const levelIODD = "acme-level100-20261118-IODD1.1.xml"

// Level100's identity and process data in (Level -12.5).
const (
	portVendor, portDevice = 65261, 1048577
	portImage              = "fe0dffd1"
)

// portsProjectIn writes a project with an ice3 master PF1 whose port 1 is
// LEVEL1, a program that reads the port's struct and writes its process
// data out items from three setpoints;
// the members arg is unused on this branch (no members mode).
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
		// Seen reads the port's struct: naut check must know its type
		// (stproject.DeviceTypes).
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

// portsRun is a ports project running against its master's virtual twin.
type portsRun struct {
	rt  *runtime.Runtime
	dev *runtime.Tags // the virtual master's tags
}

func (p portsRun) pdo() string {
	v, _ := p.dev.ReadPath("PF1_Port1_PdoBytes")
	if s, ok := v.(string); ok {
		return s
	}
	if iv, ok := v.(ir.Value); ok {
		return iv.S
	}
	return fmt.Sprint(v)
}

func (p portsRun) pdoValid() bool { return p.dev.Bool("PF1_Port1_PdoValid") }

func (p portsRun) num(path string) int64 {
	v, _ := p.rt.Tags().ReadPath(path)
	switch x := v.(type) {
	case int64:
		return x
	case ir.Value:
		return x.I
	}
	return -1
}

func (p portsRun) setDev(t *testing.T, path string, v any) {
	t.Helper()
	if err := p.dev.SetPath(path, v); err != nil {
		t.Fatalf("device %s: %v", path, err)
	}
}

// startPorts checks the project (naut check must pass), starts the master's
// virtual twin with the right sensor on port 1, and runs the project
// against it.
func startPorts(t *testing.T, members bool) (portsRun, *project.Project) {
	t.Helper()
	dir := t.TempDir()
	portsProjectIn(t, dir, "10.0.0.21", members)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatalf("naut devices add exited %d", code)
	}
	var code int
	if out := captureStdout(t, func() int { code = runCheck([]string{dir}); return code }); code != 0 {
		t.Fatalf("naut check exited %d:\n%s", code, out)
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
	pr := portsRun{dev: run.Runtime.Tags()}
	pr.setDev(t, "PF1_Port1_PdiBytes", portImage)
	pr.setDev(t, "PF1_Port1_VendorID", int64(portVendor))
	pr.setDev(t, "PF1_Port1_DeviceID", int64(portDevice))
	pr.setDev(t, "PF1_Port1_PdiValid", true)

	portsProjectIn(t, dir, run.Endpoints[0].Listen, members)
	proj, err := project.Load(os.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatalf("the program does not compile: %v", err)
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
	pr.rt = rt
	return pr, proj
}

// The program's values stand still from the start, so the runtime has no
// change of its own to push: the port still sends the image its first check
// armed it with, then its valid flag, and takes the flag away from a swapped
// sensor (#1458 slice 16 found it: the runtime pushes on a change only, and
// the flag rides a push behind its image).
func TestPortSendsItsFlagWithTheProgramStandingStill(t *testing.T) {
	pr, _ := startPorts(t, false)
	waitFor(t, "the port decodes and the program reads its struct", func() bool {
		v, _ := pr.rt.Tags().ReadPath("Seen")
		f, ok := v.(float64)
		if iv, isIR := v.(ir.Value); isIR {
			f, ok = iv.F, true
		}
		return ok && f == -12.5 && pr.num("LEVEL1__Identity") == 0
	})
	waitFor(t, "the image and the flag reach the device with no change to push", func() bool { return pr.pdo() == "00" && pr.pdoValid() })
	pr.setDev(t, "PF1_Port1_DeviceID", int64(portDevice+100))
	waitFor(t, "the identity fault", func() bool { return pr.num("LEVEL1__Identity") == 2 })
	waitFor(t, "the flag goes down with no change to push", func() bool { return !pr.pdoValid() })
	time.Sleep(200 * time.Millisecond)
	if pr.pdoValid() {
		t.Error("the flag came back for a wrong device")
	}
}
