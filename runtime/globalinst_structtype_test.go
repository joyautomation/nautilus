package runtime

import (
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// A library TYPE that holds a project block leaves the tag types readable:
// a global instance of a block still resolves, and a tag of the struct is
// still refused as holding one (global-inst-lib-struct-type).
func TestAGlobalInstanceBesideATypeHoldingAProjectBlock(t *testing.T) {
	const lib = `FUNCTION_BLOCK Leaf
VAR n : DINT; END_VAR
n := n + 1;
END_FUNCTION_BLOCK

TYPE
  Unit : STRUCT pump : Leaf; spare : ARRAY[1..2] OF Leaf; END_STRUCT;
  Other : STRUCT x : DINT; END_STRUCT;
END_TYPE

FUNCTION_BLOCK Skid
VAR u : Unit; used : DINT; END_VAR
used := used + 1;
END_FUNCTION_BLOCK`
	const main = `PROGRAM Main
VAR_EXTERNAL g : Skid; o : Other; END_VAR
g();
END_PROGRAM`
	opts := func(tags ...TagDef) Options {
		return Options{Program: main, Libraries: []string{lib}, Tags: tags}
	}
	rt, err := New(opts(TagDef{Name: "g", Role: RoleState, Type: "Skid"}, TagDef{Name: "o", Role: RoleState, Type: "Other"}))
	if err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	v, err := rt.Tags().ReadGlobal("g")
	if err != nil || v.Kind != ir.TypeFB {
		t.Fatalf("g = %+v, %v", v, err)
	}
	_, err = New(opts(TagDef{Name: "g", Role: RoleState, Type: "Skid"}, TagDef{Name: "o", Role: RoleState, Type: "Unit"}))
	if !errors.Is(err, st.ErrFunctionBlockType) || !strings.Contains(err.Error(), "member pump is a Leaf") {
		t.Errorf("a tag of the struct: %v", err)
	}
}
