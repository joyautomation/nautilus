//go:build !js

package project

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/joyautomation/nautilus/eip/logixserver"
	"github.com/joyautomation/nautilus/runtime"
)

// EtherNet/IP fill and both: end to end (#1458 slice 12), through the real
// eip driver against an emulated Logix controller: a fill reads the peer's
// UDT whole into an extended type and into a wrapped member, a both: member
// the program assigns reaches the controller's member and shows once the
// controller shows it, a both: with a write: address of its own writes there
// and reads its read-back, and the extension's memory is never touched.

func startLogix(t *testing.T) (addr string, store *logixserver.TagStore) {
	t.Helper()
	spec := &logixserver.TagSurfaceSpec{
		ControllerName: "Line",
		Templates: []logixserver.TemplateSpec{{Name: "Motor_UDT", Members: []logixserver.MemberSpec{
			{Name: "Speed", Datatype: "REAL"},
			{Name: "Running", Datatype: "BOOL"},
			{Name: "SpeedSP", Datatype: "REAL"},
		}}},
		Symbols: []logixserver.SymbolSpec{
			{Name: "M1Tag", Datatype: "Motor_UDT"},
			{Name: "M2Tag", Datatype: "Motor_UDT"},
			{Name: "Drive_SpeedSP", Datatype: "REAL"},
			{Name: "Drive_SpeedFb", Datatype: "REAL"},
		},
		Tags: []logixserver.TagSpec{
			{Path: "M1Tag.Speed", Datatype: "REAL"}, {Path: "M1Tag.Running", Datatype: "BOOL"}, {Path: "M1Tag.SpeedSP", Datatype: "REAL"},
			{Path: "M2Tag.Speed", Datatype: "REAL"}, {Path: "M2Tag.Running", Datatype: "BOOL"}, {Path: "M2Tag.SpeedSP", Datatype: "REAL"},
			{Path: "Drive_SpeedSP", Datatype: "REAL"}, {Path: "Drive_SpeedFb", Datatype: "REAL"},
		},
	}
	schema, tags, name, err := logixserver.CompileSurface(spec)
	if err != nil {
		t.Fatal(err)
	}
	store = logixserver.NewTagStore()
	for _, tc := range tags {
		store.Set(tc.Path, tc.LeafType, tc.Default)
	}
	srv := logixserver.NewServer(store, schema, name, "127.0.0.1:0", nil)
	if err := srv.Listen(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); srv.Stop() })
	go func() { _ = srv.Run(ctx) }()
	return srv.Addr(), store
}

const logixTypes = `TYPE Motor_UDT : STRUCT
  Speed   : REAL;
  Running : BOOL;
  SpeedSP : REAL;
END_STRUCT; END_TYPE
TYPE Motor : STRUCT EXTENDS Motor_UDT
  Hours   : REAL;
  Refused : BOOL;
END_STRUCT; END_TYPE
TYPE Wrapped : STRUCT
  Plc  : Motor_UDT;
  Note : INT;
END_STRUCT; END_TYPE
TYPE Drive : STRUCT
  SpeedSP : REAL;
END_STRUCT; END_TYPE
`

const logixManifest = `types:
  - name: Motor_UDT
    fields:
      - { name: Speed, type: REAL }
      - { name: Running, type: BOOL }
      - { name: SpeedSP, type: REAL }
tags: []
`

func eipProject(addr, wiring, program string) fstest.MapFS {
	return fstest.MapFS{
		"nautilus.yaml": {Data: []byte(`name: e
tasks: [{ program: main.st, scan: 20ms }]
drivers: [{ type: eip, name: line-plc, host: "` + addr + `", manifest: eip.yaml, scan-rate: 20ms }]
tags:
  - { name: Want, role: setpoint, type: REAL, init: 0.0 }
` + wiring)},
		"main.st":  {Data: []byte(program)},
		"types.st": {Data: []byte(logixTypes)},
		"eip.yaml": {Data: []byte(logixManifest)},
	}
}

