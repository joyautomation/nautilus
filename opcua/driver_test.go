// driver_test.go is the acceptance suite: the whole driver against gopcua's
// in-process server over 127.0.0.1 — no build tags, no environment gating
// (the eip/logixserver and modbus/slave precedent). The server is a foreign
// implementation of the protocol, which is the point: the driver is tested
// against something it did not write.
package opcua

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gopcua/opcua/id"
	"github.com/gopcua/opcua/server"
	"github.com/gopcua/opcua/ua"
	"github.com/gopcua/opcua/uasc"
	nio "github.com/joyautomation/nautilus/io"
)

// testServer is one gopcua server with a small address space:
//
//	Objects/Plant (folder)
//	  Speed   Double   (ns=2;s=Speed)
//	  Count   Int32    (ns=2;s=Count)
//	  Run     Boolean  (ns=2;s=Run)
//	  Name    String   (ns=2;s=Name)
//	  Setpoint Double  (ns=2;s=Setpoint)   written by the driver
type testServer struct {
	srv  *server.Server
	ns   *lockedNS
	url  string
	port int
	vars map[string]*server.Node
	sess *Session
}

func startServer(t *testing.T, port int) *testServer {
	t.Helper()
	return startServerWith(t, port, "urn:nautilus:test", 12.5)
}

// startServerWith is startServer with the namespace URI and Speed's value
// chosen, so a test can restart "the same" server with its namespace gone
// and another namespace holding the same index and node ids.
func startServerWith(t *testing.T, port int, nsURI string, speed float64, opts ...server.Option) *testServer {
	t.Helper()
	return startServerHooked(t, port, nsURI, speed, nil, opts...)
}

