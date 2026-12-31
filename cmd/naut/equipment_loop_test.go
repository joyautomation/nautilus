package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/assetpages"
	"github.com/joyautomation/nautilus/internal/eqtemplate"
	"github.com/joyautomation/nautilus/internal/plant"
)

// The generated Loop screen names the block's output limits, so its faceplate
// holds a typed manual output to them.
func TestEquipmentLoopNamesItsOutputLimits(t *testing.T) {
	tpl, ok := eqtemplate.Get("Loop")
	if !ok {
		t.Fatal("no Loop template")
	}
	f := tpl.AssetType()
	at, err := plant.ParseAssetType(f.Data, f.Path)
	if err != nil {
		t.Fatal(err)
	}
	// the manifest's tags are checked against these
	named := strings.Join(at.Templates(), " ")
	if !strings.Contains(named, "{tag}.OutMin") || !strings.Contains(named, "{tag}.OutMax") {
		t.Errorf("the type does not name its output limits: %s", named)
	}
	b, err := json.Marshal(assetpages.TypePanel(at, "EQ1"))
	if err != nil {
		t.Fatal(err)
	}
	var panel struct {
		Loop struct{ OutLo, OutHi string }
	}
	if err := json.Unmarshal(b, &panel); err != nil {
		t.Fatal(err)
	}
	if panel.Loop.OutLo != "EQ1.OutMin" || panel.Loop.OutHi != "EQ1.OutMax" {
		t.Errorf("output limits %q %q: %s", panel.Loop.OutLo, panel.Loop.OutHi, b)
	}
}
