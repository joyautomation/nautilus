package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// Strings on the Logix target (#1842): the forms the writer writes, and
// everything else refused by name.

const strLib = `TYPE
  STRING12 : STRING; (* @logix STRING 12 *)
  Bare : STRING;
  Slot : STRUCT
    tag : STRING;
    value : DINT;
  END_STRUCT;
END_TYPE
`

func strProg(decls, body string) string {
	return "PROGRAM P\nVAR\n  s : STRING; t : STRING; u : STRING12; n : DINT; i : INT; r : REAL; b : BOOL; sl : Slot;\n" + decls + "END_VAR\n" + body + "\nEND_PROGRAM\n"
}

func TestStringsWritten(t *testing.T) {
	src := strProg("", `s := CONCAT(t, u);
u := DINT_TO_STRING(n);
n := STRING_TO_DINT(sl.tag);
i := STRING_TO_INT(s);
r := STRING_TO_REAL(u);
IF LEN(s) > 0 AND s = sl.tag THEN b := s <> t; END_IF;
t := sl.tag;
s := CONCAT(S, t);`)
	var warns []string
	doc, diags, err := WriteST(src, Options{Controller: "C", Libs: []string{strLib}, Warn: func(s string) { warns = append(warns, s) }})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %s", err, joinDiags(diags))
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	text := f.Controller.Programs[0].Routines[0].Text
	for _, want := range []string{
		"CONCAT(t, u, s);", "DTOS(n, u);", "STOD(sl.tag, n);", "STOD(s, i);", "STOR(u, r);",
		"IF ((s.LEN > 0) AND (s = sl.tag)) THEN", "b := s <> t;", "COP(sl.tag, t, 1);", "CONCAT(s, t, s);",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("routine lacks %q:\n%s", want, text)
		}
	}
	// The string type goes back as a StringFamily type of its length;
	// the structure's string member is a STRING, starting empty.
	var str12, slot bool
	for _, d := range f.Controller.DataTypes {
		if n, ok := l5x.StringLength(d); ok && d.Name == "STRING12" && n == 12 {
			str12 = true
		}
		if d.Name == "Slot" && len(d.Members) == 2 && d.Members[0].DataType == "STRING" {
			slot = true
		}
	}
	if !str12 || !slot {
		t.Errorf("data types %+v: want STRING12 (StringFamily, 12) and Slot with a STRING member", f.Controller.DataTypes)
	}
	if !strings.Contains(string(doc), `<DataValueMember Name="DATA" DataType="STRING" Radix="ASCII">`) {
		t.Errorf("sl's string member has no empty value:\n%s", doc)
	}
	for _, tg := range f.Controller.Programs[0].Tags {
		if (tg.Name == "s" || tg.Name == "u") && tg.Radix != "" {
			t.Errorf("string tag %s has a radix %q (a structure takes none)", tg.Name, tg.Radix)
		}
	}
	if len(warns) != 6 || !strings.HasPrefix(warns[4], "a string = or <>: on texts that differ") || !strings.HasPrefix(warns[5], "CONCAT's append form: on a destination that is also its first operand") {
		t.Errorf("warnings %q, want one each for CONCAT, DTOS, STOD, STOR, the compare and the append form", warns)
	}
}

// The warning is switched off as every Logix warning is: by @allow over
// its scope, or the project's check.disable (Options.Quiet).
func TestStringUnmeasuredSilenceable(t *testing.T) {
	body := "s := CONCAT(t, u);"
	for name, c := range map[string]struct {
		src   string
		quiet map[string]bool
	}{
		"allow": {"(* @allow logix/string-unmeasured: measured on our controller *)\n" + strProg("", body), nil},
		"quiet": {strProg("", body), map[string]bool{StringUnmeasuredRule: true}},
	} {
		var warns []string
		_, diags, err := WriteST(c.src, Options{Controller: "C", Libs: []string{strLib}, Quiet: c.quiet, Warn: func(s string) { warns = append(warns, s) }})
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %s", name, err, joinDiags(diags))
		}
		if len(warns) != 0 {
			t.Errorf("%s: warnings %q", name, warns)
		}
	}
	if w, known := IsWarningRule(StringUnmeasuredRule); !w || !known {
		t.Errorf("%s is not a warning rule", StringUnmeasuredRule)
	}
}

