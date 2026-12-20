package logixd

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"reflect"
	"strings"
	"testing"
)

// What a download sends and reads, byte for byte: tools/logixd.Tests
// (PlanCheckTests.cs) holds the same two texts. A field renamed on one side
// would silently be "not checked".
func TestExpectOnTheWire(t *testing.T) {
	const sent = `{"sha256":"ab12","changes":0,"commPath":"EmulateEthernet\\192.0.2.21\\Backplane\\0","serial":12648430,"vendor":1,"product":"Emulate 5580 Controller","controller":"Line1","state":"run"}`
	none, serial, vendor := 0, uint32(0x00C0FFEE), uint16(1)
	e := &Expect{SHA256: "ab12", Changes: &none, CommPath: `EmulateEthernet\192.0.2.21\Backplane\0`, Serial: &serial, Vendor: &vendor,
		Product: "Emulate 5580 Controller", Controller: "Line1", State: StateRun}
	if got, err := json.Marshal(e); err != nil || string(got) != sent {
		t.Errorf("sent %s, %v\nwant %s", got, err, sent)
	}

	var bodies []map[string]any
	f := &fakeAgent{t: t, handler: func(r *http.Request, body map[string]any) (int, any) {
		bodies = append(bodies, body)
		return 200, okEnvelope(map[string]any{"check": json.RawMessage(`{"checked":["file"],"notChecked":[{"what":"serial","why":"no answer"}]}`)})
	}}
	c, stop := f.start()
	defer stop()
	s := &Session{ID: "s", c: c}
	got, _, err := s.Download(context.Background(), true, e)
	want := &PlanChecked{Checked: []string{"file"}, NotChecked: []NotChecked{{What: "serial", Why: "no answer"}}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("read %+v, %v", got, err)
	}
	if _, got, err = s.SetModeExpecting(context.Background(), ModeProgram, e); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the mode change read %+v, %v", got, err)
	}
	if _, err := s.SetMode(context.Background(), ModeProgram); err != nil {
		t.Fatal(err)
	}
	for i, has := range []bool{true, true, false} {
		if _, is := bodies[i]["expect"]; is != has {
			t.Errorf("call %d carries expect: %v, want %v", i, is, has)
		}
	}
}

// A refused plan says why in words, and names what differs. The words stand
// by themselves: an older naut reads past the names, and an agent that sends
// none is read too.
func TestPlanMismatchOnTheWire(t *testing.T) {
	const words = "the controller runs, and naut expects it stopped"
	for _, tc := range []struct {
		name, extra string
		differs     []string
	}{
		{"with the names", `,"differs":["run state"]`, []string{FactRunState}},
		{"without them", "", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := json.RawMessage(`{"ok":false,"error":{"kind":"plan_mismatch","message":"` + words + `","type":"PlanMismatchException","fatal":false` + tc.extra + `}}`)
			f := &fakeAgent{t: t, handler: func(*http.Request, map[string]any) (int, any) { return 409, raw }}
			c, stop := f.start()
			defer stop()
			_, _, err := (&Session{ID: "s", c: c}).Download(context.Background(), true, nil)
			var le *Error
			if !IsPlanMismatch(err) || !asError(err, &le) || le.Message != words || !reflect.DeepEqual(le.Differs, tc.differs) {
				t.Errorf("read %+v", err)
			}
			// What a naut without Differs shows.
			var older struct {
				Error struct{ Kind, Message string } `json:"error"`
			}
			if err := json.Unmarshal(raw, &older); err != nil || older.Error.Kind != "plan_mismatch" || older.Error.Message != words {
				t.Errorf("an older naut reads %+v, %v", older, err)
			}
		})
	}
}

// The names naut tells apart are the agent's own.
func TestFactNamesAreTheAgents(t *testing.T) {
	src, err := os.ReadFile("../../tools/logixd/PlanCheck.cs")
	if err != nil {
		t.Fatal(err)
	}
	for fact, said := range map[string]string{FactFile: `Fact("` + FactFile + `",`, FactChanges: `Fact("` + FactChanges + `",`, FactRunState: `RunState = "` + FactRunState + `";`} {
		if !strings.Contains(string(src), said) {
			t.Errorf("the agent does not name %q", fact)
		}
	}
}
