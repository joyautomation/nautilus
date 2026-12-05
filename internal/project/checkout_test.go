//go:build !js

package project

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

// A checkout may force a wiring to: member, since a force of one goes out
// as a command (runtime.TestPushForcedCommandGoesOut), but never a both:
// member, whose force is the logic's view and is never sent
// (runtime.TestPushBothForceIsNoCommand), nor a from: member.
func TestForceSendsOutOnlyThroughATo(t *testing.T) {
	wired := &wirebind.Set{Instances: []*wirebind.Instance{{Name: "P1", Members: []wirebind.Member{
		{Path: "Running", Kind: wiring.From},
		{Path: "Cmd.Start", Kind: wiring.To},
		{Path: "SpeedSP", Kind: wiring.Both},
		{Path: "Cmd.Reset", Kind: wiring.To, Event: true},
	}}}}
	for path, want := range map[string]bool{"P1.Cmd.Start": true, "p1.cmd.start": true, "P1.SpeedSP": false, "P1.Running": false, "P2.Cmd.Start": false, "P1.Cmd.Reset": false} {
		if got := forceSendsOut(nil, wired, path); got != want {
			t.Errorf("%s: %v, want %v", path, got, want)
		}
	}
	for path, want := range map[string]string{"P1.SpeedSP": "a both: member", "P1.Cmd.Reset": "an event: command", "P1.Cmd.Start": "", "P1.Running": ""} {
		if got := notSent(nil, wired, path); got != want {
			t.Errorf("notSent(%s) = %q, want %q", path, got, want)
		}
	}
}

// A device point's command may be forced in either mode: its command tag
// (tags mode, a level) or its Cmd member (members mode, a to: member). Not
// its read-back, not a point the device produces, and not an event: point
// in members mode, whose forced value at its baseline is never sent (in
// tags mode its command tag is a level, so a force goes out).
func TestForceSendsOutForADevicePoint(t *testing.T) {
	for _, mode := range []string{"", "members"} {
		man := "name: d\ntasks: [{ program: main.st, scan: 20ms }]\ndrivers: [{ type: modbus, scan-rate: 20ms }]\n" +
			"devices:\n  - { name: CONV, profile: abb-acs355-fmbt21, endpoint: \"192.0.2.1\" }\n"
		cmd := func(pt string) string { return "CONV_" + pt }
		if mode != "" {
			man += "device-commands: members\n"
			cmd = func(pt string) string { return "CONV.Cmd." + pt }
		}
		fs := devicesProject(t, man, "PROGRAM Main\nEND_PROGRAM\n")
		raw := string(fs["profiles/abb-acs355-fmbt21.yaml"].Data)
		i := strings.Index(raw, "  - { name: ControlWord,")
		if i < 0 {
			t.Fatal("no ControlWord point in the profile")
		}
		trip := `  - { name: Trip, type: BOOL, table: coil, address: 0, writable: true, event: true, desc: "a pulse, for the test", unverified: true }` + "\n"
		fs["profiles/abb-acs355-fmbt21.yaml"] = &fstest.MapFile{Data: []byte(raw[:i] + trip + raw[i:])}
		m, err := ReadManifest(fs, "")
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		for path, want := range map[string]bool{
			cmd("Reference1"): true,  // a writable point's command
			"CONV.Reference1": false, // its read-back
			cmd("Current"):    false, // a point the device produces: no command
			"CONV.Current":    false,
			cmd("Trip"):       mode == "", // an event: point: a level in tags mode only
		} {
			if got := m.ForceSendsOut(path); got != want {
				t.Errorf("mode %q: ForceSendsOut(%s) = %v, want %v", mode, path, got, want)
			}
		}
		wantWhy := ""
		if mode != "" {
			wantWhy = "an event: command"
		}
		if got := m.NotSent(cmd("Trip")); got != wantWhy {
			t.Errorf("mode %q: NotSent(%s) = %q, want %q", mode, cmd("Trip"), got, wantWhy)
		}
	}
}
