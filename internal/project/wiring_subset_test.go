package project

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
	"github.com/joyautomation/nautilus/runtime"
	"github.com/joyautomation/nautilus/wirebind"
	"github.com/joyautomation/nautilus/wiring"
)

const subsetTypes = `TYPE Rig : STRUCT
  FaultA : BOOL;
  FaultB : BOOL;
  FaultC : BOOL;
  AorB   : BOOL;
  BorC   : BOOL;
  Quiet  : BOOL;
END_STRUCT; END_TYPE
`

const subsetWiring = `name: w
tasks: [{ program: main.st }]
wirings:
  - type: Rig
    params: { a: null, b: null, c: null }
    sources:
      a: { driver: modbus, endpoint: "{a}" }
      b: { driver: modbus, endpoint: "{b}" }
      c: { driver: modbus, endpoint: "{c}" }
    members:
      FaultA: { from: a, table: coil, address: 0 }
      FaultB: { from: b, table: coil, address: 0 }
      FaultC: { from: c, table: coil, address: 0 }
      AorB:   { expr: "FaultA OR FaultB" }
      BorC:   { expr: "FaultB OR FaultC" }
      Quiet:  { expr: "FaultA AND FaultC" }
    alarms:
      - { member: AorB }
      - { member: BorC }
instances:
  - { name: R1, type: Rig, params: { a: 192.0.2.1, b: 192.0.2.2, c: 192.0.2.3 } }
alarms: {}
`

func loadSubsetProject(t *testing.T, manifest string) (*Project, error) {
	t.Helper()
	return Load(fstest.MapFS{
		"nautilus.yaml": {Data: []byte(manifest)},
		"main.st":       {Data: []byte("PROGRAM Main\nEND_PROGRAM\n")},
		"types.st":      {Data: []byte(subsetTypes)},
	}, "")
}

// #1458 slice 9d: an alarmed expression over two of an instance's three
// connections is held off by a subset companion over just those two
// (R1_a_b__Online), so the third going down leaves it standing, while one
// of its own going down holds it off. The subset companion is declared
// only for an alarm that needs it (Quiet, unalarmed, gets none), is an
// input BOOL the runtime computes, and is refused to an outside write.
func TestAlarmedExprOverSomeConnectionsIsHeldOffByThoseAlone(t *testing.T) {
	proj, err := loadSubsetProject(t, subsetWiring)
	if err != nil {
		t.Fatal(err)
	}
	rt0, err := runtime.New(proj.Runtime)
	if err != nil {
		t.Fatal(err)
	}
	defs, err := proj.AlarmDefs(rt0)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"R1.AorB": "R1_a_b__Online", "R1.BorC": "R1_b_c__Online"}
	for _, d := range defs {
		if w, ok := want[d.ID]; ok && d.Enable != w {
			t.Errorf("%s enable %q, want %q", d.ID, d.Enable, w)
		}
	}
	declared := map[string]runtime.TagDef{}
	for _, td := range proj.Runtime.Tags {
		declared[td.Name] = td
	}
	for _, name := range []string{"R1_a_b__Online", "R1_b_c__Online"} {
		if tc, ok := declared[name]; !ok || tc.Role != runtime.RoleInput || !strings.EqualFold(tc.Type, "BOOL") {
			t.Errorf("%s declared %+v (%v), want an input BOOL", name, tc, ok)
		}
	}
	if _, ok := declared["R1_a_c__Online"]; ok {
		t.Error("R1_a_c__Online is declared, yet no alarm reads a and c (Quiet is not alarmed)")
	}
	if inst := rt0.Instances()["R1"]; len(inst.Subsets) != 2 {
		t.Errorf("R1's subsets %+v, want a_b and b_c", inst.Subsets)
	}
	if err := rt0.Tags().Write([]runtime.WriteOp{{Path: "R1_a_b__Online", Value: true}})[0]; err == nil {
		t.Error("an outside write to the subset companion R1_a_b__Online was taken")
	}

	drv := stubFor(t, proj, nil)
	for _, s := range []string{"a", "b", "c"} {
		drv.set("R1_"+s+"__Online", true)
	}
	drv.set("R1.FaultA", true)
	drv.set("R1.FaultB", false)
	drv.set("R1.FaultC", true)
	r := rig(t, proj, drv)
	r.step(3)
	r.want("all answering", []string{"R1.AorB", "R1.BorC"}, nil)
	if !r.rt.Tags().Bool("R1_a_b__Online") {
		t.Error("R1_a_b__Online FALSE with a and b answering")
	}

	drv.set("R1_c__Online", false)
	r.step(2)
	r.want("c down", []string{"R1.AorB"}, []string{"R1.BorC"})
	if !r.rt.Tags().Bool("R1_a_b__Online") || r.rt.Tags().Bool("R1__Online") {
		t.Errorf("c down: R1_a_b__Online %v (want TRUE), R1__Online %v (want FALSE)", r.rt.Tags().Bool("R1_a_b__Online"), r.rt.Tags().Bool("R1__Online"))
	}

	drv.set("R1_c__Online", true)
	drv.set("R1_a__Online", false)
	r.step(2)
	r.want("a down", []string{"R1.BorC"}, []string{"R1.AorB"})
	if r.rt.Tags().Bool("R1_a_b__Online") {
		t.Error("R1_a_b__Online TRUE with a down")
	}
}

// A source named like two others joined collides with their subset
// companion: an error naming it, and the fix.
func TestSubsetCompanionNameCollision(t *testing.T) {
	m := strings.NewReplacer(
		`c: { driver: modbus, endpoint: "{c}" }`, `a_b: { driver: modbus, endpoint: "{c}" }`,
		`FaultC: { from: c,`, `FaultC: { from: a_b,`,
	).Replace(subsetWiring)
	_, err := loadSubsetProject(t, m)
	if err == nil || !strings.Contains(err.Error(), "R1_a_b__Online") || !strings.Contains(err.Error(), "rename a source") {
		t.Fatalf("load = %v, want the collision on R1_a_b__Online and its fix", err)
	}
}

// The subset companion is named by its sources, sorted, whatever its
// connections' companions are called (a shared session's is its driver's).
func TestSubsetCompanionIsNamedBySortedSources(t *testing.T) {
	set := &wirebind.Set{Instances: []*wirebind.Instance{{
		Name: "I", Type: "Skid",
		Conns: []wirebind.Conn{{Source: "z", ID: "I_z"}, {Source: "a", Shared: true, Driver: "q"}, {Source: "m", ID: "I_m"}},
		Members: []wirebind.Member{
			{Path: "FaultA", Kind: wiring.From, Source: "z"},
			{Path: "FaultB", Kind: wiring.From, Source: "a"},
			{Path: "Either", Kind: wiring.Expr, Expr: "FaultA OR FaultB"},
		},
		Alarms: []wirebind.Alarm{{Member: "Either"}},
	}}}
	comp := func(c wirebind.Conn) string {
		if c.Shared {
			return c.Driver + "__Online"
		}
		return c.Online()
	}
	prog, _ := st.Parse(alarmTypes + "PROGRAM p\nEND_PROGRAM\n")
	types, _ := st.Types(prog)
	en, subs, err := memberEnablesSubsets(set, types, nil, comp)
	if err != nil {
		t.Fatal(err)
	}
	if got := en[ir.NameKey("I.Either")]; got != "I_a_z__Online" {
		t.Errorf("I.Either enable %q, want I_a_z__Online (sources a and z, sorted)", got)
	}
	if len(subs["I"]) != 1 || subs["I"][0].Name != "I_a_z__Online" {
		t.Errorf("subsets %+v", subs)
	}
}
