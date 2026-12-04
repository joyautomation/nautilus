package project

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/runtime"
)

// IO010 counts what names a wired input: a program, an alarm, a screen or
// an asset type (io-list.md §6). Only the input nothing names warns.
func TestCheckIOListReferences(t *testing.T) {
	list := `modules:
  - { id: RIO, driver: modbus, endpoint: "192.0.2.1", unit-id: 3, groups: { DI: { channels: 8, table: discrete } } }
signals:
  - { signal: WetWell.HiHi, tag: LSHH101, at: RIO.DI0 }
  - { signal: WetWell.LoLo, at: RIO.DI1 }
  - { signal: WetWell.Door, at: RIO.DI2 }
  - { signal: WetWell.Lamp, at: RIO.DI3 }
  - { signal: WetWell.Float, at: RIO.DI4 }
  - { signal: WetWell.Nothing, at: RIO.DI5 }
`
	fsys := fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: s
tasks: [{ program: main.st, scan: 20ms }]
plant: plant.yaml
io-list: { file: io.yaml, bind: false }
tags: [{ name: Horn, role: output, init: false }]
alarms:
  defs: [{ id: LoLo, tag: WetWell_LoLo, equipment: WetWell }]
`)},
		"main.st":                     {Data: []byte("PROGRAM Main\nHorn := LSHH101;\nEND_PROGRAM\n")},
		"plant.yaml":                  {Data: []byte("equipment:\n  - { id: WetWell, type: Tank }\n")},
		"io.yaml":                     {Data: []byte(list)},
		"asset-types/Tank.asset.yaml": {Data: []byte("type: Tank\ncomponent: Tank\nreadings: [{ tag: WetWell_Lamp, label: Lamp }]\n")},
		"s.mimic.json":                {Data: []byte(`{"equipment":[{"id":"d","component":"Lamp","bind":{"on":"WetWell_Door"}}],"pipes":[]}`)},
		"w.scene.json":                {Data: []byte(`{"bind":{"x":"WetWell_Float.y"}}`)},
	}
	p, err := Load(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(p.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, aerrs, _, err := p.CheckAlarms(rt)
	if err != nil || len(aerrs) != 0 {
		t.Fatalf("alarms: %v %v", err, aerrs)
	}
	errs, warns := p.CheckIOList(fsys, rt, defs)
	if len(errs) != 0 || len(warns) != 1 || warns[0].ID != "IO010" || !strings.Contains(warns[0].Msg, "signal WetWell.Nothing") {
		t.Errorf("errors %v\nwarnings %v\nwant one IO010, on WetWell.Nothing", errs, warns)
	}
}
