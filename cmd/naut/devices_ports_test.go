package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/internal/project"
	nio "github.com/joyautomation/nautilus/io"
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
// data out items from three setpoints; in device-commands: members when
// members is set.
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
	return startPortsWith(t, members, nil)
}

// startPortsWith is startPorts with tweak applied to the project after each
// write of it (nil: none).
func startPortsWith(t *testing.T, members bool, tweak func(dir string)) (portsRun, *project.Project) {
	t.Helper()
	dir := t.TempDir()
	portsProjectIn(t, dir, "10.0.0.21", members)
	if tweak != nil {
		tweak(dir)
	}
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
	if tweak != nil {
		tweak(dir)
	}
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

// #1550, on the wire: a v0.23.0 project whose program writes the ice3's
// PdoU32 twin next to a port device still checks (with a warning naming
// the fix), loads and runs; nothing it writes there reaches the master, the
// tag reads Bad, and the log names the fix. The port's gate still drives
// the port.
func TestPortTwinWriteIsDroppedOnTheWire(t *testing.T) {
	var logged strings.Builder
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&twinLog{w: &logged}, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	var checkOut string
	twin := func(dir string) {
		y, _ := os.ReadFile(filepath.Join(dir, project.ManifestName))
		y = []byte(strings.Replace(string(y), "tags:\n", "tags:\n  - { name: Twin, role: setpoint, type: UDINT, init: 0 }\n", 1))
		if err := os.WriteFile(filepath.Join(dir, project.ManifestName), y, 0o644); err != nil {
			t.Fatal(err)
		}
		m, _ := os.ReadFile(filepath.Join(dir, "main.st"))
		m = []byte(strings.Replace(string(m), "END_PROGRAM", "PF1_Port1_PdoU32 := Twin;\nEND_PROGRAM", 1))
		if err := os.WriteFile(filepath.Join(dir, "main.st"), m, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "profiles")); err == nil && checkOut == "" {
			var code int
			checkOut = captureStdout(t, func() int { code = runCheck([]string{dir}); return code })
			if code != 0 {
				t.Fatalf("naut check refused a project that writes the twin:\n%s", checkOut)
			}
		}
	}
	pr, _ := startPortsWith(t, false, twin)
	if !strings.Contains(checkOut, "main.st:6: warning: PF1_Port1_PdoU32: port 1 of PF1 has a port device (LEVEL1), whose process data out is written only through the port device (LEVEL1_<item>), so this write is ignored") {
		t.Errorf("naut check does not warn with the fix:\n%s", checkOut)
	}
	waitFor(t, "the gate still drives the port", func() bool { return pr.pdo() == "00" && pr.pdoValid() })
	if err := pr.rt.Tags().SetPath("Twin", int64(5)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the twin reads Bad", func() bool { return pr.rt.TagQuality("PF1_Port1_PdoU32") == nio.Bad })
	time.Sleep(300 * time.Millisecond)
	if v, _ := pr.dev.ReadPath("PF1_Port1_PdoU32"); v != int64(0) && v != uint32(0) {
		if iv, ok := v.(ir.Value); !ok || iv.I != 0 {
			t.Errorf("the twin's write reached the master: %v", v)
		}
	}
	if !strings.Contains(logged.String(), "so this write is ignored and never reaches the master (#1550)") {
		t.Errorf("the log does not name the fix:\n%s", logged.String())
	}
}

// twinLog serialises a log handler's writes for a test to read.
type twinLog struct {
	mu sync.Mutex
	w  *strings.Builder
}

func (l *twinLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// #1550, the gate's own names: a v0.23.0 project that declared
// PF1_Port1_PdoBytes itself (as an output tag) and writes it still checks
// (with the warning) and loads; its writes never reach the master while the
// port's gate owns the point, the tag reads Bad, and the gate's image is
// what the master holds.
func TestPortDeclaredGateNameLoadsAndIsDropped(t *testing.T) {
	var checkOut string
	declare := func(dir string) {
		y, _ := os.ReadFile(filepath.Join(dir, project.ManifestName))
		y = []byte(strings.Replace(string(y), "tags:\n", "tags:\n  - { name: PF1_Port1_PdoBytes, role: output, type: STRING, init: '' }\n", 1))
		if err := os.WriteFile(filepath.Join(dir, project.ManifestName), y, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "profiles")); err == nil && checkOut == "" {
			var code int
			checkOut = captureStdout(t, func() int { code = runCheck([]string{dir}); return code })
			if code != 0 {
				t.Fatalf("naut check refused a project that declares the gate's name:\n%s", checkOut)
			}
		}
	}
	pr, _ := startPortsWith(t, false, declare)
	if !strings.Contains(checkOut, "warning: PF1_Port1_PdoBytes: port 1 of PF1 has a port device (LEVEL1)") {
		t.Errorf("naut check does not warn with the fix:\n%s", checkOut)
	}
	waitFor(t, "the gate drives the port", func() bool { return pr.pdo() == "00" && pr.pdoValid() })
	if err := pr.rt.Tags().SetPath("PF1_Port1_PdoBytes", "ff"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the declared tag reads Bad", func() bool { return pr.rt.TagQuality("PF1_Port1_PdoBytes") == nio.Bad })
	time.Sleep(300 * time.Millisecond)
	if pr.pdo() != "00" {
		t.Errorf("the project's own write reached the master: %s", pr.pdo())
	}
}

// naut check's #1550 warning is for writes: in ST an assignment to the
// twin, not a read or a comment; notes and pages are not scanned.
func TestCheckTwinWarningIsForWrites(t *testing.T) {
	dir := t.TempDir()
	portsProjectIn(t, dir, "10.0.0.21", false)
	if code := runDevicesAdd([]string{"pepperl-fuchs-ice3", dir}, io.Discard); code != 0 {
		t.Fatal("devices add")
	}
	files := map[string]string{
		"main.st":  "PROGRAM Main\nVAR x : UDINT; END_VAR\nx := PF1_Port1_PdoU32; (* PF1_Port1_PdoU32 := 1 in a comment *)\n// PF1_Port1_PdoU32 := 2\nLEVEL1_Teach := FALSE;\nPF1_Port1_PdoU32 := 3;\nPF1_Port1_PdoU32.0 := TRUE;\nEND_PROGRAM\n",
		"notes.md": "PF1_Port1_PdoU32 is the twin.\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	out := captureStdout(t, func() int { return runCheck([]string{dir}) })
	if n := strings.Count(out, "so this write is ignored"); n != 2 || !strings.Contains(out, "main.st:6: warning: PF1_Port1_PdoU32") ||
		!strings.Contains(out, "main.st:7: warning: PF1_Port1_PdoU32") {
		t.Errorf("%d warnings, want two, for main.st:6-7 (an assignment, a bit):\n%s", n, out)
	}
	// A function block's output bound to it is a write too.
	for src, want := range map[string]bool{"c(CU := x, CV => PF1_Port1_PdoU32);": true, "y := PF1_Port1_PdoU32;": false} {
		if got := assignedAt(src, "f.st:1", "PF1_Port1_PdoU32"); got != want {
			t.Errorf("assignedAt(%q) = %v, want %v", src, got, want)
		}
	}
}
