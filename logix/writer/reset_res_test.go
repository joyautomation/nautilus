package writer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A counter's reset is CLR of the count and OTU of the done bit, which
// leave CU alone as nautilus's R does; (* @logix reset: RES *) on the CTU's
// declaration (an import's RES) writes RES back, on its own rung in the
// same place. The pragma names a counter of the program, of an array or
// of a block's logic, beside other attributes or alone.
func TestResetRESPragma(t *testing.T) {
	for _, c := range []struct{ name, decl, rung, want string }{
		{"no pragma", "k : CTU;", "A k:CTU(PV := 3, R := B) ( Y )", "XIC(A)CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)OTE(Y);"},
		{"the pragma", "(* @logix reset: RES *)|k : CTU;", "A k:CTU(PV := 3, R := B) ( Y )", "XIC(A)CTU(k,?,?);|XIC(B)RES(k);|XIC(k.DN)OTE(Y);"},
		{"beside another attribute", `(* @logix external-access: "Read Only", reset: RES *)|k : CTU;`, "A k:CTU(PV := 3, R := B)", "XIC(A)CTU(k,?,?);|XIC(B)RES(k);"},
		{"an array of counters", "(* @logix reset: RES *)|ks : ARRAY [0..1] OF CTU;", "A ks[1]:CTU(PV := 3, R := B) ( Y )", "XIC(A)CTU(ks[1],?,?);|XIC(B)RES(ks[1]);|XIC(ks[1].DN)OTE(Y);"},
		{"a counter of a mixed-case name", "(* @logix reset: RES *)|P_Kc : CTU;", "A p_kC:CTU(PV := 3, R := B)", "XIC(A)CTU(p_kC,?,?);|XIC(B)RES(p_kC);"},
		{"another counter", "k : CTU;|(* @logix reset: RES *)|k2 : CTU;", "A k:CTU(PV := 3, R := B) ( Y )", "XIC(A)CTU(k,?,?);|XIC(B)CLR(k.ACC)OTU(k.DN);|XIC(k.DN)OTE(Y);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, diags, warns := resetFile(t, c.decl, c.rung)
			if f == nil {
				t.Fatalf("%v", diags)
			}
			if got := strings.Join(rungTexts(f.Controller.Programs[0].Routines[0]), "|"); got != c.want {
				t.Errorf("got  %s\nwant %s", got, c.want)
			}
			if c.name != "another counter" && len(warns) > 0 {
				t.Errorf("warnings %v", warns)
			}
			if c.name == "beside another attribute" {
				if tg := tagOf(f, "k"); tg == nil || tg.ExternalAccess != "Read Only" {
					t.Errorf("want k Read Only: %+v", tg)
				}
			}
		})
	}
}

// A reset: RES on a counter no rung resets warns (logix/reset-unused),
// which @allow silences; on anything but a CTU it is refused.
func TestResetRESPragmaChecks(t *testing.T) {
	_, _, warns := resetFile(t, "(* @logix reset: RES *)|k : CTU;", "A k:CTU(PV := 3) ( Y )")
	if len(warns) != 1 || warns[0].Rule != ruleResetUnused || !strings.Contains(warns[0].Message, "k: @logix reset: RES, but no rung binds its R") {
		t.Errorf("want one %s warning: %v", ruleResetUnused, warns)
	}
	if f, diags, warns := resetFile(t, "(* @logix reset: RES *)|k : CTU;", "A k:CTU(PV := 3) ( Y )", "(* @allow logix/reset-unused: kept *)\n"); f == nil || len(warns) > 0 {
		t.Errorf("want it silenced: %v %v", diags, warns)
	}
	if f, diags, _ := resetFile(t, "k : CTU;|(* @logix reset: RES *)|t : TON;", "A t:TON(PT := T#1S) ( Y )"); f != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "t: @logix reset: RES is for a CTU") {
		t.Errorf("want the pragma refused on a TON: %v", diags)
	}
}

// The same pragma on a counter of a block's logic.
func TestResetRESPragmaInABlock(t *testing.T) {
	lib := `
FUNCTION_BLOCK Counted
VAR_INPUT Go : BOOL; Clr : BOOL; END_VAR
VAR_OUTPUT Hit : BOOL; END_VAR
VAR
    kc : CTU; (* @logix reset: RES *)
END_VAR
LD
  RUNG a Go kc:CTU(PV := 3, R := Clr) ( Hit )
END_LD
END_FUNCTION_BLOCK
`
	src := "PROGRAM P\nVAR_EXTERNAL A, F : BOOL; END_VAR\nVAR u : Counted; END_VAR\nLD\n  RUNG r\n    A u:Counted(Clr := F)\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := Write(src, Options{Controller: "T", Libs: []string{lib}, ExportDate: "(pinned)"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	want := "XIC(Go)CTU(kc,?,?);|XIC(Clr)RES(kc);|XIC(kc.DN)OTE(Hit);"
	if got := strings.Join(rungTexts(f.Controller.AOIs[0].Routines[0]), "|"); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
	// with no reset left, the block's pragma warns, naming the block
	_, warns, err := CheckProgramWarnings("P.ld", src, nil, strings.Replace(lib, ", R := Clr", "", 1))
	if err != nil || len(warns) != 1 || warns[0].Rule != ruleResetUnused || !strings.Contains(warns[0].Message, "block Counted, line 6 of its source: kc: @logix reset: RES") {
		t.Errorf("want one %s warning on the block: %v %v", ruleResetUnused, err, warns)
	}
}

func resetFile(t *testing.T, decl, rung string, header ...string) (*l5x.File, []Diag, []Diag) {
	t.Helper()
	src := "PROGRAM P\n" + strings.Join(header, "") + "VAR_EXTERNAL A, B, Y : BOOL; END_VAR\nVAR\n    " + strings.ReplaceAll(decl, "|", "\n    ") + "\nEND_VAR\nLD\n  RUNG r\n    " + rung + "\nEND_LD\nEND_PROGRAM\n"
	var warns []Diag
	out, diags, err := Write(src, Options{Controller: "T", ExportDate: "(pinned)", Warn: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	_, warns, _ = CheckProgramWarnings("P.ld", src, nil)
	if len(diags) > 0 {
		return nil, diags, warns
	}
	f, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	return f, nil, warns
}

func tagOf(f *l5x.File, name string) *l5x.Tag {
	for _, tg := range f.Controller.Programs[0].Tags {
		if tg.Name == name {
			return tg
		}
	}
	return nil
}
