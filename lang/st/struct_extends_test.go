package st

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

func typesOf(t *testing.T, src string) (map[string]*ir.Type, error) {
	t.Helper()
	prog, err := Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return Types(prog)
}

func memberNames(sd *ir.StructDef) string {
	var n []string
	for _, f := range sd.Fields {
		n = append(n, f.Name)
	}
	return strings.Join(n, ",")
}

const extendsSrc = `
TYPE
  Motor : STRUCT
    Run   : BOOL;
    Speed : REAL := 10.0;
  END_STRUCT;
  Pump : STRUCT EXTENDS Motor
    Flow : REAL;
  END_STRUCT;
  Skid : STRUCT EXTENDS Pump
    Tag : INT := 7;
  END_STRUCT;
END_TYPE`

// A struct that extends another lists the base's members first, then its
// own, through a chain; the base's initial values come with them; and the
// StructDef records the base for the tools.
func TestStructExtendsFlattensBaseFirst(t *testing.T) {
	types, err := typesOf(t, extendsSrc)
	if err != nil {
		t.Fatal(err)
	}
	pump, skid := types["Pump"].Struct, types["Skid"].Struct
	if got := memberNames(pump); got != "Run,Speed,Flow" {
		t.Errorf("Pump members = %s, want Run,Speed,Flow", got)
	}
	if got := memberNames(skid); got != "Run,Speed,Flow,Tag" {
		t.Errorf("Skid members = %s, want Run,Speed,Flow,Tag", got)
	}
	if pump.Base != "Motor" || skid.Base != "Pump" || types["Motor"].Struct.Base != "" {
		t.Errorf("bases = %q %q %q", types["Motor"].Struct.Base, pump.Base, skid.Base)
	}
	if i, ok := skid.FieldOf("tag"); !ok || i != 3 {
		t.Errorf("Skid.Tag index = %d,%v, want 3", i, ok)
	}
	z := ir.Zero(types["Skid"])
	if z.Fld[1].F != 10.0 || z.Fld[3].I != 7 {
		t.Errorf("initial values: Speed=%v Tag=%v, want 10 and 7", z.Fld[1].F, z.Fld[3].I)
	}
	// Motor itself is untouched by its extensions.
	if got := memberNames(types["Motor"].Struct); got != "Run,Speed" {
		t.Errorf("Motor members = %s", got)
	}
}

// The base may be declared after the struct that extends it.
func TestStructExtendsBaseDeclaredLater(t *testing.T) {
	types, err := typesOf(t, `
TYPE
  Pump : STRUCT EXTENDS Motor
    Flow : REAL;
  END_STRUCT;
  Motor : STRUCT
    Run : BOOL;
  END_STRUCT;
END_TYPE`)
	if err != nil {
		t.Fatal(err)
	}
	if got := memberNames(types["Pump"].Struct); got != "Run,Flow" {
		t.Errorf("Pump members = %s, want Run,Flow", got)
	}
}

// `extends` stays an ordinary name outside a STRUCT header.
func TestExtendsIsNotReserved(t *testing.T) {
	src := `
TYPE
  T : STRUCT
    extends : BOOL;
  END_STRUCT;
END_TYPE
PROGRAM P
VAR extends : INT; END_VAR
extends := 1;
END_PROGRAM`
	if _, err := Parse(src); err != nil {
		t.Fatal(err)
	}
	types, err := typesOf(t, src)
	if err != nil {
		t.Fatal(err)
	}
	if got := memberNames(types["T"].Struct); got != "extends" {
		t.Errorf("members = %s", got)
	}
}

func TestStructExtendsRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		want      []string
	}{
		{"repeated member", `
TYPE
  Motor : STRUCT
    Speed : REAL;
  END_STRUCT;
  Pump : STRUCT EXTENDS Motor
    speed : REAL;
  END_STRUCT;
END_TYPE`, []string{"Pump", "speed", "Motor", "Speed", "line 4"}},
		{"repeats a grand-base member", `
TYPE
  A : STRUCT
    X : INT;
  END_STRUCT;
  B : STRUCT EXTENDS A
    Y : INT;
  END_STRUCT;
  C : STRUCT EXTENDS B
    X : INT;
  END_STRUCT;
END_TYPE`, []string{"C", "X", "declared in A (line 4)"}},
		{"cycle", `
TYPE
  A : STRUCT EXTENDS B
    X : INT;
  END_STRUCT;
  B : STRUCT EXTENDS A
    Y : INT;
  END_STRUCT;
END_TYPE`, []string{"cycle", "A -> B -> A"}},
		{"extends itself", `
TYPE
  A : STRUCT EXTENDS A
    X : INT;
  END_STRUCT;
END_TYPE`, []string{"cycle", "A -> A"}},
		{"not a struct", `
TYPE
  Mode : (Idle, Run);
  A : STRUCT EXTENDS Mode
    X : INT;
  END_STRUCT;
END_TYPE`, []string{"A", "Mode", "not a STRUCT"}},
		{"unknown base", `
TYPE
  A : STRUCT EXTENDS Nope
    X : INT;
  END_STRUCT;
END_TYPE`, []string{"A", "Nope", "no TYPE Nope"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := typesOf(t, tc.src)
			if err == nil {
				t.Fatal("want a refusal")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not name %q", err, w)
				}
			}
		})
	}
}

// The AST-level flattening the writers and the LSP use agrees with the
// lowering, and returns what it found with an error on a broken chain.
func TestFlattenStructAgreesWithLowering(t *testing.T) {
	prog, err := Parse(extendsSrc)
	if err != nil {
		t.Fatal(err)
	}
	types, err := Types(prog)
	if err != nil {
		t.Fatal(err)
	}
	for _, td := range prog.TypeDecls {
		fields, err := FlattenStruct(prog.TypeDecls, td)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range fields {
			names = append(names, f.Name)
		}
		if got, want := strings.Join(names, ","), memberNames(types[td.Name].Struct); got != want {
			t.Errorf("%s: FlattenStruct = %s, lowering = %s", td.Name, got, want)
		}
	}
	bad, _ := Parse(`TYPE A : STRUCT EXTENDS B X : INT; END_STRUCT; B : STRUCT EXTENDS A Y : INT; END_STRUCT; END_TYPE`)
	if _, err := FlattenStruct(bad.TypeDecls, bad.TypeDecls[0]); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Errorf("a cycle must be an error, got %v", err)
	}
}

// An extension with no members of its own is the base under a new name.
func TestStructExtendsWithNoOwnMembers(t *testing.T) {
	types, err := typesOf(t, `
TYPE
  Motor : STRUCT
    Run : BOOL;
  END_STRUCT;
  Fan : STRUCT EXTENDS Motor END_STRUCT;
END_TYPE`)
	if err != nil {
		t.Fatal(err)
	}
	if got := memberNames(types["Fan"].Struct); got != "Run" {
		t.Errorf("Fan members = %s, want Run", got)
	}
}

// A struct declared inline in a variable cannot extend: the refusal says
// to declare it as a TYPE.
func TestInlineStructCannotExtend(t *testing.T) {
	prog, err := Parse(`
TYPE
  M : STRUCT
    Run : BOOL;
  END_STRUCT;
END_TYPE
PROGRAM P
VAR v : STRUCT EXTENDS M X : INT; END_STRUCT; END_VAR
END_PROGRAM`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Lower(prog)
	if err == nil || !strings.Contains(err.Error(), "only allowed in a TYPE") {
		t.Errorf("err = %v, want a refusal naming TYPE", err)
	}
}

// FlattenStruct drops a member the chain repeats and says so.
func TestFlattenStructRepeatedMember(t *testing.T) {
	prog, err := Parse(`TYPE A : STRUCT X : INT; END_STRUCT; B : STRUCT EXTENDS A X : INT; Y : INT; END_STRUCT; END_TYPE`)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := FlattenStruct(prog.TypeDecls, prog.TypeDecls[1])
	if err == nil || !strings.Contains(err.Error(), "repeats") {
		t.Errorf("err = %v, want a repeat refusal", err)
	}
	if len(fields) != 2 || fields[0].Name != "X" || fields[1].Name != "Y" {
		t.Errorf("fields = %+v, want X,Y once each", fields)
	}
}
