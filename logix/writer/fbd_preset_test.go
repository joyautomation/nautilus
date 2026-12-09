package writer_test

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An FBD timer's constant PT is folded as in ST and ladder (#1822): a
// negative or past-DINT constant is refused by line under logix/preset,
// including one computed by TO_TIME or named by a constant (#1823).

func fbdPresetSrc(pt, init string) string {
	return "PROGRAM P\nVAR CONSTANT NegPT : DINT := -5000; END_VAR\nVAR Go : BOOL; Q : BOOL; Var1 : DINT; t : TON" + init + "; END_VAR\nFBD\n  t : TON(IN := Go, PT := " + pt + ")\n  Q := t.Q\nEND_FBD\nEND_PROGRAM\n"
}

func TestFBDPresetConstantIsRefusedByLine(t *testing.T) {
	opts := writer.Options{Controller: "C", Program: "P", Routine: "R", Libs: []string{"VAR_GLOBAL CONSTANT GNeg : DINT := -7; END_VAR\n"}}
	for _, pt := range []string{"DINT#-5000", "TO_TIME(DINT#-5000)", "DINT#3000000000", "TO_TIME(NegPT)", "NegPT", "TO_TIME(GNeg)"} {
		_, _, diags, err := writer.WriteFBDOnline(fbdPresetSrc(pt, ""), opts)
		if err != nil || len(diags) != 1 || diags[0].Rule != "logix/preset" || diags[0].Line != 5 {
			t.Errorf("PT := %s: err %v diags %v", pt, err, diags)
		}
		if _, d, _ := writer.WriteRoutine("p.fbd", fbdPresetSrc(pt, ""), opts); len(d) == 0 {
			t.Errorf("PT := %s: WriteRoutine wrote it", pt)
		}
	}
}

func TestFBDPresetGoodOrRuntimeIsWritten(t *testing.T) {
	opts := writer.Options{Controller: "C", Program: "P", Routine: "R"}
	for pt, want := range map[string]string{"T#5s": "5000", "DINT#5000": "5000", "TO_TIME(DINT#5000)": "", "TO_TIME(Var1)": ""} {
		_, vals, diags, err := writer.WriteFBDOnline(fbdPresetSrc(pt, ""), opts)
		if err != nil || len(diags) > 0 {
			t.Fatalf("PT := %s: %v %v", pt, err, diags)
		}
		got := ""
		for _, v := range vals {
			if v.Member == "PRE" {
				got = v.Value
			}
		}
		if got != want {
			t.Errorf("PT := %s: PRE %q, want %q", pt, got, want)
		}
	}
}

func TestFBDPresetInitializerIsRefused(t *testing.T) {
	_, _, diags, err := writer.WriteFBDOnline(fbdPresetSrc("T#1s", " := (PT := DINT#-5000)"), writer.Options{Controller: "C", Program: "P", Routine: "R"})
	if err != nil || len(diags) != 1 || diags[0].Rule != "logix/preset" || !strings.Contains(diags[0].Message, "negative") {
		t.Errorf("%v %v", err, diags)
	}
}

// A manifest tag a library constant shares its name with is the run
// time's, as in ST: not folded, so not refused.
func TestFBDPresetManifestTagShadowsLibraryConstant(t *testing.T) {
	opts := writer.Options{Controller: "C", Program: "P", Routine: "R", Libs: []string{"VAR_GLOBAL CONSTANT GNeg : DINT := -7; END_VAR\n"}}
	if _, _, d, _ := writer.WriteFBDOnline(fbdPresetSrc("TO_TIME(GNeg)", ""), opts); len(d) != 1 {
		t.Fatalf("without the tag: %v", d)
	}
	opts.Tags = map[string]string{"GNeg": "DINT"}
	if _, _, d, err := writer.WriteFBDOnline(fbdPresetSrc("TO_TIME(GNeg)", ""), opts); err != nil || len(d) != 0 {
		t.Errorf("with the tag: %v %v", err, d)
	}
}
