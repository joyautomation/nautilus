package project

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/server"
)

// #1458 slice 9c: a wiring's member kinds and read-backs reach /api/meta
// through Load, the manifest's instance tag and runtime.New (the wiring
// checker already holds a member and its readback to the TYPE's spelling;
// runtime.Instances respells a Go caller's); a member's unit stays its own
// dotted tags entry.
func TestWiredInstanceMeta(t *testing.T) {
	proj, err := Load(wiredProject(`name: w
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: modbus, scan-rate: 20ms }]
`+pumpWiring+`instances:
  - { name: P101, type: Pump, desc: Lift pump 1, params: { endpoint: "127.0.0.1:1" } }
`, "PROGRAM Main\nEND_PROGRAM\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	server.New(rt).Handler().ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost/api/meta", nil))
	var m struct {
		Tags map[string]struct {
			Desc     string `json:"desc"`
			Unit     string `json:"unit"`
			Type     string `json:"type"`
			Instance *struct {
				Members map[string]map[string]any `json:"members"`
			} `json:"instance"`
		} `json:"tags"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	p := m.Tags["P101"]
	if p.Desc != "Lift pump 1" || p.Type != "Pump" || p.Instance == nil {
		t.Fatalf("P101 = %+v; want its desc, type and instance in one entry: %s", p, rec.Body.String())
	}
	want := map[string]map[string]any{
		"Running":      {"kind": "from"},
		"Speed":        {"kind": "from"},
		"Cmd.Start":    {"kind": "to"},
		"Cmd.SpeedRef": {"kind": "to", "readback": "Speed"},
	}
	if !reflect.DeepEqual(p.Instance.Members, want) {
		t.Errorf("P101 members = %v\nwant           %v", p.Instance.Members, want)
	}
	if u := m.Tags["P101.Speed"].Unit; u != "%" {
		t.Errorf("P101.Speed unit = %q, want %%", u)
	}
	if c := m.Tags["P101__Online"]; c.Instance != nil {
		t.Errorf("the companion P101__Online is no instance: %+v", c)
	}
}
