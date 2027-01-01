//go:build !js

package project

import (
	"context"
	"fmt"
	"maps"
	"net"
	"reflect"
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
			"  - {name: node__Online, role: input, type: BOOL, init: true}\n  - {name: node__LastPollMs, role: input, type: LINT, init: 5}\n" + pump,
	} {
		t.Run(name, func(t *testing.T) {
			files := wiredProject(manifest, offlineProgram)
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

// Instances start beside a driver that runs as it is, which has none of their
// members: the simulated one takes every key of theirs and no other, or
// runtime.New refuses the project. What is sent reaches it.
func TestSimInstancesBesideADriverThatRuns(t *testing.T) {
	const health = "  - { type: runtime, name: health, tags: [{ name: Faulting, task: main, status: faulting }] }\n"
	const tags = "tags:\n  - { name: Faulting, role: input, type: BOOL }\n"
	const plc = `  - { type: eip, name: line-plc, host: 192.0.2.1, manifest: eip.yaml }` + "\n"
	const extra = "TYPE Tank : STRUCT\n  Levels : ARRAY[1..3] OF INT;\n  SP : ARRAY[1..2] OF INT;\n  Far__Online : BOOL;\nEND_STRUCT; END_TYPE\n"
	for name, c := range map[string]struct{ drivers, wiring, program, sent string }{
		"members": {"  - { type: modbus }\n", pumpWiring + "instances:\n  - { name: P101, type: Pump, params: { endpoint: 192.0.2.1 } }\n",
			"P101.Cmd.Start := TRUE;", "P101.Cmd.Start"},
		"array elements, a member named like a companion": {"  - { type: modbus }\n", `wirings:
  - type: Tank
    sources: { io: { driver: modbus, endpoint: 192.0.2.1 } }
    members:
      Levels[1]: { from: io, table: holding, address: 1, format: int16 }
      Far__Online: { from: io, table: coil, address: 3 }
      SP[02]: { to: io, table: holding, address: 2, format: int16 }
instances: [{ name: T1, type: Tank }]
`, "T1.SP[2] := 7;", "T1.SP[2]"},
		"a fill": {plc, logixWiring, "", ""},
		"a member both ways inside a fill": {plc, `wirings:
  - type: Wrapped
    sources: { plc: { driver: line-plc } }
    fill: { from: plc, member: Plc, tag: M2Tag }
    members:
      Plc.SpeedSP: { both: plc }
instances: [{ name: W2, type: Wrapped }]
`, "", ""},
		"a struct both ways": {plc, `wirings:
  - type: Wrapped
    sources: { plc: { driver: line-plc } }
    fill: { from: plc, member: Plc, tag: M2Tag }
    members:
      Plc: { both: plc }
instances: [{ name: W2, type: Wrapped }]
`, "", ""},
	} {
		files := map[string]string{
			"nautilus.yaml": "tasks: [{ program: main.st }]\ndrivers:\n" + c.drivers + health + tags + c.wiring,
			"main.st":       "PROGRAM Main\nVAR n : INT; END_VAR\nn := n + 1;\n" + c.program + "\nEND_PROGRAM\n",
			"types.st":      pumpTypes + logixTypes + extra,
			"eip.yaml":      logixManifest,
		}
		for _, offline := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, offline=%v", name, offline), func(t *testing.T) {
				plain, err := Load(mapProject(files), "")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := runtime.New(plain.Runtime); err != nil {
					t.Fatalf("a plain run does not start it: %v", err)
				}
				proj, err := simLoad(t, files)
				if err != nil {
					t.Fatal(err)
				}
				if offline {
					if err := proj.SimDriversOffline(); err != nil {
						t.Fatal(err)
					}
				}
				rt, err := runtime.New(proj.Runtime)
				if err != nil {
					t.Fatal(err)
				}
				for range 3 {
					rt.Scan()
				}
				if in, _ := proj.wired.DriverKeys(); offline {
					for _, key := range in {
						if q := rt.Quality()[key]; q != nio.NotConnected {
							t.Errorf("%s is %s, from a device that was never reached", key, q)
						}
					}
				}
				multi := proj.Runtime.Driver.(*nio.Multi)
				if lost := multi.Unclaimed(); len(lost) > 0 {
					t.Errorf("sent to no driver: %v", lost)
				}
				if in, err := multi.ReadInputs(); err != nil || c.sent != "" && (in[c.sent] != nil) == offline {
					t.Errorf("the simulated device has %v (%v)", in, err)
				}
			})
		}
	}
}

