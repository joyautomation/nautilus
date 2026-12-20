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
		refused         bool // the write is refused, and nothing is sent
	}{
		{"ST assignment", "p.st", ext("y := TRUE;\nb := false;"), nil, false},
		{"ST IF", "p.st", ext("IF b = TRUE THEN y := 1; END_IF;\nIF c <> False THEN y := 0; END_IF;"), nil, false},
		{"ST nested expression", "p.st", ext("y := (b AND TRUE) OR NOT (c OR FALSE);"), nil, false},
		{"ST CASE", "p.st", ext("CASE n OF\n 1: y := TRUE;\n 2: y := FALSE;\nEND_CASE;"), nil, false},
		{"ST WHILE", "p.st", ext("WHILE b = TRUE DO n := n + 1; IF n > 5 THEN b := FALSE; END_IF; END_WHILE;"), nil, false},
		{"ST FOR", "p.st", ext("FOR n := 0 TO 3 DO y := TRUE; END_FOR;"), nil, false},
		{"ST a call's argument", "p.st", "PROGRAM P\nVAR_EXTERNAL\n  g : Gate; y : BOOL;\nEND_VAR\ng(Go := TRUE, Off := FALSE);\ny := g.Run;\nEND_PROGRAM\n", []string{fn}, false},
		{"a block's body and defaults", "p.ld", "PROGRAM P\nVAR_EXTERNAL\n  g : Gate; b : BOOL;\nEND_VAR\nLD\n  RUNG r1 b g:Gate(Go := TRUE, Off := FALSE) ( b )\nEND_LD\nEND_PROGRAM\n", []string{fn}, false},
		{"ladder compare, TRUE", "p.ld", ld("EQ(b, TRUE) ( y )"), nil, true},
		{"ladder compare, FALSE", "p.ld", ld("NE(b, FALSE) ( y )"), nil, true},
		{"ladder compare, the literal first", "p.ld", ld("EQ(true, b) ( y )"), nil, true},
		{"ladder compare, negated", "p.ld", ld("/EQ(b, False) ( y )"), nil, true},
		{"ladder compare, an expression", "p.ld", ld("EQ(b AND TRUE, c) ( y )"), nil, false},
		{"CMP text", "p.ld", ld("EQ(b = TRUE, c) ( y )"), nil, false},
		{"CMP text, a compare of numbers", "p.ld", ld("GT(n + 1, 3) ( y )"), nil, false},
		{"CPT text", "p.ld", ld("b { n := n + 1 } ( y )"), nil, false},
		{"MOVE", "p.ld", ld("b { y := TRUE } ( c )"), nil, false},
		{"MOVE, FALSE", "p.ld", ld("b { y := FALSE } ( c )"), nil, false},
		{"a coil's rung", "p.ld", ld("b ( y )"), nil, false},
		{"a contact on the literal", "p.ld", ld("TRUE ( y )"), nil, true},
		{"a negated contact on the literal", "p.ld", ld("/FALSE ( y )"), nil, true},
		{"a contact on the literal, lower case, in series", "p.ld", ld("b true ( y )"), nil, true},
		{"a coil on the literal", "p.ld", ld("b ( TRUE )"), nil, true},
		{"a set coil on the literal", "p.ld", ld("b (S false )"), nil, true},
		{"a set coil", "p.ld", ld("b (S y )"), nil, false},
		{"FBD literal input", "p.fbd", ext("FBD\n  NETWORK\n  y := TRUE\nEND_FBD"), nil, false},
		{"FBD compare", "p.fbd", ext("FBD\n  NETWORK\n  y := EQ(b, TRUE)\nEND_FBD"), nil, true},
		{"FBD expression", "p.fbd", ext("FBD\n  NETWORK\n  y := AND(b, FALSE)\nEND_FBD"), nil, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, diags, err := WriteRoutine(c.path, c.src, Options{Controller: "C", Program: "P", Libs: c.libs})
			if refused := err != nil || len(diags) > 0; refused != c.refused {
				t.Fatalf("refused = %v, want %v: %v %v", refused, c.refused, err, diags)
			}
			if c.refused {
				return // nothing is sent
			}
			if w := wordsInL5X(string(doc)); w != "" {
				t.Errorf("the word leaves in %s", w)
			}
		})
	}
	// The whole project's form carries a block's definition, body and defaults.
	whole := "PROGRAM P\nVAR_EXTERNAL\n  g : Gate; b : BOOL;\nEND_VAR\nLD\n  RUNG r1 b g:Gate(Go := TRUE, Off := FALSE) ( b )\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := Write(fn+whole, Options{Controller: "C", Program: "P"})
	if err != nil || len(diags) > 0 || !strings.Contains(string(doc), `Name="Gate"`) {
		t.Fatalf("the whole project: %v %v", err, diags)
	}
	if w := wordsInL5X(string(doc)); w != "" {
		t.Errorf("the whole project: the word leaves in %s", w)
	}
	// A refusal says what to use: the operand's own contact, negated for the
	// other state, whichever side the literal is on and however the element
	// is negated; any other compare only says a BOOL literal has no form.
	for _, c := range []struct{ rung, want string }{
		{"EQ(b, TRUE) ( y )", "use a contact on b instead"},
		{"EQ(b, FALSE) ( y )", "use a negated contact on b instead"},
		{"NE(b, TRUE) ( y )", "use a negated contact on b instead"},
		{"NE(false, c) ( y )", "use a contact on c instead"},
		{"/EQ(c, FALSE) ( y )", "use a contact on c instead"},
		{"/NE(b, FALSE) ( y )", "use a negated contact on b instead"},
		{"GT(n, TRUE) ( y )", ""},
		{"LE(FALSE, n) ( y )", ""},
	} {
		_, diags, err := WriteRoutine("p.ld", ld(c.rung), Options{Controller: "C", Program: "P"})
		if err != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "has no form in a Logix compare") {
			t.Errorf("%q: %v %v; want one refusal", c.rung, err, diags)
			continue
		}
		if m := diags[0].Message; c.want != "" && !strings.Contains(m, c.want) || c.want == "" && strings.Contains(m, "contact") {
			t.Errorf("%q: %q, want advice %q", c.rung, m, c.want)
		}
	}
	// A contact or a coil on the literal is refused, and says so.
	for _, rung := range []string{"TRUE ( y )", "/FALSE ( y )", "b true ( y )", "b ( TRUE )"} {
		_, diags, err := WriteRoutine("p.ld", ld(rung), Options{Controller: "C", Program: "P"})
		if err != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "has no form as a contact or a coil") {
			t.Errorf("%q: %v %v; want one refusal", rung, err, diags)
		}
	}
}

// wordsInL5X is the first place the word TRUE or FALSE is in the L5X, where
// Logix would read it as a tag: in any CDATA, and in an attribute that holds a
// reference (an FBD operand, a value).
func wordsInL5X(doc string) string {
	word := regexp.MustCompile(`(?i)\b(TRUE|FALSE)\b`)
	for _, m := range regexp.MustCompile(`(?s)<!\[CDATA\[(.*?)\]\]>`).FindAllStringSubmatch(doc, -1) {
		if word.MatchString(m[1]) {
			return "CDATA " + strings.TrimSpace(m[1])
		}
	}
	for _, m := range regexp.MustCompile(`(?:Operand|Value|Text|Expression|Source|Param)="([^"]*)"`).FindAllStringSubmatch(doc, -1) {
		if word.MatchString(m[1]) {
			return "attribute " + m[0]
		}
	}
	return ""
}
