//go:build !js

package project

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// askingMaster stands in for a members-mode IO-Link master's session: the
// push goes through the master's real port transform (PortWrites, the
// gate), and the master's own session takes whatever the transform leaves
// for it, as a healthy one does. It asks for its outputs on cue, as the
// OPC UA client does when its gate reopens and it has forgotten what it
// wrote.
type askingMaster struct {
	real interface {
		nio.Driver
		OutputNames() []string
		InputNames() []string
		PortWrites(nio.Values) (nio.Values, error)
	}
	mu     sync.Mutex
	pushes []nio.Values
	last   error // the transform's error on the last push
	want   bool
}

func (m *askingMaster) ReadInputs() (nio.Values, error) { return nio.Values{}, nil }
func (m *askingMaster) Close() error                    { return nil }
func (m *askingMaster) OutputNames() []string           { return m.real.OutputNames() }
func (m *askingMaster) InputNames() []string            { return m.real.InputNames() }
func (m *askingMaster) WriteOutputs(v nio.Values) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := make(nio.Values, len(v))
	for k, x := range v {
		c[k] = x
	}
	m.pushes = append(m.pushes, c)
	_, err := m.real.PortWrites(v)
	m.last = err
	return err
}
func (m *askingMaster) OutputsWanted() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	w := m.want
	m.want = false
	return w
}
func (m *askingMaster) ask() { m.mu.Lock(); m.want = true; m.mu.Unlock() }

// handed is every value key was handed since push n.
func (m *askingMaster) handed(n int, key string) []any {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []any
	for _, p := range m.pushes[n:] {
		if v, ok := p[key]; ok {
			out = append(out, v)
		}
	}
	return out
}

// quietSibling is a driver that owns nothing of this project.
type quietSibling struct{ *nio.Memory }

func (quietSibling) InputNames() []string  { return nil }
func (quietSibling) OutputNames() []string { return nil }

func (m *askingMaster) count() int { m.mu.Lock(); defer m.mu.Unlock(); return len(m.pushes) }

// #1497 through a port: one push in which the master's own event: command
// (PF1.Cmd.Reset) is taken while the port refuses a value (LEVEL1.Cmd.Mode,
// out of its 3 bits) and a re-arm (LEVEL1.Cmd.Rearm, no device checked
// yet). The master's driver took the push, so after its ask the held TRUE
// is not handed again (a driver that forgot would send it late), while the
// refused value, by the instance member path the runtime pushes, is not
// counted as handed. The refused re-arm is taken: the gate acted on it by
// refusing it, and handing the held TRUE again later (after any number of
// scans, or to a port a driver swap made fresh) would be a late press.
func TestPortRefusalCountsTheRestOfThePushAsHanded(t *testing.T) {
	// The master asks on the scan after the refusal, or after scans that
	// retried the push while the refusal of Mode stood. (A retry before an
	// ask hands the master the same values again, which its driver sends
	// only once.)
	for _, retries := range []int{0, 2} {
		t.Run(fmt.Sprintf("ask after %d retries", retries), func(t *testing.T) { portRefusalThenAsk(t, retries) })
	}
}

