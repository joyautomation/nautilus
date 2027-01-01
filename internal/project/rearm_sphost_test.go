package project

import (
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/server"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/sparkplug/spb"
)

// Pressing STOP again, end to end: the operator starts the pump, a STOP written
// while the site is dark expires (command-max-age 1s), the site comes back
// running, and the operator presses STOP again through POST /api/tags: one
// NCMD carries Run FALSE. The host is one of two drivers, so the forget goes through io.Multi.
func TestPressingStopAgainSendsIt(t *testing.T) {
	broker := spBroker(t)
	proj, err := Load(fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: s
tasks: [{ program: main.st, scan: 20ms }]
drivers:
  - { type: sparkplug-host, name: site, broker: "tcp://` + broker + `", host-id: nautilus-host-rearm, group-id: G, manifest: sp.yaml, rebirth-on-start: false, command-max-age: 1s }
  - { type: runtime, name: stats, tags: [{ name: Main__Faulting, task: main, status: faulting }] }
tags:
  - { name: N1_Run, role: output, type: BOOL, init: false }
  - { name: N1__Online, role: input, type: BOOL, init: false }
`)},
		"main.st": {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"sp.yaml": {Data: []byte(`group: G
nodes:
  - { edgenode: N1 }
tags:
  - { name: N1_Run, node: N1, device: "", metric: Run, type: Boolean, arraylen: 0, writable: true, init: false }
`)},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := proj.Runtime.Driver.(*nio.Multi); !ok {
		t.Fatalf("setup: the driver is a %T, want the io.Multi of two drivers", proj.Runtime.Driver)
	}
	rt := startWired(t, proj)
	edge := newSPEdge(t, broker)

	var mu sync.Mutex
	var runs []any // every Run an NCMD carried
	if tok := edge.c.Subscribe("spBv1.0/G/NCMD/N1", 0, func(_ mqtt.Client, m mqtt.Message) {
		p, err := sparkplug.DecodePayload(m.Payload())
		if err != nil {
			return
		}
		for _, x := range p.Metrics {
			if x.Name == "Run" {
				mu.Lock()
				runs = append(runs, x.Value)
				mu.Unlock()
			}
		}
	}); !tok.WaitTimeout(5*time.Second) || tok.Error() != nil {
		t.Fatalf("edge subscribe: %v", tok.Error())
	}
	sent := func() []any {
		mu.Lock()
		defer mu.Unlock()
		return append([]any(nil), runs...)
	}
	running := sparkplug.Metric{Name: "Run", Datatype: spb.DataType_Boolean, Value: true}
	online := func(want bool) func() bool {
		return func() bool { v, _ := rt.Tags().ReadPath("N1__Online"); return v == want }
	}
	eventually(t, "the site to be online", func() bool { edge.birth(running); return online(true)() })
	pastFirstScans(t, rt)

	post := func(body string) {
		t.Helper()
		rec := httptest.NewRecorder()
		server.New(rt).Handler().ServeHTTP(rec, httptest.NewRequest("POST", "http://localhost/api/tags", strings.NewReader(body)))
		if rec.Code/100 != 2 {
			t.Fatalf("POST /api/tags %s: %d %s", body, rec.Code, rec.Body)
		}
	}

	post(`{"name": "N1_Run", "value": true}`) // START, while the site is up
	eventually(t, "the START to go out", func() bool { return len(sent()) == 1 })

	edge.pub("NDEATH", sparkplug.Payload{Timestamp: uint64(time.Now().UnixMilli()), OmitSeq: true, Metrics: []sparkplug.Metric{{Name: "bdSeq", Datatype: spb.DataType_Int64, Value: edge.bd}}})
	eventually(t, "the site to be dark", online(false))
	post(`{"name": "N1_Run", "value": false}`)
	expired := func() uint64 {
		for _, r := range proj.DriverStatus(nil, nil)() {
			for _, m := range r.Metrics {
				if m.Label == "expired writes" {
					return uint64(m.Value)
				}
			}
		}
		return 0
	}
	waitFor(t, "the STOP to expire", func() bool { return expired() == 1 })

	edge.bd++
	edge.birth(running)
	eventually(t, "the site to be back", online(true))
	time.Sleep(200 * time.Millisecond) // scans enough to send anything owed
	if s := sent(); len(s) != 1 {
		t.Fatalf("NCMD Run = %v after the expired STOP, want the START alone", s)
	}

	post(`{"name": "N1_Run", "value": false}`)
	eventually(t, "the STOP pressed again to go out", func() bool { return len(sent()) > 1 })
	time.Sleep(200 * time.Millisecond)
	if s := sent(); len(s) != 2 || s[0] != true || s[1] != false {
		t.Fatalf("NCMD Run = %v, want the START and one STOP", s)
	}
	if n := expired(); n != 1 {
		t.Fatalf("expired writes = %d, want the first STOP's 1", n)
	}
}
