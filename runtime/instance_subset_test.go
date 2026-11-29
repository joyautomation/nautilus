package runtime

import (
	"strings"
	"testing"
	"time"
)

// subsetRig is a tank on three connections (a, b, c) with T1__Online over
// all three and the subset companion T1_a_b__Online over a and b.
func subsetRig(t *testing.T, opt func(*Options)) (*Runtime, *instDriver) {
	t.Helper()
	def := tankDef()
	def.Online, def.OnlineOf = "T1__Online", []string{"T1_a__Online", "T1_b__Online", "T1_c__Online"}
	def.Subsets = []OnlineSubset{{Name: "T1_a_b__Online", Of: []string{"T1_a__Online", "T1_b__Online"}}}
	r, d := newTankRuntime(t, func(o *Options) {
		o.Tags = []TagDef{
			InstanceTag("T1", "Tank", def),
			Typed("T1_a__Online", RoleInput, "BOOL", Comms()),
			Typed("T1_b__Online", RoleInput, "BOOL", Comms()),
			Typed("T1_c__Online", RoleInput, "BOOL", Comms()),
			Typed("T1__Online", RoleInput, "BOOL"),
			Typed("T1_a_b__Online", RoleInput, "BOOL"),
		}
		if opt != nil {
			opt(o)
		}
	})
	return r, d
}

// #1458 slice 9d: a subset companion is the AND of its own connections only:
// seeded FALSE, TRUE while a and b answer whatever c does, FALSE when one of
// them stops, FALSE through a failed read, refused to an outside write and a
// substitute, and reported by Instances.
func TestInstanceSubsetCompanion(t *testing.T) {
	r, d := subsetRig(t, func(o *Options) { o.Substitutable = []string{"T1_a_b__Online"} })
	if v, err := r.Tags().ReadGlobal("T1_a_b__Online"); err != nil || v.B {
		t.Fatalf("before any scan T1_a_b__Online = %v, %v; want a seeded FALSE", v, err)
	}
	sub := func() bool { t.Helper(); r.Scan(); return r.Tags().Bool("T1_a_b__Online") }
	d.set("T1_a__Online", true)
	d.set("T1_b__Online", true)
	d.set("T1_c__Online", false)
	if !sub() {
		t.Error("FALSE with a and b answering (c down is none of its business)")
	}
	if r.Tags().Bool("T1__Online") {
		t.Error("T1__Online TRUE with c down")
	}
	d.set("T1_b__Online", false)
	if sub() {
		t.Error("TRUE with b down")
	}
	d.set("T1_b__Online", true)
	if !sub() {
		t.Fatal("not TRUE again")
	}
	d.mu.Lock()
	d.fail = true
	d.mu.Unlock()
	if sub() {
		t.Error("a stale TRUE held through a failed read")
	}
	d.mu.Lock()
	d.fail = false
	d.mu.Unlock()

	if err := r.Tags().Write([]WriteOp{{Path: "T1_a_b__Online", Value: true}})[0]; err == nil {
		t.Error("an outside write to the subset companion was taken")
	}
	if _, err := r.Substitute("T1_a_b__Online", SubstituteRequest{Value: true, For: time.Minute, By: "test"}); err == nil || !strings.Contains(err.Error(), "computed by the runtime") {
		t.Errorf("Substitute = %v, want it refused", err)
	}
	got := r.Instances()["T1"].Subsets
	if len(got) != 1 || got[0].Name != "T1_a_b__Online" || len(got[0].Of) != 2 {
		t.Fatalf("Instances subsets = %+v", got)
	}
	got[0].Of[0] = "X"
	if r.Instances()["T1"].Subsets[0].Of[0] != "T1_a__Online" {
		t.Error("Instances handed out its own subset slice")
	}
}

// A subset must sit beside a combined companion, be named, read at least
// two but not all of its OnlineOf, read only those, and be declared like
// the combined companion (an input BOOL with no init); two subsets of one
// name are refused.
func TestInstanceSubsetRefusals(t *testing.T) {
	of := []string{"A", "B", "C"}
	inst := func(online string, subs ...OnlineSubset) TagDef {
		def := tankDef()
		def.Online = online
		if online != "" {
			def.OnlineOf = of
		}
		def.Subsets = subs
		return InstanceTag("T1", "Tank", def)
	}
	conns := []TagDef{Typed("A", RoleInput, "BOOL", Comms()), Typed("B", RoleInput, "BOOL", Comms()), Typed("C", RoleInput, "BOOL", Comms()), Typed("T1__Online", RoleInput, "BOOL")}
	ab := OnlineSubset{Name: "AB", Of: []string{"A", "B"}}
	with := func(extra ...TagDef) []TagDef { return append(append([]TagDef(nil), conns...), extra...) }
	for name, tc := range map[string]struct {
		tags []TagDef
		want string
	}{
		"no combined companion": {with(inst("", ab), Typed("AB", RoleInput, "BOOL")), "beside no combined companion"},
		"one connection":        {with(inst("T1__Online", OnlineSubset{Name: "AB", Of: []string{"A"}}), Typed("AB", RoleInput, "BOOL")), "reads at least two, but not all"},
		"all connections":       {with(inst("T1__Online", OnlineSubset{Name: "AB", Of: of}), Typed("AB", RoleInput, "BOOL")), "reads at least two, but not all"},
		"no name":               {with(inst("T1__Online", OnlineSubset{Of: []string{"A", "B"}})), "is named"},
		"not of OnlineOf":       {with(inst("T1__Online", OnlineSubset{Name: "AB", Of: []string{"A", "X"}}), Typed("AB", RoleInput, "BOOL"), Typed("X", RoleInput, "BOOL", Comms())), "reads X, which is none of its OnlineOf"},
		"undeclared":            {with(inst("T1__Online", ab)), "its combined companion is no declared tag"},
		"not a BOOL input":      {with(inst("T1__Online", ab), Typed("AB", RoleState, "BOOL")), "is not an input of type BOOL"},
		"an init":               {with(inst("T1__Online", ab), Typed("AB", RoleInput, "BOOL", Init(false))), "has an init"},
		"twice":                 {with(inst("T1__Online", ab, ab), Typed("AB", RoleInput, "BOOL")), "both name AB"},
		"named like Online":     {with(inst("T1__Online", OnlineSubset{Name: "T1__Online", Of: []string{"A", "B"}})), "both name T1__Online"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := New(Options{
				Program:   "PROGRAM Main\nVAR_EXTERNAL T1 : Tank; END_VAR\nEND_PROGRAM",
				Libraries: []string{tankLib}, Driver: &instDriver{},
				Tags: tc.tags,
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New = %v, want it to say %q", err, tc.want)
			}
		})
	}
}
