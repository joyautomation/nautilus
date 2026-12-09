package writer

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// nestLEFT is n LEFTs around a STRING: n calls deep.
func nestLEFT(n int, inner string) string {
	for range n {
		inner = "LEFT(IN := " + inner + ", L := 5)"
	}
	return inner
}

// nestF is n calls of f around inner, each with rest after it.
func nestF(n int, f, inner, rest string) string {
	for range n {
		inner = f + "(" + inner + rest + ")"
	}
	return inner
}

// nestedLib holds what the cases below call: a FUNCTION that writes a tag
// (W), one that reads a STRING (P), an FB with two STRING inputs (H) and
// one with an in-out (H2).
const nestedLib = "FUNCTION W : INT\nVAR_EXTERNAL N : DINT; END_VAR\nN := N + 1;\nW := 1;\nEND_FUNCTION\n" +
	"FUNCTION P : INT\nVAR_INPUT a : STRING; END_VAR\nP := LEN(a);\nEND_FUNCTION\n" +
	"FUNCTION_BLOCK H\nVAR_INPUT a : STRING; c : STRING; END_VAR\nVAR_OUTPUT y : STRING; END_VAR\ny := CONCAT(a, c);\nEND_FUNCTION_BLOCK\n" +
	"FUNCTION_BLOCK H2\nVAR_IN_OUT io : INT; END_VAR\nio := io + 1;\nEND_FUNCTION_BLOCK\n"

const nestedVars = "s : STRING; l : INT; ui : UINT; d : DINT; x : REAL; lx : LREAL; h : H; ct : CTU; h2 : H2; rt : R_TRIG; arr : ARRAY[0..300] OF INT; ba : ARRAY[0..300] OF BOOL;"

// writeNested writes one statement in a program over nestedVars (and
// extra), and returns its block from VAR_TEMP (or BEGIN when it has none)
// to its end, blank lines out, and the diagnostics.
func writeNested(t *testing.T, extra, body string) (string, []Diag) {
	t.Helper()
	src := "PROGRAM main\nVAR_EXTERNAL Msg : STRING; Go : BOOL; N : DINT; END_VAR\nVAR\n" + nestedVars + extra + "\nEND_VAR\n" + body + "\nEND_PROGRAM\n"
	in := stringsInput(src)
	in.Programs[0].Libs = []string{nestedLib}
	out, diags, err := Write(in)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range out.Files {
		if f.Path != "naut_main.scl" {
			continue
		}
		s := string(f.Data)
		i := strings.Index(s, "VAR_TEMP")
		if i < 0 {
			i = strings.Index(s, "BEGIN")
		}
		var keep []string
		for _, l := range strings.Split(s[i:], "\n") {
			if l = strings.TrimSpace(l); l != "" && l != "BEGIN" && l != "END_VAR" && l != "END_FUNCTION_BLOCK" {
				keep = append(keep, l)
			}
		}
		return strings.Join(keep, "\n"), diags
	}
	return "", diags
}

// sclLEFT is nestLEFT as the writer writes it, around inner.
func sclLEFT(n int, inner string) string { return nestLEFT(n, inner) }

const tagMsg = `"naut_Tags".Msg`

// callDepthOracle measures call depth by another method than
// textCallDepth: literals blanked, then the innermost parentheses folded
// into a token carrying their depth, until none is left.
func callDepthOracle(s string) int {
	s = regexp.MustCompile(`'(\$.|[^'$])*'`).ReplaceAllString(s, "''")
	inner := regexp.MustCompile(`("[^"]*"|#?[A-Za-z_][A-Za-z0-9_]*)?\s*\(([^()]*)\)`)
	tok := regexp.MustCompile(`«(\d+)»`)
	for strings.Contains(s, "(") {
		s = inner.ReplaceAllStringFunc(s, func(m string) string {
			sub := inner.FindStringSubmatch(m)
			d := 0
			for _, k := range tok.FindAllStringSubmatch(sub[2], -1) {
				n, _ := strconv.Atoi(k[1])
				d = max(d, n)
			}
			name := strings.TrimLeft(sub[1], "#")
			if name != "" && !callKeywords[strings.ToUpper(name)] {
				d++
			}
			return "«" + strconv.Itoa(d) + "»"
		})
	}
	d := 0
	for _, k := range tok.FindAllStringSubmatch(s, -1) {
		n, _ := strconv.Atoi(k[1])
		d = max(d, n)
	}
	return d
}

