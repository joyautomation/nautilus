package server

import (
	"encoding/json"
	"net/http/httptest"
	"slices"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// The variables the diagram transpilers name themselves (a rung's stored
// power, an FBD ENO) stay off the watch surfaces (#1887). The user's own do
// not: x__p1 looks like one, and t1 shares a VAR block's origin with them.
func TestGeneratedLocalsAreNotListed(t *testing.T) {
	const ladder = `PROGRAM Main
VAR_EXTERNAL Y : BOOL; Lamp : BOOL; Horn : BOOL; END_VAR
VAR n : DINT; x__p1 : BOOL; END_VAR
LD
  RUNG once  EQ(n, 0) { n := 1 } ( Y )
  RUNG fan   /Lamp ( Lamp ) ( Horn )
END_LD
END_PROGRAM`
	const fbd = `PROGRAM Main
VAR_EXTERNAL En : BOOL; Y : BOOL; END_VAR
VAR x__p1 : BOOL; END_VAR
FBD
  t1 : TON(EN := En, IN := TRUE, PT := T#1S)
  Y := t1.ENO
END_FBD
END_PROGRAM`
	for _, c := range []struct {
		name, src string
		want      []string
	}{
		{"ladder", ladder, []string{"n", "x__p1"}},
		{"fbd", fbd, []string{"t1", "x__p1"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rt, err := runtime.New(runtime.Options{Program: c.src,
				Seed: nio.Values{"En": true, "Y": false, "Lamp": false, "Horn": false}})
			if err != nil {
				t.Fatal(err)
			}
			rt.Scan()

			rec := httptest.NewRecorder()
			New(rt).Handler().ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost/api/meta", nil))
			var meta metaResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
				t.Fatal(err)
			}
			check := func(surface string, got []string) {
				slices.Sort(got)
				if !slices.Equal(got, c.want) {
					t.Errorf("%s locals = %v, want %v", surface, got, c.want)
				}
			}
			var names []string
			for n := range meta.Locals {
				names = append(names, n)
			}
			check("/api/meta", names)

			frame := openStream(t, rt, "").next()
			names = nil
			for n := range frame.Locals {
				names = append(names, n)
			}
			check("stream", names)
		})
	}
}
