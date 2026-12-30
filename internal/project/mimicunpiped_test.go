package project

import (
	"strings"
	"testing"
)

// #2192: a pump or valve no pipe meets, on a screen with pipes.
func TestUnpipedWarnings(t *testing.T) {
	const equip = `"equipment": [
		{"id": "A", "component": "Tank", "x": 0, "y": 0, "width": 140},
		{"id": "B", "component": "Tank", "x": 600, "y": 0, "width": 140},
		{"id": "P", "component": "Pump", "x": 300, "y": 300, "width": 90},
		{"id": "V", "component": "Valve", "x": 300, "y": 40},
		{"id": "G", "component": "Gauge", "x": 900, "y": 900}
	]`
	for _, c := range []struct {
		name, pipes, want string
	}{
		{"no pipes", ``, ""},
		{"a run through the valve, the pump aside", `{"from": {"equip": "A", "port": "right"}, "to": {"equip": "B", "port": "left"}}`, "P"},
		{"the pump anchored", `{"from": {"equip": "P", "port": "out"}, "points": [[900, 300]]}`, "V"},
		{"an L that turns short of both", `{"points": [[0, 500], [800, 450]], "routing": "orthogonal"}`, "P V"},
		{"an L whose leg crosses the pump", `{"points": [[345, 600], [400, 150]], "routing": "orthogonal"}`, "V"},
		{"an L whose first leg crosses the pump", `{"points": [[100, 345], [500, 500]], "routing": "orthogonal"}`, "V"},
		{"direct, the same points", `{"points": [[100, 345], [500, 500]]}`, "P V"},
	} {
		var got []string
		for _, w := range unpipedWarnings("s.mimic.json", []byte("{"+equip+`, "pipes": [`+c.pipes+"]}"), nil) {
			got = append(got, strings.Fields(w)[1])
		}
		named := strings.Join(got, " ")
		if named != c.want {
			t.Errorf("%s: warned of %q, want %q", c.name, named, c.want)
		}
	}
}

// A copy of the Pump is a pump: it is named when no pipe meets it, and an
// anchored pipe leaves it at the copy's own port, so it meets the valve there.
func TestUnpipedKnowsACopy(t *testing.T) {
	own := map[string]ScreenComponent{"MyPump": {Like: "Pump", Ports: []ScreenPort{{Name: "drain", X: 0.5, Y: 1.0}}}}
	const equip = `"equipment": [
		{"id": "P", "component": "MyPump", "x": 0, "y": 0, "width": 90, "height": 80},
		{"id": "Q", "component": "MyPump", "x": 500, "y": 500},
		{"id": "V", "component": "Valve", "x": 60, "y": 86, "width": 30}
	]`
	got := unpipedWarnings("s.mimic.json", []byte("{"+equip+`, "pipes": [{"from": {"equip": "P", "port": "drain"}, "points": [[300, 80]]}]}`), own)
	if len(got) != 1 || !strings.HasPrefix(got[0], "s.mimic.json: Q is a Pump") {
		t.Errorf("warned %q", got)
	}
}

// check.disable takes the rule's ID.
func TestCheckDisableTakesMimicUnpiped(t *testing.T) {
	c := CheckConfig{Disable: []string{MimicUnpipedRule}}
	if _, err := c.Structure(); err != nil {
		t.Error(err)
	}
}

// A pipe from a conveyor is traced from its chute's mouth, which `dir` moves.
func TestUnpipedConveyorAnchor(t *testing.T) {
	e := unpipedEquip{kind: "Conveyor", X: 100, Y: 50, Width: 320, Height: 90}
	for _, c := range []struct {
		dir, port string
		want      [2]float64
	}{
		{"", "in", [2]float64{210, 54}},
		{"", "out", [2]float64{322, 122}},
		{"left", "in", [2]float64{310, 54}},
		{"left", "out", [2]float64{198, 122}},
	} {
		e.Props.Dir = c.dir
		if got := e.anchor(c.port); got != c.want {
			t.Errorf("dir %q %s: %v, want %v", c.dir, c.port, got, c.want)
		}
	}
}

// A peristaltic pump is a pump to the unpiped check: warned of when no pipe
// meets it, and its discharge is on top, where a pipe leaves it.
func TestUnpipedPeristalticPump(t *testing.T) {
	const doc = `{"equipment": [
		{"id": "P", "component": "PeristalticPump", "x": 300, "y": 300},
		{"id": "A", "component": "Tank", "x": 0, "y": 0}],
		"pipes": [{"from": {"equip": "A", "port": "right"}, "points": [[900, 0]]}]}`
	if w := unpipedWarnings("s.mimic.json", []byte(doc), nil); len(w) != 1 || !strings.Contains(w[0], "P is a PeristalticPump") {
		t.Errorf("warnings: %v", w)
	}
	e := unpipedEquip{X: 300, Y: 300, kind: "PeristalticPump"}
	if got := e.anchor("out"); got != [2]float64{360, 300} {
		t.Errorf("out at %v, want the top middle", got)
	}
}
