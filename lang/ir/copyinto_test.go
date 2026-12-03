package ir_test

import (
	"reflect"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

// copyIntoDefs is a block with a slot of every shape CopyInto walks: a
// scalar input, a STRING output, an ARRAY, a STRUCT and a nested instance.
func copyIntoDefs() *ir.FBDef {
	inner := &ir.FBDef{Name: "Inner", Outputs: []ir.FBSlot{{Name: "Q", Type: &ir.Type{Kind: ir.TypeBool}}}}
	st := &ir.StructDef{Name: "Pt", Fields: []ir.StructField{{Name: "X", Type: &ir.Type{Kind: ir.TypeInt}}, {Name: "Tag", Type: &ir.Type{Kind: ir.TypeString}}}}
	return &ir.FBDef{
		Name:    "Outer",
		Inputs:  []ir.FBSlot{{Name: "IN", Type: &ir.Type{Kind: ir.TypeReal}}},
		Outputs: []ir.FBSlot{{Name: "S", Type: &ir.Type{Kind: ir.TypeString}}},
		Internals: []ir.FBSlot{
			{Name: "A", Type: &ir.Type{Kind: ir.TypeArray, Elem: &ir.Type{Kind: ir.TypeInt}, ArrLen: 3}},
			{Name: "P", Type: &ir.Type{Kind: ir.TypeStruct, Struct: st}},
			{Name: "N", Type: &ir.Type{Kind: ir.TypeFB, FB: inner}},
		},
	}
}

// step changes every slot of inst, the nested instance's included.
func stepAll(inst *ir.FBInstance, k int64, s string) {
	inst.Slots[0] = ir.RealVal(float64(k))
	inst.Slots[1] = ir.StringVal(s)
	inst.Slots[2].Arr[k%3] = ir.IntVal(k)
	inst.Slots[3].Fld[0] = ir.IntVal(k)
	inst.Slots[3].Fld[1] = ir.StringVal(s)
	inst.Slots[4].FB.Slots[0] = ir.BoolVal(k%2 == 1)
}

// CopyInto makes dst equal src, keeps nothing of src (a later change to
// src leaves dst as it was), and allocates nothing once dst has src's
// shape, a STRING slot and a nested instance included.
func TestCopyIntoIsADeepCopyThatAllocatesNothing(t *testing.T) {
	def := copyIntoDefs()
	src, dst := ir.NewFBInstance(def), ir.NewFBInstance(def)
	stepAll(src, 7, "seven")
	if !ir.CopyInto(dst, src) {
		t.Fatal("CopyInto refused two instances of one block")
	}
	if !reflect.DeepEqual(ir.CloneValue(ir.Value{Kind: ir.TypeFB, FB: dst}).FB.Slots, src.Slots) {
		t.Fatalf("dst %+v, want src %+v", dst.Slots, src.Slots)
	}
	want := ir.CloneValue(ir.Value{Kind: ir.TypeFB, FB: dst})
	stepAll(src, 8, "eight")
	if !reflect.DeepEqual(dst.Slots, want.FB.Slots) {
		t.Fatalf("dst changed with src: %+v, want %+v", dst.Slots, want.FB.Slots)
	}
	strs := []string{"alpha", "bravo"}
	k := int64(0)
	if n := testing.AllocsPerRun(100, func() {
		k++
		stepAll(src, k, strs[k%2])
		ir.CopyInto(dst, src)
	}); n != 0 {
		t.Errorf("CopyInto allocates %v per copy, want 0", n)
	}
	if dst.Slots[1].S != strs[k%2] || dst.Slots[4].FB.Slots[0].B != (k%2 == 1) {
		t.Errorf("after the loop dst S %q N.Q %v, want %q %v", dst.Slots[1].S, dst.Slots[4].FB.Slots[0].B, strs[k%2], k%2 == 1)
	}
}

// Another block, or a destination that IS the source's storage, is never
// written element by element: CopyInto refuses the first, and a part
// shared with the source is cloned, not copied over itself.
func TestCopyIntoRefusesAnotherBlockAndClonesSharedParts(t *testing.T) {
	def := copyIntoDefs()
	other := copyIntoDefs()
	if ir.CopyInto(ir.NewFBInstance(other), ir.NewFBInstance(def)) {
		t.Error("CopyInto copied an instance of another FBDef")
	}
	src := ir.NewFBInstance(def)
	dst := &ir.FBInstance{Def: def, Slots: make([]ir.Value, len(src.Slots))}
	copy(dst.Slots, src.Slots) // shares src's array, struct and instance
	if !ir.CopyInto(dst, src) {
		t.Fatal("refused")
	}
	stepAll(src, 2, "x")
	if dst.Slots[2].Arr[2].I != 0 || dst.Slots[3].Fld[0].I != 0 || dst.Slots[4].FB.Slots[0].B {
		t.Errorf("dst still shares src's storage: %+v", dst.Slots)
	}
}
