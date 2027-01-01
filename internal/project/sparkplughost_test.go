package project

// Sparkplug host driver claims that cross the manifest: group-ids alone name
// the group, stale-after reaches the driver's ticker, an absent tag faults the
// scan until its site births, on-unknown reaches the driver, and queued
// writes show on /api/drivers.

import (
	"context"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"gopkg.in/yaml.v3"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/sparkplug"
	sphost "github.com/joyautomation/nautilus/sparkplug/host"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// SPH-001: `group-ids` alone satisfies the group requirement.
func TestSparkplugHostGroupIDsAlone(t *testing.T) {
	files := fsys(`tasks:
  - program: program.fbd
driver:
  type: sparkplug-host
  broker: tcp://b:1883
  host-id: central
  manifest: m.yaml
  group-ids: [Plant, Plant2]
`)
	files["m.yaml"] = &fstest.MapFile{Data: []byte("group: Plant\n")}
	p, err := Load(files, "")
	if err != nil {
		t.Fatalf("group-ids alone must satisfy the group requirement: %v", err)
	}
	drv, ok := p.Runtime.Driver.(*sphost.Driver)
	if !ok {
		t.Fatalf("driver = %T", p.Runtime.Driver)
	}
	if got := drv.Status().Groups; len(got) != 2 || got[0] != "Plant" || got[1] != "Plant2" {
		t.Errorf("groups = %v, want [Plant Plant2]", got)
	}
}

// edgeClient is a raw MQTT client standing in for an edge node.
func edgeClient(t *testing.T, url string) mqtt.Client {
	t.Helper()
	cli := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(url).SetClientID("edge1-sim").
		SetCleanSession(true).SetOrderMatters(true))
	if tok := cli.Connect(); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("edge connect: %v", tok.Error())
	}
	t.Cleanup(func() { cli.Disconnect(50) })
	return cli
}

// birth publishes an NBIRTH for Edge1 carrying the given metrics.
func birth(t *testing.T, cli mqtt.Client, metrics ...sparkplug.Metric) {
	t.Helper()
	body, err := sparkplug.Payload{
		Timestamp: uint64(time.Now().UnixMilli()),
		Metrics: append([]sparkplug.Metric{
			{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: int64(1)},
		}, metrics...),
	}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if tok := cli.Publish("spBv1.0/Plant/NBIRTH/Edge1", 1, false, body); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("publish NBIRTH: %v", tok.Error())
	}
}