// #1374: no statement the writer writes nests calls past TIA's 7, however
// deep the program does. Up to 7 is written as it is.
func TestNestedCallsAreHoistedPastSeven(t *testing.T) {
	for _, n := range []int{7, 8, 9, 14} {
		body := fmt.Sprintf("Msg := %s;\n", nestLEFT(n, "Msg"))
		src, diags, _ := writeMain(t, body)
		if len(diags) > 0 {
			t.Fatalf("n=%d: %v", n, diags)
		}
		deepest := 0
		for _, l := range strings.Split(src, "\n") {
			deepest = max(deepest, callDepthOracle(l))
		}
		if want := min(n, maxCallNest); deepest != want {
			t.Errorf("n=%d: deepest line %d calls deep, want %d:\n%s", n, deepest, want, src)
		}
		temps := strings.Count(src, "naut_nc")
		if (n <= maxCallNest) != (temps == 0) {
			t.Errorf("n=%d: %d mentions of naut_nc", n, temps)
		}
	}
}

// The oracle agrees with itself on what it is for: a check of the check.
func TestCallDepthOracle(t *testing.T) {
	for s, want := range map[string]int{
		"a := 1;":                           0,
		"a := LEFT(IN := (b + c), L := 1);": 1,
		`a := "f"(x := LEN(s));`:            2,
		"a := NOT (b AND c);":               0,
		"a := CONCAT('f(f(f(', s);":         1,
	} {
		if got := callDepthOracle(s); got != want {
			t.Errorf("oracle %q = %d, want %d", s, got, want)
		}
	}
}

// textCallDepth's corners: a quoted FUNCTION name is a call, a literal
// (its $-escapes included) and a comment are not, nor is a keyword's
// parenthesis.
func TestTextCallDepth(t *testing.T) {
	for s, want := range map[string]int{
		`#l := "naut_STR_LINT"("naut_STR_LINT"(#s));`:                   2,
		`#s := CONCAT(IN1 := 'it$'s(', IN2 := LEFT(IN := #s, L := 1));`: 2,
		`#s := 'f(f(f(f(f(f(f(f(';`:                                     0,
		`#s := '$$'; #t := LEFT(IN := #s, L := 1);`:                     1,
		`#b := NOT(#c) AND(#d);`:                                        0,
		`#h(a := #s); // f(f(f(`:                                        1,
		"#a := LEFT(IN := LEFT(IN := #s,\n L := 1), L := 1);":           2,
	} {
		if got := textCallDepth(s); got != want {
			t.Errorf("textCallDepth(%q) = %d, want %d", s, got, want)
		}
	}
}

// The temps are assigned innermost first, ahead of the statement.
func TestNestedCallsKeepEvaluationOrder(t *testing.T) {
	body := fmt.Sprintf("Msg := CONCAT(%s, %s);\n", nestLEFT(8, "'a'"), nestLEFT(8, "'b'"))
	src, diags, _ := writeMain(t, body)
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	a, b := strings.Index(src, "'a'"), strings.Index(src, "'b'")
	if a < 0 || b < 0 || a > b {
		t.Fatalf("the first operand must be computed before the second:\n%s", src)
	}
	if !strings.Contains(src, "naut_nc1 :=") || !strings.Contains(src, "naut_nc2 :=") {
		t.Fatalf("temps missing:\n%s", src)
	}
}

