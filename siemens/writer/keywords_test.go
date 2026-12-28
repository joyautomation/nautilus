package writer

import (
	"regexp"
	"strings"
	"testing"
)

// #2194: a variable named like an SCL keyword is written quoted, in its
// declaration and at each use; other names stay as they are.
func TestSCLKeywordNamesAreQuoted(t *testing.T) {
	const lib = `FUNCTION_BLOCK Hold
VAR_INPUT Counter : BOOL; END_VAR
VAR_IN_OUT Eno : INT; END_VAR
VAR Nil : BOOL; END_VAR
Nil := Counter;
IF Nil THEN Eno := Eno + 1; END_IF;
END_FUNCTION_BLOCK
`
	out, diags := writePOU(t, `PROGRAM P
VAR
  Timer : TON;
  Exit_ : BOOL;
  Ret_Val : Hold;
  plain : INT;
END_VAR
Timer(IN := Exit_, PT := T#1s);
Ret_Val(Counter := Timer.Q, Eno := plain);
END_PROGRAM
`, lib)
	for _, d := range diags {
		t.Fatalf("diag: %+v", d)
	}
	var all strings.Builder
	for _, f := range out.Files {
		all.Write(f.Data)
	}
	scl := all.String()
	for _, want := range []string{
		`"Timer" : TON_TIME;`, `#"Timer"(`, // FB instance
		`"Counter" : BOOL;`, `#"Counter"`, // input
		`"Eno" : INT;`, `#"Eno" := `, // in/out
		`"Nil" : BOOL;`, `#"Nil" := `, // local
		`"Ret_Val" : `, `#"Ret_Val"(`,
		`#plain`, `#Exit_`,
	} {
		if !strings.Contains(scl, want) {
			t.Errorf("no %s", want)
		}
	}
	bare := regexp.MustCompile(`(^|[^"A-Za-z0-9_])#?(Timer|Counter|Eno|Nil|Ret_Val)([^"A-Za-z0-9_]|$)`)
	for _, line := range strings.Split(scl, "\n") {
		if code, _, _ := strings.Cut(line, "//"); bare.MatchString(code) {
			t.Errorf("unquoted: %s", line)
		}
	}
	if t.Failed() {
		t.Log(scl)
	}
}
