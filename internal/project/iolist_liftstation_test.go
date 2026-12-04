//go:build !js

package project

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/modbus"
	"github.com/joyautomation/nautilus/runtime"
)

const liftStation = "../../examples/lift-station"

// The lift station's field build is driven by its I/O list (#1706 slice 1b,
// io-list.md §12): the Modbus driver gets exactly the bindings the deleted
// modbus_manifest.yaml gave it for the 20 points kept, with the 8 rack
// points under the names the programs read (LIT101_Level, not RIO_Level),
// so no glue program renames them. The status words were read by nothing
// and are gone. The rows below were generated from that file before it
// was deleted, with the RIO_ names replaced by the canonical ones.
func TestLiftStationFieldBindingsFromTheList(t *testing.T) {
	fsys := os.DirFS(liftStation)
	m, err := ReadManifest(fsys, "field.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfgs, err := driverConfigs(m)
	if err != nil {
		t.Fatal(err)
	}
	var mm modbus.Manifest
	n := 0
	for _, c := range cfgs {
		if strings.EqualFold(c.Type, "modbus") {
			n++
			if mm, err = modbusManifest(fsys, c); err != nil {
				t.Fatal(err)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d modbus drivers, want the one field.yaml names", n)
	}

	src := func(id, host string, unit any) string { return fmt.Sprintf("%s %s %v", id, host, unit) }
	var gotSrc []string
	for _, s := range mm.Sources {
		gotSrc = append(gotSrc, src(s.ID, s.Host, s.UnitID))
	}
	sort.Strings(gotSrc)
	wantSrc := []string{src("P101", "192.168.20.11", 1), src("P102", "192.168.20.12", 2), src("RIO", "192.168.20.20", 3)}
	if strings.Join(gotSrc, "|") != strings.Join(wantSrc, "|") {
		t.Errorf("sources = %v, want %v", gotSrc, wantSrc)
	}

	type row struct {
		Source, Table string
		Address       uint16
		Format        string
		Scale         float64
		Writable      bool
		Rewrite       time.Duration
	}
	want := map[string]row{
		"P101_Running":  {"P101", "holding", 2000, "bit:0", 0, false, 0},
		"P101_VfdFault": {"P101", "holding", 2000, "bit:3", 0, false, 0},
		"P101_SpeedHz":  {"P101", "holding", 2001, "int16", 0.01, false, 0},
		"P101_Amps":     {"P101", "holding", 2002, "int16", 0.1, false, 0},
		"P101_RunCmd":   {"P101", "holding", 2100, "bit:0", 0, true, 0},
		"P101_SpeedCmd": {"P101", "holding", 2101, "int16", 0.01, true, time.Second},
		"P102_Running":  {"P102", "holding", 2000, "bit:0", 0, false, 0},
		"P102_VfdFault": {"P102", "holding", 2000, "bit:3", 0, false, 0},
		"P102_SpeedHz":  {"P102", "holding", 2001, "int16", 0.01, false, 0},
		"P102_Amps":     {"P102", "holding", 2002, "int16", 0.1, false, 0},
		"P102_RunCmd":   {"P102", "holding", 2100, "bit:0", 0, true, 0},
		"P102_SpeedCmd": {"P102", "holding", 2101, "int16", 0.01, true, time.Second},
		"LIT101_Level":  {"RIO", "input", 0, "int16", 0.01, false, 0},
		"FIT101_Flow":   {"RIO", "input", 1, "int16", 0.1, false, 0},
		"LSHH101":       {"RIO", "discrete", 0, "bool", 0, false, 0},
		"LSLL101":       {"RIO", "discrete", 1, "bool", 0, false, 0},
		"P101_SealFail": {"RIO", "discrete", 2, "bool", 0, false, 0},
		"P101_OverTemp": {"RIO", "discrete", 3, "bool", 0, false, 0},
		"P102_SealFail": {"RIO", "discrete", 4, "bool", 0, false, 0},
		"P102_OverTemp": {"RIO", "discrete", 5, "bool", 0, false, 0},
	}
	got := map[string]row{}
	for _, b := range mm.Tags {
		f := b.Format
		if f == "" {
			f = "bool" // a coil or discrete: empty means bool
		}
		if b.Offset != 0 {
			t.Errorf("%s: offset %g, want 0", b.Name, b.Offset)
		}
		if _, dup := got[b.Name]; dup {
			t.Errorf("%s bound twice", b.Name)
		}
		got[b.Name] = row{b.Source, b.Table, b.Address, f, roundScale(b.Scale), b.Writable, b.Rewrite}
	}
	for name, w := range want {
		if g, ok := got[name]; !ok {
			t.Errorf("%s: not bound", name)
		} else if g != w {
			t.Errorf("%s: bound %+v, want %+v", name, g, w)
		}
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			t.Errorf("%s: bound, and the old manifest kept no such point", name)
		}
	}
}

// roundScale drops the float noise of (hi-lo)/(rhi-rlo): 100/10000 is
// 0.01 to the ten digits a register's scale means anything to.
func roundScale(f float64) float64 {
	const k = 1e10
	if f < 0 {
		return -roundScale(-f)
	}
	return float64(int64(f*k+0.5)) / k
}

// Both builds declare the station's field signals from the one list: the
// bench as state (its sim task writes them), the field as inputs, and the
// commands as outputs in both. Neither declares them by hand any more.
func TestLiftStationBothBuildsNameTheList(t *testing.T) {
	inputs := []string{"LIT101_Level", "FIT101_Flow", "LSHH101", "LSLL101", "P101_SealFail", "P101_OverTemp",
		"P102_SealFail", "P102_OverTemp", "P101_Running", "P101_VfdFault", "P101_SpeedHz", "P101_Amps",
		"P102_Running", "P102_VfdFault", "P102_SpeedHz", "P102_Amps"}
	outputs := []string{"P101_RunCmd", "P101_SpeedCmd", "P102_RunCmd", "P102_SpeedCmd"}
	for _, c := range []struct {
		manifest string
		bind     bool
		in       runtime.TagRole
	}{
		{"nautilus.yaml", false, runtime.RoleState},
		{"field.yaml", true, runtime.RoleInput},
	} {
		t.Run(c.manifest, func(t *testing.T) {
			p, err := Load(os.DirFS(liftStation), c.manifest)
			if err != nil {
				t.Fatal(err)
			}
			set := p.IOList()
			if set == nil || set.Bind != c.bind || len(set.Tags) != 20 {
				t.Fatalf("io list: %+v", set)
			}
			roles := map[string]runtime.TagRole{}
			for _, d := range p.Runtime.Tags {
				if _, dup := roles[d.Name]; dup {
					t.Errorf("%s declared twice", d.Name)
				}
				roles[d.Name] = d.Role
			}
			for _, n := range inputs {
				if roles[n] != c.in {
					t.Errorf("%s: role %v, want %v", n, roles[n], c.in)
				}
			}
			for _, n := range outputs {
				if roles[n] != runtime.RoleOutput {
					t.Errorf("%s: role %v, want output", n, roles[n])
				}
			}
			for n := range roles {
				if strings.HasPrefix(n, "RIO_") || strings.HasSuffix(n, "_Status") {
					t.Errorf("%s: the glue names and status words are gone", n)
				}
			}
		})
	}
}
