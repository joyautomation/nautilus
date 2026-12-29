package project

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/runtime"
)

// A control's target is a path the tag API can write: a member its struct
// has, an element inside its array's bounds. With no runtime it can't be
// checked, and the check says so (mimic-struct-member-writes).
func TestCheckMimicsWrittenPaths(t *testing.T) {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	button := func(id, tag string) string {
		return `{"id":"` + id + `","component":"CommandButton","x":0,"y":0,"props":{"tag":"` + tag + `"}}`
	}
	targets := []string{"P.Start", "Arr[2].Start", "P.Strt", "Speed.Max", "Speed[3]", "Arr[99].Start", "Arr[0].Start", "P.Start.3"}
	var buttons []string
	for i, target := range targets {
		buttons = append(buttons, button("B"+string(rune('a'+i)), target))
	}
	fsys := fstest.MapFS{
		"nautilus.yaml": file("name: p\ntasks:\n  - program: main.st\n    scan: 100ms\ntags:\n" +
			"  - { name: P, type: PumpT, role: state }\n  - { name: Speed, type: REAL, role: state }\n" +
			"  - { name: Arr, type: \"ARRAY[1..4] OF PumpT\", role: state }\n"),
		"main.st":      file("TYPE PumpT : STRUCT Start : BOOL; END_STRUCT; END_TYPE\nPROGRAM main\nEND_PROGRAM\n"),
		"x.mimic.json": file(`{"canvas":{"width":800,"height":600},"equipment":[` + strings.Join(buttons, ",") + `]}`),
	}
	p, err := Load(fsys, ManifestName)
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(p.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	_, errs, warns := p.CheckMimics(fsys, rt, true)
	all := strings.Join(errs, "\n")
	for _, want := range []string{
		"writes P.Strt: P has no member Strt (it has Start)",
		"writes Speed.Max: Speed is not a struct, so it has no member Max",
		"writes Speed[3]: Speed is not an array, so it has no element [3]",
		"writes Arr[99].Start: Arr has no element [99] (it has [1..4])",
		"writes Arr[0].Start: Arr has no element [0] (it has [1..4])",
		"writes P.Start.3: P.Start is not a struct, so it has no member 3",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("no error %q in:\n%s", want, all)
		}
	}
	if len(errs) != 6 || len(warns) != 0 {
		t.Errorf("%d errors, %q warnings, want 6 and none:\n%s", len(errs), warns, all)
	}

	_, errs, warns = p.CheckMimics(fsys, nil, true)
	if len(errs) != 0 || len(warns) != len(targets) || !strings.Contains(warns[0], "writes P.Start, which is not checked") {
		t.Errorf("with no runtime: errors %q, warnings %q", errs, warns)
	}
}
