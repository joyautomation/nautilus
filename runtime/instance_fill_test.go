package runtime

import (
	"strings"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// A fill (#1458 slice 12): a peer driver fills a type whole. Wrapped, the
// peer's struct is one member; extended (STRUCT EXTENDS), the peer's
// struct is the type's first members, delivered under the instance's own
// name as a value of the base.

const fillLib = `
TYPE
  LogixMotor : STRUCT
    Speed   : REAL;
    Running : BOOL;
  END_STRUCT;
  Motor : STRUCT EXTENDS LogixMotor
    Hours : REAL;
  END_STRUCT;
  Wrapped : STRUCT
    Plc   : LogixMotor;
    Hours : REAL;
  END_STRUCT;
  Plain : STRUCT
    Speed   : REAL;
    Running : BOOL;
    Hours   : REAL;
  END_STRUCT;
END_TYPE
`

func logixMotor(names [2]string, speed float64, running bool) ir.Value {
	sd := &ir.StructDef{Name: "LogixMotor", Fields: []ir.StructField{{Name: names[0], Type: ir.RealT}, {Name: names[1], Type: ir.BoolT}}}
	return ir.Value{Kind: ir.TypeStruct, Struct: sd, Fld: []ir.Value{ir.RealVal(speed), ir.BoolVal(running)}}
}

func newFillRuntime(t *testing.T, d nio.Driver, typ string, def InstanceDef) *Runtime {
	t.Helper()
	r, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL M1 : " + typ + "; END_VAR\nEND_PROGRAM",
		Libraries: []string{fillLib},
		Driver:    d,
		Tags:      []TagDef{InstanceTag("M1", typ, def)},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func extendDef() InstanceDef {
	return InstanceDef{Members: map[string]MemberDef{"Speed": {Kind: MemberFrom}, "Running": {Kind: MemberFrom}}}
}

// The base's value lands in the base's members; the extension's memory is
// untouched, and the instance counts as delivered.
func TestFillExtendDeliversTheBase(t *testing.T) {
	d := &instDriver{in: nio.Values{"M1": logixMotor([2]string{"Speed", "Running"}, 42, true)}}
	r := newFillRuntime(t, d, "Motor", extendDef())
	write(t, r, "M1.Hours", 7.0)
	r.Scan()
	wantPath(t, r, "M1.Speed", 42.0)
	wantPath(t, r, "M1.Running", true)
	wantPath(t, r, "M1.Hours", 7.0)
	if in := r.tags.instanceOf("M1"); in.dropped.Load() {
		t.Error("the base's value was counted as dropped")
	}
}

// A struct whose member names are not the type's first members is refused
// whole, not merged by position.
func TestFillExtendRefusesAMismatchedPrefix(t *testing.T) {
	d := &instDriver{in: nio.Values{"M1": logixMotor([2]string{"Spd", "Running"}, 42, true)}}
	r := newFillRuntime(t, d, "Motor", extendDef())
	r.Scan()
	wantPath(t, r, "M1.Speed", 0.0)
	wantPath(t, r, "M1.Running", false)
	in := r.tags.instanceOf("M1")
	if !in.dropped.Load() || in.drops.Load() == 0 {
		t.Error("a struct with other member names was not counted as dropped")
	}
	// One member short of the base is no prefix either.
	sd := &ir.StructDef{Name: "LogixMotor", Fields: []ir.StructField{{Name: "Speed", Type: ir.RealT}, {Name: "Hours", Type: ir.RealT}}}
	d.mu.Lock()
	d.in["M1"] = ir.Value{Kind: ir.TypeStruct, Struct: sd, Fld: []ir.Value{ir.RealVal(1), ir.RealVal(2)}}
	d.mu.Unlock()
	r.Scan()
	wantPath(t, r, "M1.Speed", 0.0)
	wantPath(t, r, "M1.Hours", 0.0)
}

// fillClaimDriver declares the tags it owns, as the eip driver does.
type fillClaimDriver struct {
	instDriver
	ins, outs []string
}

func (d *fillClaimDriver) InputNames() []string  { return d.ins }
func (d *fillClaimDriver) OutputNames() []string { return d.outs }

// A both: member inside a wrapped struct is delivered with the struct: a
// driver that delivers "M1.Plc" and takes "M1.Plc.Speed" as an output owns
// both keys, so New takes the instance.
func TestFillWrapNestedBothIsClaimed(t *testing.T) {
	def := InstanceDef{Members: map[string]MemberDef{"Plc": {Kind: MemberFrom}, "Plc.Speed": {Kind: MemberBoth}}}
	d := &fillClaimDriver{ins: []string{"M1.Plc"}, outs: []string{"M1.Plc.Speed"}}
	d.in = nio.Values{"M1.Plc": logixMotor([2]string{"Speed", "Running"}, 9, false)}
	r := newFillRuntime(t, d, "Wrapped", def)
	r.Scan()
	wantPath(t, r, "M1.Plc.Speed", 9.0)
	// A both: member delivered by nothing is still refused.
	def = InstanceDef{Members: map[string]MemberDef{"Plc.Speed": {Kind: MemberBoth}}}
	_, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL M1 : Wrapped; END_VAR\nEND_PROGRAM",
		Libraries: []string{fillLib},
		Driver:    &fillClaimDriver{ins: []string{"M1.Other"}, outs: []string{"M1.Plc.Speed"}},
		Tags:      []TagDef{InstanceTag("M1", "Wrapped", def)},
	})
	if err == nil || !strings.Contains(err.Error(), "comes from no driver") {
		t.Errorf("New = %v, want the undelivered both: member refused", err)
	}
}

// Only a type that extends takes a value of its base: a plain struct whose
// first members happen to share the names refuses a shorter value whole,
// as it always did (a stale, shorter UDT is not half merged).
func TestFillBaseOnlyIntoAnExtendedType(t *testing.T) {
	d := &instDriver{in: nio.Values{"M1": logixMotor([2]string{"Speed", "Running"}, 42, true)}}
	r := newFillRuntime(t, d, "Plain", extendDef())
	r.Scan()
	wantPath(t, r, "M1.Speed", 0.0)
	if in := r.tags.instanceOf("M1"); !in.dropped.Load() {
		t.Error("a shorter value was not counted as dropped")
	}
}