const logixWiring = `wirings:
  - type: Motor
    params: { tag: null }
    sources: { plc: { driver: line-plc } }
    fill: { from: plc, tag: "{tag}" }
    members:
      SpeedSP: { both: plc }
      Refused: { expr: "NOT ACCEPTED(SpeedSP)" }
  - type: Wrapped
    params: { tag: null }
    sources: { plc: { driver: line-plc } }
    fill: { from: plc, member: Plc, tag: "{tag}" }
  - type: Drive
    sources: { plc: { driver: line-plc } }
    members:
      SpeedSP: { both: plc, read: Drive_SpeedFb, write: Drive_SpeedSP }
instances:
  - { name: M1, type: Motor, params: { tag: M1Tag } }
  - { name: W2, type: Wrapped, params: { tag: M2Tag } }
  - { name: D1, type: Drive }
`

func TestEIPFillAndBothEndToEnd(t *testing.T) {
	addr, store := startLogix(t)
	store.UpdateValue("M1Tag.Speed", float32(12.5))
	store.UpdateValue("M1Tag.Running", true)
	store.UpdateValue("M1Tag.SpeedSP", float32(30))
	store.UpdateValue("M2Tag.Speed", float32(7))
	store.UpdateValue("Drive_SpeedFb", float32(5))

	proj, err := Load(eipProject(addr, logixWiring, `PROGRAM Main
IF Want > 0.0 THEN M1.SpeedSP := Want; D1.SpeedSP := Want; END_IF;
END_PROGRAM
`), "")
	if err != nil {
		t.Fatal(err)
	}
	rt := startWired(t, proj)
	if err := rt.Tags().Write([]runtime.WriteOp{{Path: "M1.Hours", Value: 3.0}}); err[0] != nil {
		t.Fatal(err[0])
	}

	eventually(t, "the fills read the controller", func() bool {
		s, _ := rt.Tags().ReadPath("M1.Speed")
		r, _ := rt.Tags().ReadPath("M1.Running")
		sp, _ := rt.Tags().ReadPath("M1.SpeedSP")
		w, _ := rt.Tags().ReadPath("W2.Plc.Speed")
		d, _ := rt.Tags().ReadPath("D1.SpeedSP")
		return s == 12.5 && r == true && sp == 30.0 && w == 7.0 && d == 5.0
	})
	if h, _ := rt.Tags().ReadPath("M1.Hours"); h != 3.0 {
		t.Errorf("the fill touched the extension's memory: M1.Hours = %v", h)
	}
	on, _ := rt.Tags().ReadPath("line_plc__Online")
	if on != true {
		t.Errorf("line_plc__Online = %v", on)
	}

	if err := rt.Tags().Write([]runtime.WriteOp{{Path: "Want", Value: 45.0}}); err[0] != nil {
		t.Fatal(err[0])
	}
	eventually(t, "the both: member reaches the controller's member", func() bool {
		_, v, _ := store.Resolve("M1Tag.SpeedSP")
		return fmt.Sprint(v) == "45"
	})
	eventually(t, "the split both: member writes its write: tag", func() bool {
		_, v, _ := store.Resolve("Drive_SpeedSP")
		return fmt.Sprint(v) == "45"
	})
	if _, v, _ := store.Resolve("Drive_SpeedFb"); fmt.Sprint(v) != "5" {
		t.Errorf("the read-back tag was written: %v", v)
	}
	eventually(t, "M1.SpeedSP shows the controller's 45, accepted", func() bool {
		sp, _ := rt.Tags().ReadPath("M1.SpeedSP")
		ref, _ := rt.Tags().ReadPath("M1.Refused")
		return sp == 45.0 && ref == false
	})
	// Another client of the controller moves the member to 30: the program,
	// which still assigns 45, commands it again (the two writers take
	// turns), and the driver sends the same value again rather than taking
	// it for what it last wrote.
	// (The member shows 45 while in flight too: let the 20 ms polls read
	// the controller's 45 first, so the write is accepted, not still in
	// flight when the other client moves it; a move the runtime never saw
	// the write land before is a refusal, by design.)
	time.Sleep(300 * time.Millisecond)
	store.UpdateValue("M1Tag.SpeedSP", float32(30))
	eventually(t, "the program's 45 goes out again after the controller moved off it", func() bool {
		_, v, _ := store.Resolve("M1Tag.SpeedSP")
		ref, _ := rt.Tags().ReadPath("M1.Refused")
		return fmt.Sprint(v) == "45" && ref == false
	})
	// D1's read-back (Drive_SpeedFb) never shows 45: refused once its bound
	// (the 1 s floor over three 20 ms polls) has passed; it shows the
	// read-back. When the controller's logic makes the read-back follow,
	// the late accept takes it.
	eventually(t, "D1.SpeedSP shows its read-back, refused", func() bool {
		d, _ := rt.Tags().ReadPath("D1.SpeedSP")
		return d == 5.0
	})
	store.UpdateValue("Drive_SpeedFb", float32(45))
	eventually(t, "D1.SpeedSP accepted late", func() bool {
		d, _ := rt.Tags().ReadPath("D1.SpeedSP")
		return d == 45.0
	})
}

