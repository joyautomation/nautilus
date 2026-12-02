package st

import (
	"strings"
	"testing"
)

// A block with an input, an output and an internal, declared ahead of each
// program below; Mix1 is a global instance of it.
const instLib = `FUNCTION_BLOCK Cnt
VAR_INPUT IN : BOOL; END_VAR
VAR_OUTPUT N : DINT; END_VAR
VAR prev : BOOL; END_VAR
IF IN AND NOT prev THEN N := N + 1; END_IF;
prev := IN;
END_FUNCTION_BLOCK
`

// The program that calls a global instance owns it: the call lowers onto
// the tag, the program records it as a call, and it may use every member
// as it may a local instance's.
func TestGlobalInstanceCallerOwnsIt(t *testing.T) {
	p := mustLower(t, instLib+`PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; END_VAR
VAR n : DINT; was : BOOL; END_VAR
Mix1(IN := TRUE);
n := Mix1.N;
Mix1.N := 0;
was := Mix1.prev;
END_PROGRAM`)
	if !p.GlobalInstanceCalls["Mix1"] {
		t.Fatalf("GlobalInstanceCalls = %v, want Mix1", p.GlobalInstanceCalls)
	}
}

// Every other POU reads inputs and outputs and writes inputs only.
func TestGlobalInstanceNonCallerRules(t *testing.T) {
	ok := []string{
		`PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; END_VAR
VAR n : DINT; i : BOOL; END_VAR
n := Mix1.N;
i := Mix1.IN;
Mix1.IN := NOT i;
END_PROGRAM`,
		// A block body reaches the instance through its own VAR_EXTERNAL.
		`FUNCTION_BLOCK Panel
VAR_EXTERNAL Mix1 : Cnt; END_VAR
VAR_OUTPUT n : DINT; END_VAR
n := Mix1.N;
Mix1.IN := TRUE;
END_FUNCTION_BLOCK
PROGRAM P
VAR pn : Panel; END_VAR
pn();
END_PROGRAM`,
	}
	for _, src := range ok {
		mustLower(t, instLib+src)
	}
	bad := map[string]string{
		`PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1.N := 0;
END_PROGRAM`: "Mix1.N is an output of the global block instance Mix1; only the program that calls Mix1 writes it — others write its inputs",
		`PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; END_VAR
VAR b : BOOL; END_VAR
b := Mix1.prev;
END_PROGRAM`: "Mix1.prev is an internal variable of the global block instance Mix1; only the program that calls Mix1 reads it",
		`PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1.prev := TRUE;
END_PROGRAM`: "Mix1.prev is an internal variable of the global block instance Mix1; only the program that calls Mix1 writes it",
		`FUNCTION_BLOCK Panel
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1(IN := TRUE);
END_FUNCTION_BLOCK
PROGRAM P
VAR pn : Panel; END_VAR
pn();
END_PROGRAM`: "Mix1 is a global block instance; a FUNCTION_BLOCK or FUNCTION body cannot call one yet",
		// A block body never calls it, so it is never its caller.
		`FUNCTION_BLOCK Panel
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1.N := 1;
END_FUNCTION_BLOCK
PROGRAM P
VAR pn : Panel; END_VAR
pn();
END_PROGRAM`: "Mix1.N is an output of the global block instance Mix1",
		// An output binding is a write too.
		`PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; END_VAR
VAR c : Cnt; END_VAR
c(IN := TRUE, N => Mix1.N);
END_PROGRAM`: "Mix1.N is an output of the global block instance Mix1; only the program that calls Mix1 writes it",
	}
	for src, want := range bad {
		_, err := lowerSrc(instLib + src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v\nwant %q\nfor:\n%s", err, want, src)
		}
	}
}

// A local instance keeps today's rules: any program writes any member.
func TestLocalInstanceRulesUnchanged(t *testing.T) {
	mustLower(t, instLib+`PROGRAM P
VAR c : Cnt; b : BOOL; END_VAR
c.N := 0;
c.prev := TRUE;
b := c.prev;
END_PROGRAM`)
}

// Holes the first review found, each refused: a bit of an output, an output
// bound to an in-out pin, and the instance (or a block inside a tag) used
// as a whole value — by anyone, its caller included, since the store hands
// every program the same copy.
func TestGlobalInstanceReviewHoles(t *testing.T) {
	const more = `FUNCTION_BLOCK Bump
VAR_IN_OUT x : DINT; END_VAR
x := x + 10;
END_FUNCTION_BLOCK
FUNCTION_BLOCK WrapIn
VAR_INPUT m : Cnt; END_VAR
m(IN := TRUE);
END_FUNCTION_BLOCK
FUNCTION_BLOCK Holder
VAR_INPUT m : Cnt; END_VAR
END_FUNCTION_BLOCK
FUNCTION Peek : DINT
VAR_INPUT m : Cnt; END_VAR
Peek := m.N;
END_FUNCTION
`
	bad := map[string]string{
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1.N.3 := TRUE;\nEND_PROGRAM":                                   "Mix1.N is an output of the global block instance Mix1; only the program that calls Mix1 writes it",
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR b : Bump; END_VAR\nb(x := Mix1.N);\nEND_PROGRAM":              "Mix1.N is an output of the global block instance Mix1",
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR L : Cnt; END_VAR\nL := Mix1;\nEND_PROGRAM":                    "is a block held in the tag Mix1; use its members",
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR L : Cnt; END_VAR\nMix1 := L;\nEND_PROGRAM":                    "is a block held in the tag Mix1; use its members",
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR w : WrapIn; END_VAR\nw(m := Mix1);\nEND_PROGRAM":              "is a block held in the tag Mix1",
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR n : DINT; END_VAR\nn := Peek(Mix1);\nEND_PROGRAM":             "is a block held in the tag Mix1",
		"PROGRAM R\nVAR_EXTERNAL G : Holder; END_VAR\nVAR L : Cnt; END_VAR\nL := G.m;\nEND_PROGRAM":                     "is a block held in the tag G",
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR L, L2 : Cnt; END_VAR\nL := SEL(TRUE, L2, Mix1);\nEND_PROGRAM": "is a block held in the tag Mix1",
		"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR L, L2 : Cnt; END_VAR\nL := MUX(1, L2, Mix1);\nEND_PROGRAM":    "is a block held in the tag Mix1",
		// The caller too: a whole-value use would alias its copy.
		"PROGRAM C\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR L : Cnt; END_VAR\nMix1(IN := TRUE);\nL := Mix1;\nEND_PROGRAM": "is a block held in the tag Mix1",
	}
	for src, want := range bad {
		_, err := lowerSrc(instLib + more + src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v\nwant %q\nfor:\n%s", err, want, src)
		}
	}
	// An input bound to an in-out pin is a write a non-caller may make.
	mustLower(t, instLib+more+"PROGRAM R\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nVAR b : Bump; i : DINT; END_VAR\nb(x := i);\nEND_PROGRAM")
	// A local instance keeps value semantics as before.
	mustLower(t, instLib+more+"PROGRAM P\nVAR L, M : Cnt; END_VAR\nL := M;\nEND_PROGRAM")
}
