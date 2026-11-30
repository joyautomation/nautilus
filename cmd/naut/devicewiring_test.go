package main

import (
	"bytes"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/devbind"
	"github.com/joyautomation/nautilus/devprofile"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wiring"
)

// stripPositions zeroes where things were declared: a rendered file and the
// in-memory wiring differ only there.
func stripPositions(f *wiring.File) {
	for i := range f.Wirings {
		f.Wirings[i].Pos = wiring.Pos{}
		for k, m := range f.Wirings[i].Members {
			m.Line = 0
			f.Wirings[i].Members[k] = m
		}
	}
	for i := range f.Instances {
		f.Instances[i].Pos = wiring.Pos{}
	}
}

// What `naut devices render` prints as wiring is the wiring the rows mean:
// pasted into a file and decoded it is the same wirings and instances, for
// every built-in profile (a row of its own, with a params override and a
// driver: section where the profile has them).
func TestRenderedWiringDecodesToTheProducedWiring(t *testing.T) {
	entries, err := os.ReadDir("../../devprofile/profiles")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		id, ok := strings.CutSuffix(e.Name(), ".yaml")
		if !ok {
			continue
		}
		t.Run(id, func(t *testing.T) {
			fsys := fstest.MapFS{}
			raw, _ := os.ReadFile("../../devprofile/profiles/" + e.Name())
			fsys["profiles/"+e.Name()] = &fstest.MapFile{Data: raw}
			row := devbind.Device{Name: "DEV", Profile: id, Endpoint: "192.0.2.5", Desc: "A device: with, odd 'chars' {x}",
				OfflineAlarm: &devbind.OfflineAlarm{Priority: "low", OnDelay: "30s"}}
			if p, err := devprofile.ParseProfile(raw, e.Name()); err == nil {
				if p.Protocol == devprofile.ProtoOPCUA {
					row.Driver = "a-section" // a driver: section: its own wiring name and source
				}
				for k := range p.Params {
					row.Params = map[string]string{k: "Other: value"} // a params override
				}
			}
			set, err := devbind.Resolve(fsys, []devbind.Device{row})
			if err != nil {
				t.Fatal(err)
			}
			want, err := set.Wiring()
			if err != nil {
				t.Fatal(err)
			}
			var b bytes.Buffer
			if err := renderWiring(&b, want); err != nil {
				t.Fatal(err)
			}
			got, err := wiring.Decode("rendered.yaml", b.Bytes())
			if err != nil {
				t.Fatalf("the rendering does not decode: %v\n%s", err, b.String())
			}
			stripPositions(want)
			stripPositions(got)
			if !reflect.DeepEqual(want, got) {
				t.Errorf("rendered wiring differs from the produced wiring\nrendered:\n%s\nproduced: %+v\ndecoded:  %+v", b.String(), want, got)
			}
		})
	}
}

// Leaving the profile works: the types and wiring `naut devices render
// -wiring` prints, pasted into a project with no devices:, load and compile
// the same program as device-commands: members does.
func TestRenderedWiringLeavesTheProfile(t *testing.T) {
	copyEx := func(dir string) {
		if err := os.CopyFS(dir, os.DirFS("../../examples/device-library")); err != nil {
			t.Fatal(err)
		}
		skid, _ := os.ReadFile(dir + "/skid.st")
		s := string(skid)
		for _, c := range []string{"PUMP_ControlWord", "PUMP_Reference1", "VALVE_Relay1"} {
			dev, pt, _ := strings.Cut(c, "_")
			s = strings.ReplaceAll(s, c, dev+".Cmd."+pt)
		}
		if err := os.WriteFile(dir+"/skid.st", []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		os.Remove(dir + "/skid_test.yaml")
	}
	members := t.TempDir()
	copyEx(members)
	y, _ := os.ReadFile(members + "/nautilus.yaml")
	if err := os.WriteFile(members+"/nautilus.yaml", []byte("device-commands: members\n"+string(y)), 0o644); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if code := runDevicesRender([]string{"-wiring", members}, &out); code != 0 {
		t.Fatalf("render exited %d", code)
	}
	text := out.String()
	i := strings.Index(text, "TYPE\n")
	j := strings.Index(text, "END_TYPE\n") + len("END_TYPE\n")
	k := strings.Index(text, "\nwirings:\n") + 1
	if i < 0 || j < i || k < j {
		t.Fatalf("render has no types or wiring:\n%s", text)
	}

	left := t.TempDir()
	copyEx(left)
	if err := os.WriteFile(left+"/device_types.st", []byte(text[i:j]), 0o644); err != nil {
		t.Fatal(err)
	}
	y, _ = os.ReadFile(left + "/nautilus.yaml")
	manifest := string(y)
	d := strings.Index(manifest, "\ndevices:\n") + 1
	e := strings.Index(manifest, "\ntags:\n") + 1
	manifest = manifest[:d] + manifest[e:] + "\n" + text[k:]
	if err := os.WriteFile(left+"/nautilus.yaml", []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"members", "left"} {
		dir := map[string]string{"members": members, "left": left}[name]
		proj, err := project.Load(os.DirFS(dir), "")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := runtime.New(proj.Runtime); err != nil {
			t.Fatalf("%s: the program does not compile: %v", name, err)
		}
	}
}
