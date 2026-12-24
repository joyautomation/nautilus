package server

import (
	"fmt"
	"maps"
	"net/http"
	"strings"
	"testing"
)

// Cameras that are off are listed to who may read, and nobody gets a picture:
// who may view is told why, the others what they are always told.
func TestCamerasOff(t *testing.T) {
	const why = "switched off for the test"
	o := Options{}
	CamerasOff{Cameras: []CameraOff{{ID: "dock", Label: `Dock </script>"`, Asset: "A2"}, {ID: "gate", Asset: "A3"}}, Reason: why}.Install(&o)
	srv, toks, _ := patServerSettings(t, newTestRuntime(t), o, camSettings())
	for who, view := range map[string]string{"akhan": "true", "jsmith": "false"} {
		rec := call(t, srv, "GET", "/api/cameras", "", bearer(toks[who]))
		want := `{"cameras":[{"id":"dock","label":"Dock \u003c/script\u003e\"","asset":"A2","view":` + view + `,"off":true,"reason":"` + why + `"},` +
			`{"id":"gate","label":"","asset":"A3","view":` + view + `,"off":true,"reason":"` + why + `"}]}`
		if rec.Code != 200 || strings.TrimSpace(rec.Body.String()) != want {
			t.Errorf("%s's list: %d %s\nwant %s", who, rec.Code, rec.Body, want)
		}
	}
	for _, p := range []string{"/snapshot", "/stream", "/hls/index.m3u8"} {
		for who, c := range map[string]struct {
			code int
			says string
		}{"akhan": {503, "this camera is " + why}, "jsmith": {403, noView}, "ghost": {403, ""}, "": {401, ""}} {
			mod := func(*http.Request) {}
			if who != "" {
				mod = bearer(toks[who])
			}
			if rec := call(t, srv, "GET", "/api/cameras/dock"+p, "", mod); rec.Code != c.code || !strings.Contains(rec.Body.String(), c.says) {
				t.Errorf("%q: %s: %d %s, want %d %s", who, p, rec.Code, rec.Body, c.code, c.says)
			}
		}
		if rec := call(t, srv, "GET", "/api/cameras/nope"+p, "", bearer(toks["akhan"])); rec.Code != 404 {
			t.Errorf("an unknown camera: %s: %d", p, rec.Code)
		}
	}
	// The live views asked for above, and no still, are in the journal: one
	// refused and one that could not start for each of the two live routes.
	got := map[string]int{}
	for _, e := range srv.audit.ring.Recent() {
		if e.Action == "camera.view" {
			got[fmt.Sprint(e.Target, " ", e.User, " ", e.Result, " ", e.Detail["event"], " ", e.Detail["asset"], " ", e.Detail["reason"], " ", e.Detail["error"])]++
		}
	}
	want := map[string]int{
		"dock user:jsmith refused start A2 " + noView + " <nil>":     2,
		"dock user:akhan error start A2 <nil> this camera is " + why: 2,
	}
	if !maps.Equal(got, want) {
		t.Errorf("journalled views: %v\nwant %v", got, want)
	}
	for who, code := range map[string]int{"ghost": 403, "": 401} {
		mod := func(*http.Request) {}
		if who != "" {
			mod = bearer(toks[who])
		}
		if rec := call(t, srv, "GET", "/api/cameras", "", mod); rec.Code != code || strings.Contains(rec.Body.String(), "dock") {
			t.Errorf("%q: the list: %d %s", who, rec.Code, rec.Body)
		}
	}
	if rec := call(t, srv, "GET", "/api/me", "", bearer(toks["akhan"])); !strings.Contains(rec.Body.String(), `"camera"`) {
		t.Errorf("/api/me does not list the permission: %s", rec.Body)
	}
}
