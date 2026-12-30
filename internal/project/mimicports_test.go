package project

import (
	"strings"
	"testing"
	"testing/fstest"
)

// A port is a fraction of the box. One a pipe ends on that was written in
// pixels is an error that says the fraction; one a little outside is a
// warning with a rule id; a nozzle no pipe ends on is left alone.
func TestCheckMimicsPortOutsideItsBox(t *testing.T) {
	check := func(sidecar, equip, pipes string) (errs, outside string) {
		p := &Project{}
		rs, es, _ := p.CheckMimics(fstest.MapFS{
			"Cell.svelte":         {Data: []byte("<svg/>")},
			"Cell.component.json": {Data: []byte(`{"examples": {"a": {}}, "ports": [` + sidecar + `]}`)},
			"a.mimic.json": {Data: []byte(`{"canvas": {"width": 800, "height": 480}, "equipment": [` + equip + `],
				"pipes": [` + pipes + `]}`)},
		}, nil, true)
		if len(rs) != 1 {
			t.Fatalf("%d reports, errors %q", len(rs), es)
		}
		return strings.Join(es, "\n"), strings.Join(rs[0].PortsOutside, "\n")
	}
	const (
		sized = `{"id": "F1", "component": "Cell", "x": 100, "y": 100, "width": 80, "height": 48}`
		two   = sized + `, {"id": "F2", "component": "Cell", "x": 300, "y": 100, "width": 80, "height": 48}`
		pipes = `{"id": "l", "points": [[10, 10]], "from": {"equip": "F1", "port": "out"}}, {"id": "m", "points": [[10, 10]], "from": {"equip": "F2", "port": "out"}}`
		one   = `{"id": "l", "points": [[10, 10]], "from": {"equip": "F1", "port": "out"}}`
	)

	errs, warns := check(`{"name": "out", "x": 80, "y": 24}`, two, pipes)
	for _, want := range []string{`F1 (a Cell): pipe l ends on F1's port "out"`, "Cell.component.json puts at x 80, y 24", "fractions of the box, 0 to 1", "If those are pixels: x 1, y 0.5"} {
		if !strings.Contains(errs, want) {
			t.Errorf("errors %q, want %q", errs, want)
		}
	}
	if strings.Count(errs, "puts at") != 1 || warns != "" {
		t.Errorf("said once, and not warned too: %q %q", errs, warns)
	}

	// no size on the equipment: the divisor is named, not guessed
	errs, _ = check(`{"name": "out", "x": 80, "y": 0.5}`, `{"id": "F1", "component": "Cell", "x": 0, "y": 0}`, one)
	if !strings.Contains(errs, "x is its distance in from the left divided by the width") {
		t.Errorf("unsized: %q", errs)
	}

	for _, c := range []struct {
		x             string
		errs, warning bool
	}{
		{"0", false, false}, {"1", false, false}, {"1.0004", false, false},
		{"1.01", false, true}, {"-0.5", false, true}, {"1.5", false, true},
		{"1.51", true, false}, {"-0.51", true, false},
	} {
		errs, warns := check(`{"name": "out", "x": `+c.x+`, "y": 0.5}`, sized, one)
		if (errs != "") != c.errs || (warns != "") != c.warning {
			t.Errorf("x %s: errors %q, warnings %q", c.x, errs, warns)
		}
		if c.warning && !strings.Contains(warns, MimicPortRule) {
			t.Errorf("x %s: no rule id in %q", c.x, warns)
		}
	}

	// the equipment's own ports replace the component's
	own := `{"id": "F1", "component": "Cell", "x": 0, "y": 0, "ports": [{"name": "out", "x": 80, "y": 0.5}]}`
	errs, _ = check(`{"name": "out", "x": 1, "y": 0.5}`, own, one)
	if !strings.Contains(errs, "the equipment's ports puts at x 80") {
		t.Errorf("own ports: %q", errs)
	}
	if errs, _ = check(`{"name": "out", "x": 80, "y": 0.5}`, strings.Replace(own, `"x": 80`, `"x": 1`, 1), one); errs != "" {
		t.Errorf("the component's ports are not used: %q", errs)
	}

	// a part's port is a fraction of the part, which may stand well outside it
	for x, want := range map[string]bool{"-0.4": false, "1.3": false, "80": true} {
		errs, warns := check(`{"name": "out", "part": "neck", "x": `+x+`, "y": 0.5}`, sized, one)
		if errs != "" || (warns != "") != want || (want && !strings.Contains(warns, "fractions of the part neck")) {
			t.Errorf("part port x %s: errors %q, warnings %q", x, errs, warns)
		}
	}

	// a size written as text was never this check's to refuse
	if errs, warns = check(`{"name": "out", "x": 1, "y": 0.5}`, strings.Replace(sized, `"width": 80`, `"width": "80"`, 1), one); errs+warns != "" {
		t.Errorf("width as text: %q %q", errs, warns)
	}

	// each equipment with ports of its own is named
	bad := `"ports": [{"name": "out", "x": 80, "y": 0.5}]`
	both := `{"id": "F1", "component": "Cell", "x": 0, "y": 0, ` + bad + `}, {"id": "F2", "component": "Cell", "x": 9, "y": 9, ` + bad + `}`
	errs, _ = check(`{"name": "out", "x": 1, "y": 0.5}`, both, pipes)
	if strings.Count(errs, "puts at") != 2 {
		t.Errorf("own ports of two: %q", errs)
	}

	// a port no pipe ends on draws nothing wrong
	if errs, warns = check(`{"name": "out", "x": 1, "y": 0.5}, {"name": "far", "x": 80, "y": 24}`, sized, one); errs+warns != "" {
		t.Errorf("unused port: %q %q", errs, warns)
	}
}