// startServerHooked is startServerWith with before run on the server just
// before Start: gopcua registers its service handlers in Start and keeps
// one registered earlier, so a test can replace a service there.
func startServerHooked(t *testing.T, port int, nsURI string, speed float64, before func(*server.Server), opts ...server.Option) *testServer {
	t.Helper()
	if len(opts) == 0 {
		opts = []server.Option{server.EnableSecurity("None", ua.MessageSecurityModeNone)}
	}
	srv := server.New(append(opts,
		server.EnableAuthMode(ua.UserTokenTypeAnonymous),
		server.EndPoint("127.0.0.1", port),
	)...)
	ns := newLockedNS(srv, nsURI)
	plant := ns.AddNode(server.NewFolderNode(ua.NewStringNodeID(ns.ID(), "Plant"), "Plant"))
	// gopcua routes a Browse by the node's namespace, so the ns=0 Objects
	// folder (what every client starts from) must reference our folder.
	srv.Node(server.ObjectsFolder).AddRef(plant, id.Organizes, true)
	ts := &testServer{srv: srv, ns: ns, port: port, url: fmt.Sprintf("opc.tcp://127.0.0.1:%d", port), vars: map[string]*server.Node{}}
	add := func(name string, v any, typ uint32, access uint8) {
		n := ns.AddNewVariableStringNode(name, v)
		_ = n.SetAttribute(ua.AttributeIDDataType, server.DataValueFromValue(ua.NewNumericNodeID(0, typ)))
		_ = n.SetAttribute(ua.AttributeIDAccessLevel, server.DataValueFromValue(access))
		plant.AddRef(n, id.HasComponent, true)
		ts.vars[name] = n
	}
	const rd, rw = uint8(ua.AccessLevelTypeCurrentRead), uint8(ua.AccessLevelTypeCurrentRead | ua.AccessLevelTypeCurrentWrite)
	add("Speed", speed, id.Double, rd)
	add("Count", int32(7), id.Int32, rd)
	add("Run", true, id.Boolean, rd)
	add("Name", "pump-1", id.String, rd)
	add("Setpoint", 0.0, id.Double, rw)
	add("Start", false, id.Boolean, rw) // an event command's node (event_outage_test.go)
	if before != nil {
		before(srv)
	}
	if err := srv.Start(context.Background()); err != nil {
		t.Fatalf("start server: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	return ts
}

// set and get go through an OPC UA session of the test's own, never the
// server's Node directly: gopcua's nodes are unsynchronized and its server
// handles every service on one goroutine, so a request is the only
// race-free way in. A set therefore meets the access check (rw nodes only).
func (ts *testServer) session(t *testing.T) *Session {
	t.Helper()
	if ts.sess == nil {
		sess, err := Dial(context.Background(), ts.url, Connect{Timeout: 2 * time.Second, SessionName: "fixture"})
		if err != nil {
			t.Fatalf("fixture session: %v", err)
		}
		ts.sess = sess
		t.Cleanup(sess.Close)
	}
	return ts.sess
}

func (ts *testServer) set(t *testing.T, name string, v any) {
	t.Helper()
	variant, err := ua.NewVariant(v)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := ts.session(t).Client.Write(context.Background(), &ua.WriteRequest{NodesToWrite: []*ua.WriteValue{{
		NodeID: ts.vars[name].ID(), AttributeID: ua.AttributeIDValue,
		Value: &ua.DataValue{EncodingMask: ua.DataValueValue, Value: variant},
	}}})
	if err != nil || len(resp.Results) != 1 || resp.Results[0] != ua.StatusOK {
		t.Fatalf("fixture write %s: %v %v", name, err, resp)
	}
}

func (ts *testServer) get(t *testing.T, name string) any {
	t.Helper()
	resp, err := ts.session(t).Client.Read(context.Background(), &ua.ReadRequest{NodesToRead: []*ua.ReadValueID{{
		NodeID: ts.vars[name].ID(), AttributeID: ua.AttributeIDValue}}})
	if err != nil || len(resp.Results) != 1 || resp.Results[0].Value == nil {
		t.Fatalf("fixture read %s: %v", name, err)
	}
	return resp.Results[0].Value.Value()
}

// manifest binds the five variables; nsIndex lets a test claim the wrong
// index to prove the URI remap works.
func manifest(nsIndex int) Manifest {
	nid := func(s string) string { return fmt.Sprintf("ns=%d;s=%s", nsIndex, s) }
	return Manifest{
		Namespaces: []string{"http://opcfoundation.org/UA/", "urn:nautilus:test"},
		Tags: []TagBinding{
			{Name: "Speed", NodeID: nid("Speed"), Namespace: "urn:nautilus:test", Type: "Double"},
			{Name: "Count", NodeID: nid("Count"), Namespace: "urn:nautilus:test", Type: "Int32"},
			{Name: "Run", NodeID: nid("Run"), Namespace: "urn:nautilus:test", Type: "Boolean"},
			{Name: "Name", NodeID: nid("Name"), Namespace: "urn:nautilus:test", Type: "String"},
			{Name: "Setpoint", NodeID: nid("Setpoint"), Namespace: "urn:nautilus:test", Type: "Double", Writable: true},
		},
	}
}

func fastOpts(extra ...Option) []Option {
	return append([]Option{
		WithName("plant"),
		WithScanRate(50 * time.Millisecond),
		WithTimeout(2 * time.Second),
		WithRetry(20*time.Millisecond, 100*time.Millisecond),
	}, extra...)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func startDriver(t *testing.T, url string, m Manifest, opts ...Option) *Driver {
	t.Helper()
	d, err := New(url, m, fastOpts(opts...)...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	d.Start(ctx)
	t.Cleanup(func() { cancel(); d.Stop() })
	return d
}

// startPaired is startDriver for a driver on a pair: both gates are in
// place before the first session is dialled. A session dialled before
// SetSendGate has no socket to reset (it is dialled fenced only when the
// driver is paired), so a fenced write could never reset it; on a slow
// runner the driver's first dial beat a SetSendGate called after Start.
func startPaired(t *testing.T, url string, m Manifest, send nio.SendGate) *Driver {
	t.Helper()
	d, err := New(url, m, fastOpts()...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	d.SetWriteGate(func() bool { return true })
	d.SetSendGate(send)
	ctx, cancel := context.WithCancel(context.Background())
	d.Start(ctx)
	t.Cleanup(func() { cancel(); d.Stop() })
	return d
}

func read(t *testing.T, d *Driver) nio.Values {
	t.Helper()
	v, err := d.ReadInputs()
	if err != nil {
		t.Fatalf("ReadInputs: %v", err)
	}
	return v
}

func TestNewNeverDials(t *testing.T) {
	d, err := New("opc.tcp://192.0.2.1:4840", manifest(2), WithName("plant"), WithScanClass("slow", time.Minute), WithTagClass("slow", "Name"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := d.ReadInputs(); err == nil {
		t.Fatal("ReadInputs before Start must error")
	}
	want := map[string][]string{"default": {"Count", "Run", "Setpoint", "Speed"}, "slow": {"Name"}}
	if got := d.ScanClasses(); !reflect.DeepEqual(got, want) {
		t.Errorf("ScanClasses = %v, want %v", got, want)
	}
	if got := d.InputNames(); !reflect.DeepEqual(got, []string{"Count", "Name", "Run", "Setpoint", "Speed", "plant__Online"}) {
		t.Errorf("InputNames = %v", got)
	}
	if got := d.OutputNames(); !reflect.DeepEqual(got, []string{"Setpoint"}) {
		t.Errorf("OutputNames = %v", got)
	}
}

func TestValidate(t *testing.T) {
	m := Manifest{Tags: []TagBinding{
		{Name: "", NodeID: "ns=2;s=A", Type: "Double"},
		{Name: "B", NodeID: "garbage", Type: "Double"},
		{Name: "C", NodeID: "ns=2;s=C", Type: "Dobule"},
		{Name: "C", NodeID: "ns=2;s=C2", Type: "Double"},
	}}
	err := m.Validate()
	if err == nil {
		t.Fatal("a broken manifest validated")
	}
	for _, want := range []string{"missing name", "nodeid \"garbage\"", "unknown type \"Dobule\" (did you mean Double?)", "duplicate tag name \"C\""} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error lacks %q:\n%v", want, err)
		}
	}
}

func TestReadsAndQuality(t *testing.T) {
	ts := startServer(t, freePort(t))
	d := startDriver(t, ts.url, manifest(2))

	waitFor(t, "first poll", func() bool { return read(t, d)["plant__Online"] == true })
	got := read(t, d)
	want := nio.Values{"Speed": 12.5, "Count": int64(7), "Run": true, "Name": "pump-1", "Setpoint": 0.0, "plant__Online": true}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("snapshot = %v, want %v", got, want)
	}
	if q := d.Quality(); len(q) != 0 {
		t.Errorf("quality on a healthy session = %v, want empty", q)
	}

	ts.set(t, "Setpoint", 99.0)
	waitFor(t, "a changed value", func() bool { return read(t, d)["Setpoint"] == 99.0 })

	h := d.Health()
	if h.State != "connected" || h.Policy != "None" || h.Tags != 5 || h.Reads == 0 {
		t.Errorf("health = %+v", h)
	}

	// ReadInputsInto refills in place and prunes nothing it still holds.
	dst := nio.Values{"stale-key": 1}
	if err := d.ReadInputsInto(dst); err != nil {
		t.Fatal(err)
	}
	if _, ok := dst["stale-key"]; ok {
		t.Error("ReadInputsInto kept a key the driver does not deliver")
	}
	if dst["Setpoint"] != 99.0 {
		t.Errorf("ReadInputsInto Setpoint = %v", dst["Setpoint"])
	}
}

func TestNamespaceRemap(t *testing.T) {
	ts := startServer(t, freePort(t))
	// The manifest claims ns=7; the URI resolves to the server's real index.
	d := startDriver(t, ts.url, manifest(7))
	waitFor(t, "remapped read", func() bool { return read(t, d)["Count"] == int64(7) })
}

func TestBadNodeIsBadNotFatal(t *testing.T) {
	ts := startServer(t, freePort(t))
	m := manifest(2)
	m.Tags = append(m.Tags, TagBinding{Name: "Ghost", NodeID: "ns=2;s=Ghost", Type: "Double"})
	d := startDriver(t, ts.url, m)
	waitFor(t, "first poll", func() bool { _, ok := read(t, d)["Speed"]; return ok })
	q := d.Quality()
	if q["Ghost"] != nio.Bad {
		t.Errorf("Ghost quality = %v, want bad", q["Ghost"])
	}
	if _, ok := q["Speed"]; ok {
		t.Errorf("Speed quality = %v, want good", q["Speed"])
	}
	if _, ok := read(t, d)["Ghost"]; ok {
		t.Error("a refused node delivered a value")
	}
	if h := d.Health(); h.BadTags != 1 || !strings.Contains(h.LastError, "Ghost") {
		t.Errorf("health = %+v", h)
	}
}

func TestWrites(t *testing.T) {
	ts := startServer(t, freePort(t))
	d := startDriver(t, ts.url, manifest(2))
	waitFor(t, "first poll", func() bool { _, ok := read(t, d)["Setpoint"]; return ok })

	// Baseline: the server holds 0.0 and so does the program, so nothing is
	// sent (a differing first value is a command: TestFirstOutput*).
	if err := d.WriteOutputs(nio.Values{"Setpoint": 0.0}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if got := ts.get(t, "Setpoint"); got != 0.0 {
		t.Fatalf("baseline wrote %v to the server", got)
	}
	// A change is a command.
	if err := d.WriteOutputs(nio.Values{"Setpoint": 42.5}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "write to land", func() bool { return ts.get(t, "Setpoint") == 42.5 })
	waitFor(t, "read-back", func() bool { return read(t, d)["Setpoint"] == 42.5 })
	if h := d.Health(); h.Writes != 1 {
		t.Errorf("writes = %d, want 1", h.Writes)
	}
	// A non-writable binding is ignored; a wrong-typed value is dropped.
	_ = d.WriteOutputs(nio.Values{"Speed": 1.0, "Setpoint": "not a number"})
	time.Sleep(100 * time.Millisecond)
	if got := ts.get(t, "Setpoint"); got != 42.5 {
		t.Errorf("a bad value reached the server: %v", got)
	}
}

func TestWriteGate(t *testing.T) {
	ts := startServer(t, freePort(t))
	d := startDriver(t, ts.url, manifest(2))
	waitFor(t, "first poll", func() bool { _, ok := read(t, d)["Setpoint"]; return ok })
	_ = d.WriteOutputs(nio.Values{"Setpoint": 0.0}) // baseline
	// Atomic: the session loop looks at the gate too.
	var open atomic.Bool
	d.SetWriteGate(open.Load)
	_ = d.WriteOutputs(nio.Values{"Setpoint": 9.0})
	time.Sleep(100 * time.Millisecond)
	if ts.get(t, "Setpoint") != 0.0 {
		t.Fatal("a closed gate let a command through")
	}
	open.Store(true)
	_ = d.WriteOutputs(nio.Values{"Setpoint": 9.0})
	waitFor(t, "gated write", func() bool { return ts.get(t, "Setpoint") == 9.0 })
}

func TestReconnectAndStale(t *testing.T) {
	port := freePort(t)
	ts := startServer(t, port)
	d := startDriver(t, ts.url, manifest(2))
	waitFor(t, "first poll", func() bool { _, ok := read(t, d)["Speed"]; return ok })
	_ = d.WriteOutputs(nio.Values{"Setpoint": 0.0}) // baseline, equal to the server's value

	_ = ts.srv.Close()
	waitFor(t, "offline", func() bool { return read(t, d)["plant__Online"] == false })
	if v := read(t, d)["Speed"]; v != 12.5 {
		t.Errorf("value did not hold across the outage: %v", v)
	}
	if q := d.Quality(); q["Speed"] != nio.Stale {
		t.Errorf("Speed quality during outage = %v, want stale", q["Speed"])
	}
	// A write queued while down waits for the reconnect.
	_ = d.WriteOutputs(nio.Values{"Setpoint": 3.0})
	if h := d.Health(); h.QueuedWrites != 1 || h.State == "connected" {
		t.Errorf("health during outage = %+v", h)
	}

	ts2 := startServer(t, port)
	waitFor(t, "reconnect", func() bool { return read(t, d)["plant__Online"] == true })
	waitFor(t, "queued write flushed", func() bool { return ts2.get(t, "Setpoint") == 3.0 })
	if q := d.Quality(); len(q) != 0 {
		t.Errorf("quality after reconnect = %v", q)
	}
}

func TestBrowseFindsTheVariables(t *testing.T) {
	ts := startServer(t, freePort(t))
	sess, err := Dial(context.Background(), ts.url, Connect{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	br, err := Browse(context.Background(), sess.Client, ObjectsFolder, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Variable{}
	for _, v := range br.Variables {
		byName[strings.Join(v.Path, "/")] = v
	}
	for name, typ := range map[string]string{"Plant/Speed": "Double", "Plant/Count": "Int32", "Plant/Run": "Boolean", "Plant/Name": "String"} {
		v, ok := byName[name]
		if !ok {
			t.Errorf("browse missed %s (found %v)", name, keys(byName))
			continue
		}
		if v.Type != typ || !v.Scalar || v.Namespace != "urn:nautilus:test" || v.NodeID != fmt.Sprintf("ns=%d;s=%s", ts.ns.ID(), strings.TrimPrefix(name, "Plant/")) || v.Writable || !v.Readable {
			t.Errorf("%s = %+v", name, v)
		}
	}
	if sp := byName["Plant/Setpoint"]; !sp.Writable {
		t.Errorf("Setpoint should browse as writable: %+v", sp)
	}
	if len(br.Namespaces) < 2 || br.Namespaces[1] != "urn:nautilus:test" {
		t.Errorf("namespaces = %v", br.Namespaces)
	}
}

func keys(m map[string]Variable) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestSelectEndpoint(t *testing.T) {
	eps := []*ua.EndpointDescription{
		{SecurityPolicyURI: ua.SecurityPolicyURINone, SecurityMode: ua.MessageSecurityModeNone, SecurityLevel: 0},
		{SecurityPolicyURI: ua.SecurityPolicyURIBasic256Sha256, SecurityMode: ua.MessageSecurityModeSign, SecurityLevel: 3},
		{SecurityPolicyURI: ua.SecurityPolicyURIBasic256Sha256, SecurityMode: ua.MessageSecurityModeSignAndEncrypt, SecurityLevel: 4},
	}
	ep, err := selectEndpoint(eps, Security{})
	if err != nil || ep.SecurityMode != ua.MessageSecurityModeSignAndEncrypt {
		t.Errorf("open request picked %v, %v (want the strongest)", ep, err)
	}
	ep, err = selectEndpoint(eps, Security{Policy: "basic256sha256", Mode: "Sign"})
	if err != nil || ep.SecurityMode != ua.MessageSecurityModeSign {
		t.Errorf("explicit request picked %v, %v", ep, err)
	}
	ep, err = selectEndpoint(eps, Security{Policy: "None"})
	if err != nil || ep.SecurityPolicyURI != ua.SecurityPolicyURINone {
		t.Errorf("None picked %v, %v", ep, err)
	}
	if _, err = selectEndpoint(eps, Security{Policy: "Basic128Rsa15"}); err == nil || !strings.Contains(err.Error(), "offers") {
		t.Errorf("an unoffered policy did not list what is offered: %v", err)
	}
}

func TestValueCodec(t *testing.T) {
	for _, tc := range []struct {
		typ  string
		in   any
		want any
		bad  bool
	}{
		{"Int16", int64(300), int16(300), false},
		{"Int16", int64(70000), nil, true},
		{"UInt16", int64(-1), nil, true},
		{"Byte", float64(200), uint8(200), false},
		{"Float", 1.5, float32(1.5), false},
		{"Double", int64(2), 2.0, false},
		{"Boolean", int64(1), true, false},
		{"String", 12, "12", false},
		{"DateTime", int64(1_700_000_000_000), time.UnixMilli(1_700_000_000_000).UTC(), false},
	} {
		v, err := toVariant(tc.typ, tc.in)
		if tc.bad {
			if err == nil {
				t.Errorf("%s(%v) encoded as %v, want an error", tc.typ, tc.in, v.Value())
			}
			continue
		}
		if err != nil {
			t.Errorf("%s(%v): %v", tc.typ, tc.in, err)
			continue
		}
		if !reflect.DeepEqual(v.Value(), tc.want) {
			t.Errorf("%s(%v) = %v (%T), want %v (%T)", tc.typ, tc.in, v.Value(), v.Value(), tc.want, tc.want)
		}
	}
	arr := ua.MustVariant([]float64{1, 2})
	if _, ok := toValue(arr); ok {
		t.Error("an array decoded as a scalar")
	}
}

// The loader's contract: the companion named as every single-connection
// driver names it, the IEC type each input seeds as, security typos caught
// offline, and the check-time warnings.
func TestLoaderContract(t *testing.T) {
	for in, want := range map[string]string{"": "opcua_client__Online", "opcua-client-2": "opcua_client_2__Online", "Line 3": "Line_3__Online", "2nd": "_nd__Online"} {
		if got := OnlineTagFor(in); got != want {
			t.Errorf("OnlineTagFor(%q) = %q, want %q", in, got, want)
		}
	}
	m := manifest(2)
	m.Tags = append(m.Tags,
		TagBinding{Name: "Big", NodeID: "ns=2;s=Big", Type: "UInt32"},
		TagBinding{Name: "Ratio", NodeID: "ns=2;s=Ratio", Type: "Float"},
		TagBinding{Name: "When", NodeID: "ns=2;s=When", Type: "DateTime"},
		TagBinding{Name: "Off", NodeID: "ns=2;s=Off", Type: "Double", ScanClass: NoPoll})
	d, err := New("opc.tcp://192.0.2.1:4840", m, WithName("gw-1"))
	if err != nil {
		t.Fatal(err)
	}
	if d.OnlineTagName() != "gw_1__Online" {
		t.Errorf("companion = %q", d.OnlineTagName())
	}
	for name, want := range map[string]string{
		"Speed": "LREAL", "Count": "DINT", "Run": "BOOL", "Name": "STRING", "Setpoint": "LREAL",
		"Big": "LINT", "Ratio": "REAL", "When": "LINT", "gw_1__Online": "BOOL", "Off": "", "Nope": "",
	} {
		if got := d.InputType(name); got != want {
			t.Errorf("InputType(%s) = %q, want %q", name, got, want)
		}
	}
	if d.Online() {
		t.Error("Online before Start")
	}
	if w := d.Warnings(); len(w) != 1 || !strings.Contains(w[0], "pki-dir") {
		t.Errorf("warnings = %q, want one about pki-dir", w)
	}
	d, err = New("opc.tcp://192.0.2.1:4840", m, WithOnlineTag("Gateway__Online"),
		WithSecurity("Basic256Sha256", "SignAndEncrypt"), WithPKIDir(t.TempDir()), WithAuth("op", ""))
	if err != nil {
		t.Fatal(err)
	}
	if d.OnlineTagName() != "Gateway__Online" || d.InputType("Gateway__Online") != "BOOL" {
		t.Errorf("WithOnlineTag: companion %q", d.OnlineTagName())
	}
	if w := d.Warnings(); len(w) != 1 || !strings.Contains(w[0], "NAUTILUS_OPCUA_PASSWORD") {
		t.Errorf("warnings = %q, want one about the password", w)
	}
	// A username without a pinned secure mode is warned about; with
	// security None it is refused outright.
	d, err = New("opc.tcp://192.0.2.1:4840", m, WithPKIDir(t.TempDir()), WithAuth("op", "pw"))
	if err != nil {
		t.Fatal(err)
	}
	if w := d.Warnings(); len(w) != 1 || !strings.Contains(w[0], "Sign or SignAndEncrypt") {
		t.Errorf("warnings = %q, want one about the unpinned security mode", w)
	}
	for _, sec := range [][2]string{{"None", ""}, {"Basic256Sha256", "None"}} {
		if _, err := New("opc.tcp://192.0.2.1:4840", m, WithSecurity(sec[0], sec[1]), WithAuth("op", "pw")); err == nil || !strings.Contains(err.Error(), "unsecured") {
			t.Errorf("username with security %q/%q: err = %v, want a refusal", sec[0], sec[1], err)
		}
	}
	for _, sec := range [][2]string{{"Basic256Sha265", ""}, {"", "Encrypt"}} {
		if _, err := New("opc.tcp://192.0.2.1:4840", m, WithSecurity(sec[0], sec[1])); err == nil {
			t.Errorf("New accepted security %q/%q", sec[0], sec[1])
		}
	}
	if _, err := New("opc.tcp://192.0.2.1:4840", m, WithSecurity("aes128_sha256_rsaoaep", "SignAndEncrypt")); err != nil {
		t.Errorf("New refused a valid policy spelling: %v", err)
	}
}

// A binding whose namespace URI is gone from the server is Bad and not
// read, even when another namespace now holds the same index with a node
// of the same id — that node's value must never be delivered as ours. When
// the URI comes back, the binding reads again.
func TestMissingNamespaceIsBadNotAnotherNode(t *testing.T) {
	port := freePort(t)
	ts := startServer(t, port)
	d := startDriver(t, ts.url, manifest(2))
	waitFor(t, "first poll", func() bool { return read(t, d)["plant__Online"] == true })

	_ = ts.srv.Close()
	waitFor(t, "offline", func() bool { return read(t, d)["plant__Online"] == false })
	other := startServerWith(t, port, "urn:someone:else", 777)
	if other.ns.ID() != ts.ns.ID() {
		t.Fatalf("fixture: the other namespace took index %d, want %d", other.ns.ID(), ts.ns.ID())
	}
	waitFor(t, "reconnect", func() bool { return read(t, d)["plant__Online"] == true })
	time.Sleep(200 * time.Millisecond) // several polls
	if v := read(t, d)["Speed"]; v == 777.0 {
		t.Fatal("the other namespace's Speed was delivered as ours")
	}
	if q := d.Quality(); q["Speed"] != nio.Bad || q["Count"] != nio.Bad {
		t.Errorf("quality with the namespace gone = %v, want Bad", q)
	}
	if h := d.Health(); h.BadTags != 5 {
		t.Errorf("health = %+v, want all 5 bindings bad", h)
	}

	_ = other.srv.Close()
	waitFor(t, "offline again", func() bool { return read(t, d)["plant__Online"] == false })
	back := startServerWith(t, port, "urn:nautilus:test", 33)
	_ = back
	waitFor(t, "the namespace back", func() bool { return read(t, d)["Speed"] == 33.0 })
	waitFor(t, "good again", func() bool { return len(d.Quality()) == 0 })
}

// A value carried over from the last session is Stale until the new
// session has read it, not Good from the moment the session is up.
func TestCarriedOverValueIsStaleUntilReadOnTheNewSession(t *testing.T) {
	d, err := New("opc.tcp://192.0.2.1:4840", manifest(2))
	if err != nil {
		t.Fatal(err)
	}
	b := d.byName["Speed"]
	d.mu.Lock()
	b.delivered = true
	d.online, b.answered = true, false // up, not yet read on this session
	d.mu.Unlock()
	if q := d.Quality()["Speed"]; q != nio.Stale {
		t.Errorf("up, not yet read: %v, want stale", q)
	}
	d.mu.Lock()
	b.answered = true
	d.mu.Unlock()
	if q, ok := d.Quality()["Speed"]; ok {
		t.Errorf("up and read: %v, want good", q)
	}
	d.mu.Lock()
	d.online = false
	d.mu.Unlock()
	if q := d.Quality()["Speed"]; q != nio.Stale {
		t.Errorf("down: %v, want stale", q)
	}
}

// A command queued during an outage is not sent if the write gate has
// closed by the time the session comes back (leadership lost while down);
// once the gate reopens, the same value is a command again.
func TestQueuedWriteRechecksTheGate(t *testing.T) {
	port := freePort(t)
	ts := startServer(t, port)
	d := startDriver(t, ts.url, manifest(2))
	waitFor(t, "first poll", func() bool { return read(t, d)["plant__Online"] == true })
	var mu sync.Mutex
	open := true
	d.SetWriteGate(func() bool { mu.Lock(); defer mu.Unlock(); return open })
	_ = d.WriteOutputs(nio.Values{"Setpoint": 0.0}) // baseline

	_ = ts.srv.Close()
	waitFor(t, "offline", func() bool { return read(t, d)["plant__Online"] == false })
	_ = d.WriteOutputs(nio.Values{"Setpoint": 3.0}) // queued while leader
	mu.Lock()
	open = false // leadership lost while down
	mu.Unlock()
	ts2 := startServer(t, port)
	waitFor(t, "reconnect", func() bool { return read(t, d)["plant__Online"] == true })
	time.Sleep(150 * time.Millisecond)
	if got := ts2.get(t, "Setpoint"); got != 0.0 {
		t.Fatalf("a closed gate let a queued command through: Setpoint = %v", got)
	}
	if h := d.Health(); h.QueuedWrites != 0 {
		t.Errorf("queued writes after the drop = %d", h.QueuedWrites)
	}
	mu.Lock()
	open = true
	mu.Unlock()
	_ = d.WriteOutputs(nio.Values{"Setpoint": 3.0})
	waitFor(t, "the command once the gate reopens", func() bool { return ts2.get(t, "Setpoint") == 3.0 })
}

// Regaining the write gate (#600): the driver wrote a value as leader, lost
// the gate, another client wrote the node, and the gate came back with the
// program's value unchanged. The driver asks for the outputs, and the push
// that answers sends the unchanged value again: written from the previous
// term is not trusted.
func TestRegainedGateSendsTheUnchangedValueAgain(t *testing.T) {
	ts := startServer(t, freePort(t))
	d := startDriver(t, ts.url, manifest(2))
	waitFor(t, "first poll", func() bool { return read(t, d)["plant__Online"] == true })
	var open atomic.Bool
	var looks atomic.Int64
	open.Store(true)
	d.SetWriteGate(func() bool { looks.Add(1); return open.Load() })
	// seen waits until the session loop, the only other caller, has looked
	// at the gate after the test moved it: the second look after a move
	// started after the first finished. A driver that never looks (one
	// that does not track the gate) is given two seconds and fails on what
	// it sends, below, not here.
	seen := func() {
		n := looks.Load()
		for deadline := time.Now().Add(2 * time.Second); looks.Load() < n+2 && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
	}
	_ = d.WriteOutputs(nio.Values{"Setpoint": 0.0}) // baseline
	_ = d.WriteOutputs(nio.Values{"Setpoint": 9.0})
	waitFor(t, "the leader's write", func() bool { return ts.get(t, "Setpoint") == 9.0 })

	open.Store(false)
	seen() // the driver sees the gate close
	// Another client writes the node while this one is not leader.
	ts.set(t, "Setpoint", 5.0)
	open.Store(true)
	seen() // and reopen
	if !d.OutputsWanted() {
		t.Error("the driver did not ask for the outputs when the gate reopened")
	}
	if d.OutputsWanted() {
		t.Error("the request must be answered once")
	}
	_ = d.WriteOutputs(nio.Values{"Setpoint": 9.0}) // the push: unchanged
	waitFor(t, "the program's value back", func() bool { return ts.get(t, "Setpoint") == 9.0 })
}

// A driver that has seen its write gate closed was a standby and has no
// start-up baseline (#606): its first push once the gate opens, a
// takeover's, commands the program's value. A plain start keeps the
// baseline (TestWrites, TestWriteGate).
func TestStandbyFirstPushCommands(t *testing.T) {
	ts := startServer(t, freePort(t))
	d := startDriver(t, ts.url, manifest(2))
	var open atomic.Bool
	var looks atomic.Int64
	d.SetWriteGate(func() bool { looks.Add(1); return open.Load() })
	waitFor(t, "first poll", func() bool { return read(t, d)["plant__Online"] == true })
	// The session loop, the only caller, looks at least once a second.
	n := looks.Load()
	waitFor(t, "the driver to see the gate closed", func() bool { return looks.Load() >= n+2 })
	// Takeover: the first push since start.
	open.Store(true)
	_ = d.WriteOutputs(nio.Values{"Setpoint": 9.0})
	waitFor(t, "the takeover push commands", func() bool { return ts.get(t, "Setpoint") == 9.0 })
}

// A demotion in the middle of a batch stops the rest of it (G1c, #861):
// the gate is looked at before every chunk, not once per batch. Here the
// server closes the gate while it handles the first chunk (one write per
// chunk), so no second chunk may arrive; the dropped commands are
// forgotten and asked for again, as when the whole batch is dropped.
func TestWriteGateClosingMidBatchStopsTheRest(t *testing.T) {
	var open atomic.Bool
	open.Store(true)
	var writeCalls atomic.Int64
	// What the server received, node by node: each tag has a node of its
	// own, so a value that slipped past the gate is seen (#1568: all three
	// wrote one node and only the requests were counted).
	var recvMu sync.Mutex
	received := map[string]any{}
	ts := startServerHooked(t, freePort(t), "urn:nautilus:test", 12.5, func(s *server.Server) {
		s.RegisterHandler(id.WriteRequest_Encoding_DefaultBinary,
			func(_ *uasc.SecureChannel, r ua.Request, _ uint32) (ua.Response, error) {
				req := r.(*ua.WriteRequest)
				writeCalls.Add(1)
				recvMu.Lock()
				for _, w := range req.NodesToWrite {
					if w.Value != nil && w.Value.Value != nil {
						received[w.NodeID.StringID()] = w.Value.Value.Value()
					}
				}
				recvMu.Unlock()
				open.Store(false) // demoted while this chunk is on the wire
				res := make([]ua.StatusCode, len(req.NodesToWrite))
				return &ua.WriteResponse{
					ResponseHeader: &ua.ResponseHeader{ // as gopcua's server fills one in
						Timestamp:          time.Now(),
						RequestHandle:      req.RequestHeader.RequestHandle,
						ServiceDiagnostics: &ua.DiagnosticInfo{},
						StringTable:        []string{},
						AdditionalHeader:   ua.NewExtensionObject(nil),
					},
					Results:         res,
					DiagnosticInfos: []*ua.DiagnosticInfo{},
				}, nil
			})
	})
	m := manifest(2)
	for _, n := range []string{"SetA", "SetB"} {
		addRW(t, ts, n)
		m.Tags = append(m.Tags, TagBinding{Name: n, NodeID: "ns=2;s=" + n, Namespace: "urn:nautilus:test", Type: "Double", Writable: true})
	}
	logs := &lockedBuffer{}
	d := startDriver(t, ts.url, m, WithMaxNodes(1),
		WithLogger(slog.New(slog.NewTextHandler(logs, nil))))
	d.SetWriteGate(open.Load)
	waitFor(t, "online", d.Online)

	_ = d.WriteOutputs(nio.Values{"Setpoint": 0.0, "SetA": 0.0, "SetB": 0.0}) // baseline
	_ = d.WriteOutputs(nio.Values{"Setpoint": 1.0, "SetA": 2.0, "SetB": 3.0})
	waitFor(t, "the first chunk", func() bool { return writeCalls.Load() >= 1 })
	time.Sleep(500 * time.Millisecond) // time for further chunks, were they sent
	if n := writeCalls.Load(); n != 1 {
		t.Errorf("%d write requests reached the server; the gate closed during the first, so only it may", n)
	}
	// Exactly one of the three new values reached the server, at its own
	// node; the two after the gate closed never did.
	recvMu.Lock()
	got := map[string]any{}
	for k, v := range received {
		got[k] = v
	}
	recvMu.Unlock()
	want := map[string]float64{"Setpoint": 1.0, "SetA": 2.0, "SetB": 3.0}
	if len(got) != 1 {
		t.Errorf("the server received %v; want exactly one tag's new value (one chunk of one node went out)", got)
	}
	for node, v := range got {
		if w, ok := want[node]; !ok || v != w {
			t.Errorf("the server received %v at %s, want that node's new value %v", v, node, w)
		}
	}
	if h := d.Health(); h.Writes != 1 {
		t.Errorf("health counts %d writes, want 1", h.Writes)
	}
	if !d.OutputsWanted() {
		t.Error("the commands dropped mid-batch must be asked for again")
	}
	// The log says the batch was cut short, how much went out, and which
	// tags did not, so an operator can tell what reached the PLC. Map
	// order decides which tag went first; the other two were dropped.
	var line string
	for _, l := range strings.Split(logs.String(), "\n") {
		if strings.Contains(l, "mid-batch") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no mid-batch log line; got:\n%s", logs.String())
	}
	if !strings.Contains(line, "sent=1") || !strings.Contains(line, "dropped=2") {
		t.Errorf("log line should give sent=1 dropped=2: %s", line)
	}
	named := 0
	for _, n := range []string{"Setpoint", "SetA", "SetB"} {
		if strings.Contains(line, n) {
			named++
		}
	}
	if named != 2 {
		t.Errorf("log line names %d of the tags, want the 2 dropped: %s", named, line)
	}
}

// addRW adds a writable Double node to the test server's Plant folder.
func addRW(t *testing.T, ts *testServer, name string) {
	t.Helper()
	n := ts.ns.AddNewVariableStringNode(name, 0.0)
	_ = n.SetAttribute(ua.AttributeIDDataType, server.DataValueFromValue(ua.NewNumericNodeID(0, id.Double)))
	_ = n.SetAttribute(ua.AttributeIDAccessLevel, server.DataValueFromValue(uint8(ua.AccessLevelTypeCurrentRead|ua.AccessLevelTypeCurrentWrite)))
	ts.srv.Node(ua.NewStringNodeID(ts.ns.ID(), "Plant")).AddRef(n, id.HasComponent, true)
	ts.vars[name] = n
}

// lockedBuffer is a log sink the driver's goroutines and the test can share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// Uncertain_SubstituteValue keeps its value and reports Substituted; any other
// Uncertain code is still Bad; a later Good read clears it (#707).
func TestSubstituteValueStatus(t *testing.T) {
	d := &Driver{snapshot: map[string]any{}, online: true}
	b := &binding{TagBinding: TagBinding{Name: "Speed"}}
	d.classes = []*scanClass{{bindings: []*binding{b}}}
	dv := func(sc ua.StatusCode, v float64) *ua.DataValue {
		return &ua.DataValue{EncodingMask: ua.DataValueValue | ua.DataValueStatusCode, Status: sc, Value: ua.MustVariant(v)}
	}
	q := func() nio.Quality { return d.Quality()["Speed"] }

	d.apply(b, dv(0x40910000, 41.5))
	if q() != nio.Substituted || d.snapshot["Speed"] != 41.5 {
		t.Errorf("substitute value: quality %v value %v", q(), d.snapshot["Speed"])
	}
	d.apply(b, dv(0x40900000, 1)) // Uncertain_LastUsableValue
	if q() != nio.Bad {
		t.Errorf("other uncertain: quality %v, want bad", q())
	}
	d.apply(b, dv(0x40910000, 42))
	d.apply(b, dv(0, 43))
	if _, ok := d.Quality()["Speed"]; ok || d.snapshot["Speed"] != 43.0 {
		t.Errorf("good again: %v %v", d.Quality(), d.snapshot["Speed"])
	}
}

// A server that restarts with its state reset must be commanded again
// with the program's unchanged value (#1061): an unchanged value is not a
// command, but a new session is a new start for the server.
func TestReassertAfterServerRestart(t *testing.T) {
	for _, on := range []bool{true, false} {
		on := on
		t.Run(fmt.Sprintf("on=%v", on), func(t *testing.T) {
			t.Parallel()
			port := freePort(t)
			ts := startServer(t, port)
			d := startDriver(t, ts.url, manifest(2), WithReassertOnReconnect(on))
			waitFor(t, "online", func() bool { return read(t, d)["plant__Online"] == true })
			_ = d.WriteOutputs(nio.Values{"Setpoint": 0.0}) // baseline
			_ = d.WriteOutputs(nio.Values{"Setpoint": 9.0})
			waitFor(t, "the write", func() bool { return ts.get(t, "Setpoint") == 9.0 })

			_ = ts.srv.Close()
			waitFor(t, "offline", func() bool { return read(t, d)["plant__Online"] == false })
			ts2 := startServer(t, port) // fresh state: Setpoint back at its start value
			start := ts2.get(t, "Setpoint")
			waitFor(t, "reconnect", func() bool { return read(t, d)["plant__Online"] == true })
			// The runtime's scan: the driver asks for every output, and
			// the program's value has not changed.
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) && ts2.get(t, "Setpoint") != 9.0 {
				if d.OutputsWanted() {
					_ = d.WriteOutputs(nio.Values{"Setpoint": 9.0})
				}
				time.Sleep(20 * time.Millisecond)
			}
			if got := ts2.get(t, "Setpoint") == 9.0; got != on {
				t.Errorf("reassert=%v: Setpoint %v after the restart (start value %v)", on, ts2.get(t, "Setpoint"), start)
			}
		})
	}
}
