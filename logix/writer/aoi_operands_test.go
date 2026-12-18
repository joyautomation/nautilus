package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// operandLib declares its parameters in every order there is: a call passes
// Out1, A, Box, C, Out2 and D, in that order, and nothing for N, Seen and NB.
const operandLib = `TYPE Pair : STRUCT X : DINT; Y : REAL; END_STRUCT END_TYPE
FUNCTION_BLOCK Mix
VAR_OUTPUT
  Out1 : DINT; (* @logix required: true *)
END_VAR
VAR_INPUT A : BOOL; END_VAR
VAR_IN_OUT Box : Pair; END_VAR
VAR_INPUT
  N : DINT := 4; (* @logix required: false *)
  R : REAL; (* @logix required: false *)
END_VAR
VAR_OUTPUT Seen : DINT; END_VAR
VAR_INPUT
  C : DINT;
  NB : BOOL; (* @logix required: false *)
END_VAR
VAR_OUTPUT
  Out2 : BOOL; (* @logix required: true *)
END_VAR
VAR_INPUT D : DINT; END_VAR
Out1 := C + N;
Seen := N;
Out2 := A AND NOT NB;
Box.X := D;
END_FUNCTION_BLOCK
`

func mixWrite(t *testing.T, rungs string) (string, []Diag) {
	t.Helper()
	src := "PROGRAM P\nVAR_EXTERNAL go, b : BOOL; c, d, o1, s : DINT; o2 : BOOL; bx : Pair; END_VAR\nVAR m : Mix; END_VAR\nLD\n" + rungs + "END_LD\nEND_PROGRAM\n"
	out, diags, err := WriteProgram("p.ld", src, Options{Controller: "C", Libs: []string{operandLib}})
	if err != nil && len(diags) == 0 {
		t.Fatal(err)
	}
	return string(out), diags
}

