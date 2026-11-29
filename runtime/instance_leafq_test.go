//go:build !js

package runtime

import (
	"strconv"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// InstanceMemberQualities is TagQuality for every leaf at once (#1458 slice
// 13b): a leaf under a key that covers a sub-struct, an array whose element
// is a key, an expression over a stale member, a substitute.
const leafqLib = `
TYPE
  Status : STRUCT
    Code : INT;
    Note : INT;
  END_STRUCT;
  Pump : STRUCT
    Running : BOOL;
    Fault   : BOOL;
    Healthy : BOOL;
    Hours   : REAL;
    Levels  : ARRAY[1..3] OF REAL;
    St      : Status;
  END_STRUCT;
END_TYPE
`

func leafqRuntime(t *testing.T) (*Runtime, *instDriver) {
	t.Helper()
	d := &instDriver{}
	r, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL P101 : Pump; END_VAR\nEND_PROGRAM",
		Libraries: []string{leafqLib},
		Driver:    d,
		Tags: []TagDef{InstanceTag("P101", "Pump", InstanceDef{Members: map[string]MemberDef{
			"Running":   {Kind: MemberFrom},
			"Fault":     {Kind: MemberFrom},
			"Healthy":   {Kind: MemberExpr, Expr: "Running AND NOT Fault"},
			"Hours":     {Kind: MemberMemory},
			"Levels[2]": {Kind: MemberFrom},
			"St":        {Kind: MemberFrom}, // one key for the whole sub-struct
		}})},
		Substitutable: []string{"P101"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r, d
}

var leafqLeaves = []string{"P101.Running", "P101.Fault", "P101.Healthy", "P101.Hours", "P101.Levels", "P101.St.Code", "P101.St.Note"}

// agree checks every leaf's InstanceMemberQualities against TagQuality and
// against want (absent = Good).
func agree(t *testing.T, label string, r *Runtime, want map[string]nio.Quality) {
	t.Helper()
	got := r.InstanceMemberQualities()["P101"]
	for _, leaf := range leafqLeaves {
		g, ok := got[leaf]
		if !ok {
			g = nio.Good
		}
		if ok && g == nio.Good {
			t.Errorf("%s: %s listed Good; only non-Good leaves are", label, leaf)
		}
		if tq := r.TagQuality(leaf); g != tq {
			t.Errorf("%s: %s = %v, TagQuality says %v", label, leaf, g, tq)
		}
		w, ok := want[leaf]
		if !ok {
			w = nio.Good
		}
		if g != w {
			t.Errorf("%s: %s = %v, want %v", label, leaf, g, w)
		}
	}
	for path := range got {
		found := false
		for _, leaf := range leafqLeaves {
			found = found || path == leaf
		}
		if !found {
			t.Errorf("%s: %s listed, but it is no leaf", label, path)
		}
	}
}

func leafqStatus(t *testing.T, r *Runtime) ir.Value {
	t.Helper()
	typ := r.tags.types[ir.NameKey("P101")]
	st := ir.Zero(typ.Struct.Fields[5].Type)
	st.Fld[0] = ir.IntVal(3)
	return st
}

func TestInstanceMemberQualitiesIsTagQualityPerLeaf(t *testing.T) {
	r, d := leafqRuntime(t)
	r.Scan()
	agree(t, "never delivered", r, map[string]nio.Quality{
		"P101.Running": nio.NotConnected, "P101.Fault": nio.NotConnected,
		"P101.Levels": nio.NotConnected, "P101.St.Code": nio.NotConnected, "P101.St.Note": nio.NotConnected,
		"P101.Healthy": r.TagQuality("P101.Healthy"), // over two NotConnected members
	})
	if q := r.TagQuality("P101.Healthy"); q == nio.Good {
		t.Fatalf("setup: an expression over undelivered members reads Good")
	}

	d.set("P101.Running", true)
	d.set("P101.Fault", false)
	d.set("P101.Levels[2]", 2.5)
	d.set("P101.St", leafqStatus(t, r))
	r.Scan()
	r.Scan()
	if got := r.InstanceMemberQualities(); got != nil {
		t.Fatalf("a healthy instance reports %v, want nil", got)
	}

	// The sub-struct's key goes Stale: both its leaves do. An array
	// element's key goes Bad: the array leaf does. Running goes Stale: the
	// expression over it follows.
	d.setQ("P101.St", nio.Stale)
	d.setQ("P101.Levels[2]", nio.Bad)
	d.setQ("P101.Running", nio.Stale)
	agree(t, "keys above and below the leaves", r, map[string]nio.Quality{
		"P101.St.Code": nio.Stale, "P101.St.Note": nio.Stale,
		"P101.Levels": nio.Bad, "P101.Running": nio.Stale,
		"P101.Healthy": r.TagQuality("P101.Healthy"),
	})
	if q := r.TagQuality("P101.Healthy"); q == nio.Good {
		t.Errorf("an expression over a stale member reads Good")
	}

	// A substitute on a healthy member: Substituted, the only one.
	d.setQ("P101.St", nio.Good)
	d.setQ("P101.Levels[2]", nio.Good)
	d.setQ("P101.Running", nio.Good)
	subFor(t, r, "P101.Fault", true, time.Hour, false)
	r.Scan()
	agree(t, "substituted", r, map[string]nio.Quality{
		"P101.Fault": nio.Substituted, "P101.Healthy": r.TagQuality("P101.Healthy"),
	})
	if got := r.InstanceMemberQualities()["P101"]["P101.Fault"]; got != nio.Substituted {
		t.Errorf("P101.Fault = %v, want Substituted", got)
	}
}

// The cost a healthy plant pays per publish tick: one roll per instance,
// no member walked.
func BenchmarkInstanceMemberQualitiesHealthy(b *testing.B) {
	const n = 200
	d := &instDriver{}
	var tags []TagDef
	prog := "PROGRAM Main\nVAR_EXTERNAL\n"
	for i := range n {
		name := "P" + itoa(i)
		tags = append(tags, InstanceTag(name, "Pump", InstanceDef{Members: map[string]MemberDef{
			"Running": {Kind: MemberFrom}, "Fault": {Kind: MemberFrom}, "Levels[2]": {Kind: MemberFrom},
			"St": {Kind: MemberFrom},
		}}))
		prog += "  " + name + " : Pump;\n"
	}
	r, err := New(Options{Program: prog + "END_VAR\nEND_PROGRAM", Libraries: []string{leafqLib}, Driver: d, Tags: tags})
	if err != nil {
		b.Fatal(err)
	}
	typ := r.tags.types[ir.NameKey("P0")]
	st := ir.Zero(typ.Struct.Fields[5].Type)
	for i := range n {
		name := "P" + itoa(i)
		d.set(name+".Running", true)
		d.set(name+".Fault", false)
		d.set(name+".Levels[2]", 1.0)
		d.set(name+".St", st)
	}
	r.Scan()
	if got := r.InstanceMemberQualities(); got != nil {
		b.Fatalf("setup: healthy plant reports %v", got)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = r.InstanceMemberQualities()
	}
}

func itoa(i int) string { return strconv.Itoa(i) }