// Which tags are the drivers' own, which rows there are, and what is said.
// Without the call nothing of it changes.
func TestSimDriversOffline(t *testing.T) {
	const field = `tasks: [{program: p.st}]
drivers:
  - {type: eip, name: plc, host: 192.0.2.77}
  - {type: siemens, name: cpu, host: 192.0.2.77}
  - {type: eip, name: line.plc, host: 192.0.2.77}
  - {type: runtime, name: health, tags: [{name: Faulting, task: main, status: faulting}]}
` + simTags + `  - {name: cpu__Run, role: input, type: BOOL}
  - {name: Other__Run, role: input, type: BOOL}
  - {name: line.plc__Online, role: input, type: BOOL, init: true}
  - {name: Area.Level, role: input, type: REAL, init: 1.0}
  - {name: Area.Pump, role: output, init: false}
  - {name: Faulting, role: input, type: BOOL}
`
	for name, c := range map[string]struct {
		manifest      string
		offline       bool
		quality, rows string
		replaced      string
		online        bool
	}{
		"online": {field, false, "", "", "drivers cpu siemens=simulated\ndrivers line.plc eip=simulated\ndrivers plc eip=simulated", true},
		"offline": {field, true, "Area.Level=notConnected Area.Pump=notConnected Level=notConnected Other__Run=notConnected Pump=notConnected",
			"ethernet-ip plc offline, siemens cpu offline, ethernet-ip line.plc offline", "drivers cpu siemens=offline\ndrivers line.plc eip=offline\ndrivers plc eip=offline", false},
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
			for _, tag := range []string{"plc__Online", "cpu__Run", "line.plc__Online"} {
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

// A simulated Sparkplug host's site reports what is written to it, and the
// flag is TRUE exactly while the report is Good, as with a real one; with the
// drivers offline nothing is reported.
func TestSimReportsWhatIsWritten(t *testing.T) {
	for name, more := range map[string]string{
		"alone":                "",
		"beside one that runs": "  - {type: runtime, name: health, tags: [{name: Faulting, task: main, status: faulting}]}\n",
	} {
		files := map[string]string{
			"p.st": `TYPE Motor : STRUCT Speed : REAL; Mode : INT; END_STRUCT; END_TYPE
PROGRAM P
VAR_EXTERNAL SP, SP__Reported : REAL; M, M__Reported : Motor; SP__ReportedGood, M__ReportedGood, Confirmed : BOOL; END_VAR
SP := SP + 1.0;
M.Mode := M.Mode + 1;
Confirmed := SP__ReportedGood AND M__ReportedGood;
END_PROGRAM
`,
			"nautilus.yaml": "tasks: [{program: p.st}]\ndrivers:\n  - {type: sparkplug-host, name: fleet}\n" + more + `tags:
  - {name: SP, role: output, init: 5.0}
  - {name: SP__Reported, role: input}
  - {name: SP__ReportedGood, role: input}
  - {name: M, role: output, type: Motor}
  - {name: M__Reported, role: input, type: Motor}
  - {name: M__ReportedGood, role: input}
  - {name: Confirmed, role: state, type: BOOL, init: false}
`,
		}
		if more != "" {
			files["nautilus.yaml"] += "  - {name: Faulting, role: input, type: BOOL}\n"
		}
		for _, offline := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, offline %v", name, offline), func(t *testing.T) {
				proj, err := simLoad(t, files)
				if err != nil {
					t.Fatal(err)
				}
				if offline {
					if err := proj.SimDriversOffline(); err != nil {
						t.Fatal(err)
					}
				}
				rt, err := runtime.New(proj.Runtime)
				if err != nil {
					t.Fatal(err)
				}
				before := proj.Runtime.Driver.(nio.QualityReporter).Quality()
				if before["SP__Reported"] != nio.NotConnected || before["M__Reported"] != nio.NotConnected {
					t.Errorf("before the first write: %v, want both reports not connected", before)
				}
				for scan := 1; scan <= 3; scan++ {
					rt.Scan()
					reported := scan > 1 && !offline
					sp, mode := 0.0, int64(0)
					if reported { // what the scan before wrote
						sp, mode = 5+float64(scan-1), int64(scan-1)
					}
					for tag, want := range map[string]any{
						"SP__Reported": sp, "M__Reported.Mode": mode,
						"SP__ReportedGood": reported, "M__ReportedGood": reported, "Confirmed": reported,
					} {
						if got, _ := rt.Tags().ReadPath(tag); got != want {
							t.Errorf("scan %d: %s = %v, want %v", scan, tag, got, want)
						}
					}
				}
				for _, tag := range []string{"SP", "M"} {
					want := nio.Good
					if offline {
						want = nio.NotConnected
					}
					if q := rt.Quality()[tag+"__Reported"]; q != want {
						t.Errorf("%s__Reported is %v, want %v", tag, q, want)
					}
					if q := rt.Quality()[tag+"__ReportedGood"]; q != nio.Good {
						t.Errorf("%s__ReportedGood is %v, want no verdict", tag, q)
					}
				}
			})
		}
	}
}

// Only a Sparkplug host has the companions: under another driver an input with
// such a name is an input like any, and holds its init.
func TestSimReportsOnlyForASparkplugHost(t *testing.T) {
	for typ, want := range map[string]any{"modbus": 42.0, "sparkplug-host": 6.0} {
		proj, err := simLoad(t, map[string]string{
			"p.st": "PROGRAM P\nVAR_EXTERNAL SP, SP__Reported : REAL; END_VAR\nSP := 6.0;\nEND_PROGRAM\n",
			"nautilus.yaml": "tasks: [{program: p.st}]\ndrivers:\n  - {type: eip, name: plc}\n  - {type: " + typ + ", name: fleet}\n" +
				"tags:\n  - {name: SP, role: output, init: 0.0}\n  - {name: SP__Reported, role: input, init: 42.0}\n",
		})
		if err != nil {
			t.Fatal(err)
		}
		rt, err := runtime.New(proj.Runtime)
		if err != nil {
			t.Fatal(err)
		}
		rt.Scan()
		rt.Scan()
		if got, _ := rt.Tags().ReadPath("SP__Reported"); got != want {
			t.Errorf("%s: SP__Reported = %v, want %v", typ, got, want)
		}
		if q := rt.Quality()["SP__Reported"]; q != nio.Good {
			t.Errorf("%s: SP__Reported is %v, want Good", typ, q)
		}
	}
}
