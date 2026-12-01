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
