package main

import (
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

const scan = 100 * time.Millisecond

func addPD(t *testing.T, dir string) string {
	t.Helper()
	out, code := addPump(t, dir, "--kind", "pd")
	if code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	return out
}

// The PD pump is a kind of Pump: beside a centrifugal one it checks clean and
// passes its test, and add asks for a relief valve and names what is off.
func TestEquipmentAddPD(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	out := addPD(t, dir)
	for _, want := range []string{"fit a relief valve", "no pressure trip until P102.MaxPressure is set", "no dry-run protection until P102.MinFlow is set"} {
		if !strings.Contains(out, want) {
			t.Errorf("add does not say %q:\n%s", want, out)
		}
	}
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	for _, want := range []string{"P102 follows its speed within its limits", "P102 trips on high pressure, and Reset waits for it to fall"} {
		if tc != 0 || !strings.Contains(test, want) {
			t.Errorf("test (%s): exit %d\n%s", want, tc, test)
		}
	}
}

// pd is one added PD pump with no simulator: the test is the field.
type pd struct {
	t   *testing.T
	rt  *runtime.Runtime
	sch *acceptance.Scheduler
}

func newPD(t *testing.T) *pd {
	t.Helper()
	dir := newMinimal(t)
	addPD(t, dir)
	m := readProjectFile(t, dir, "nautilus.yaml")
	bare := strings.Replace(m, "  - { name: P101_sim, program: p101_sim.st, scan: 100ms }\n", "", 1)
	if bare == m {
		t.Fatal("no simulator task to remove")
	}
	writeProjectFile(t, dir, "nautilus.yaml", bare)
	proj, err := project.Load(project.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := acceptance.NewClock()
	proj.Runtime.Clock = clk
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	return &pd{t: t, rt: rt, sch: acceptance.NewScheduler(rt, clk)}
}

func (p *pd) set(member string, v any) { p.rt.Tags().Set("P101."+member, v) }

func (p *pd) is(member string) bool { return global(p.t, p.rt, "P101."+member) == "true" }

// run advances d a scan at a time, the run feedback following the command.
func (p *pd) run(d time.Duration) {
	p.t.Helper()
	for range int(d / scan) {
		p.set("Running", p.is("RunCmd"))
		p.sch.Advance(scan)
	}
}

func (p *pd) start(auto bool) {
	if auto {
		p.set("Auto", true)
		p.set("AutoRun", true)
	} else {
		p.set("Start", true)
		p.run(scan)
		p.set("Start", false)
	}
	p.run(2 * time.Second)
	if !p.is("RunCmd") {
		p.t.Fatal("did not start")
	}
}

// The trip waits 0.5 s, latches, refuses a Reset while the pressure is up, and
// no Reset starts the pump.
func TestEquipmentPDHighPressure(t *testing.T) {
	for name, auto := range map[string]bool{"auto": true, "hand": false} {
		t.Run(name, func(t *testing.T) {
			p := newPD(t)
			p.set("MaxPressure", 3.0)
			p.start(auto)
			p.set("Pressure", 4.0)
			p.run(500 * time.Millisecond) // the first of these scans starts the timer
			if p.is("HighPressTrip") {
				t.Fatal("tripped before 0.5 s")
			}
			p.run(2 * scan)
			if !p.is("HighPressTrip") || p.is("RunCmd") || !p.is("Fault") {
				t.Fatalf("after 0.5 s: trip %v, run %v", p.is("HighPressTrip"), p.is("RunCmd"))
			}
			reset := func() {
				p.set("Reset", true)
				p.run(time.Second)
				p.set("Reset", false)
				p.run(time.Second)
				if p.is("RunCmd") {
					t.Fatal("Reset started it")
				}
			}
			reset()
			if !p.is("HighPressTrip") {
				t.Fatal("Reset cleared the trip with the pressure up")
			}
			p.set("Pressure", 1.0)
			p.run(5 * time.Second)
			if !p.is("HighPressTrip") || p.is("RunCmd") {
				t.Fatal("the trip did not stay latched")
			}
			reset()
			if p.is("HighPressTrip") || p.is("Fault") {
				t.Fatal("Reset did not clear the trip")
			}
			p.run(10 * time.Second)
			if p.is("RunCmd") {
				t.Fatal("started by itself")
			}
			if auto {
				p.set("AutoRun", false)
				p.run(scan)
				p.set("AutoRun", true)
				p.run(time.Second)
			} else {
				p.start(false)
			}
			if !p.is("RunCmd") {
				t.Fatal("a new command does not start it")
			}
		})
	}
}

// A field trip that clears by itself does not restart the pump either.
func TestEquipmentPDFaultHolds(t *testing.T) {
	p := newPD(t)
	p.start(true)
	p.set("Tripped", true)
	p.run(time.Second)
	p.set("Tripped", false)
	p.run(10 * time.Second)
	if p.is("RunCmd") || !p.is("Held") {
		t.Errorf("run %v, held %v", p.is("RunCmd"), p.is("Held"))
	}
}

// The command stays within the limits whatever is asked for.
func TestEquipmentPDSpeedLimits(t *testing.T) {
	p := newPD(t)
	p.set("MinSpeedPct", 20.0)
	p.set("MaxSpeedPct", 80.0)
	speed := func() float64 {
		v, err := strconv.ParseFloat(global(t, p.rt, "P101.SpeedCmdPct"), 64)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	p.run(time.Second)
	if v := speed(); v != 0 {
		t.Errorf("stopped: %v", v)
	}
	p.start(false)
	for sp, want := range map[float64]float64{-50: 20, 0: 20, 50: 50, 100: 80, 1e9: 80, math.Inf(1): 80, math.Inf(-1): 20, math.NaN(): 20} {
		p.set("SpeedSpPct", sp)
		p.run(2 * scan)
		if v := speed(); v != want {
			t.Errorf("setpoint %v: command %v, want %v", sp, v, want)
		}
	}
	// limits that are out of range or crossed are themselves bounded
	for _, c := range []struct{ min, max, sp, want float64 }{
		{-10, 150, 1000, 100}, // no faster than 100
		{-10, 150, -50, 0},    // no slower than 0
		{90, 40, 50, 40},      // the maximum wins over a minimum above it
		{-10, -5, 50, 0},      // a negative maximum is 0
	} {
		p.set("MinSpeedPct", c.min)
		p.set("MaxSpeedPct", c.max)
		p.set("SpeedSpPct", c.sp)
		p.run(2 * scan)
		if v := speed(); v != c.want {
			t.Errorf("min %v, max %v, setpoint %v: command %v, want %v", c.min, c.max, c.sp, v, c.want)
		}
	}
}

// A pump told to run is watched before the drive reports it running: a shut
// valve at start-up.
func TestEquipmentPDHighPressureNoFeedback(t *testing.T) {
	p := newPD(t)
	p.set("MaxPressure", 3.0)
	p.set("Pressure", 4.0)
	p.set("Auto", true)
	p.set("AutoRun", true)
	p.sch.Advance(scan)
	if !p.is("RunCmd") {
		t.Fatal("did not start")
	}
	p.sch.Advance(time.Second) // well inside StartTime, Running still FALSE
	if !p.is("HighPressTrip") || p.is("RunCmd") {
		t.Errorf("trip %v, run %v", p.is("HighPressTrip"), p.is("RunCmd"))
	}
}

// With both limits 0 no pressure or flow trips it.
func TestEquipmentPDLimitsOff(t *testing.T) {
	p := newPD(t)
	p.set("Pressure", 1e9)
	p.set("Flow", -1.0)
	p.start(true)
	p.run(time.Minute)
	if !p.is("RunCmd") || p.is("HighPressTrip") || p.is("LowFlowTrip") || p.is("Fault") {
		t.Errorf("run %v, pressure %v, flow %v", p.is("RunCmd"), p.is("HighPressTrip"), p.is("LowFlowTrip"))
	}
}

// A restart brings the pump back stopped.
func TestEquipmentPDRestart(t *testing.T) {
	dir := newMinimal(t)
	writeProjectFile(t, dir, "nautilus.yaml", readProjectFile(t, dir, "nautilus.yaml")+"retain: {}\n")
	addPD(t, dir)
	file := t.TempDir() + "/retain.json"
	before := restartEquipment(t, dir, file, 10*time.Second, map[string]any{"P101.Auto": true, "P101.AutoRun": true})
	if global(t, before, "P101.RunCmd") != "true" {
		t.Fatal("not running before the restart")
	}
	after := restartEquipment(t, dir, file, time.Second, nil)
	if got := global(t, after, "P101.RunCmd"); got != "false" {
		t.Errorf("after the restart RunCmd is %s", got)
	}
}

// The shipped test gives the settings it relies on: a pump with its own still
// passes it.
func TestEquipmentPDOwnSettings(t *testing.T) {
	dir := newMinimal(t)
	addPD(t, dir)
	m := readProjectFile(t, dir, "nautilus.yaml")
	own := strings.Replace(m, "type: PDPump }", "type: PDPump, init: { Auto: true, PressTripTime: T#5s } }", 1)
	if own == m {
		t.Fatal("no tag to set")
	}
	writeProjectFile(t, dir, "nautilus.yaml", own)
	if _, _, test, code := checkAndTest(t, dir); code != 0 {
		t.Errorf("test: exit %d\n%s", code, test)
	}
}