func fit(v float64) sparkplug.Metric {
	return sparkplug.Metric{Name: "Zone1/FIT_001", Datatype: spb.DataType_Double, Value: v}
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func startHost(t *testing.T, url, extra string) *sphost.Driver {
	t.Helper()
	drv := loadHostDriver(t, url, extra)
	drv.Start(context.Background())
	t.Cleanup(drv.Stop)
	waitFor(t, "the host to connect", func() bool { return drv.Status().Connected })
	return drv
}

// SPH-020: `stale-after: 200ms` in the manifest reaches the driver, and the
// driver's own ticker (nobody calls the sweep) marks the silent node stale
// while its value stays.
func TestSparkplugHostStaleAfterReachesTheDriver(t *testing.T) {
	url := testBroker(t, nil)
	drv := startHost(t, url, "  stale-after: 200ms\n  rebirth-on-start: false\n")
	birth(t, edgeClient(t, url), fit(12.5))
	waitFor(t, "the site to birth", func() bool {
		v, err := drv.ReadInputs()
		return err == nil && v["Edge1__Online"] == true
	})

	// The edge says nothing more. Without the ticker nothing would ever
	// change; with it the node goes stale within a couple of ticks.
	tag := "Edge1_ZONE1_FIT_001"
	waitFor(t, "the silent node to go stale", func() bool { return drv.Quality()[tag] == nio.Stale })

	v, err := drv.ReadInputs()
	if err != nil {
		t.Fatal(err)
	}
	if v[tag] != 12.5 {
		t.Errorf("%s = %v after going stale, want the last value 12.5 undisturbed", tag, v[tag])
	}
	if v["Edge1__Online"] != true {
		t.Errorf("a stale node is silent, not dead: Edge1__Online = %v, want true", v["Edge1__Online"])
	}
}

// SPH-041: `on-unknown: strict` reaches the driver — a metric the manifest
// never bound makes the driver, and /api/drivers, report degraded.
func TestSparkplugHostOnUnknownReachesTheDriver(t *testing.T) {
	for _, tc := range []struct {
		mode     string
		degraded bool
	}{{"strict", true}, {"log", false}, {"ignore", false}} {
		t.Run(tc.mode, func(t *testing.T) {
			url := testBroker(t, nil)
			p := hostProject(t, url, "  on-unknown: "+tc.mode+"\n  rebirth-on-start: false\n")
			drv := p.Runtime.Driver.(*sphost.Driver)
			drv.Start(context.Background())
			t.Cleanup(drv.Stop)
			waitFor(t, "the host to connect", func() bool { return drv.Status().Connected })
			birth(t, edgeClient(t, url), fit(1), sparkplug.Metric{
				Name: "Zone9/Unbound", Datatype: spb.DataType_Double, Value: 2.0})
			waitFor(t, "the site to birth", func() bool {
				v, err := drv.ReadInputs()
				return err == nil && v["Edge1__Online"] == true
			})
			st := drv.Status()
			if st.Degraded != tc.degraded {
				t.Errorf("on-unknown %s: Degraded = %v, want %v", tc.mode, st.Degraded, tc.degraded)
			}
			if st.Unknown != 1 {
				t.Errorf("on-unknown %s: Unknown = %d, want the one unbound metric counted", tc.mode, st.Unknown)
			}
			if got := hostStatus(st).State; (got == "degraded") != tc.degraded {
				t.Errorf("on-unknown %s: /api/drivers state = %q", tc.mode, got)
			}
		})
	}
}

func hostProject(t *testing.T, url, extra string) *Project {
	t.Helper()
	p, err := Load(hostDriverFiles(url, extra), "")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// SPH-017: until its site births, a data tag is absent from the driver's
// snapshot — but it is a protocol input, so the tag store holds it at the zero
// of its type and a program that reads it RUNS, on 0.0, instead of faulting
// every scan while the site is dark. `__Online` is present (false) from t=0,
// and the driver's quality says NotConnected for the data tag meanwhile. After
// the birth the delivered value replaces the seed.
func TestSparkplugHostUnbirthedTagReadsZeroUntilBirth(t *testing.T) {
	url := testBroker(t, nil)
	files := hostDriverFiles(url, "  rebirth-on-start: false\n")
	files["nautilus.yaml"] = &fstest.MapFile{Data: []byte(`name: central
tasks:
  - name: bare
    program: bare.st
    scan: 50ms
  - name: guarded
    program: guarded.st
    scan: 50ms
driver:
  type: sparkplug-host
  broker: "` + url + `"
  group-id: Plant
  host-id: central
  manifest: sparkplug_manifest.yaml
  rebirth-on-start: false
tags:
  - { name: Edge1_ZONE1_FIT_001, role: input }
  - { name: Edge1__Online, role: input }
  - { name: BareOut, role: state, init: 0.0 }
  - { name: GuardedOut, role: state, init: 0.0 }
`)}
	files["bare.st"] = &fstest.MapFile{Data: []byte(`PROGRAM Bare
VAR_EXTERNAL
	Edge1_ZONE1_FIT_001 : REAL;
	BareOut : REAL;
END_VAR
BareOut := Edge1_ZONE1_FIT_001;
END_PROGRAM
`)}
	files["guarded.st"] = &fstest.MapFile{Data: []byte(`PROGRAM Guarded
VAR_EXTERNAL
	Edge1_ZONE1_FIT_001 : REAL;
	Edge1__Online : BOOL;
	GuardedOut : REAL;
END_VAR
IF Edge1__Online THEN
	GuardedOut := Edge1_ZONE1_FIT_001;
END_IF;
END_PROGRAM
`)}
	p, err := Load(files, "")
	if err != nil {
		t.Fatal(err)
	}
	rt, err := runtime.New(p.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	drv := p.Runtime.Driver.(*sphost.Driver)
	drv.Start(context.Background())
	t.Cleanup(drv.Stop)
	waitFor(t, "the host to connect", func() bool { return drv.Status().Connected })

	// Before the birth: the data tag is absent, __Online is present and false.
	snap, err := drv.ReadInputs()
	if err != nil {
		t.Fatal(err)
	}
	if _, present := snap["Edge1_ZONE1_FIT_001"]; present {
		t.Fatal("the data tag is in the snapshot before its site has birthed")
	}
	if v, present := snap["Edge1__Online"]; !present || v != false {
		t.Fatalf("Edge1__Online = %v (present %v), want present and false from t=0", v, present)
	}
	// "bare" is the main task, "guarded" an additional one.
	rt.Scan()
	if err := rt.ScanTask("guarded"); err != nil {
		t.Fatal(err)
	}
	st := rt.Stats()
	if st.LogicErrors != 0 {
		t.Errorf("a program reading an unbirthed protocol tag faulted: %d (%s) — it must run on the seed", st.LogicErrors, st.LastError)
	}
	if v := rt.Tags().Real("BareOut"); v != 0 {
		t.Errorf("BareOut = %v before the birth, want the seeded 0", v)
	}
	if q := rt.TagQuality("Edge1_ZONE1_FIT_001"); q != nio.NotConnected {
		t.Errorf("unbirthed tag quality = %v, want NotConnected (a seed is not a reading)", q)
	}
	if len(st.Tasks) != 1 || st.Tasks[0].LogicErrors != 0 {
		t.Errorf("a program guarded on __Online must not fault before the birth: %+v", st.Tasks)
	}

	birth(t, edgeClient(t, url), fit(12.5))
	waitFor(t, "the site to birth", func() bool {
		v, err := drv.ReadInputs()
		return err == nil && v["Edge1__Online"] == true
	})
	rt.Scan() // the main scan pulls the new snapshot into the tag store
	rt.Scan()
	if err := rt.ScanTask("guarded"); err != nil {
		t.Fatal(err)
	}
	st = rt.Stats()
	if st.LogicErrors != 0 {
		t.Errorf("after the birth the bare program faults: LogicErrors = %d (%s)", st.LogicErrors, st.LastError)
	}
	if st.Tasks[0].LogicErrors != 0 {
		t.Errorf("guarded task faulted after the birth: %+v", st.Tasks[0])
	}
	if v := rt.Tags().Real("BareOut"); v != 12.5 {
		t.Errorf("BareOut = %v after the birth, want the delivered 12.5", v)
	}
}

// SPH-025: a write to a dark site is queued, and the count shows as a
// "queued writes" metric on /api/drivers.
func TestSparkplugHostQueuedWritesAreReportedOnAPIDrivers(t *testing.T) {
	url := testBroker(t, nil)
	files := hostFilesWith(url, "  rebirth-on-start: false\n",
		`    - { name: Edge1_ZONE1_SP_001, node: Edge1, device: "", metric: Zone1/SP_001, type: Double, arraylen: 0, writable: true, init: 0.0 }
`)
	p, err := Load(files, "")
	if err != nil {
		t.Fatal(err)
	}
	drv := p.Runtime.Driver.(*sphost.Driver)
	drv.Start(context.Background())
	t.Cleanup(drv.Stop)
	waitFor(t, "the host to connect", func() bool { return drv.Status().Connected })

	queuedMetric := func() (float64, bool) {
		for _, m := range p.DriverStatus(nil, nil)()[0].Metrics {
			if m.Label == "queued writes" {
				return m.Value, true
			}
		}
		return 0, false
	}
	if _, shown := queuedMetric(); shown {
		t.Fatal("a 'queued writes' metric is shown with nothing queued")
	}
	// Baseline snapshot, then an operator move, for a site that has not birthed.
	if err := drv.WriteOutputs(nio.Values{"Edge1_ZONE1_SP_001": 0.0, "Edge1__Rebirth": false}); err != nil {
		t.Fatal(err)
	}
	if err := drv.WriteOutputs(nio.Values{"Edge1_ZONE1_SP_001": 7.5, "Edge1__Rebirth": false}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the write to be queued", func() bool { return drv.Status().QueuedWrites == 1 })
	if v, shown := queuedMetric(); !shown || v != 1 {
		t.Fatalf("queued writes metric = %v (shown %v), want 1", v, shown)
	}
}

// SPH-022: a write held past command-max-age expires: it leaves "queued
// writes" and shows as "expired writes" on /api/drivers, as a total and on its
// node's row. The key reaches the driver: 1s expires it, the 10s default
// would not within this test.
func TestSparkplugHostExpiredWritesAreReportedOnAPIDrivers(t *testing.T) {
	url := testBroker(t, nil)
	files := hostFilesWith(url, "  rebirth-on-start: false\n  command-max-age: 1s\n",
		`    - { name: Edge1_ZONE1_SP_001, node: Edge1, device: "", metric: Zone1/SP_001, type: Double, arraylen: 0, writable: true, init: 0.0 }
`)
	p, err := Load(files, "")
	if err != nil {
		t.Fatal(err)
	}
	drv := p.Runtime.Driver.(*sphost.Driver)
	drv.Start(context.Background())
	t.Cleanup(drv.Stop)
	waitFor(t, "the host to connect", func() bool { return drv.Status().Connected })

	metric := func(label string) (float64, bool) {
		for _, m := range p.DriverStatus(nil, nil)()[0].Metrics {
			if m.Label == label {
				return m.Value, true
			}
		}
		return 0, false
	}
	if _, shown := metric("expired writes"); shown {
		t.Fatal("an 'expired writes' metric is shown with nothing expired")
	}
	if err := drv.WriteOutputs(nio.Values{"Edge1_ZONE1_SP_001": 0.0, "Edge1__Rebirth": false}); err != nil {
		t.Fatal(err)
	}
	if err := drv.WriteOutputs(nio.Values{"Edge1_ZONE1_SP_001": 7.5, "Edge1__Rebirth": false}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the write to expire", func() bool { return drv.Status().WriteExpired == 1 })
	if v, shown := metric("expired writes"); !shown || v != 1 {
		t.Fatalf("expired writes metric = %v (shown %v), want 1", v, shown)
	}
	if _, shown := metric("queued writes"); shown {
		t.Fatal("the expired write is still shown as queued")
	}
	// A node has a row once it has birthed; its count goes on it.
	rows := nodeRows([]sphost.NodeStatus{{EdgeNode: "Edge1", WriteExpired: 1}})
	if len(rows) != 1 || rows[0].WriteExpired != 1 {
		t.Fatalf("node rows = %+v, want Edge1 with writeExpired 1", rows)
	}
}

// command-max-age: absent is the host's 10s default, 1s to 1h pass through,
// anything else (0, which would read as the default, included) is refused by
// the load that naut check runs.
func TestSparkplugHostCommandMaxAge(t *testing.T) {
	for _, tc := range []struct {
		key  string
		want time.Duration // passed to the host; 0 = its default
		bad  bool
	}{
		{"", 0, false},
		{"  command-max-age: 1s\n", time.Second, false},
		{"  command-max-age: 30s\n", 30 * time.Second, false},
		{"  command-max-age: 1h\n", time.Hour, false},
		{"  command-max-age: 0s\n", 0, true},
		{"  command-max-age: -5s\n", 0, true},
		{"  command-max-age: 999ms\n", 0, true},
		{"  command-max-age: 1h0m1s\n", 0, true},
	} {
		t.Run(strings.TrimSpace(tc.key), func(t *testing.T) {
			p, err := Load(hostDriverFiles("tcp://192.0.2.1:1883", tc.key), "")
			if tc.bad {
				if err == nil || !strings.Contains(err.Error(), "command-max-age") || !strings.Contains(err.Error(), "1s to 1h") {
					t.Fatalf("Load = %v, want command-max-age refused with its range", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, ok := p.Runtime.Driver.(*sphost.Driver); !ok {
				t.Fatalf("driver = %T", p.Runtime.Driver)
			}
			var d DriverConfig
			if err := yaml.Unmarshal([]byte(strings.TrimSpace(tc.key)), &d); err != nil {
				t.Fatal(err)
			}
			if got := hostConfig(d).CommandMaxAge; got != tc.want {
				t.Fatalf("CommandMaxAge = %v, want %v", got, tc.want)
			}
		})
	}
}

// SPH-047: `rebirth-requests: false` with `primary: false` reaches the
// driver: the host publishes nothing at all (no STATE, no NCMD Rebirth on
// connect or on data before a birth), and still adopts the birth it did
// not ask for.
func TestSparkplugHostRebirthRequestsOffPublishesNothing(t *testing.T) {
	url := testBroker(t, nil)
	var mu sync.Mutex
	var got []string
	obs := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(url).SetClientID("obs-rr").
		SetCleanSession(true).
		SetDefaultPublishHandler(func(_ mqtt.Client, m mqtt.Message) {
			mu.Lock()
			got = append(got, m.Topic())
			mu.Unlock()
		}))
	if tok := obs.Connect(); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("observer connect: %v", tok.Error())
	}
	t.Cleanup(func() { obs.Disconnect(50) })
	for _, f := range []string{"spBv1.0/STATE/#", "STATE/#", "spBv1.0/Plant/NCMD/#", "spBv1.0/Plant/DCMD/#"} {
		if tok := obs.Subscribe(f, 1, nil); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
			t.Fatalf("observer subscribe %s: %v", f, tok.Error())
		}
	}

	drv := startHost(t, url, "  primary: false\n  rebirth-requests: false\n")
	edge := edgeClient(t, url)
	body, err := sparkplug.Payload{Timestamp: uint64(time.Now().UnixMilli()), Seq: 4,
		Metrics: []sparkplug.Metric{fit(1)}}.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if tok := edge.Publish("spBv1.0/Plant/NDATA/Edge1", 1, false, body); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("publish NDATA: %v", tok.Error())
	}
	time.Sleep(500 * time.Millisecond)
	mu.Lock()
	if len(got) != 0 {
		t.Errorf("a passive host with rebirth-requests: false published %v; want nothing", got)
	}
	mu.Unlock()

	birth(t, edge, fit(12.5))
	waitFor(t, "the unrequested birth to be adopted", func() bool {
		v, err := drv.ReadInputs()
		return err == nil && v["Edge1__Online"] == true && v["Edge1_ZONE1_FIT_001"] == 12.5
	})
}

// Link losses show on the host's /api/drivers detail, and not before there
// are any.
func TestHostStatusDetailShowsLinkLosses(t *testing.T) {
	st := hostStatusLike(true, 1, 1)
	if d := hostStatus(st).Detail; strings.Contains(d, "link loss") {
		t.Fatalf("detail %q names link losses on a healthy link", d)
	}
	st.LinkLosses = 3
	if d := hostStatus(st).Detail; !strings.Contains(d, "3 link losses") {
		t.Fatalf("detail %q does not name the 3 link losses", d)
	}
}
