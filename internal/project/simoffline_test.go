//go:build !js

package project

import (
	"context"
	"maps"
	"net"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

const offlineProgram = `PROGRAM Main
VAR_EXTERNAL Speed, Echo : REAL; Run : BOOL; plc__Online : BOOL; CommsLost : BOOL; Seen : BOOL; END_VAR
CommsLost := NOT plc__Online;
Run := NOT CommsLost OR Speed > 1.0;
P101.Cmd.Start := TRUE;
P101.Cmd.SpeedRef := 40.0;
Echo := P101.Speed;
Seen := P101__Online;
END_PROGRAM
`

const offlineTags = `tags:
  - {name: Speed, role: input, type: REAL, init: 2.5}
  - {name: plc__Online, role: input, type: BOOL, init: true}
  - {name: plc__Outages, role: input, type: DINT, init: 7}
  - {name: Run, role: output, init: false}
  - {name: CommsLost, role: state, type: BOOL, init: false}
  - {name: Seen, role: state, type: BOOL, init: true}
  - {name: Echo, role: state, type: REAL, init: 9.0}
`

// A plain run whose devices do not answer and a sim-only one with its drivers
// offline read the same: every tag, and what each is worth.
func TestSimOfflineReadsAsAPlainRunThatReachesNothing(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	at := ln.Addr().String()
	ln.Close() // nobody answers there
	_, port, _ := net.SplitHostPort(at)
	const one = "tasks: [{ program: main.st, scan: 20ms }]\n"
	pump := pumpWiring + "instances:\n  - { name: P101, type: Pump, params: { endpoint: \"" + at + "\", unit-id: 2 } }\n"
	for name, manifest := range map[string]string{
		"one driver": one + "drivers: [{ type: modbus, manifest: m.yaml }]\n" + offlineTags + pump,
		"a set, one of it running": one + `drivers:
  - { type: modbus, manifest: m.yaml }
  - { type: prometheus, manifest: prom.yaml }
  - { type: runtime, name: health, tags: [{ name: Faulting, task: main, status: faulting }] }
` + offlineTags + "  - {name: Faulting, role: input, type: BOOL}\n  - {name: Node, role: input, type: Server}\n" +
			"  - {name: node__Online, role: input, type: BOOL, init: true}\n  - {name: node__LastPollMs, role: input, type: LINT, init: 5}\n",
	} {
		t.Run(name, func(t *testing.T) {
			program := offlineProgram
			if !strings.Contains(manifest, "instances:") {
				program = regexp.MustCompile(`(?m)^.*P101.*\n`).ReplaceAllString(program, "")
			}
			files := wiredProject(manifest, program)
			files["server.st"] = &fstest.MapFile{Data: []byte("TYPE Server : STRUCT\n  Load1 : REAL;\nEND_STRUCT; END_TYPE\n")}
			files["m.yaml"] = &fstest.MapFile{Data: []byte("sources:\n  - { id: plc, host: 127.0.0.1, port: " + port + ", unitid: 1 }\ntags:\n" +
				"  - { name: Speed, source: plc, table: holding, address: 4, format: int16 }\n" +
				"  - { name: Run, source: plc, table: coil, address: 1, writable: true }\n")}
			files["prom.yaml"] = &fstest.MapFile{Data: []byte("sources:\n  - { id: node, url: \"http://" + at + "/metrics\" }\ntags:\n" +
				"  - { name: Node, type: Server, source: node, members: { Load1: { metric: node_load1 } } }\n")}
			read := func(proj *Project) (map[string]any, map[string]nio.Quality) {
				t.Helper()
				rt, err := runtime.New(proj.Runtime)
				if err != nil {
					t.Fatal(err)
				}
				if d, ok := proj.Runtime.Driver.(interface {
					Start(context.Context)
					Stop()
				}); ok {
					d.Start(t.Context())
					t.Cleanup(d.Stop)
				}
				for range 10 { // the plain one's drivers try, and fail, meanwhile
					rt.Scan()
					time.Sleep(20 * time.Millisecond)
				}
				return rt.Tags().All(), rt.Quality()
			}
			plain, err := Load(files, "")
			if err != nil {
				t.Fatal(err)
			}
			wantTags, wantQ := read(plain)

			dir := t.TempDir()
			tree := map[string]string{}
			for n, f := range files {
				tree[n] = string(f.Data)
			}
			writeTree(t, dir, tree)
			if p := enterForTest(t, dir); len(p) > 0 {
				t.Fatal(p[0])
			}
			sim, err := Load(DirFS(dir), "")
			if err != nil {
				t.Fatal(err)
			}
			if err := sim.SimDriversOffline(); err != nil {
				t.Fatal(err)
			}
			tags, q := read(sim)
			if !reflect.DeepEqual(tags, wantTags) {
				t.Errorf("tags\n%v\na plain run has\n%v", tags, wantTags)
			}
			if !reflect.DeepEqual(q, wantQ) {
				t.Errorf("quality\n%v\na plain run has\n%v", q, wantQ)
			}
			// And that is the picture meant, not two empty ones.
			if tags["CommsLost"] != true || tags["Speed"] != 2.5 || q["Speed"] != nio.NotConnected || q["Run"] != nio.NotConnected {
				t.Errorf("tags %v\nquality %v", tags, q)
			}
		})
	}
}

// Which tags are the drivers' own, which rows there are, and what is said.
// Without the call nothing of it changes.
func TestSimDriversOffline(t *testing.T) {
	const field = `tasks: [{program: p.st}]
drivers:
  - {type: eip, name: plc, host: 192.0.2.77}
  - {type: siemens, name: cpu, host: 192.0.2.77}
  - {type: runtime, name: health, tags: [{name: Faulting, task: main, status: faulting}]}
` + simTags + `  - {name: cpu__Run, role: input, type: BOOL}
  - {name: Other__Run, role: input, type: BOOL}
  - {name: Faulting, role: input, type: BOOL}
`
	for name, c := range map[string]struct {
		manifest      string
		offline       bool
		quality, rows string
		replaced      string
		online        bool
	}{
		"online": {field, false, "", "", "drivers cpu siemens=simulated\ndrivers plc eip=simulated", true},
		"offline": {field, true, "Level=notConnected Other__Run=notConnected Pump=notConnected",
			"ethernet-ip plc offline, siemens cpu offline", "drivers cpu siemens=offline\ndrivers plc eip=offline", false},
		"nothing to turn over": {"tasks: [{program: p.st}]\ndriver: {type: memory}\ntags:\n  - {name: Level, role: state, type: REAL, init: 2.5}\n  - {name: Pump, role: output, init: false}\n",
			true, "", "", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			proj, err := simLoad(t, map[string]string{"p.st": simProgram, "nautilus.yaml": c.manifest})
			if err != nil {
				t.Fatal(err)
			}
			if c.offline {
				if err := proj.SimDriversOffline(); err != nil {
					t.Fatal(err)
				}
			}
			if got := replacedText(proj.SimReplaced); got != c.replaced {
				t.Errorf("replaced %q, want %q", got, c.replaced)
			}
			for _, r := range proj.SimReplaced {
				if says := strings.Contains(r.String(), "read TRUE"); says != c.online {
					t.Errorf("it says %q", r)
				}
			}
			rt, err := runtime.New(proj.Runtime)
			if err != nil {
				t.Fatal(err)
			}
			rt.Scan()
			var q []string
			for _, k := range slices.Sorted(maps.Keys(rt.Quality())) {
				q = append(q, k+"="+rt.Quality()[k].String())
			}
			if got := strings.Join(q, " "); got != c.quality {
				t.Errorf("quality %q, want %q", got, c.quality)
			}
			for _, tag := range []string{"plc__Online", "cpu__Run"} {
				if got := rt.Tags().Bool(tag); got != c.online {
					t.Errorf("%s = %v, want %v", tag, got, c.online)
				}
			}
			if got, _ := rt.Tags().ReadPath("Level"); got != 2.5 {
				t.Errorf("Level = %v, want its init", got)
			}
			var rows []string
			if status := proj.DriverStatus(nil, nil); status != nil {
				for _, s := range status() {
					rows = append(rows, s.Kind+" "+s.Name+" "+s.State)
					if s.Message != "not connected: sim-only" || s.Detail != "" {
						t.Errorf("row %+v", s)
					}
				}
			}
			if got := strings.Join(rows, ", "); got != c.rows {
				t.Errorf("rows %q, want %q", got, c.rows)
			}
		})
	}
}