// What is hoisted, written whole: the temp's type is nautilus's type of
// the value, and only the deepest argument goes.
func TestNestedCallsGolden(t *testing.T) {
	maxD := func(n int, v, lit string) string {
		s := v
		for range n {
			s = "MAX(IN1 := " + s + ", IN2 := " + lit + ")"
		}
		return s
	}
	for _, c := range []struct{ name, extra, st, want string }{
		{"DINT", "", "d := " + nestF(8, "MAX", "d", ", d") + ";",
			"VAR_TEMP\nnaut_nc1 : DINT;\n#naut_nc1 := " + maxD(7, "#d", "#d") + ";\n#d := MAX(IN1 := #naut_nc1, IN2 := #d);"},
		{"UINT with a literal it holds", "", "ui := " + nestF(8, "MAX", "ui", ", 0") + ";",
			"VAR_TEMP\nnaut_nc1 : UINT;\n#naut_nc1 := " + maxD(7, "#ui", "0") + ";\n#ui := MAX(IN1 := #naut_nc1, IN2 := 0);"},
		{"INT with a literal it holds", "", "l := " + nestF(8, "MAX", "l", ", 32767") + ";",
			"VAR_TEMP\nnaut_nc1 : INT;\n#naut_nc1 := " + maxD(7, "#l", "32767") + ";\n#l := MAX(IN1 := #naut_nc1, IN2 := 32767);"},
		{"LREAL with a literal", "", "lx := " + nestF(8, "MAX", "lx", ", 0.1") + ";",
			"VAR_TEMP\nnaut_nc1 : LREAL;\n#naut_nc1 := MAX(IN1 := "},
		{"SEL's values, its selector aside", "", "l := MAX(l, " + nestF(6, "MAX", "SEL(Go, l, l)", ", l") + ");",
			"VAR_TEMP\nnaut_nc1 : INT;\n#naut_nc1 := MAX(IN1 := "},
		{"STRING, the deepest argument only", "", "Msg := CONCAT(LEFT(IN := Msg, L := 1), " + nestLEFT(7, "Msg") + ");",
			"VAR_TEMP\nnaut_nc1 : String;\n#naut_nc1 := " + sclLEFT(7, tagMsg) + ";\n" + tagMsg + " := CONCAT(IN1 := LEFT(IN := " + tagMsg + ", L := 1), IN2 := #naut_nc1);"},
		{"a variable named naut_nc1", " naut_nc1 : INT;", "Msg := " + nestLEFT(8, "Msg") + ";",
			"VAR_TEMP\nnaut_nc2 : String;\n#naut_nc2 := " + sclLEFT(7, tagMsg) + ";\n" + tagMsg + " := LEFT(IN := #naut_nc2, L := 5);"},
		{"WHILE: recomputed before each pass", "", "WHILE LEN(" + nestLEFT(8, "Msg") + ") > 1 DO Msg := 'a'; END_WHILE;",
			"VAR_TEMP\nnaut_nc1 : String;\nWHILE TRUE DO\n#naut_nc1 := " + sclLEFT(7, tagMsg) + ";\nIF NOT (LEN(LEFT(IN := #naut_nc1, L := 5)) > 1) THEN\nEXIT;\nEND_IF;\n" + tagMsg + " := 'a';\nEND_WHILE;"},
		{"FOR: the bound once", "", "FOR l := 1 TO LEN(" + nestLEFT(8, "Msg") + ") DO Msg := 'a'; END_FOR;",
			"VAR_TEMP\nnaut_nc1 : String;\nnaut_for_c1 : LINT;\nnaut_for_e2 : LINT;\nnaut_for_r3 : BOOL;\n#naut_nc1 := " + sclLEFT(7, tagMsg) + ";\n#naut_for_c1 := 1;\n#naut_for_e2 := INT_TO_LINT(LEN(LEFT(IN := #naut_nc1, L := 5)));"},
		{"CASE: the selector", "", "CASE LEN(" + nestLEFT(8, "Msg") + ") OF 1: Msg := 'a'; END_CASE;",
			"VAR_TEMP\nnaut_nc1 : String;\n#naut_nc1 := " + sclLEFT(7, tagMsg) + ";\nCASE LEN(LEFT(IN := #naut_nc1, L := 5)) OF\n1:\n" + tagMsg + " := 'a';\nEND_CASE;"},
		{"an FB's input", "", "h(a := Msg, c := " + nestLEFT(8, "Msg") + ");",
			"VAR_TEMP\nnaut_nc1 : String;\n#h.a := " + tagMsg + ";\n#naut_nc1 := " + sclLEFT(7, tagMsg) + ";\n#h.c := LEFT(IN := #naut_nc1, L := 5);\n#h();"},
		{"a FUNCTION's argument: the FUNCTION is the eighth call", "", "l := P(" + nestLEFT(7, "Msg") + ");",
			"VAR_TEMP\nnaut_nc1 : String;\n#naut_nc1 := " + sclLEFT(7, tagMsg) + ";\n#l := \"naut_P\"(a := #naut_nc1);"},
	} {
		got, diags := writeNested(t, c.extra, c.st)
		if len(diags) > 0 {
			t.Errorf("%s: %v", c.name, diags)
			continue
		}
		if !strings.HasPrefix(got, c.want) {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.want)
		}
	}
}