// The operands the writer puts in a rung are for the parameters, in the
// order, that l5x.CallParams reads from the definition it wrote: each
// operand here names its parameter. Logix refuses a call with an operand
// too many, and stores one out of place into the wrong parameter.
func TestLadderOperandsFollowTheWrittenDefinition(t *testing.T) {
	out, diags := mixWrite(t, "  RUNG r (* call *)\n    m:Mix(D := d, C := c, Box := bx, NB := m.NB, A := b, Out2 => o2, Out1 => o1, Seen => s)\n")
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	f, err := l5x.Parse([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	operand := map[string]string{"A": "b", "Box": "bx", "C": "c", "D": "d", "Out1": "o1", "Out2": "o2"}
	want := "Mix(m"
	for _, a := range f.Controller.AOIs {
		for _, p := range a.CallParams() {
			want += "," + operand[p.Name]
		}
	}
	if want += ")"; want != "Mix(m,o1,b,bx,c,o2,d)" {
		t.Fatalf("CallParams gives %s", want)
	}
	if !strings.Contains(out, "<![CDATA["+want) {
		t.Errorf("the written rung is not %s:\n%s", want, out[strings.Index(out, "<RLLContent>"):])
	}
	// A Required output is stored by the call; another is copied after it.
	if !strings.Contains(out, "MOVE(m.Seen,s)") || strings.Contains(out, "MOVE(m.Out1") || strings.Contains(out, "XIC(m.Out2)OTE(o2)") {
		t.Errorf("want a copy of Seen only:\n%s", out[strings.Index(out, "<RLLContent>"):])
	}
}

// What a call has no operand for is refused by name, never dropped, with a
// form that writes and builds: a coil for a BOOL (Logix's MOVE takes none).
func TestLadderCallNamesWhatItHasNoOperandFor(t *testing.T) {
	const rest = "A := b, Box := bx, C := c, D := d, Out1 => o1"
	const all = rest + ", Out2 => o2"
	for _, c := range []struct{ name, rung, want string }{
		{"a number", "m:Mix(N := 7, NB := m.NB, " + all + ")", "input N is not Required, so a Logix call has no operand for it; set it on a rung ahead of the call, { m.N := 7 }, or mark it required"},
		{"a REAL", "m:Mix(R := 1.5, NB := m.NB, " + all + ")", "{ m.R := 1.5 }"},
		{"arithmetic", "m:Mix(N := c + 1, NB := m.NB, " + all + ")", "{ m.N := c + 1 }"},
		// { m.N := ADD(c, 1) } does not write, so it is not offered.
		{"a function", "m:Mix(N := ADD(c, 1), NB := m.NB, " + all + ")", "has no operand for it; compute it on a rung ahead of the call and store it in m.N, or mark"},
		{"a BOOL tag", "m:Mix(NB := go, " + all + ")", "ahead of the call, go ( m.NB ), or"},
		{"a BOOL tag's not", "m:Mix(NB := /go, " + all + ")", "ahead of the call, /go ( m.NB ), or"},
		// Words on a rung are contacts: NOT go ( m.NB ) is two of them.
		{"a BOOL expression", "m:Mix(NB := NOT go, " + all + ")", "ahead of the call, contacts for NOT go and then ( m.NB ), or"},
		{"a BOOL TRUE", "m:Mix(NB := TRUE, " + all + ")", "ahead of the call, ( m.NB ), or"},
		{"a BOOL FALSE", "m:Mix(NB := FALSE, " + all + ")", "ahead of the call, ( R m.NB ), or"},
		{"the rung's power", "go m:Mix(" + all + ")", "the rung's power drives input NB, which is not Required, so a Logix call has no operand for it; mark it required, or bind NB := m.NB"},
		{"the rail's power", "m:Mix(" + all + ")", "the rung's power drives input NB"},
		{"a Required output", "m:Mix(NB := m.NB, " + rest + ")", "output Out2 is Required, so a Logix call must name a tag for it; add Out2 => a tag"},
		{"a Required output twice", "m:Mix(NB := m.NB, " + all + ", Out1 => s)", "output Out1 is Required, so a Logix call stores it in one tag, and this one names two, o1 and s; keep one, and copy m.Out1 to the other on a rung after the call"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags := mixWrite(t, "  RUNG r (* call *)\n    "+c.rung+"\n")
			if len(diags) != 1 || diags[0].Rule != ruleFBPin || diags[0].Line != 5 || !strings.Contains(diags[0].Message, c.want) {
				t.Errorf("diags %v, want one of line 5 with %q", diags, c.want)
			}
			if strings.Contains(diags[0].Message, "import it again") {
				t.Errorf("the block's counts differ, so no import could misread it: %s", diags[0].Message)
			}
		})
	}
}

// The forms the refusal offers write, and leave the call as it was.
func TestLadderInputSetAheadOfTheCall(t *testing.T) {
	out, diags := mixWrite(t, `  RUNG n (* number *)
    { m.N := 7 }
  RUNG x (* real *)
    { m.R := 1.5 }
  RUNG b (* bool *)
    go ( m.NB )
  RUNG on (* always on *)
    ( m.NB )
  RUNG off (* always off *)
    ( R m.NB )
  RUNG r (* call *)
    m:Mix(A := b, Box := bx, C := c, NB := m.NB, D := d, Out1 => o1, Out2 => o2)
`)
	for _, want := range []string{"MOVE(7,m.N);", "MOVE(1.5,m.R);", "XIC(go)OTE(m.NB);", "OTE(m.NB);", "OTU(m.NB);", "Mix(m,o1,b,bx,c,o2,d);"} {
		if len(diags) > 0 || !strings.Contains(out, "<![CDATA["+want) {
			t.Errorf("no rung %s: %v", want, diags)
		}
	}
}

// A program an earlier import bound to the wrong parameters (as many Inputs
// left out as Outputs passed, so the operand count agreed) is refused
// whichever way it was misread, and the refusal says first to import it again:
// the other offers would keep the operands where the misread put them.
func TestLadderCallMisreadByAnEarlierImport(t *testing.T) {
	lib := "FUNCTION_BLOCK Add2\nVAR_INPUT\n  N : @T@; (* @logix required: false *)\n  C : DINT;\nEND_VAR\nVAR_OUTPUT\n  Sum : DINT; (* @logix required: true *)\nEND_VAR\nSum := C;\nEND_FUNCTION_BLOCK\n"
	for _, c := range []struct{ typ, call string }{
		{"DINT", "a:Add2(N := c, C := o)"}, // Add2(a,c,o)
		{"DINT", "a:Add2(C := o)"},         // Add2(a,a.N,o)
		{"BOOL", "a:Add2(C := o)"},         // Add2(a,1,o)
	} {
		src := "PROGRAM P\nVAR_EXTERNAL c, o : DINT; END_VAR\nVAR a : Add2; END_VAR\nLD\n  RUNG r (* call *)\n    " + c.call + " { o := 1 }\nEND_LD\nEND_PROGRAM\n"
		_, diags, _ := WriteProgram("p.ld", src, Options{Controller: "C", Libs: []string{strings.Replace(lib, "@T@", c.typ, 1)}})
		if len(diags) == 0 || !strings.HasPrefix(diags[0].Message, "if an earlier naut imported this program, import it again") {
			t.Errorf("%s with N a %s: %v", c.call, c.typ, diags)
		}
	}
	// No import wrote a => for a Required output: this call was written so.
	src := "PROGRAM P\nVAR_EXTERNAL c, o : DINT; END_VAR\nVAR a : Add2; END_VAR\nLD\n  RUNG r (* call *)\n    a:Add2(N := 7, C := c, Sum => o)\nEND_LD\nEND_PROGRAM\n"
	_, diags, _ := WriteProgram("p.ld", src, Options{Controller: "C", Libs: []string{strings.Replace(lib, "@T@", "DINT", 1)}})
	if len(diags) != 1 || !strings.HasPrefix(diags[0].Message, "a:Add2: input N is not Required") {
		t.Errorf("a call that names the output: %v", diags)
	}
}