// What slice 12 refuses at load, each naming its fix.
func TestEIPWiringRefusals(t *testing.T) {
	addr := "127.0.0.1:1"
	for name, c := range map[string]struct{ wiring, want string }{
		"host on a source":  {strings.Replace(logixWiring, "sources: { plc: { driver: line-plc } }\n    fill: { from: plc, member: Plc", "sources: { plc: { driver: line-plc, host: 10.0.0.9 } }\n    fill: { from: plc, member: Plc", 1), "a controller of each instance's own"},
		"address in a fill": {strings.Replace(logixWiring, "SpeedSP: { both: plc }", "SpeedSP: { both: plc, tag: X }", 1), "its address is the fill's tag and its member path"},
		"to: in a fill":     {strings.Replace(logixWiring, "SpeedSP: { both: plc }", "SpeedSP: { to: plc }", 1), "a member the peer fills is from:"},
		"no extend":         {strings.Replace(logixWiring, "  - type: Wrapped\n    params: { tag: null }\n    sources: { plc: { driver: line-plc } }\n    fill: { from: plc, member: Plc, tag: \"{tag}\" }", "  - type: Wrapped\n    params: { tag: null }\n    sources: { plc: { driver: line-plc } }\n    fill: { from: plc, tag: \"{tag}\" }", 1), "must extend the peer's type"},
		"no such eip entry": {strings.Replace(logixWiring, "  - type: Drive\n    sources: { plc: { driver: line-plc } }", "  - type: Drive\n    sources: { plc: { driver: other-plc } }", 1), "other-plc"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Load(eipProject(addr, c.wiring, "PROGRAM Main\nEND_PROGRAM\n"), "")
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("Load = %v, want %q", err, c.want)
			}
		})
	}
}

// A both: member's bound is three polls of the class it is read in (the
// fill's, for a member the fill brings), and its re-arm companion is its
// controller's.
func TestEIPBothBound(t *testing.T) {
	for name, c := range map[string]struct {
		driver string
		want   time.Duration
	}{
		"scan-rate":     {"scan-rate: 500ms", 1500 * time.Millisecond},
		"default":       {"", 750 * time.Millisecond},
		"tag-classes":   {"scan-rate: 500ms, scan-classes: { slow: 2s }, tag-classes: { slow: [M1Tag] }", 6 * time.Second},
		"default class": {"scan-rate: 500ms, scan-classes: { default: 2s }", 6 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			fs := eipProject("127.0.0.1:1", logixWiring, "PROGRAM Main\nEND_PROGRAM\n")
			y := strings.Replace(string(fs["nautilus.yaml"].Data), "scan-rate: 20ms", c.driver, 1)
			y = strings.Replace(y, ", }]", " }]", 1)
			fs["nautilus.yaml"] = &fstest.MapFile{Data: []byte(y)}
			proj, err := Load(fs, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, d := range proj.Runtime.Tags {
				if d.Name != "M1" {
					continue
				}
				md := d.Instance.Members["SpeedSP"]
				if md.AcceptWithin != c.want || md.Online != "line_plc__Online" {
					t.Errorf("SpeedSP: AcceptWithin %v Online %q, want %v line_plc__Online", md.AcceptWithin, md.Online, c.want)
				}
				return
			}
			t.Fatal("no instance M1")
		})
	}
}
