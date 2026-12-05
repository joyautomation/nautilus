package iobind

import (
	"strings"
	"testing"
)

// A Logix rack (§3.4): two cards and a Modbus module beside them, so the
// card rows are seen not to disturb the driver's half.
const rack = `
modules:
  - { id: S3, part: 1756-IB16, slot: 3, kind: DI, channels: 16, alias: "Local:3:I.Data.{ch}" }
  - { id: S4, part: 1756-OB16E, slot: 4, kind: DO, channels: 16, alias: "Local:4:O.Data.{ch}" }
  - { id: S5, kind: AI, channels: 4, alias: "Local:5:I.Ch{ch}Data" }
signals:
  - { signal: Mixer.Running, at: S3.2 }
  - { signal: Mixer.Start, at: S4.0, fail: off }
  - { signal: Mixer.Stop, at: S4.1 }
  - { signal: Mixer.Level, at: S5.1, range: [0, 100], unit: "%" }
  - { signal: Mixer.Counts, at: S5.2, type: INT }
  - { at: S3.15, spare: true }
`

func rackEnv(bind, logix bool) Env {
	return Env{Bind: bind, Logix: logix, Plant: plantOf("Mixer"), Driver: modbusDriver}
}

// Bound on a Logix build, each row's tag carries its card's alias with
// {ch} filled in; an analog is REAL unless the row types it; the card adds
// no driver binding, and two outputs on one card are not one register.
func TestRackRowsAlias(t *testing.T) {
	set, probs := resolve(t, rack, rackEnv(true, true))
	if probs != "" {
		t.Fatal(probs)
	}
	var got []string
	for _, tg := range set.Tags {
		got = append(got, tg.Name+" "+tg.Role+" "+tg.Type+" "+tg.Alias)
	}
	want := []string{
		"Mixer_Running input BOOL Local:3:I.Data.2",
		"Mixer_Start output BOOL Local:4:O.Data.0",
		"Mixer_Stop output BOOL Local:4:O.Data.1",
		"Mixer_Level input REAL Local:5:I.Ch1Data",
		"Mixer_Counts input INT Local:5:I.Ch2Data",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("tags:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for i, d := range set.Drivers {
		if d != "" {
			t.Errorf("module %s is bound to %s: a card has no driver", set.File.Modules[i].ID, d)
		}
	}
	if n := set.RackCards(); n != 3 {
		t.Errorf("RackCards %d, want 3", n)
	}
	mm, ps := set.ModbusManifest(all)
	if len(ps) > 0 || len(mm.Sources)+len(mm.Tags) > 0 {
		t.Errorf("a card added Modbus: %+v %v", mm, ps)
	}
}

// IO009's target half (§3.4, §3.5), and the bench that shares the field's
// list: bindings off with no target.logix declares the rows as plain tags,
// inputs as state, with no alias.
func TestRackTargetIO009(t *testing.T) {
	_, probs := resolve(t, rack, rackEnv(true, false))
	for _, card := range []string{"S3", "S4", "S5"} {
		if !strings.Contains(probs, "IO009: module "+card+" is a rack card") {
			t.Errorf("bound, no target.logix: want IO009 on %s, got\n%s", card, probs)
		}
	}
	if !strings.Contains(probs, "add target: logix, or bind: false for a bench") && !strings.Contains(probs, "Add target: logix, or bind: false for a bench") {
		t.Errorf("IO009 says no fix:\n%s", probs)
	}

	_, probs = resolve(t, rack, rackEnv(false, true))
	if !strings.Contains(probs, "IO009: io-list: bind: false, and the project names target.logix and its list has rack rows (signal Mixer.Running, line 7)") {
		t.Errorf("bindings off on a Logix build: want IO009, got\n%s", probs)
	}
	if strings.Count(probs, "IO009") != 1 {
		t.Errorf("one IO009, not one a card:\n%s", probs)
	}

	set, probs := resolve(t, rack, rackEnv(false, false))
	if probs != "" {
		t.Fatalf("the bench sharing the field's list: %s", probs)
	}
	for _, tg := range set.Tags {
		if tg.Alias != "" {
			t.Errorf("%s: bindings off carries alias %s", tg.Name, tg.Alias)
		}
		if strings.HasSuffix(tg.Signal, "Running") && tg.Role != "state" {
			t.Errorf("%s: an input is state with bindings off, got %s", tg.Name, tg.Role)
		}
	}

	// A card with only a spare row is no rack row.
	spareOnly := "modules:\n  - { id: S3, kind: DI, channels: 16, alias: \"Local:3:I.Data.{ch}\" }\nsignals:\n  - { at: S3.1, spare: true }\n"
	if _, probs := resolve(t, spareOnly, rackEnv(true, false)); probs != "" {
		t.Errorf("a spare is no rack row: %s", probs)
	}
}

// A card's id shares at:'s names with devices: rows and wiring instances.
func TestRackCardNameClash(t *testing.T) {
	e := rackEnv(true, true)
	e.Elsewhere = func(x string) (string, bool) { return "devices: row S4", strings.EqualFold(x, "S4") }
	_, probs := resolve(t, rack, e)
	if !strings.Contains(probs, "IO008: module S4 has the name of the devices: row S4") {
		t.Errorf("got\n%s", probs)
	}
}

// A card's fail: is recorded, never enforced or contradicted: nautilus
// drives no card, so IO020 names the card, with bindings on or off.
func TestRackFailRecorded(t *testing.T) {
	for _, bind := range []bool{true, false} {
		set, probs := resolve(t, rack, rackEnv(bind, bind))
		if probs != "" {
			t.Fatal(probs)
		}
		errs, warns := set.Checks(func(string) bool { return true }, nil)
		if len(errs) != 0 {
			t.Errorf("bind %v: %v", bind, errs)
		}
		if len(warns) != 1 || warns[0].ID != "IO020" || !strings.Contains(warns[0].Msg, "signal Mixer.Start: fail: off is recorded, not enforced by nautilus: rack card S4 is the controller's") {
			t.Errorf("bind %v: %v", bind, warns)
		}
		c := set.FailCase(1)
		c.Driver = "plcnext" // a card is never the driver's to enforce
		if v, _ := FailVerdict(c); v != Recorded {
			t.Errorf("bind %v: verdict %v", bind, v)
		}
	}
}

// One point, one tag (§3.4): two cards whose aliases name one point, and
// a card row on a point a hand-written alias: already names, are IO004 at
// the row; Logix compares the names without case.
func TestRackSharedPoint(t *testing.T) {
	twoCards := `
modules:
  - { id: S4, kind: DO, channels: 16, alias: "Local:4:O.Data.{ch}" }
  - { id: S9, kind: DO, channels: 16, alias: "local:4:o.data.{ch}" }
signals:
  - { signal: Mixer.Start, at: S4.0 }
  - { signal: Mixer.Stop, at: S9.0 }
  - { signal: Mixer.Horn, at: S9.1 }
`
	_, probs := resolve(t, twoCards, rackEnv(true, true))
	if !strings.Contains(probs, "io.yaml:7: IO004: signal Mixer.Stop and signal Mixer.Start (line 6) are both local:4:o.data.0") || strings.Contains(probs, "Mixer.Horn") {
		t.Errorf("two cards on one point:\n%s", probs)
	}

	e := rackEnv(true, true)
	e.Aliased = map[string]string{"local:3:i.data.2": "FlowSw"}
	_, probs = resolve(t, rack, e)
	if !strings.Contains(probs, "io.yaml:7: IO004: signal Mixer.Running is Local:3:I.Data.2, which the tag FlowSw already aliases") {
		t.Errorf("a row on a hand-written alias's point:\n%s", probs)
	}

	// Bindings off carry no alias, so the bench is not refused for one.
	if _, probs := resolve(t, twoCards, rackEnv(false, false)); probs != "" {
		t.Errorf("bench: %s", probs)
	}
}