func portRefusalThenAsk(t *testing.T, retries int) {
	fsys := portsFS(t, true)
	prof := string(fsys["profiles/pepperl-fuchs-ice3.yaml"].Data)
	prof = strings.Replace(prof, "points:\n", "points:\n  - { name: Reset, type: BOOL, writable: true, event: true, node-id: \"ns=1;s=IOLM/Reset\", path: \"IOLM/Reset\", desc: \"a test trigger\", unverified: true }\n", 1)
	fsys["profiles/pepperl-fuchs-ice3.yaml"] = &fstest.MapFile{Data: []byte(prof)}
	man := string(fsys["nautilus.yaml"].Data)
	man = strings.Replace(man, `points: ["Port1_*"]`, `points: ["Port1_*", Reset]`, 1)
	man = strings.Replace(man, "devices:\n", "tags:\n  - { name: Demand, role: setpoint, type: BOOL, init: false }\n  - { name: Arm, role: setpoint, type: BOOL, init: false }\n  - { name: Mode, role: setpoint, type: USINT, init: 2 }\ndevices:\n", 1)
	fsys["nautilus.yaml"] = &fstest.MapFile{Data: []byte(man)}
	fsys["main.st"] = &fstest.MapFile{Data: []byte("PROGRAM Main\nPF1.Cmd.Reset := Demand;\nLEVEL1.Cmd.Rearm := Arm;\nLEVEL1.Cmd.Mode := Mode;\nEND_PROGRAM\n")}
	proj, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	real, ok := proj.Runtime.Driver.(interface {
		nio.Driver
		OutputNames() []string
		InputNames() []string
		PortWrites(nio.Values) (nio.Values, error)
	})
	if !ok {
		t.Fatalf("the master's driver is %T, with no PortWrites", proj.Runtime.Driver)
	}
	master := &askingMaster{real: real}
	sibling := quietSibling{nio.NewMemory()} // a project's other driver: the master is a child of an io.Multi
	multi, err := nio.NewMulti(nio.NamedDriver{Name: "PF1", Driver: master}, nio.NamedDriver{Name: "other", Driver: sibling})
	if err != nil {
		t.Fatal(err)
	}
	opts := proj.Runtime
	opts.Driver = multi
	rt, err := runtime.New(opts)
	if err != nil {
		t.Fatal(err)
	}
	set := func(k string, v any) {
		t.Helper()
		if err := rt.Tags().SetPath(k, v); err != nil {
			t.Fatal(err)
		}
	}
	if names := strings.Join(real.OutputNames(), " "); !strings.Contains(names, "PF1.Cmd.Reset") || !strings.Contains(names, "LEVEL1.Cmd.Rearm") {
		t.Fatalf("the premise: the master's outputs %s", names)
	}
	rt.Scan()
	rt.Scan()             // the baselines: FALSE
	set("Mode", int64(9)) // fits no 3-bit item: refused
	set("Demand", true)   // the press the master takes
	set("Arm", true)      // the re-arm the port refuses
	n := master.count()
	rt.Scan()
	if got := master.handed(n, "PF1.Cmd.Reset"); len(got) != 1 || got[0] != true {
		t.Fatalf("the premise: the press handed %v", got)
	}
	if got := master.handed(n, "LEVEL1.Cmd.Rearm"); len(got) != 1 || got[0] != true {
		t.Fatalf("the premise: the re-arm handed %v", got)
	}
	if e := master.last; e == nil || !strings.Contains(e.Error(), "LEVEL1.Cmd.Mode") {
		t.Fatalf("the premise: the port refuses Mode: %v", e)
	}
	// The refusals by the instance member paths the runtime pushes.
	var partial *nio.PartialWriteError
	if !errors.As(master.last, &partial) {
		t.Errorf("the port's refusal: %v (%T), want a PartialWriteError", master.last, master.last)
	} else {
		for k, want := range map[string]bool{"PF1.Cmd.Reset": true, "LEVEL1.Cmd.Mode": false, "LEVEL1.Cmd.Rearm": true} {
			if partial.Taken(k) != want {
				t.Errorf("Taken(%s) = %v, want %v", k, partial.Taken(k), want)
			}
		}
	}

	for range retries {
		rt.Scan()
	}
	n = master.count()
	master.ask() // the master's gate reopened: it forgot what it wrote
	rt.Scan()
	rt.Scan()
	if got := master.handed(n, "PF1.Cmd.Reset"); len(got) != 0 {
		t.Errorf("the press the master took was handed again after its ask: %v", got)
	}
	if got := master.handed(n, "LEVEL1.Cmd.Rearm"); len(got) != 0 {
		t.Errorf("the re-arm the port refused was handed again after its ask (a late press): %v", got)
	}
	if got := master.handed(n, "LEVEL1.Cmd.Mode"); len(got) == 0 || got[len(got)-1] != int64(9) {
		t.Errorf("the refused Mode was not handed again: %v", got)
	}
}