func TestStringsRefused(t *testing.T) {
	cases := []struct{ name, decls, body, rule, mention string }{
		{"nested CONCAT", "", "s := CONCAT(CONCAT(t, u), t);", ruleST, "#1842"},
		{"CONCAT in an expression", "", "b := CONCAT(t, u) = s;", ruleST, "compared only with another string tag"},
		{"ordering compare", "", "b := s < t;", ruleST, "an ordering compare of strings is not mapped until measured"},
		{"compare across types", "", "b := s = u;", ruleST, "= of a STRING and a STRING12: a compare across string types"},
		{"CONCAT of three", "", "s := CONCAT(t, u, t);", ruleST, "takes 2 operands"},
		{"CONCAT into its second operand", "", "s := CONCAT(t, S);", ruleST, "s is both the destination and an operand other than CONCAT's first"},
		{"CONCAT into both operands", "", "s := CONCAT(s, s);", ruleST, "s is both the destination and an operand other than CONCAT's first"},
		{"CONCAT into a DINT", "", "n := CONCAT(t, u);", ruleST, "n is not one"},
		{"conversion nested", "", "n := STRING_TO_DINT(s) + 1;", ruleConversion, "DTOS, STOD, STOR"},
		{"STOD into a REAL", "", "r := STRING_TO_DINT(s);", ruleConversion, "only into a DINT tag"},
		{"DTOS of an INT", "", "s := DINT_TO_STRING(i);", ruleConversion, "DINT tag, member or element"},
		{"DTOS of an expression", "", "s := DINT_TO_STRING(n + 1);", ruleConversion, "tag of its own"},
		{"DTOS of a literal", "", "s := DINT_TO_STRING(5);", ruleConversion, "tag of its own"},
		{"overloaded TO_STRING", "", "s := TO_STRING(n);", ruleConversion, "DTOS, STOD, STOR"},
		{"string literal", "", "s := 'abc';", ruleType, "string literal"},
		{"copy into another string type", "", "u := s;", ruleDataOp, "a copy of a STRING into a STRING12"},
		{"LEN of a literal", "", "n := LEN('abc');", ruleST, ".LEN of a string tag"},
		{"MID", "", "s := MID(t, 2, 1);", ruleST, "not mapped until measured"},
		{"FIND", "", "n := FIND(t, u);", ruleST, "not mapped until measured"},
		{"LEFT", "", "s := LEFT(t, 2);", ruleST, "no Logix string instruction"},
		{"initial value too long", "  v : STRING12 := 'abcdefghijklm';\n", "", ruleInit, "13 characters, longer than STRING12's 12"},
		{"array of strings", "  a : ARRAY [0..3] OF STRING;\n", "", ruleArrayShape, "array of STRING"},
		{"alias with no length", "  w : Bare;\n", "", ruleType, "no length"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			diags, err := CheckST(strProg(c.decls, c.body), strLib)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			for _, d := range diags {
				if d.Rule == c.rule && strings.Contains(d.Message, c.mention) {
					return
				}
			}
			t.Errorf("want %s mentioning %q, got %s", c.rule, c.mention, joinDiags(diags))
		})
	}
}

// An Add-On Instruction takes a string only by reference, and a string
// member's declared initial value is refused rather than written empty.
func TestStringsInBlocksAndTypes(t *testing.T) {
	lib := strLib + `FUNCTION_BLOCK ByVal
VAR_INPUT x : STRING; END_VAR
END_FUNCTION_BLOCK
TYPE Named : STRUCT label : STRING := 'pump'; END_STRUCT; END_TYPE
`
	src := "PROGRAM P\nVAR\n  f : ByVal; nm : Named;\nEND_VAR\nf();\nEND_PROGRAM\n"
	diags, err := CheckST(src, lib)
	if err != nil {
		t.Fatal(err)
	}
	var byVal, init bool
	for _, d := range diags {
		byVal = byVal || d.Rule == ruleType && strings.Contains(d.Message, "declare it VAR_IN_OUT (#1842)")
		init = init || d.Rule == ruleInit && strings.Contains(d.Message, "member label: a string starts empty")
	}
	if !byVal || !init {
		t.Errorf("want the VAR_INPUT string and the member's initial value refused, got %s", joinDiags(diags))
	}
}

// A block's body warns once per instruction, naming the block and the
// line of its own source; an @allow in that source switches it off; and
// naut check (CheckProgramWarnings) reports it on a ladder program too.
func TestStringUnmeasuredInBlocks(t *testing.T) {
	lib := `FUNCTION_BLOCK Quiet
VAR_IN_OUT a : STRING; d : STRING; END_VAR
VAR_OUTPUT ok : BOOL; END_VAR
(* @allow logix/string-unmeasured: measured on our controller *)
d := CONCAT(a, a);
END_FUNCTION_BLOCK
FUNCTION_BLOCK Loud
VAR_IN_OUT d : STRING; END_VAR
VAR_OUTPUT ok : BOOL; END_VAR
VAR n : DINT; END_VAR
d := DINT_TO_STRING(n);
END_FUNCTION_BLOCK
`
	src := "PROGRAM P\nVAR\n  q : Quiet; l : Loud; x : STRING; y : STRING;\nEND_VAR\nLD\n  RUNG r0 (* format *)\n    q:Quiet(a := x, d := y)\n  RUNG r1 (* number *)\n    l:Loud(d := y)\nEND_LD\nEND_PROGRAM\n"
	diags, warns, err := CheckProgramWarnings("p.ld", src, nil, lib)
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %s", err, joinDiags(diags))
	}
	if len(warns) != 1 || warns[0].Rule != StringUnmeasuredRule || warns[0].Line != 0 || !strings.HasPrefix(warns[0].Message, "block Loud, line 11 of its source: DTOS: ") {
		t.Errorf("warnings %+v, want one for Loud's DTOS on its line 11 and none for Quiet's allowed CONCAT", warns)
	}
}