// Refused by line, with what to do: a temp nautilus would type otherwise
// than the writer (the temp is a new store), a call TIA may or may not
// skip, an order the hoist cannot keep, and what has no statement ahead
// of it to go in.
func TestNestedCallsRefused(t *testing.T) {
	const mixed = "an inner value whose type the writer cannot name as nautilus types it"
	for _, c := range []struct{ name, st, want string }{
		{"MAX of INT and UINT (DINT in nautilus)", "d := " + nestF(7, "MAX", "MAX(l, ui)", ", l") + ";", mixed},
		{"MIN of UINT and INT", "d := " + nestF(7, "MIN", "MIN(ui, l)", ", ui") + ";", mixed},
		{"MAX of an INT and a literal past it", "d := " + nestF(8, "MAX", "l", ", 40000") + ";", mixed},
		{"MAX of an INT and a literal one past it (32767 is written)", "d := " + nestF(8, "MAX", "l", ", 32768") + ";", mixed},
		{"SEL of INT and UINT", "d := MAX(l, " + nestF(6, "MAX", "SEL(Go, l, ui)", ", l") + ");", mixed},
		{"LIMIT of INT and UINT", "d := MAX(l, " + nestF(6, "MAX", "LIMIT(l, ui, l)", ", l") + ");", mixed},
		{"MAX of REAL and DINT (LREAL in nautilus)", "lx := " + nestF(8, "MAX", "MAX(x, d)", ", x") + ";", mixed},
		{"MAX of a REAL and a literal (not a REAL's value in nautilus)", "x := " + nestF(8, "MAX", "x", ", 0.1") + ";", mixed},
		{"SHL of MAX of INT and UINT", "d := MAX(l, SHL(MAX(l, " + nestF(3, "MAX", "ui", ", ui") + "), 1));", mixed},
		{"REAL times DINT (LREAL in nautilus)", "lx := " + nestF(8, "MAX", "x * d", ", x") + ";", mixed},
		{"after a FUNCTION that writes a tag", "Msg := CONCAT(INT_TO_STRING(W()), " + nestLEFT(8, "Msg") + ");", "after a FUNCTION that writes a tag"},
		{"around a FUNCTION that writes a tag", "Msg := " + nestLEFT(8, "INT_TO_STRING(W())") + ";", "after a FUNCTION that writes a tag"},
		{"right of AND", "Go := Go AND LEN(" + nestLEFT(8, "Msg") + ") > 1;", "right of AND"},
		{"right of OR", "Go := Go OR LEN(" + nestLEFT(8, "Msg") + ") > 1;", "right of AND"},
		{"right of XOR", "Go := Go XOR LEN(" + nestLEFT(8, "Msg") + ") > 1;", "right of AND"},
		{"REPEAT's UNTIL", "REPEAT Msg := 'a'; UNTIL LEN(" + nestLEFT(8, "Msg") + ") > 1 END_REPEAT;", "nested more than 7 deep in a REPEAT's UNTIL"},
		{"an in-out bound to an element", "h2(io := arr[LEN(" + nestLEFT(8, "Msg") + ")]);", "nested more than 7 deep in what is bound to the in-out io of"},
		{"an output bound with =>", "rt(CLK := Go, Q => ba[LEN(" + nestLEFT(8, "Msg") + ")]);", "nested more than 7 deep in an output bound with => to rt"},
		{"a CTU's input after its first", "ct(CU := Go, PV := LEN(" + nestLEFT(8, "Msg") + "));", "nested more than 7 deep in an input of ct after its first"},
	} {
		got, diags := writeNested(t, "", c.st)
		if len(diags) == 0 || !strings.Contains(diags[0].Message, c.want) || !strings.Contains(diags[0].Message, "into a variable") || diags[0].Line != 6 {
			t.Errorf("%s: %v\n%s", c.name, diags, got)
		}
	}
	// On the left of AND it runs every time: hoisted.
	if _, diags := writeNested(t, "", "Go := LEN("+nestLEFT(8, "Msg")+") > 1 AND Go;"); len(diags) > 0 {
		t.Error(diags)
	}
}

// What the hoist does not measure (the conversions wide integer
// arithmetic adds) is measured in the written body: refused, never
// written past 7. A literal's parentheses are not calls.
func TestNestedCallsGate(t *testing.T) {
	_, diags := writeNested(t, "", "l := LEN("+nestLEFT(6, "Msg")+") + 1;")
	if len(diags) == 0 || !strings.Contains(diags[0].Message, "calls nested more than 7 deep, which TIA refuses") || diags[0].Line != 6 {
		t.Errorf("wide arithmetic 9 deep: %v", diags)
	}
	got, diags := writeNested(t, "", "Msg := CONCAT('f(f(f(f(f(f(f(f(', Msg);")
	if len(diags) > 0 || !strings.Contains(got, "CONCAT(IN1 := 'f(f(f(f(f(f(f(f(', IN2 := "+tagMsg+")") {
		t.Errorf("a literal's parentheses: %v\n%s", diags, got)
	}
	got, diags = writeNested(t, "", "Msg := CONCAT('it$'s', "+nestLEFT(7, "Msg")+");")
	if len(diags) > 0 || !strings.Contains(got, "#naut_nc1 := "+sclLEFT(7, tagMsg)+";") {
		t.Errorf("a $' in a literal: %v\n%s", diags, got)
	}
}

// An ELSIF condition is evaluated only when the ones before are FALSE:
// its temps go in the ELSE.
func TestNestedCallsInElsif(t *testing.T) {
	body := fmt.Sprintf("IF Go THEN Msg := 'x'; ELSIF LEN(%s) > 1 THEN Msg := 'y'; END_IF;\n", nestLEFT(8, "Msg"))
	src, diags, _ := writeMain(t, body)
	if len(diags) > 0 {
		t.Fatal(diags)
	}
	i, j := strings.Index(src, "ELSE"), strings.Index(src, "naut_nc1 :=")
	if i < 0 || j < i {
		t.Fatalf("the hoist must be inside the ELSE:\n%s", src)
	}
}
