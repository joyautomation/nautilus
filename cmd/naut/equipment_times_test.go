package main

import (
	"encoding/json"
	"testing"

	"github.com/joyautomation/nautilus/internal/assetpages"
	"github.com/joyautomation/nautilus/internal/eqtemplate"
	"github.com/joyautomation/nautilus/internal/plant"
)

// The generated Valve, Motor, pump and Conveyor screens show how long a move
// or a start may take and let an operator change it, in seconds (the tag is a TIME, in
// milliseconds). The Conveyor's is shown only: it is also its belt-stall trip
// delay.
func TestEquipmentScreensShowTheirTimes(t *testing.T) {
	for _, c := range []struct{ name, kind, member string }{{"Valve", "", "TravelTime"}, {"Motor", "", "StartTime"}, {"Motor", "dol", "StartTime"},
		{"Conveyor", "", "StartTime"}, {"Pump", "peristaltic", "StartTime"}, {"Pump", "vfd", "StartTime"}, {"Pump", "pd", "StartTime"}} {
		name, member := c.name+" "+c.kind, c.member
		tpl, ok := eqtemplate.Get(c.name)
		if c.kind != "" {
			tpl, ok = eqtemplate.GetKind(c.name, c.kind)
		}
		if !ok {
			t.Fatalf("no template %s", name)
		}
		f := tpl.AssetType()
		at, err := plant.ParseAssetType(f.Data, f.Path)
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(assetpages.TypePanel(at, "EQ1"))
		if err != nil {
			t.Fatal(err)
		}
		var panel struct {
			Readings, Setpoints []struct {
				Tag, Unit       string
				Scale, Min, Max float64
			}
		}
		if err := json.Unmarshal(b, &panel); err != nil {
			t.Fatal(err)
		}
		tag := "EQ1." + member
		var read, write bool
		for _, r := range panel.Readings {
			read = read || r.Tag == tag && r.Unit == "s" && r.Scale == 1000
		}
		for _, s := range panel.Setpoints {
			// 0 means the block's default: the screen does not offer it.
			write = write || s.Tag == tag && s.Unit == "s" && s.Scale == 1000 && s.Min > 0 && s.Max == 600
		}
		if !read || write != (c.name != "Conveyor") {
			t.Errorf("%s: reading %v, setpoint %v of %s: %s", name, read, write, tag, b)
		}
	}
}
