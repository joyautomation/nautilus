package logixd

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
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
	if _, err := s.SetModeExpecting(context.Background(), ModeProgram, e); err != nil {
		t.Fatal(err)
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
