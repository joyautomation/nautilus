//go:build !js

package runtime

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// What a driver says about a member below a delivery key (#1458 slice 14):
// a Sparkplug host filling an instance from one Template metric knows each
// member's own quality from the edge's Quality property. A member reads the
// worse of its key's quality and its own (naut-lead's ruling, 11-30).
const subqLib = `
TYPE
  Status : STRUCT
    Code : INT;
    Note : INT;
  END_STRUCT;
  Skid : STRUCT
    Running : BOOL;
    St      : Status;
    Ok      : BOOL;
    Hours   : REAL;
  END_STRUCT;
END_TYPE
`

func subqRuntime(t *testing.T) (*Runtime, *instDriver) {
	t.Helper()
	d := &instDriver{}
	r, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL S1 : Skid; END_VAR\nEND_PROGRAM",
		Libraries: []string{subqLib},
		Driver:    d,
		Tags: []TagDef{InstanceTag("S1", "Skid", InstanceDef{Members: map[string]MemberDef{
			"Running": {Kind: MemberFrom},
			"St":      {Kind: MemberFrom}, // one key for the whole sub-struct
			"Ok":      {Kind: MemberExpr, Expr: "St.Code = 0"},
			"Hours":   {Kind: MemberMemory},
		}})},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, d
}

// deliverSkid hands every key a value and scans twice (the expression is
// computed on the scan after its inputs land).
func deliverSkid(t *testing.T, r *Runtime, d *instDriver) {
	t.Helper()
	st := ir.Zero(r.tags.types[ir.NameKey("S1")].Struct.Fields[1].Type)
	d.set("S1.Running", true)
	d.set("S1.St", st)
	r.Scan()
	r.Scan()
	if q := r.Quality(); len(q) != 0 {
		t.Fatalf("setup: a healthy instance reports %v", q)
	}
}

func (d *instDriver) say(q map[string]nio.Quality) {
	d.mu.Lock()
	d.q = q
	d.mu.Unlock()
}

// checkSkid compares every leaf, by each of the three ways to ask, with
// want (absent = Good), and the root.
func checkSkid(t *testing.T, label string, r *Runtime, want map[string]nio.Quality, root nio.Quality) {
	t.Helper()
	all := r.Quality()
	members := r.InstanceMemberQualities()["S1"]
	for _, leaf := range []string{"S1.Running", "S1.St.Code", "S1.St.Note", "S1.Ok", "S1.Hours"} {
		w, ok := want[leaf]
		if !ok {
			w = nio.Good
		}
		if q := r.TagQuality(leaf); q != w {
			t.Errorf("%s: TagQuality(%s) = %v, want %v", label, leaf, q, w)
		}
		if q, ok := members[leaf]; !ok && w != nio.Good || ok && q != w {
			t.Errorf("%s: InstanceMemberQualities %s = %v (listed %v), want %v", label, leaf, q, ok, w)
		}
	}
	// The map lists keys and what the driver said below them (in the
	// type's spelling); a leaf it is silent about is covered by its key.
	if w, ok := want["S1.St.Code"]; ok {
		if q := all["S1.St.Code"]; q != w {
			t.Errorf("%s: Quality()[S1.St.Code] = %v, want %v", label, all["S1.St.Code"], w)
		}
	}
	if q := r.TagQuality("S1"); q != root {
		t.Errorf("%s: TagQuality(S1) = %v, want %v", label, q, root)
	}
	if q := all["S1"]; q != root && !(root == nio.Good && q == nio.Good) {
		t.Errorf("%s: Quality()[S1] = %v, want %v", label, q, root)
	}
}

