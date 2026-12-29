package project

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/runtime"
)

const plantAlarmPlant = `equipment:
  - { id: PU1, type: Pump, tag: P101 }
  - { id: PU2, type: Pump, tag: P102 }
`

const plantAlarmType = `type: Pump
readings: [{ tag: "{tag}.Running", label: Running, on: Running, off: Stopped }]
alarms:
  - { member: fault, name: "{tag} type fault", priority: low }
  - { member: Hot, name: "{tag} hot", priority: medium, on-delay: 3s }
  - { member: Running, name: "{tag} running" }
`

func plantAlarmFS(manifest, plantYAML, asset string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml":               {Data: []byte(manifest)},
		"main.st":                     {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":                    {Data: []byte(alarmTypes)},
		"plant.yaml":                  {Data: []byte(plantYAML)},
		"asset-types/Pump.asset.yaml": {Data: []byte(asset)},
	}
}

func plantAlarmDefs(t *testing.T, manifest string) map[string]alarm.Def {
	t.Helper()
	proj, err := Load(plantAlarmFS(manifest, plantAlarmPlant, plantAlarmType), "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := proj.AlarmDefs(rt)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]alarm.Def{}
	for _, d := range defs {
		by[d.ID] = d
	}
	return by
}

const plainPumps = `name: p
tasks: [{ program: main.st }]
plant: plant.yaml
tags:
  - { name: P101, role: state, type: Pump }
  - { name: P102, role: state, type: Pump }
`

// Each equipment of a type gets the type's alarms under its plant id; a
// manifest rule or a hand-written alarm on the same member replaces it.
func TestAssetTypeAlarms(t *testing.T) {
	by := plantAlarmDefs(t, plainPumps+"alarms: {}\n")
	h := by["P102.Hot"]
	if len(by) != 6 || h.Name != "P102 hot" || h.Priority != alarm.Medium || h.Equipment != "PU2" || h.OnDelay.Seconds() != 3 || h.Enable != "" {
		t.Errorf("%d defs, P102.Hot %+v", len(by), h)
	}

	by = plantAlarmDefs(t, plainPumps+`alarms:
  rules:
    - { match: { type: Pump, member: Hot }, name: "project hot" }
  defs:
    - { id: MINE, tag: P101.Fault, name: "by hand" }
`)
	if by["P101.Hot"].Name != "project hot" {
		t.Errorf("the manifest's rule must win: %+v", by["P101.Hot"])
	}
	if _, dup := by["P101.Fault"]; dup || by["MINE"].Name != "by hand" || by["P102.Fault"].Name != "P102 type fault" {
		t.Errorf("a hand-written alarm replaces the type's on its member only: %v", by)
	}
}

// On a wired pump the wiring's alarm wins, one it turned off stays off, and
// the type's alarms are held off while the member's connection is down.
func TestAssetTypeAlarmsOnWiredEquipment(t *testing.T) {
	m := strings.Replace(ownWiring, "alarms: { Fault: { priority: low, on-delay: 2s, name: \"{name} second fault\" } }", "alarms: { Hot: false }", 1)
	by := plantAlarmDefs(t, strings.Replace(m, "alarms: {}\n", "plant: plant.yaml\nalarms: {}\n", 1))
	if f := by["P101.Fault"]; !strings.Contains(f.Source, "wiring:") {
		t.Errorf("P101.Fault %+v, want the wiring's", f)
	}
	if r := by["P101.Running"]; r.Enable != "P101__Online" || !strings.Contains(r.Source, "plant:") {
		t.Errorf("P101.Running %+v", r)
	}
	if h, ok := by["P102.Hot"]; ok {
		t.Errorf("P102.Hot was turned off by the instance: %+v", h)
	}
}

func TestAssetTypeAlarmsAreChecked(t *testing.T) {
	for name, c := range map[string]struct{ member, tag, want string }{
		"no such member": {"Fautl", "P101", "has no member Fautl"},
		"not a BOOL":     {"Speed", "P101", "is not a BOOL"},
		"a nested tag":   {"Start", "M1.Cmd", "needs a tag of its own"},
		"not a struct":   {"Fault", "N", "is not a struct"},
	} {
		t.Run(name, func(t *testing.T) {
			m := plainPumps + "  - { name: M1, role: state, type: Motor }\n  - { name: N, role: state, type: REAL, init: 0.0 }\nalarms: {}\n"
			fsys := plantAlarmFS(m, "equipment:\n  - { id: PU1, type: Pump, tag: "+c.tag+" }\n",
				"type: Pump\nalarms:\n  - { member: "+c.member+" }\n")
			fsys["types.st"] = &fstest.MapFile{Data: []byte(`TYPE Cmd : STRUCT Start : BOOL; END_STRUCT; END_TYPE
TYPE Pump : STRUCT Fault : BOOL; Speed : REAL; END_STRUCT; END_TYPE
TYPE Motor : STRUCT Cmd : Cmd; END_STRUCT; END_TYPE
`)}
			proj, err := Load(fsys, "")
			if err != nil {
				t.Fatal(err)
			}
			rt, err := runtime.New(proj.Runtime)
			if err != nil {
				t.Fatal(err)
			}
			_, errs, _ := proj.CheckPlant(fsys, rt, nil)
			if !strings.Contains(strings.Join(errs, "\n"), c.want) {
				t.Errorf("no %q in %v", c.want, errs)
			}
		})
	}
	for _, bad := range []string{"priority: urgent", "on-delay: soon"} {
		_, err := Load(plantAlarmFS(plainPumps, plantAlarmPlant, "type: Pump\nalarms:\n  - { member: Fault, "+bad+" }\n"), "")
		if err == nil || !strings.Contains(err.Error(), "asset type Pump: alarms: Fault") {
			t.Errorf("%s: %v", bad, err)
		}
	}
}
