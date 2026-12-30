package main

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
)

const retainHint = "resets on restart until you add `retain: {}`"

func addPeristaltic(t *testing.T, dir string) string {
	t.Helper()
	out, code := addPump(t, dir, "--kind", "peristaltic")
	if code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	return out
}

// The peristaltic pump is a kind of Pump: beside a centrifugal one it checks
// clean and passes its test, a leak stops it and a worn tube does not.
func TestEquipmentAddPeristaltic(t *testing.T) {
	dir := newMinimal(t)
	if out, code := addPump(t, dir); code != 0 {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	addPeristaltic(t, dir)
	check, cc, test, tc := checkAndTest(t, dir)
	if cc != 0 || strings.Contains(check, "warning:") {
		t.Errorf("check: exit %d\n%s", cc, check)
	}
	for _, want := range []string{"P102 starts, counts its turns, leaks and alarms", "P102 asks for a new tube and keeps running"} {
		if tc != 0 || !strings.Contains(test, want) {
			t.Errorf("test (%s): exit %d\n%s", want, tc, test)
		}
	}
}

// restartPeristaltic runs the project for d over the retain file (none when
// file is empty), saving at the end, as a controller that then loses power.
func restartPeristaltic(t *testing.T, dir, file string, d time.Duration, set map[string]any) *runtime.Runtime {
	t.Helper()
	proj, err := project.Load(project.DirFS(dir), "")
	if err != nil {
		t.Fatal(err)
	}
	clk := acceptance.NewClock()
	proj.Runtime.Clock = clk
	if file != "" {
		proj.Runtime.Retain = retain.NewFile(file)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rt.LoadRetained()
	for name, v := range set {
		rt.Tags().Set(name, v)
	}
	acceptance.NewScheduler(rt, clk).Advance(d)
	// Run with a context already done: its shutdown save is what a stopped
	// controller writes.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rt.Run(ctx)
	return rt
}

// global is a tag's value, or a member of one ("P101.RunCmd"), as text.
func global(t *testing.T, rt *runtime.Runtime, path string) string {
	t.Helper()
	name, member, has := strings.Cut(path, ".")
	v, ok := rt.Tags().All()[name]
	if has {
		m, isStruct := v.(map[string]any)
		v, ok = m[member]
		ok = ok && isStruct
	}
	if !ok {
		t.Fatalf("no %s", path)
	}
	return fmt.Sprint(v)
}

// A restart keeps the tube's count, where the project keeps anything, and
// nothing that would start the pump.
func TestEquipmentPeristalticRestart(t *testing.T) {
	for name, keeps := range map[string]bool{"with retain:": true, "without": false} {
		t.Run(name, func(t *testing.T) {
			dir := newMinimal(t)
			manifest := readProjectFile(t, dir, "nautilus.yaml")
			if keeps {
				writeProjectFile(t, dir, "nautilus.yaml", manifest+"retain: {}\n")
			}
			out := addPeristaltic(t, dir)
			if strings.Contains(out, retainHint) == keeps {
				t.Errorf("the hint:\n%s", out)
			}
			m := readProjectFile(t, dir, "nautilus.yaml")
			if strings.Contains(m, "retain: true }") != keeps || strings.Contains(m, "\nretain: {}") != keeps {
				t.Errorf("manifest:\n%s", m)
			}
			if check, code := capture(t, func() int { return runCheck([]string{"-render=false", dir}) }); code != 0 || strings.Contains(check, "warning:") {
				t.Errorf("check: exit %d\n%s", code, check)
			}

			file := ""
			if keeps {
				file = filepath.Join(t.TempDir(), "retain.json")
			}
			before := restartPeristaltic(t, dir, file, 10*time.Second, map[string]any{"P101.Auto": true, "P101.AutoRun": true})
			if global(t, before, "P101.RunCmd") != "true" || global(t, before, "P101_TubeRevs") == "0" {
				t.Fatalf("not running and counting before the restart: RunCmd %s, turns %s", global(t, before, "P101.RunCmd"), global(t, before, "P101_TubeRevs"))
			}
			turns := global(t, before, "P101_TubeRevs")
			if !keeps {
				turns = "0"
			}
			after := restartPeristaltic(t, dir, file, time.Second, nil)
			for tag, want := range map[string]string{"P101.RunCmd": "false", "P101.Running": "false", "P101_TubeRevs": turns} {
				if got := global(t, after, tag); got != want {
					t.Errorf("after the restart %s is %s, want %s", tag, got, want)
				}
			}
		})
	}
}

// The turns follow the time the pump really ran: a task slower than the
// default, and a dosing pump run in bursts under a second, both count.
func TestEquipmentPeristalticTurns(t *testing.T) {
	dir := newMinimal(t)
	addPeristaltic(t, dir)
	m := readProjectFile(t, dir, "nautilus.yaml")
	slow := strings.Replace(m, "{ program: p101.st, scan: 100ms }", "{ program: p101.st, scan: 300ms }", 1)
	if slow == m {
		t.Fatal("no task to slow")
	}
	turns := func(rt *runtime.Runtime) int {
		n, err := strconv.Atoi(global(t, rt, "P101_TubeRevs"))
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	start := map[string]any{"P101.MaxRpm": 60.0, "P101.Auto": true, "P101.AutoRun": true}
	writeProjectFile(t, dir, "nautilus.yaml", slow)
	// 60 s at a turn a second, less the start
	if n := turns(restartPeristaltic(t, dir, "", time.Minute, start)); n < 57 || n > 60 {
		t.Errorf("on a 300 ms task: %d turns in a minute at 60 rpm", n)
	}

	writeProjectFile(t, dir, "nautilus.yaml", m)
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
	sch := acceptance.NewScheduler(rt, clk)
	rt.Tags().Set("P101.MaxRpm", 600.0) // ten turns a second
	rt.Tags().Set("P101.Auto", true)
	for range 5 {
		rt.Tags().Set("P101.AutoRun", true)
		sch.Advance(1400 * time.Millisecond) // about 0.9 s of it running
		rt.Tags().Set("P101.AutoRun", false)
		sch.Advance(300 * time.Millisecond)
	}
	if n := turns(rt); n < 35 || n > 50 {
		t.Errorf("five runs under a second at 600 rpm: %d turns", n)
	}
}
