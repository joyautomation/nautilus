package main

import (
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

func addGrinder(t *testing.T, dir string) string {
	t.Helper()
	out, code := addPump(t, dir, "--kind", "grinder")
	if code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	return out
}

// The grinder pump is a kind of Pump: beside a centrifugal one it checks clean
// and passes its test, and add says what it does by itself.
func TestEquipmentAddGrinder(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	out := addGrinder(t, dir)
	for _, want := range []string{"reverses and restarts by itself up to 3 times", "P102.RevCmd", "no jam protection", "P102_JamCount (jam count) resets"} {
		if !strings.Contains(out, want) {
			t.Errorf("add does not say %q:\n%s", want, out)
		}
	}
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	for _, want := range []string{"P102 reverses on a jam and runs on", "P102 trips when the jam does not clear, and alarms"} {
		if tc != 0 || !strings.Contains(test, want) {
			t.Errorf("test (%s): exit %d\n%s", want, tc, test)
		}
	}
}

// grinder is one added grinder pump with no simulator: the test is the field.
// Every step is one scan, and every scan is checked for the two contactors.
type grinder struct {
	t    *testing.T
	rt   *runtime.Runtime
	sch  *acceptance.Scheduler
	amps float64

	now, fwdOff, revOff int // scans
	fwd, rev            bool
}

const scan = 100 * time.Millisecond

func newGrinder(t *testing.T, jamAmps float64) *grinder {
	t.Helper()
	dir := newMinimal(t)
	addGrinder(t, dir)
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
	g := &grinder{t: t, rt: rt, sch: acceptance.NewScheduler(rt, clk), amps: 10, fwdOff: -1000, revOff: -1000}
	g.set("JamAmps", jamAmps)
	return g
}

func (g *grinder) set(member string, v any) { g.rt.Tags().Set("P101."+member, v) }

func (g *grinder) is(member string) bool { return global(g.t, g.rt, "P101."+member) == "true" }

// step is one scan, the field answering the outputs.
func (g *grinder) step() {
	g.t.Helper()
	g.set("Running", g.is("RunCmd") || g.is("RevCmd"))
	g.set("Amps", g.amps)
	g.sch.Advance(scan)
	g.now++
	fwd, rev := g.is("RunCmd"), g.is("RevCmd")
	dead := int(2 * time.Second / scan)
	if g.fwd && !fwd {
		g.fwdOff = g.now
	}
	if g.rev && !rev {
		g.revOff = g.now
	}
	switch {
	case fwd && rev:
		g.t.Fatalf("scan %d: RunCmd and RevCmd both on", g.now)
	case fwd && !g.fwd && g.now-g.revOff < dead:
		g.t.Fatalf("scan %d: forward %d scans after reverse went off", g.now, g.now-g.revOff)
	case rev && !g.rev && g.now-g.fwdOff < dead:
		g.t.Fatalf("scan %d: reverse %d scans after forward went off", g.now, g.now-g.fwdOff)
	}
	g.fwd, g.rev = fwd, rev
}

func (g *grinder) run(d time.Duration) {
	g.t.Helper()
	for range int(d / scan) {
		g.step()
	}
}

// until steps until cond, within a minute.
func (g *grinder) until(what string, cond func() bool) {
	g.t.Helper()
	for range int(time.Minute / scan) {
		if cond() {
			return
		}
		g.step()
	}
	g.t.Fatalf("never %s", what)
}

// off steps for d and fails if either output comes on.
func (g *grinder) off(why string, d time.Duration) {
	g.t.Helper()
	for range int(d / scan) {
		g.step()
		if g.fwd || g.rev {
			g.t.Fatalf("%s: runs (forward %v, reverse %v)", why, g.fwd, g.rev)
		}
	}
}

// A jam that stays: three reversals, each with the dead time both ways, then
// the trip latches. Nothing runs until Reset, and Reset alone starts nothing,
// in auto or in hand.
func TestEquipmentGrinderJamTrip(t *testing.T) {
	for name, auto := range map[string]bool{"auto": true, "hand": false} {
		t.Run(name, func(t *testing.T) {
			g := newGrinder(t, 20)
			if auto {
				g.set("Auto", true)
				g.set("AutoRun", true)
			} else {
				g.set("Start", true)
				g.step()
				g.set("Start", false)
			}
			g.amps = 30
			reversals, was := 0, false
			g.until("trips", func() bool {
				if g.rev && !was {
					reversals++
				}
				was = g.rev
				return g.is("JamTrip")
			})
			if reversals != 3 || global(t, g.rt, "P101_JamCount") != "4" || !g.is("Fault") {
				t.Errorf("%d reversals, %s jams, fault %v", reversals, global(t, g.rt, "P101_JamCount"), g.is("Fault"))
			}
			g.amps = 10
			g.off("jam tripped", 30*time.Second)
			g.set("Reset", true)
			g.off("on Reset", time.Second)
			g.set("Reset", false)
			g.off("after Reset", 30*time.Second)
			if g.is("JamTrip") || g.is("Fault") {
				t.Fatalf("Reset did not clear: jam %v, fault %v", g.is("JamTrip"), g.is("Fault"))
			}
			// a new command starts it
			if auto {
				g.set("AutoRun", false)
				g.step()
				g.set("AutoRun", true)
			} else {
				g.set("Start", true)
			}
			g.until("runs forward again", func() bool { return g.fwd })
		})
	}
}

// Stop, a fault or a dropped interlock anywhere in the retry sequence stops at
// once, and it never starts again by itself.
func TestEquipmentGrinderInterrupted(t *testing.T) {
	phases := map[string]func(*grinder){
		"dead before reverse": func(g *grinder) {
			g.until("jams", func() bool { return g.fwd })
			g.until("stops to reverse", func() bool { return !g.fwd && !g.rev })
		},
		"reversing": func(g *grinder) { g.until("reverses", func() bool { return g.rev }) },
		"dead before forward": func(g *grinder) {
			g.until("reverses", func() bool { return g.rev })
			g.until("stops reversing", func() bool { return !g.rev })
		},
		"forward again": func(g *grinder) {
			g.until("reverses", func() bool { return g.rev })
			g.amps = 10
			g.until("runs forward", func() bool { return g.fwd })
		},
	}
	stops := map[string]struct {
		auto bool
		do   func(*grinder)
		undo func(*grinder)
	}{
		"stop in hand":    {false, func(g *grinder) { g.set("Stop", true) }, func(g *grinder) { g.set("Stop", false) }},
		"stop in auto":    {true, func(g *grinder) { g.set("Stop", true) }, func(g *grinder) { g.set("Stop", false) }},
		"trip in hand":    {false, func(g *grinder) { g.set("Tripped", true) }, func(g *grinder) { g.set("Tripped", false) }},
		"trip in auto":    {true, func(g *grinder) { g.set("Tripped", true) }, func(g *grinder) { g.set("Tripped", false) }},
		"AutoRun dropped": {true, func(g *grinder) { g.set("AutoRun", false) }, func(*grinder) {}},
	}
	for phase, reach := range phases {
		for name, s := range stops {
			t.Run(phase+", "+name, func(t *testing.T) {
				g := newGrinder(t, 20)
				if s.auto {
					g.set("Auto", true)
					g.set("AutoRun", true)
				} else {
					g.set("Start", true)
					g.step()
					g.set("Start", false)
				}
				g.amps = 30
				reach(g)
				s.do(g)
				g.step()
				if g.fwd || g.rev {
					t.Fatalf("did not stop at once (forward %v, reverse %v)", g.fwd, g.rev)
				}
				g.amps = 10
				g.off("stopped", 10*time.Second)
				s.undo(g)
				g.off("condition gone", 10*time.Second)
				g.set("Reset", true)
				g.off("on Reset", 10*time.Second)
			})
		}
	}
}

// With JamAmps 0 no current is a jam; with it set, the start's inrush is not.
func TestEquipmentGrinderNoJam(t *testing.T) {
	for name, c := range map[string]struct {
		limit  float64
		inrush time.Duration
	}{"off": {0, time.Minute}, "inrush": {20, 4 * time.Second}} {
		t.Run(name, func(t *testing.T) {
			g := newGrinder(t, c.limit)
			g.set("Auto", true)
			g.set("AutoRun", true)
			g.amps = 500
			g.run(c.inrush)
			g.amps = 10
			g.run(10 * time.Second)
			if !g.fwd || global(t, g.rt, "P101_JamCount") != "0" || g.is("Fault") {
				t.Errorf("forward %v, jams %s, fault %v", g.fwd, global(t, g.rt, "P101_JamCount"), g.is("Fault"))
			}
		})
	}
}

// Clean running forgets the retries, so jams far apart do not add up.
func TestEquipmentGrinderRetriesClear(t *testing.T) {
	g := newGrinder(t, 20)
	g.set("Auto", true)
	g.set("AutoRun", true)
	for jam := range 5 {
		g.amps = 30
		g.until("reverses", func() bool { return g.rev })
		g.amps = 10
		g.until("runs forward", func() bool { return g.fwd })
		g.run(65 * time.Second)
		if n := global(t, g.rt, "P101.Retries"); n != "0" || g.is("JamTrip") {
			t.Fatalf("jam %d: retries %s, trip %v", jam, n, g.is("JamTrip"))
		}
	}
}

// A restart brings back the jam count, where the project keeps anything, and
// neither output.
func TestEquipmentGrinderRestart(t *testing.T) {
	dir := newMinimal(t)
	writeProjectFile(t, dir, "nautilus.yaml", readProjectFile(t, dir, "nautilus.yaml")+"retain: {}\n")
	addGrinder(t, dir)
	file := t.TempDir() + "/retain.json"
	before := restartPeristaltic(t, dir, file, 10*time.Second, map[string]any{"P101.Auto": true, "P101.AutoRun": true, "P101_JamCount": 7})
	if global(t, before, "P101.RunCmd") != "true" {
		t.Fatal("not running before the restart")
	}
	after := restartPeristaltic(t, dir, file, time.Second, nil)
	for tag, want := range map[string]string{"P101.RunCmd": "false", "P101.RevCmd": "false", "P101_JamCount": "7"} {
		if got := global(t, after, tag); got != want {
			t.Errorf("after the restart %s is %s, want %s", tag, got, want)
		}
	}
}

// A sequence that was stopped is forgotten: the next command starts forward,
// with no retries spent.
func TestEquipmentGrinderStartsForwardAgain(t *testing.T) {
	g := newGrinder(t, 20)
	g.set("Start", true)
	g.step()
	g.set("Start", false)
	g.amps = 30
	g.until("reverses", func() bool { return g.rev })
	g.set("Stop", true)
	g.step()
	g.set("Stop", false)
	g.amps = 10
	g.off("stopped", 10*time.Second)
	g.set("Start", true)
	g.until("runs", func() bool { return g.fwd || g.rev })
	if !g.fwd || global(t, g.rt, "P101.Retries") != "0" {
		t.Errorf("forward %v, reverse %v, retries %s", g.fwd, g.rev, global(t, g.rt, "P101.Retries"))
	}
}

// Reset with no trip latched leaves the retries under way: a stop or a trip
// after it is still held, and it gives no fresh retries.
func TestEquipmentGrinderResetMidRetry(t *testing.T) {
	phases := map[string]func(*grinder){
		"dead before forward": func(g *grinder) {
			g.until("reverses", func() bool { return g.rev })
			g.amps = 10
			g.until("stops reversing", func() bool { return !g.rev })
		},
		"forward again": func(g *grinder) {
			g.until("reverses", func() bool { return g.rev })
			g.amps = 10
			g.until("runs forward", func() bool { return g.fwd })
		},
	}
	for phase, reach := range phases {
		for _, stop := range []string{"Stop", "Tripped"} {
			t.Run(phase+", "+stop, func(t *testing.T) {
				g := newGrinder(t, 20)
				g.set("Auto", true)
				g.set("AutoRun", true)
				g.amps = 30
				reach(g)
				g.set("Reset", true)
				g.step()
				g.set("Reset", false)
				g.step()
				if n := global(t, g.rt, "P101.Retries"); n != "1" {
					t.Errorf("Reset left %s retries, want 1", n)
				}
				g.set(stop, true)
				g.step()
				g.set(stop, false)
				g.off("after "+stop, 10*time.Second)
			})
		}
	}
}