// On a rung, a whole string is copied as any structure is, by a COP of 1;
// one string type into another is refused, pragma or not (#1842).
func TestStringCopiesOnRungs(t *testing.T) {
	src := strProg("  go : BOOL;\n", "")
	src = strings.Replace(src, "\nEND_PROGRAM", "", 1)
	ldSrc := strings.Replace(src, "END_VAR\n", "END_VAR\nLD\n  RUNG r0 (* copy *)\n    go { s := sl.tag }\n  RUNG r1 (* import's copy *)\n    go { t := s (* @logix COP *) }\nEND_LD\nEND_PROGRAM\n", 1)
	doc, diags, err := Write(ldSrc, Options{Controller: "C", Libs: []string{strLib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %s", err, joinDiags(diags))
	}
	for _, want := range []string{"XIC(go)COP(sl.tag,s,1);", "XIC(go)COP(s,t,1);"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("written rungs lack %q", want)
		}
	}
	for _, rung := range []string{"go { u := s }", "go { u := s (* @logix COP *) }"} {
		bad := strings.Replace(ldSrc, "go { s := sl.tag }", rung, 1)
		diags, err := Check(bad, strLib)
		if err != nil {
			t.Fatal(err)
		}
		if len(diags) != 1 || diags[0].Rule != ruleDataOp || !strings.Contains(diags[0].Message, "a copy of a STRING into a STRING12") {
			t.Errorf("%s: diags %s, want one %s", rung, joinDiags(diags), ruleDataOp)
		}
	}
}

// An online edit lists the string types its tags use as context, in the
// StringFamily: STRING product-defined, the project's own a User type,
// one only a structure member uses included (#1842).
func TestOnlineEditListsStringTypes(t *testing.T) {
	lib := strLib + "TYPE Tagged : STRUCT label : STRING12; END_STRUCT; END_TYPE\n"
	stSrc := "PROGRAM P\nVAR\n  s : STRING; t : STRING; g : Tagged;\nEND_VAR\ns := CONCAT(t, t);\nEND_PROGRAM\n"
	ldSrc := "PROGRAM P\nVAR\n  u : STRING12; g : Tagged; go : BOOL;\nEND_VAR\nLD\n  RUNG r0 (* copy *)\n    go { u := g.label }\nEND_LD\nEND_PROGRAM\n"
	strType := `<DataType Name="STRING" Family="StringFamily" Class="ProductDefined"/>`
	str12 := `<DataType Name="STRING12" Family="StringFamily" Class="User"/>`
	tagged := `<DataType Name="Tagged" Family="NoFamily" Class="User"/>`
	opts := Options{Controller: "C", Libs: []string{lib}}
	for _, c := range []struct {
		name       string
		write      func() ([]byte, []Diag, error)
		want, none []string
	}{
		{"routine", func() ([]byte, []Diag, error) { return WriteRoutine("p.st", stSrc, opts) }, []string{strType, str12, tagged}, nil},
		{"rungs", func() ([]byte, []Diag, error) { return WriteRungs(ldSrc, opts) }, []string{str12, tagged}, []string{strType}},
	} {
		doc, diags, err := c.write()
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %s", c.name, err, joinDiags(diags))
		}
		for _, want := range c.want {
			if strings.Count(string(doc), want) != 1 {
				t.Errorf("%s: context lacks (or repeats) %s:\n%s", c.name, want, doc)
			}
		}
		for _, no := range c.none {
			if strings.Contains(string(doc), no) {
				t.Errorf("%s: context lists %s, which no tag uses", c.name, no)
			}
		}
	}
}

// A pragma in a block's source that switches nothing off is reported as
// a program's is, naming the block and its line.
func TestBlockPragmaThatSwitchesNothingOff(t *testing.T) {
	lib := `FUNCTION_BLOCK Fmt
VAR_IN_OUT a : STRING; d : STRING; END_VAR
VAR_OUTPUT ok : BOOL; END_VAR
(* @allow logix/st: hoping *)
d := CONCAT(a, a);
END_FUNCTION_BLOCK
`
	src := "PROGRAM P\nVAR\n  f : Fmt; x : STRING; y : STRING;\nEND_VAR\nLD\n  RUNG r0 (* format *)\n    f:Fmt(a := x, d := y)\nEND_LD\nEND_PROGRAM\n"
	_, warns, err := CheckProgramWarnings("p.ld", src, nil, lib)
	if err != nil {
		t.Fatal(err)
	}
	var pragma int
	for _, w := range warns {
		if strings.HasPrefix(w.Message, "block Fmt, line 4 of its source: @allow logix/st: logix/st is an error") {
			pragma++
		}
	}
	if pragma != 1 {
		t.Errorf("warnings %+v, want one naming Fmt's pragma on its line 4", warns)
	}
}
