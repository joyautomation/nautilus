package writer

import (
	"regexp"
	"strings"
	"testing"
)

// The words TRUE and FALSE never leave the writer in logic: Logix reads a
// tag of that name there (measured: with a tag True at 0, `y := True` gave
// 0), and an import makes such tags. Every BOOL literal goes as 1 or 0, or
// the write is refused, whichever way the project spells it.
func TestTheWordsTrueAndFalseNeverLeaveTheWriterInLogic(t *testing.T) {
	ext := func(body string) string {
		return "PROGRAM P\nVAR_EXTERNAL\n  b : BOOL; c : BOOL; n : DINT; y : BOOL; r : REAL;\nEND_VAR\n" + body + "\nEND_PROGRAM\n"
	}
	ld := func(rung string) string { return ext("LD\n  RUNG r1 " + rung + "\nEND_LD") }
	fn := "FUNCTION_BLOCK Gate\nVAR_INPUT Pw : BOOL; Go : BOOL := TRUE; Off : BOOL := false; END_VAR\nVAR_OUTPUT Run : BOOL; END_VAR\nVAR Seen : BOOL := True; END_VAR\nRun := Go AND NOT Off OR Seen = TRUE;\nIF Go = FALSE THEN Run := true; END_IF;\nEND_FUNCTION_BLOCK\n"
	for _, c := range []struct {
		name, path, src string
		libs            []string
	}{
		{"ST assignment", "p.st", ext("y := TRUE;\nb := false;"), nil},
		{"ST IF", "p.st", ext("IF b = TRUE THEN y := 1; END_IF;\nIF c <> False THEN y := 0; END_IF;"), nil},
		{"ST nested expression", "p.st", ext("y := (b AND TRUE) OR NOT (c OR FALSE);"), nil},
		{"ST CASE", "p.st", ext("CASE n OF\n 1: y := TRUE;\n 2: y := FALSE;\nEND_CASE;"), nil},
		{"ST WHILE", "p.st", ext("WHILE b = TRUE DO n := n + 1; IF n > 5 THEN b := FALSE; END_IF; END_WHILE;"), nil},
		{"ST FOR", "p.st", ext("FOR n := 0 TO 3 DO y := TRUE; END_FOR;"), nil},
		{"ST a call's argument", "p.st", "PROGRAM P\nVAR_EXTERNAL\n  g : Gate; y : BOOL;\nEND_VAR\ng(Go := TRUE, Off := FALSE);\ny := g.Run;\nEND_PROGRAM\n", []string{fn}},
		{"a block's body and defaults", "p.ld", "PROGRAM P\nVAR_EXTERNAL\n  g : Gate; b : BOOL;\nEND_VAR\nLD\n  RUNG r1 b g:Gate(Go := TRUE, Off := FALSE) ( b )\nEND_LD\nEND_PROGRAM\n", []string{fn}},
		{"ladder compare, TRUE", "p.ld", ld("EQ(b, TRUE) ( y )"), nil},
		{"ladder compare, FALSE", "p.ld", ld("NE(b, FALSE) ( y )"), nil},
		{"ladder compare, the literal first", "p.ld", ld("EQ(true, b) ( y )"), nil},
		{"ladder compare, negated", "p.ld", ld("/EQ(b, False) ( y )"), nil},
		{"ladder compare, an expression", "p.ld", ld("EQ(b AND TRUE, c) ( y )"), nil},
		{"CMP text", "p.ld", ld("EQ(b = TRUE, c) ( y )"), nil},
		{"CMP text, a compare of numbers", "p.ld", ld("GT(n + 1, 3) ( y )"), nil},
		{"CPT text", "p.ld", ld("b { n := n + 1 } ( y )"), nil},
		{"MOVE", "p.ld", ld("b { y := TRUE } ( c )"), nil},
		{"MOVE, FALSE", "p.ld", ld("b { y := FALSE } ( c )"), nil},
		{"a coil's rung", "p.ld", ld("b ( y )"), nil},
		{"a set coil", "p.ld", ld("b (S y )"), nil},
		{"FBD literal input", "p.fbd", ext("FBD\n  NETWORK\n  y := TRUE\nEND_FBD"), nil},
		{"FBD compare", "p.fbd", ext("FBD\n  NETWORK\n  y := EQ(b, TRUE)\nEND_FBD"), nil},
		{"FBD expression", "p.fbd", ext("FBD\n  NETWORK\n  y := AND(b, FALSE)\nEND_FBD"), nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, diags, err := WriteRoutine(c.path, c.src, Options{Controller: "C", Program: "P", Libs: c.libs})
			if err != nil || len(diags) > 0 {
				return // refused: nothing is sent
			}
			for _, m := range regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`).FindAllStringSubmatch(string(doc), -1) {
				if w := regexp.MustCompile(`(?i)\b(TRUE|FALSE)\b`).FindString(m[1]); w != "" {
					t.Errorf("the word %s leaves in %q", w, strings.TrimSpace(m[1]))
				}
			}
		})
	}
	// The whole project's form carries a block's definition, body and defaults.
	whole := "PROGRAM P\nVAR_EXTERNAL\n  g : Gate; b : BOOL;\nEND_VAR\nLD\n  RUNG r1 b g:Gate(Go := TRUE, Off := FALSE) ( b )\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := Write(fn+whole, Options{Controller: "C", Program: "P"})
	if err != nil || len(diags) > 0 || !strings.Contains(string(doc), `Name="Gate"`) {
		t.Fatalf("the whole project: %v %v", err, diags)
	}
	for _, m := range regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`).FindAllStringSubmatch(string(doc), -1) {
		if w := regexp.MustCompile(`(?i)\b(TRUE|FALSE)\b`).FindString(m[1]); w != "" {
			t.Errorf("the whole project: the word %s leaves in %q", w, strings.TrimSpace(m[1]))
		}
	}
	// The compares above are refused, with what to use, and not sent.
	for _, src := range []string{ld("EQ(b, TRUE) ( y )"), ld("NE(false, b) ( y )"), ld("/EQ(b, FALSE) ( y )")} {
		_, diags, err := WriteRoutine("p.ld", src, Options{Controller: "C", Program: "P"})
		if err != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "has no form in a Logix compare") || !strings.Contains(diags[0].Message, "contact") {
			t.Errorf("%q: %v %v; want one refusal that says to use a contact", src, err, diags)
		}
	}
}