// A member's own Bad under a Good key reads Bad, its siblings stay Good,
// the root rolls it up, and an expression reading it is Bad too.
func TestASubMembersOwnBadSurvivesAGoodKey(t *testing.T) {
	r, d := subqRuntime(t)
	deliverSkid(t, r, d)
	d.say(map[string]nio.Quality{"S1.St.Code": nio.Bad})
	checkSkid(t, "own Bad", r, map[string]nio.Quality{
		"S1.St.Code": nio.Bad,
		"S1.Ok":      nio.Bad, // reads St.Code
	}, nio.Bad)
	if q := r.TagQuality("S1.St"); q != nio.Bad {
		t.Errorf("the struct holding it: TagQuality(S1.St) = %v, want Bad", q)
	}

	// Spelled another way (the driver's case), it is the same member.
	d.say(map[string]nio.Quality{"S1.st.CODE": nio.Stale})
	checkSkid(t, "other spelling", r, map[string]nio.Quality{
		"S1.St.Code": nio.Stale,
		"S1.Ok":      nio.Stale,
	}, nio.Stale)
	if _, ok := r.Quality()["S1.st.CODE"]; ok {
		t.Errorf("other spelling: Quality() keeps the driver's spelling beside the type's")
	}

	// A member no expression reads: the root rolls it up on its own, and
	// the leaf is listed.
	d.say(map[string]nio.Quality{"S1.St.Note": nio.Bad})
	checkSkid(t, "unread member", r, map[string]nio.Quality{
		"S1.St.Note": nio.Bad,
	}, nio.Bad)

	// A member's own NotConnected (never read, as the edge says it) under
	// a Good key is the worse of the two, NotConnected, not a roll-up's Bad;
	// the struct holding it, and the root, roll it up as Bad.
	d.say(map[string]nio.Quality{"S1.St.Code": nio.NotConnected})
	checkSkid(t, "own NotConnected", r, map[string]nio.Quality{
		"S1.St.Code": nio.NotConnected,
		"S1.Ok":      nio.NotConnected,
	}, nio.Bad)
	if q := r.TagQuality("S1.St"); q != nio.Bad {
		t.Errorf("own NotConnected: TagQuality(S1.St) = %v, want Bad", q)
	}

	// A key spelled another way is that key.
	d.say(map[string]nio.Quality{"S1.RUNNING": nio.Bad})
	checkSkid(t, "key spelled otherwise", r, map[string]nio.Quality{
		"S1.Running": nio.Bad,
	}, nio.Bad)

	// A path the type lacks, or below no key (memory), changes nothing.
	d.say(map[string]nio.Quality{"S1.St.Nope": nio.Bad, "S1.Hours": nio.Bad, "S1.Hours.X": nio.Bad})
	checkSkid(t, "no such member", r, nil, nio.Good)

	// The member's own word gone (the edge sent it without the property):
	// Good again.
	d.say(nil)
	checkSkid(t, "recovered", r, nil, nio.Good)
}

// A dark node (the driver's word on the root, or on the key) makes a
// member whose own last word was Good, or milder, read the key's state.
func TestADarkKeyOutranksASubMembersOwnWord(t *testing.T) {
	r, d := subqRuntime(t)
	deliverSkid(t, r, d)

	// The root said Stale (the node is dark): every delivered member is
	// Stale, one whose own word is the milder Substituted included, and a
	// key said Substituted too.
	d.say(map[string]nio.Quality{"S1": nio.Stale, "S1.St.Code": nio.Substituted, "S1.Running": nio.Substituted})
	checkSkid(t, "root dark", r, map[string]nio.Quality{
		"S1.Running": nio.Stale,
		"S1.St.Code": nio.Stale,
		"S1.St.Note": nio.Stale,
		"S1.Ok":      nio.Stale,
	}, nio.Stale)

	// The key said Stale itself: its members follow it, a worse own word
	// (Bad) still stands.
	d.say(map[string]nio.Quality{"S1.St": nio.Stale, "S1.St.Code": nio.Bad, "S1.St.Note": nio.Substituted})
	if q := r.Quality()["S1.St.Note"]; q != nio.Stale {
		t.Errorf("key dark: Quality()[S1.St.Note] (said Substituted) = %v, want the key's Stale", q)
	}
	checkSkid(t, "key dark", r, map[string]nio.Quality{
		"S1.St.Code": nio.Bad,
		"S1.St.Note": nio.Stale,
		"S1.Ok":      nio.Bad,
	}, nio.Bad)
}

