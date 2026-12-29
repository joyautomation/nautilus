package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The panel of a scheme drawn for an asset type over a struct tag writes
// members of it (P101.Start), which naut check accepts, and a member the
// struct hasn't is still an error (mimic-struct-member-writes).
func TestSchemeOverAStructTagPassesCheck(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nautilus.yaml", "name: p\nplant: plant.yaml\ntasks:\n  - program: main.st\n    scan: 100ms\ntags:\n  - { name: P101, type: PumpT, role: state }\n")
	write("main.st", "TYPE PumpT : STRUCT Start : BOOL; Auto : BOOL; Speed : REAL; Running : BOOL; END_STRUCT; END_TYPE\nPROGRAM main\nVAR_EXTERNAL P101 : PumpT; END_VAR\nP101.Running := P101.Start OR P101.Auto OR P101.Speed > 0.0;\nEND_PROGRAM\n")
	write("plant.yaml", "areas: [{ id: Feed }]\nequipment:\n  - { id: P101, type: Pump, area: Feed, tag: P101 }\n")
	write("asset-types/Pump.asset.yaml", "type: Pump\ncomponent: Pump\nbind: { running: \"{tag}.Running\" }\nreadings: [{ tag: \"{tag}.Running\" }]\nsetpoints: [{ tag: \"{tag}.Speed\" }]\ncommands: [{ tag: \"{tag}.Start\", label: Start }]\ntoggles: [{ tag: \"{tag}.Auto\", label: Auto }]\n")
	if code := runHMIScheme([]string{dir}); code != 0 {
		t.Fatalf("scheme: %d", code)
	}
	out, code := capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
	if code != 0 || strings.Contains(out, "declare P101.") {
		t.Fatalf("check of the generated scheme: %d\n%s", code, out)
	}

	path := filepath.Join(dir, "feed.mimic.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// The kit's own controls write members too.
	more := strings.Replace(string(raw), `"equipment": [`, `"equipment": [`+
		`{"id":"B","component":"CommandButton","x":0,"y":0,"props":{"tag":"P101.Start"}},`+
		`{"id":"S","component":"SetpointGroup","x":0,"y":0,"props":{"items":[{"tag":"P101.Speed","label":"Speed"}]}},`, 1)
	write("feed.mimic.json", more)
	if out, code = capture(t, func() int { return runCheck([]string{"--render=false", dir}) }); code != 0 || more == string(raw) {
		t.Fatalf("check with a button and a setpoint group: %d\n%s", code, out)
	}
	for _, bad := range []struct{ to, want string }{
		{"P101.Strt", "P101 has no member Strt"},
		{"P102.Start", "writes P102.Start, which the project doesn't declare"},
	} {
		write("feed.mimic.json", strings.Replace(string(raw), `"P101.Start"`, `"`+bad.to+`"`, 1))
		out, code = capture(t, func() int { return runCheck([]string{"--render=false", dir}) })
		if code == 0 || !strings.Contains(out, bad.want) {
			t.Errorf("%s: check %d, want %q\n%s", bad.to, code, bad.want, out)
		}
	}
}

// naut hmi build checks a written member as naut check does.
func TestHMIBuildRefusesAMisspeltWrittenMember(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nautilus.yaml", "name: p\ntasks:\n  - program: main.st\n    scan: 100ms\ntags:\n  - { name: P101, type: PumpT, role: state }\n")
	write("main.st", "TYPE PumpT : STRUCT Start : BOOL; END_STRUCT; END_TYPE\nPROGRAM main\nEND_PROGRAM\n")
	for member, want := range map[string]int{"Start": 0, "Strat": 1} {
		write("x.mimic.json", `{"canvas":{"width":800,"height":600},"equipment":[{"id":"B","component":"CommandButton","x":0,"y":0,"props":{"tag":"P101.`+member+`"}}]}`)
		if _, out, code := captureOutErr(t, func() int { return runHMI([]string{"build", dir}) }); code != want {
			t.Errorf("P101.%s: exit %d, want %d\n%s", member, code, want, out)
		}
	}
}

// A program that doesn't compile gives no types to check a written member
// against: the screens build unless one writes a member, which fails by name.
func TestHMIBuildWhenTheProgramDoesNotCompile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("nautilus.yaml", "name: p\ntasks:\n  - program: main.st\n    scan: 100ms\ntags:\n  - { name: P101, type: PumpT, role: state }\n")
	write("main.st", "TYPE PumpT : STRUCT Start : BOOL; END_STRUCT; END_TYPE\nPROGRAM main\nVAR x : REAL; END_VAR\nx := nosuch;\nEND_PROGRAM\n")
	for tag, want := range map[string]int{"P101": 0, "P101.Start": 1} {
		write("x.mimic.json", `{"canvas":{"width":800,"height":600},"equipment":[{"id":"B","component":"CommandButton","x":0,"y":0,"props":{"tag":"`+tag+`"}}]}`)
		_, out, code := captureOutErr(t, func() int { return runHMI([]string{"build", dir}) })
		said := strings.Contains(out, "cannot check P101.Start: ") && strings.Contains(out, "nosuch")
		if code != want || said != (want == 1) {
			t.Errorf("%s: exit %d, want %d\n%s", tag, code, want, out)
		}
	}
}
