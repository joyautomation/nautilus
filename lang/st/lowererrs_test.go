package st

import (
	"fmt"
	"strings"
	"testing"
)

func lowerAllSrc(t *testing.T, src string) (any, error) {
	t.Helper()
	prog, err := Parse(src)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	p, err := Lower(prog)
	if p == nil {
		return nil, err
	}
	return p, err
}

func TestLowerReportsEveryErrorInOrder(t *testing.T) {
	src := `PROGRAM P
VAR x : INT; b : BOOL; END_VAR
x := 1 + ghost;
b := 5;
IF x THEN x := 2; END_IF;
nope();
END_PROGRAM`
	p, err := lowerAllSrc(t, src)
	if p != nil {
		t.Fatal("a program with errors must not be returned")
	}
	les, more := AllLowerErrors(err)
	if more != 0 || len(les) != 4 {
		t.Fatalf("want 4 errors, got %d (more %d): %v", len(les), more, err)
	}
	for i := 1; i < len(les); i++ {
		if les[i].Pos.Line < les[i-1].Pos.Line {
			t.Fatalf("not in source order: %v", les)
		}
	}
	if !strings.Contains(les[0].Err.Error(), "ghost") || les[0].Pos.Line != 3 {
		t.Fatalf("first error should be ghost on line 3: %v", les[0])
	}
	// The first error is what a single-error caller sees.
	if first, ok := AsLowerError(err); !ok || first != les[0] || err.Error() != les[0].Error() {
		t.Fatalf("AsLowerError/Error must be the first error: %v", err)
	}
}

func TestLowerUndeclaredNameOncePerPOU(t *testing.T) {
	src := `PROGRAM P
VAR x : INT; END_VAR
x := ghost; x := ghost + 1; x := ghost * 2; IF ghost > 1 THEN x := ghost; END_IF;
END_PROGRAM`
	_, err := lowerAllSrc(t, src)
	les, _ := AllLowerErrors(err)
	if len(les) != 1 {
		t.Fatalf("undeclared name used 5 times: want 1 report, got %d: %v", len(les), err)
	}
	if _, multi := err.(*LowerErrors); multi {
		t.Fatalf("a single error must come back bare")
	}
}

func TestLowerUndeclaredOncePerPOUNotPerFile(t *testing.T) {
	src := `FUNCTION_BLOCK B
VAR x : INT; END_VAR
x := ghost; x := ghost;
END_FUNCTION_BLOCK
PROGRAM P
VAR x : INT; END_VAR
x := ghost; x := ghost;
END_PROGRAM`
	_, err := lowerAllSrc(t, src)
	les, _ := AllLowerErrors(err)
	if len(les) != 2 {
		t.Fatalf("one report per POU: want 2, got %d: %v", len(les), err)
	}
	if les[0].Pos.Line > les[1].Pos.Line {
		t.Fatal("not in source order")
	}
	if !strings.Contains(err.Error(), "FUNCTION_BLOCK B") {
		t.Fatalf("first error keeps its POU prefix: %v", err)
	}
}

func TestLowerErrorCap(t *testing.T) {
	var b strings.Builder
	b.WriteString("PROGRAM P\nVAR x : INT; END_VAR\n")
	for i := 0; i < MaxLowerErrors+7; i++ {
		fmt.Fprintf(&b, "x := ghost%d;\n", i)
	}
	b.WriteString("END_PROGRAM")
	p, err := lowerAllSrc(t, b.String())
	if p != nil {
		t.Fatal("program returned despite errors")
	}
	les, more := AllLowerErrors(err)
	if len(les) != MaxLowerErrors || more != 7 {
		t.Fatalf("want %d shown + 7 more, got %d + %d", MaxLowerErrors, len(les), more)
	}
}

// Continuing past a failed statement must not panic on what it left
// half-built, nor ever hand back a program.
func TestLowerHostileAfterFailure(t *testing.T) {
	for name, body := range map[string]string{
		"for header fails, body uses variable": `FOR i := ghost TO 10 DO x := i; END_FOR;`,
		"for var undeclared":                   `FOR k := 0 TO 10 DO x := k; END_FOR;`,
		"case selector fails":                  `CASE ghost OF 1: x := 1; 2: x := 2; ELSE x := 3; END_CASE;`,
		"if cond fails then nested":            `IF ghost THEN x := 1; ELSE x := nope; END_IF;`,
		"while fails":                          `WHILE ghost DO x := 1; END_WHILE;`,
		"call of undeclared then member":       `fb1(IN := 1); x := fb1.Q;`,
		"failed assign then reuse":             `y := 1; x := y; y := y + 1;`,
	} {
		t.Run(name, func(t *testing.T) {
			src := "PROGRAM P\nVAR x : INT; i : INT; END_VAR\n" + body + "\nx := 1 + bad2;\nEND_PROGRAM"
			p, err := lowerAllSrc(t, src)
			if p != nil || err == nil {
				t.Fatalf("want nil program and an error, got %v %v", p, err)
			}
			if les, _ := AllLowerErrors(err); len(les) == 0 {
				t.Fatalf("no positioned errors: %v", err)
			}
		})
	}
}
