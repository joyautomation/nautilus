package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/runtime"
)

// An instance's retained memory members are parameters by path (#1458
// slice 6): GET /api/parameters lists them (a TIME one marked manual), and
// an import naming one lands, attributed, through the same front door as a
// setpoint's; a manual one is refused with its text.
func memberImportRuntime(t *testing.T) *runtime.Runtime {
	t.Helper()
	rt, err := runtime.New(runtime.Options{
		Program:   "PROGRAM P\nVAR_EXTERNAL P102 : Pump; END_VAR\nEND_PROGRAM",
		Libraries: []string{"TYPE Pump : STRUCT\n  Running : BOOL;\n  SpeedSP : REAL := 50.0;\n  Delay : TIME := T#5s;\nEND_STRUCT; END_TYPE\n"},
		Tags: []runtime.TagDef{runtime.InstanceTag("P102", "Pump", runtime.InstanceDef{
			Members: map[string]runtime.MemberDef{"Running": {Kind: runtime.MemberMemory, Initial: true}},
			Set:     map[string]any{"SpeedSP": 40.0},
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	return rt
}

func TestParameterMembersThroughTheAPI(t *testing.T) {
	srv := New(memberImportRuntime(t))
	rec := call(t, srv, "GET", "/api/parameters", "")
	var list struct {
		Parameters []runtime.Parameter `json:"parameters"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	got := map[string]runtime.Parameter{}
	for _, p := range list.Parameters {
		got[p.Name] = p
	}
	if p := got["P102.SpeedSP"]; p.Init != 40.0 || p.State != runtime.ParamInStep || p.Manual != "" {
		t.Errorf("P102.SpeedSP: %+v, want in step at set:'s 40", p)
	}
	if p := got["P102.Delay"]; p.Manual == "" {
		t.Errorf("P102.Delay: %+v, want it listed with manual", p)
	}
	if _, ok := got["P102.Running"]; ok {
		t.Error("P102.Running (memory: initial) is listed")
	}

	code, a, body := importCall(t, srv, `{"version":1,"parameters":{"P102.SpeedSP":45}}`)
	if code != http.StatusOK || !a.Applied || len(a.Results) != 1 || a.Results[0].Status != "applied" {
		t.Fatalf("%d %s", code, body)
	}
	if a.Results[0].From != 40.0 || a.Results[0].To != 45.0 {
		t.Errorf("the reply says %v -> %v, want 40 -> 45", a.Results[0].From, a.Results[0].To)
	}
	for _, p := range srv.rt.Parameters() {
		if p.Name == "P102.SpeedSP" && (p.Value != 45.0 || p.State != runtime.ParamPlantAhead || p.EditedBy == "") {
			t.Errorf("after the import: %+v, want 45, plant-ahead, attributed", p)
		}
	}

	code, a, body = importCall(t, srv, `{"version":1,"parameters":{"P102.Delay":3000}}`)
	if code == http.StatusOK && a.Applied {
		t.Fatalf("a manual parameter was imported: %s", body)
	}
	if len(a.Results) != 1 || !strings.Contains(a.Results[0].Reason, "not pulled or reset") {
		t.Errorf("the refusal: %s", body)
	}
}
