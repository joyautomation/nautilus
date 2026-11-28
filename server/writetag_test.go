package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// POST /api/tags addressing one MEMBER of a UDT tag — the write a faceplate
// Start button or an alarm setpoint inside an AnalogInput makes. The role
// rule is applied to the ROOT tag, because the store holds whole tags.

const udtLib = `
TYPE
  Limits : STRUCT
    HSP : REAL;
    LSP : REAL;
  END_STRUCT;
  Motor : STRUCT
    START : BOOL;
    Speed : REAL;
    LVL   : Limits;
  END_STRUCT;
END_TYPE
`

const udtProgram = `PROGRAM Test
VAR_EXTERNAL
  Feed : Motor;
  P101 : Motor;
  Cmd  : Motor;
  SP   : REAL;
END_VAR
Cmd.Speed := P101.Speed;
END_PROGRAM
`

// newUDTRuntime has one struct tag per role that matters to a write: a
// driver-owned input (Feed), operator/logic-owned state (P101), and an
// output (Cmd) — which a Sparkplug host driver publishes as a command, so
// it must stay writable.
func newUDTRuntime(t *testing.T) *runtime.Runtime {
	t.Helper()
	rt, err := runtime.New(runtime.Options{
		Program:   udtProgram,
		Libraries: []string{udtLib},
		Driver:    nio.NewMemory(),
		Tags: []runtime.TagDef{
			runtime.Typed("Feed", runtime.RoleInput, "Motor"),
			runtime.Typed("P101", runtime.RoleState, "Motor",
				runtime.Init(map[string]any{"Speed": 42.0, "LVL": map[string]any{"HSP": 80.0}})),
			runtime.Typed("Cmd", runtime.RoleOutput, "Motor", runtime.Init(map[string]any{})),
			runtime.Setpoint("SP", 65.0),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func postTag(t *testing.T, srv *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/api/tags", bytes.NewBufferString(body)))
	return rec
}

func tagMember(t *testing.T, rt *runtime.Runtime, tag string, path ...string) any {
	t.Helper()
	var cur any = rt.Tags().All()[tag]
	for _, seg := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("%s is not a struct: %v", tag, cur)
		}
		cur = m[seg]
	}
	return cur
}

func TestWriteMemberOfStateAndOutputRoots(t *testing.T) {
	rt := newUDTRuntime(t)
	srv := New(rt)

	if rec := postTag(t, srv, `{"name": "P101.START", "value": true}`); rec.Code != 204 {
		t.Fatalf("state member write = %d, body %s", rec.Code, rec.Body)
	}
	if got := tagMember(t, rt, "P101", "START"); got != true {
		t.Errorf("P101.START = %v, want true", got)
	}
	// A nested member, two segments deep.
	if rec := postTag(t, srv, `{"name": "P101.LVL.HSP", "value": 95.5}`); rec.Code != 204 {
		t.Fatalf("nested member write = %d, body %s", rec.Code, rec.Body)
	}
	if got := tagMember(t, rt, "P101", "LVL", "HSP"); got != 95.5 {
		t.Errorf("P101.LVL.HSP = %v, want 95.5", got)
	}
	// An OUTPUT root is writable: that is how a Sparkplug host commands an
	// edge node — the operator writes the output tag, the driver publishes.
	if rec := postTag(t, srv, `{"name": "Cmd.START", "value": true}`); rec.Code != 204 {
		t.Fatalf("output member write = %d, body %s", rec.Code, rec.Body)
	}
	if got := tagMember(t, rt, "Cmd", "START"); got != true {
		t.Errorf("Cmd.START = %v, want true", got)
	}
}

// An object payload merges into a struct tag: what it names is set, what it
// omits keeps its current value.
func TestWriteStructMapMerges(t *testing.T) {
	rt := newUDTRuntime(t)
	srv := New(rt)

	rec := postTag(t, srv, `{"name": "P101", "value": {"START": true, "LVL": {"LSP": 20.0}}}`)
	if rec.Code != 204 {
		t.Fatalf("map write = %d, body %s", rec.Code, rec.Body)
	}
	if got := tagMember(t, rt, "P101", "START"); got != true {
		t.Errorf("START = %v", got)
	}
	if got := tagMember(t, rt, "P101", "LVL", "LSP"); got != 20.0 {
		t.Errorf("LVL.LSP = %v", got)
	}
	if got := tagMember(t, rt, "P101", "Speed"); got != 42.0 {
		t.Errorf("Speed = %v, want 42 — a merge must not zero what it omits", got)
	}
	if got := tagMember(t, rt, "P101", "LVL", "HSP"); got != 80.0 {
		t.Errorf("LVL.HSP = %v, want 80 — a merge must not zero what it omits", got)
	}
}

// A driver-owned input's members are refused: the driver replaces the whole
// tag before the next scan, so the read-modify-write could not survive even
// one cycle.
func TestWriteMemberOfInputRootRefused(t *testing.T) {
	rt := newUDTRuntime(t)
	srv := New(rt)

	rec := postTag(t, srv, `{"name": "Feed.START", "value": true}`)
	if rec.Code != 400 {
		t.Fatalf("input member write = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "driver-owned input") {
		t.Errorf("body = %q", rec.Body.String())
	}
	// Same for a whole-struct merge into an input.
	rec = postTag(t, srv, `{"name": "Feed", "value": {"START": true}}`)
	if rec.Code != 400 {
		t.Errorf("input map write = %d, want 400", rec.Code)
	}
}

// F-10: a whole-tag write to a driver-owned input is refused too, as the
// docs say inputs are read-only. With the memory driver (or a device that
// has stopped delivering) the value used to stick and the logic acted on a
// reading no instrument made. A force is the way to hold an input during
// bring-up, and it still takes; a setpoint stays writable.
func TestWriteWholeInputRefusedForceStillHolds(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program: `PROGRAM Main
VAR_EXTERNAL Level : REAL; SP : REAL; END_VAR
END_PROGRAM`,
		Driver: nio.NewMemory(),
		Tags: []runtime.TagDef{
			runtime.Typed("Level", runtime.RoleInput, "REAL", runtime.Init(0.0)),
			runtime.Setpoint("SP", 65.0),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(rt)

	for _, name := range []string{"Level", "level"} {
		rec := postTag(t, srv, `{"name": "`+name+`", "value": 42.5}`)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "driver-owned input") ||
			!strings.Contains(rec.Body.String(), "/api/forces") {
			t.Errorf("whole write to input %s = %d %q, want 400 naming the input and the force", name, rec.Code, rec.Body)
		}
	}
	if v, err := rt.Tags().ReadGlobal("Level"); err == nil && v.F == 42.5 {
		t.Errorf("Level = %v after a refused write", v.F)
	}

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/api/forces", bytes.NewBufferString(`{"name": "Level", "value": 42.5}`)))
	if rec.Code != 200 {
		t.Fatalf("force on an input = %d, body %s", rec.Code, rec.Body)
	}
	if v, err := rt.Tags().ReadGlobal("Level"); err != nil || v.F != 42.5 {
		t.Errorf("forced Level = %v (%v), want 42.5", v.F, err)
	}

	if rec := postTag(t, srv, `{"name": "SP", "value": 70}`); rec.Code != 204 {
		t.Errorf("setpoint write = %d, body %s", rec.Code, rec.Body)
	}
}

// Every rejection carries its reason in the body, and none of them may
// leave a tag behind.
func TestWriteMemberErrorsAre400WithReason(t *testing.T) {
	rt := newUDTRuntime(t)
	srv := New(rt)

	cases := []struct {
		name, body, want string
	}{
		{"unknown member", `{"name": "P101.STRAT", "value": true}`,
			"tag P101: unknown member STRAT (did you mean START?)"},
		{"nested unknown member", `{"name": "P101.LVL.HSPX", "value": 1.0}`,
			"tag P101.LVL: unknown member HSPX (did you mean HSP?)"},
		{"type mismatch", `{"name": "P101.START", "value": 1.0}`,
			"tag P101.START: want BOOL, got a number"},
		{"non-struct root", `{"name": "SP.Hi", "value": 1.0}`,
			"tag SP is a REAL, not a struct — it has no member Hi"},
		{"unknown root", `{"name": "Nope.START", "value": true}`,
			"undefined tag Nope"},
		{"scalar into a struct", `{"name": "P101", "value": {"LVL": 1.0}}`,
			"tag P101.LVL: Limits is a struct — a write must be a mapping of member: value, not a number"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := postTag(t, srv, c.body)
			if rec.Code != 400 {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != c.want {
				t.Errorf("body = %q, want %q", got, c.want)
			}
		})
	}
	// The store is exactly as it was: no dotted tag, nothing retyped.
	for name := range rt.Tags().All() {
		if strings.Contains(name, ".") {
			t.Errorf("a refused write created the tag %q", name)
		}
	}
	if got := tagMember(t, rt, "P101", "START"); got != false {
		t.Errorf("P101.START = %v, want false", got)
	}
}

// A member write still answers to the same auth as any other write.
func TestWriteMemberHonorsAuth(t *testing.T) {
	rt := newUDTRuntime(t)
	srv := New(rt, Options{AuthToken: "s3cret"})
	rec := postTag(t, srv, `{"name": "P101.START", "value": true}`)
	if rec.Code != 401 {
		t.Fatalf("unauthenticated member write = %d, want 401", rec.Code)
	}
	if got := tagMember(t, rt, "P101", "START"); got != false {
		t.Error("unauthenticated member write landed anyway")
	}
}

func TestMetaAdvertisesMemberWrites(t *testing.T) {
	srv := New(newUDTRuntime(t))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "http://localhost/api/meta", nil))
	var meta struct {
		MemberWrites bool     `json:"memberWrites"`
		Inputs       []string `json:"inputs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &meta); err != nil {
		t.Fatal(err)
	}
	if !meta.MemberWrites {
		t.Error("meta.memberWrites = false — an HMI cannot tell that members are writable")
	}
	if len(meta.Inputs) != 1 || meta.Inputs[0] != "Feed" {
		t.Errorf("meta.inputs = %v — the root-role rule needs them", meta.Inputs)
	}
}

// A string is a value only a STRING tag takes: a scenario or recipe name
// lands, a string aimed at a REAL is refused rather than stored as text.
func TestWriteStringOnlyToStringTag(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program: "PROGRAM Test\nVAR_EXTERNAL\n  Scenario : STRING;\n  SP : REAL;\nEND_VAR\nEND_PROGRAM\n",
		Driver:  nio.NewMemory(),
		Tags: []runtime.TagDef{
			runtime.Setpoint("Scenario", "normal"),
			runtime.Setpoint("SP", 65.0),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := New(rt)
	if rec := postTag(t, srv, `{"name":"Scenario","value":"port-down"}`); rec.Code != 204 {
		t.Fatalf("string to STRING: %d %s", rec.Code, rec.Body)
	}
	if got := rt.Tags().All()["Scenario"]; got != "port-down" {
		t.Fatalf("Scenario = %v", got)
	}
	if rec := postTag(t, srv, `{"name":"SP","value":"fast"}`); rec.Code != 422 {
		t.Fatalf("string to REAL: %d", rec.Code)
	}
	if rec := postTag(t, srv, `{"name":"Nope","value":"x"}`); rec.Code != 400 {
		t.Fatalf("string to no tag: %d", rec.Code)
	}
	if got := rt.Tags().All()["SP"]; got != 65.0 {
		t.Fatalf("SP = %v", got)
	}
}

// statusErr is a TagWriter refusal that names its own HTTP status.
type statusErr struct {
	code int
	msg  string
}

func (e statusErr) Error() string   { return e.msg }
func (e statusErr) HTTPStatus() int { return e.code }

// With a TagWriter the write goes to it, not the store — including a member
// of a driver-owned input, which the store path refuses because the next
// poll would discard it. That refusal is about the store; a writer that
// sends the value to the device has no such problem.
func TestTagWriterTakesOverWrites(t *testing.T) {
	rt := newUDTRuntime(t)
	type write struct {
		name  string
		value any
	}
	var got []write
	var fail error
	srv := New(rt, Options{TagWriter: func(name string, value any) error {
		got = append(got, write{name, value})
		return fail
	}})

	if rec := postTag(t, srv, `{"name": "Feed.Speed", "value": 12.5}`); rec.Code != 204 {
		t.Fatalf("input member write = %d, body %s", rec.Code, rec.Body)
	}
	if len(got) != 1 || got[0].name != "Feed.Speed" || got[0].value != 12.5 {
		t.Fatalf("writer saw %+v", got)
	}
	if feed, ok := rt.Tags().All()["Feed"].(map[string]any); ok && feed["Speed"] == 12.5 {
		t.Errorf("the store took the write too; it must only mirror the device")
	}

	fail = statusErr{400, "no tag named Nope"}
	if rec := postTag(t, srv, `{"name": "Nope", "value": 1}`); rec.Code != 400 || !strings.Contains(rec.Body.String(), "no tag named Nope") {
		t.Errorf("refusal = %d %q, want 400 with the writer's message", rec.Code, rec.Body)
	}
	fail = errors.New("controller unreachable")
	if rec := postTag(t, srv, `{"name": "SP", "value": 1}`); rec.Code != 502 {
		t.Errorf("device failure = %d, want 502", rec.Code)
	}
}

func TestFieldTagWriterKeepsNormalTagPath(t *testing.T) {
	rt := newUDTRuntime(t)
	calls := 0
	srv := New(rt, Options{AuthToken: "test-token", FieldTagWriter: func(_ context.Context, name string, value any) (bool, error) {
		if name != "DeviceBit" {
			return false, nil
		}
		calls++
		if value != true {
			return true, statusErr{403, "bit refused"}
		}
		return true, nil
	}})
	request := func(method, path, body string, authorized bool) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		if authorized {
			req.Header.Set("X-Nautilus-Token", "test-token")
		}
		rec := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rec, req)
		return rec
	}
	if got := request("POST", "/api/tags", `{"name":"DeviceBit","value":true}`, false).Code; got != 401 || calls != 0 {
		t.Fatalf("unauthenticated field write: HTTP %d, calls %d", got, calls)
	}
	if got := request("GET", "/api/write-access", "", false).Code; got != 401 {
		t.Fatalf("unauthenticated access check: HTTP %d", got)
	}
	if got := request("GET", "/api/write-access", "", true).Code; got != 204 || calls != 0 {
		t.Fatalf("access check: HTTP %d, calls %d", got, calls)
	}
	if got := request("POST", "/api/tags", `{"name":"DeviceBit","value":true}`, true).Code; got != 204 || calls != 1 {
		t.Fatalf("authorized field write: HTTP %d, calls %d", got, calls)
	}
	if got := request("POST", "/api/tags", `{"name":"DeviceBit","value":false}`, true).Code; got != 403 || calls != 2 {
		t.Fatalf("field refusal: HTTP %d, calls %d", got, calls)
	}
	if got := request("POST", "/api/tags", `{"name":"SP","value":71.0}`, true).Code; got != 204 || rt.Tags().Real("SP") != 71 {
		t.Fatalf("normal write: HTTP %d, SP %v", got, rt.Tags().Real("SP"))
	}
}

// #197: tag and member names are case-insensitive identifiers. A write by
// another casing lands on the declared tag (no second tag appears), and the
// state the API answers with keeps the declared spelling.
func TestWriteTagAnyCasing(t *testing.T) {
	rt := newUDTRuntime(t)
	srv := New(rt)
	before := len(rt.Tags().All())
	for _, body := range []string{
		`{"name": "sp", "value": 70.0}`,
		`{"name": "p101.speed", "value": 12.5}`,
		`{"name": "P101", "value": {"start": true, "lvl": {"hsp": 81.0}}}`,
	} {
		if rec := postTag(t, srv, body); rec.Code != 204 {
			t.Fatalf("%s = %d, body %s", body, rec.Code, rec.Body)
		}
	}
	if got := rt.Tags().Real("SP"); got != 70 {
		t.Errorf("SP = %v, want 70", got)
	}
	if got := tagMember(t, rt, "P101", "Speed"); got != 12.5 {
		t.Errorf("P101.Speed = %v, want 12.5", got)
	}
	if got := tagMember(t, rt, "P101", "START"); got != true {
		t.Errorf("P101.START = %v, want true", got)
	}
	if got := tagMember(t, rt, "P101", "LVL", "HSP"); got != 81.0 {
		t.Errorf("P101.LVL.HSP = %v, want 81", got)
	}
	if after := len(rt.Tags().All()); after != before {
		t.Errorf("a write by another casing created a tag: %d -> %d", before, after)
	}
	// A driver-owned input is refused by any casing too.
	if rec := postTag(t, srv, `{"name": "feed.START", "value": true}`); rec.Code != 400 {
		t.Errorf("input member write by another casing = %d, want 400", rec.Code)
	}
}