// A key covered by a refused whole delivery (#1535) is Bad, and so is
// every member below it whatever its own word.
func TestARefusedDeliveryOutranksASubMembersOwnWord(t *testing.T) {
	r, d := subqRuntime(t)
	deliverSkid(t, r, d)
	d.mu.Lock()
	delete(d.in, "S1.St")
	delete(d.in, "S1.Running")
	d.mu.Unlock()
	d.set("S1", ir.IntVal(7)) // not a Skid: refused for its shape
	d.say(map[string]nio.Quality{"S1.St.Code": nio.Substituted})
	r.Scan()
	checkSkid(t, "refused", r, map[string]nio.Quality{
		"S1.Running": nio.Bad,
		"S1.St.Code": nio.Bad,
		"S1.St.Note": nio.Bad,
		"S1.Ok":      nio.Bad,
	}, nio.Bad)
}

// A member said Substituted (the edge sent Uncertain) reads Substituted,
// and so does an expression over it.
func TestASubMembersSubstitutedReadsSubstituted(t *testing.T) {
	r, d := subqRuntime(t)
	deliverSkid(t, r, d)
	d.say(map[string]nio.Quality{"S1.St.Code": nio.Substituted})
	checkSkid(t, "leader", r, map[string]nio.Quality{
		"S1.St.Code": nio.Substituted,
		"S1.Ok":      nio.Substituted,
	}, nio.Substituted)
}

// An expression in another instance reading this one's members agrees
// across Quality, TagQuality and InstanceMemberQualities: the Quality map's
// roll of the instance it reads is the one it listed, never one rolled
// again over the map's own verdicts (Fable's review of #1542). A key said
// in another spelling is listed once, in the type's.
func TestAnExpressionReadingAnotherInstanceAgrees(t *testing.T) {
	d := &instDriver{}
	r, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL S1 : Skid; W1 : Watch; END_VAR\nEND_PROGRAM",
		Libraries: []string{subqLib + "\nTYPE Watch : STRUCT Ok : BOOL; END_STRUCT; END_TYPE\n"},
		Driver:    d,
		Tags: []TagDef{
			InstanceTag("S1", "Skid", InstanceDef{Members: map[string]MemberDef{
				"Running": {Kind: MemberFrom},
				"St":      {Kind: MemberFrom},
			}}),
			InstanceTag("W1", "Watch", InstanceDef{Members: map[string]MemberDef{
				"Ok": {Kind: MemberExpr, Expr: "S1.St.Code = 0"},
			}}),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	deliverSkid(t, r, d)
	for _, said := range []map[string]nio.Quality{
		{"S1.Running": nio.Bad, "S1.St": nio.Stale},
		{"S1.RUNNING": nio.Bad},
		{"S1.st.code": nio.Stale, "S1.Running": nio.Bad},
	} {
		d.say(said)
		all := r.Quality()
		for _, p := range []string{"W1.Ok", "W1", "S1"} {
			q, ok := all[p]
			if !ok {
				q = nio.Good
			}
			if tq := r.TagQuality(p); q != tq {
				t.Errorf("said %v: Quality()[%s] = %v, TagQuality says %v", said, p, q, tq)
			}
		}
		if q := r.InstanceMemberQualities()["W1"]["W1.Ok"]; q != r.TagQuality("W1.Ok") {
			t.Errorf("said %v: InstanceMemberQualities W1.Ok = %v, TagQuality says %v", said, q, r.TagQuality("W1.Ok"))
		}
		if _, listed := all["S1.RUNNING"]; listed {
			t.Errorf("said %v: the driver's spelling of a key is listed beside the type's", said)
		}
	}
}
