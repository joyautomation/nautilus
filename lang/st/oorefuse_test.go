package st

import (
	"strings"
	"testing"
)

// #713 O0: the object-oriented constructs and references nautilus does not
// have yet are refused by name, saying it is a gap and pointing at the issue,
// not with a generic "expected END_FUNCTION_BLOCK".
func TestOOConstructsRefusedByName(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"METHOD in a function block",
			"FUNCTION_BLOCK Valve\nVAR open : BOOL; END_VAR\nMETHOD Close : BOOL\nopen := FALSE;\nEND_METHOD\nEND_FUNCTION_BLOCK\n",
			"METHOD is not supported yet (#713)"},
		{"METHOD with a visibility word",
			"FUNCTION_BLOCK Valve\nVAR open : BOOL; END_VAR\nMETHOD PRIVATE Close\nopen := FALSE;\nEND_METHOD\nEND_FUNCTION_BLOCK\n",
			"METHOD is not supported yet (#713)"},
		{"PROPERTY",
			"FUNCTION_BLOCK Valve\nVAR open : BOOL; END_VAR\nPROPERTY IsOpen : BOOL\nEND_PROPERTY\nEND_FUNCTION_BLOCK\n",
			"PROPERTY is not supported yet (#713)"},
		{"INTERFACE at file level",
			"INTERFACE IValve\nMETHOD Close : BOOL\nEND_METHOD\nEND_INTERFACE\n",
			"INTERFACE is not supported yet (#713)"},
		{"EXTENDS on a function block",
			"FUNCTION_BLOCK Fast EXTENDS Valve\nEND_FUNCTION_BLOCK\n",
			"FUNCTION_BLOCK Fast EXTENDS is not supported yet (#713)"},
		{"IMPLEMENTS",
			"FUNCTION_BLOCK Fast IMPLEMENTS IValve\nEND_FUNCTION_BLOCK\n",
			"FUNCTION_BLOCK Fast IMPLEMENTS is not supported yet (#713)"},
		{"ABSTRACT function block",
			"FUNCTION_BLOCK ABSTRACT Base\nEND_FUNCTION_BLOCK\n",
			"FUNCTION_BLOCK ABSTRACT is not supported yet (#713)"},
		{"FINAL function block",
			"FUNCTION_BLOCK FINAL Leaf\nEND_FUNCTION_BLOCK\n",
			"FUNCTION_BLOCK FINAL is not supported yet (#713)"},
		{"REF_TO variable",
			"PROGRAM P\nVAR r : REF_TO INT; END_VAR\nEND_PROGRAM\n",
			"REF_TO is not supported yet (#713)"},
		{"POINTER TO variable",
			"PROGRAM P\nVAR p : POINTER TO INT; END_VAR\nEND_PROGRAM\n",
			"POINTER TO is not supported yet (#713)"},
		{"REFERENCE TO variable",
			"PROGRAM P\nVAR r : REFERENCE TO INT; END_VAR\nEND_PROGRAM\n",
			"REFERENCE TO is not supported yet (#713)"},
		{"REF_TO in a struct member",
			"TYPE S : STRUCT\n  r : REF_TO INT;\nEND_STRUCT END_TYPE\nPROGRAM P\nEND_PROGRAM\n",
			"REF_TO is not supported yet (#713)"},
		{"PUBLIC METHOD",
			"FUNCTION_BLOCK Valve\nVAR open : BOOL; END_VAR\nPUBLIC METHOD Close : BOOL\nEND_METHOD\nEND_FUNCTION_BLOCK\n",
			"METHOD is not supported yet (#713)"},
		{"FINAL OVERRIDE METHOD",
			"FUNCTION_BLOCK Valve\nVAR open : BOOL; END_VAR\nFINAL OVERRIDE METHOD Close\nEND_METHOD\nEND_FUNCTION_BLOCK\n",
			"METHOD is not supported yet (#713)"},
		{"THIS^",
			"FUNCTION_BLOCK Valve\nVAR open : BOOL; END_VAR\nTHIS^.open := TRUE;\nEND_FUNCTION_BLOCK\n",
			"THIS^ is not supported yet (#713)"},
		{"SUPER^ in an expression",
			"PROGRAM P\nVAR x : INT; END_VAR\nx := SUPER^.y;\nEND_PROGRAM\n",
			"SUPER^ is not supported yet (#713)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse(c.src)
			if err == nil {
				t.Fatalf("parsed; want %q", c.want)
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Errorf("got %v\nwant it to contain %q", err, c.want)
			}
			if _, ok := ParseErrorPos(err); !ok {
				t.Errorf("the refusal carries no line: %v", err)
			}
		})
	}
}

// The words are contextual. A project that already names things Method,
// Interface or Property must keep compiling, and a plain dereference keeps
// its own message.
func TestOOWordsStayUsableAsNames(t *testing.T) {
	const src = `PROGRAM P
VAR
  Method : INT;
  Interface : INT;
  Property : INT;
  Extends : INT;
  Pointer : INT;
  This : INT;
END_VAR
Method := 1;
Interface := Method + 1;
Property := Interface;
Extends := Property;
Pointer := Extends;
This := Pointer;
END_PROGRAM
`
	if _, err := Parse(src); err != nil {
		t.Fatalf("a variable named like a contextual keyword was refused: %v", err)
	}
	_, err := Parse("PROGRAM P\nVAR x, y : INT; END_VAR\nx := y^;\nEND_PROGRAM\n")
	if err == nil || !strings.Contains(err.Error(), "the ^ dereference operator is not supported") {
		t.Errorf("a plain y^ lost its message: %v", err)
	}
}

// Shapes that look near the refused ones and are plain nautilus.
func TestOONearMissesStillParse(t *testing.T) {
	for name, src := range map[string]string{
		"a function block named Final":             "FUNCTION_BLOCK Final\nVAR x : INT; END_VAR\nx := 1;\nEND_FUNCTION_BLOCK\n",
		"a function block named Final, body first": "FUNCTION_BLOCK Final\nx := 1;\nEND_FUNCTION_BLOCK\n",
		"a function block named Abstract":          "FUNCTION_BLOCK Abstract\nVAR x : INT; END_VAR\nx := 1;\nEND_FUNCTION_BLOCK\n",
		"a call to a function Method":              "FUNCTION Method : INT\nVAR_INPUT a : INT; END_VAR\nMethod := a;\nEND_FUNCTION\nPROGRAM P\nVAR x : INT; END_VAR\nx := Method(1);\nMethod(2);\nEND_PROGRAM\n",
		"a member of a variable Interface":         "TYPE T : STRUCT m : INT; END_STRUCT END_TYPE\nPROGRAM P\nVAR Interface : T; END_VAR\nInterface.m := 1;\nEND_PROGRAM\n",
		"types named like the keywords":            "TYPE Pointer : STRUCT a : INT; END_STRUCT END_TYPE\nTYPE Reference : STRUCT b : INT; END_STRUCT END_TYPE\nPROGRAM P\nVAR p : Pointer; r : Reference; END_VAR\np.a := 1;\nr.b := 2;\nEND_PROGRAM\n",
		"a CASE label named Method":                "PROGRAM P\nVAR s : INT; x : INT; END_VAR\nCASE s OF\n1: x := 1;\nEND_CASE;\nEND_PROGRAM\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(src); err != nil {
				t.Errorf("refused: %v", err)
			}
		})
	}
}
