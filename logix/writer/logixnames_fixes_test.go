package writer

import (
	"strings"
	"testing"
)

// A type called Timer or Counter that is not the import's stand-in for
// Logix's own (same members, same types) is the user's, and Logix cancels
// an import that redefines a system type: refused as a declared type.
func TestATypeLikeATimerWithOtherMembersIsRefused(t *testing.T) {
	src := "PROGRAM P\nVAR t : Timer; END_VAR\nLD\n  RUNG r t.DN ( t.DN )\nEND_LD\nEND_PROGRAM\n"
	timer := func(pre, acc, en string) string {
		return "TYPE Timer : STRUCT\n PRE : " + pre + "; ACC : " + acc + "; EN : " + en + "; TT : BOOL; DN : BOOL;\nEND_STRUCT;\nEND_TYPE\n"
	}
	for _, c := range []struct {
		name, lib string
		refused   bool
	}{
		{"the stand-in", timer("DINT", "DINT", "BOOL"), false},
		{"REAL members", timer("REAL", "REAL", "BOOL"), true},
		{"EN a DINT", timer("DINT", "DINT", "DINT"), true},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, diags, err := WriteRoutine("p.ld", src, Options{Controller: "C", Program: "P", Libs: []string{c.lib}})
			if err != nil {
				t.Fatal(err)
			}
			got := false
			for _, d := range diags {
				got = got || d.Rule == ruleName && strings.Contains(d.Message, "type Timer")
			}
			if got != c.refused || !c.refused && len(diags) > 0 {
				t.Errorf("refused %v, want %v:\n%s", got, c.refused, joinDiags(diags))
			}
		})
	}
}

// A program's own tag the controller would call a word Logix refuses is
// refused whoever names it: a rung, nothing, the text.
func TestAProgramTagOfAReservedWordIsRefusedWhenWritten(t *testing.T) {
	tags := map[string]ProgramTag{"line_if_": {"Line", "If"}}
	ld := func(rung string) string {
		return "PROGRAM P\nVAR_EXTERNAL\n  a : BOOL; Line_if_ : BOOL;\nEND_VAR\nLD\n  RUNG r a " + rung + "\nEND_LD\nEND_PROGRAM\n"
	}
	stSrc := "PROGRAM P\nVAR_EXTERNAL\n  a : BOOL; Line_if_ : BOOL;\nEND_VAR\nIF a THEN Line_if_ := TRUE; END_IF;\nEND_PROGRAM\n"
	for _, c := range []struct{ name, path, src string }{
		{"a rung", "p.ld", ld("( Line_if_ )")},
		{"nothing", "p.ld", ld("( a )")},
		{"the text", "p.st", stSrc},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc, diags, err := WriteRoutine(c.path, c.src, Options{Controller: "C", Program: "Line", ProgramTags: tags})
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, d := range diags {
				if d.Rule == ruleName && strings.Contains(d.Message, "Line_if_") {
					n++
				}
			}
			if n != 1 {
				t.Errorf("want one refusal, got:\n%s", joinDiags(diags))
			}
			if strings.Contains(string(doc), `Name="If"`) || strings.Contains(string(doc), "OTE(If)") {
				t.Errorf("the tag If is written:\n%s", doc)
			}
		})
	}
	// A tag file's tag that no program names is left out of a write of every
	// tag with a warning, as any tag Logix cannot carry: nothing is refused.
	var warned []string
	doc, diags, err := WriteRoutine("p.ld", "PROGRAM P\nVAR_EXTERNAL a : BOOL; END_VAR\nLD\n  RUNG r a ( a )\nEND_LD\nEND_PROGRAM\n", Options{
		Controller: "C", Program: "Line", ProgramTags: tags, AllTags: true,
		Tags: map[string]string{"a": "BOOL", "line_if_": "DINT"},
		Warn: func(s string) { warned = append(warned, s) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) > 0 {
		t.Errorf("a tag no program names is refused:\n%s", joinDiags(diags))
	}
	if strings.Contains(string(doc), `Name="If"`) {
		t.Errorf("the tag If is written:\n%s", doc)
	}
	if len(warned) != 1 || !strings.Contains(warned[0], "line_if_ (program Line's tag If)") {
		t.Errorf("want one warning that names line_if_, got %q", warned)
	}
}

// hostBits compares a host with a member's name on the controller, a
// member's (Mod_ is Mod) included: a host called like it is not kept.
func TestHostBitsTakesAMemberNameAsTheControllerHasIt(t *testing.T) {
	ms := []udtMember{
		{Name: "Mod_", DataType: "DINT"},
		{Name: "Flag", DataType: "BOOL", host: "Mod", bit: 0},
	}
	hostBits(ms)
	if ms[1].host != "" {
		t.Errorf("a host called Mod is kept beside the member Mod_ (the controller's Mod)")
	}
}

// An FBD online edit names a setting's member as the controller has it, a
// member called like an operator too (Mod_ is Mod).
func TestFBDOnlineSettingOfAMemberCalledLikeAnOperator(t *testing.T) {
	lib := "FUNCTION_BLOCK Scaler\nVAR_INPUT Mod_ : REAL := 100.0; EUMax : REAL; END_VAR\nVAR_OUTPUT Value : REAL; END_VAR\nValue := Mod_ * EUMax;\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM Main\nVAR_EXTERNAL\n Raw : REAL;\n Scaled : REAL;\nEND_VAR\nVAR\n Sc : Scaler := (Mod_ := 27648.0);\nEND_VAR\nFBD\n NETWORK\n Sc(EUMax := Raw)\n Scaled := Sc.Value\nEND_FBD\nEND_PROGRAM\n"
	_, vals, diags, err := WriteFBDOnline(src, Options{Controller: "C", Program: "P", Routine: "R", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	if len(vals) != 1 || vals[0].Member != "Mod" || vals[0].Pin != "Mod_" {
		t.Errorf("want the one setting Sc.Mod (pin Mod_), got %+v", vals)
	}
}
