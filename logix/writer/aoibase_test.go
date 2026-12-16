package writer

import (
	"regexp"
	"strings"
	"testing"
)

const (
	baseScaler = "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nOut := Raw * 2.0;\nEND_FUNCTION_BLOCK\n"
	// baseWatch is built on Scaler, in ladder; baseAlarm on baseWatch, in ST.
	baseWatch = "FUNCTION_BLOCK Watch\nVAR_INPUT Value : REAL; END_VAR\nVAR_OUTPUT High : BOOL; END_VAR\nVAR inner : Scaler; END_VAR\nLD\n  RUNG scale\n    inner:Scaler(Raw := Value)\n  RUNG high\n    GT(inner.Out, 50.0) ( High )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	baseAlarm = "FUNCTION_BLOCK Alarm\nVAR_INPUT Value : REAL; END_VAR\nVAR_OUTPUT On : BOOL; END_VAR\nVAR w : Watch; END_VAR\nw(Value := Value);\nOn := w.High;\nEND_FUNCTION_BLOCK\n"
	// baseSpare is another one on Scaler.
	baseSpare = "FUNCTION_BLOCK Spare\nVAR_INPUT Value : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nVAR s : Scaler; END_VAR\ns(Raw := Value);\nOut := s.Out;\nEND_FUNCTION_BLOCK\n"
)

var definedRe = regexp.MustCompile(`<(?:AddOnInstructionDefinition|DataType) Name="([^"]+)"`)

// definedIn are the Add-On Instructions and types a document defines, in
// its order.
func definedIn(doc []byte) string {
	var out []string
	for _, m := range definedRe.FindAllStringSubmatch(string(doc), -1) {
		out = append(out, m[1])
	}
	return strings.Join(out, " ")
}

// A whole-project write has every block its blocks are built on, once, and
// before the first one that needs it: Logix takes no other order, and no
// project that lacks one.
func TestWriteHasTheBlocksABlockIsBuiltOn(t *testing.T) {
	libs := []string{baseAlarm, baseWatch, baseSpare, baseScaler}
	prog := func(vars, body string) string {
		return "PROGRAM P\nVAR_EXTERNAL Lvl : REAL; END_VAR\nVAR " + vars + " END_VAR\n" + body + "END_PROGRAM\n"
	}
	ladder := func(vars, rungs string) string { return prog(vars, "LD\n"+rungs+"END_LD\n") }
	for _, c := range []struct{ name, path, src, want string }{
		{"a chain of three, ST", "p.st", prog("a : Alarm;", "a(Value := Lvl);\n"), "Scaler Watch Alarm"},
		{"a chain of three, ladder", "p.ld", ladder("a : Alarm;", "  RUNG r\n    a:Alarm(Value := Lvl)\n"), "Scaler Watch Alarm"},
		{"two on one base", "p.st", prog("w : Watch; s : Spare;", "w(Value := Lvl);\ns(Value := Lvl);\n"), "Scaler Watch Spare"},
		{"the base used too, declared after", "p.st", prog("w : Watch; s : Scaler;", "w(Value := Lvl);\ns(Raw := Lvl);\n"), "Scaler Watch"},
		{"the base used too, declared before", "p.st", prog("s : Scaler; w : Watch;", "w(Value := Lvl);\ns(Raw := Lvl);\n"), "Scaler Watch"},
		{"the same in ladder", "p.ld", ladder("w : Watch; s : Scaler;", "  RUNG r\n    w:Watch(Value := Lvl)\n  RUNG q\n    s:Scaler(Raw := Lvl)\n"), "Scaler Watch"},
	} {
		t.Run(c.name, func(t *testing.T) {
			for how, write := range map[string]func(string, string, Options) ([]byte, []Diag, error){"whole": WriteProgram, "skeleton": WriteSkeleton} {
				doc, diags, err := write(c.path, c.src, Options{Controller: "C", Libs: libs})
				if err != nil || len(diags) > 0 {
					t.Fatal(how, err, diags)
				}
				if got := definedIn(doc); got != c.want {
					t.Errorf("%s defines %q, want %q", how, got, c.want)
				}
			}
		})
	}
}

// A block built on one that cannot be written is refused with it, by name:
// nothing is written without the base.
func TestWriteRefusesABlockWhoseBaseCannotBeWritten(t *testing.T) {
	bad := strings.Replace(baseScaler, "VAR_INPUT Raw : REAL; END_VAR", "VAR_INPUT Raw : REAL; END_VAR\nVAR t1 : TP; END_VAR", 1)
	for _, src := range []string{
		"PROGRAM P\nVAR_EXTERNAL Lvl : REAL; END_VAR\nVAR a : Alarm; END_VAR\na(Value := Lvl);\nEND_PROGRAM\n",
		"PROGRAM P\nVAR_EXTERNAL Lvl : REAL; END_VAR\nVAR a : Alarm; s : Spare; END_VAR\na(Value := Lvl);\ns(Value := Lvl);\nEND_PROGRAM\n",
	} {
		doc, diags, err := WriteProgram("p.st", src, Options{Controller: "C", Libs: []string{baseAlarm, baseWatch, baseSpare, bad}})
		if err != nil || doc != nil {
			t.Fatalf("%v: written all the same: %s", err, definedIn(doc))
		}
		for i, want := range []string{"t1: type TP is not in the Logix v1 subset", "block Watch is built on block Scaler, which cannot be written", "block Alarm is built on block Watch, which cannot be written"} {
			if i >= len(diags) || !strings.Contains(diags[i].Message, want) {
				t.Errorf("want %q at %d: %v", want, i, diags)
			}
		}
	}
}

// A block drawn as FBD has no Add-On Instruction form: one built on it is
// refused with it.
func TestWriteRefusesABlockOnAnFBDOne(t *testing.T) {
	drawn := strings.Replace(baseScaler, "Out := Raw * 2.0;\n", "FBD\n  Out := Raw * 2.0\nEND_FBD\n", 1)
	doc, diags, err := WriteProgram("p.st", "PROGRAM P\nVAR_EXTERNAL Lvl : REAL; END_VAR\nVAR w : Watch; END_VAR\nw(Value := Lvl);\nEND_PROGRAM\n", Options{Controller: "C", Libs: []string{baseWatch, drawn}})
	if err != nil || doc != nil || !hasDiag(diags, ruleFunctionBlock, "block Watch is built on block Scaler, which cannot be written") {
		t.Errorf("%v %v\n%s", err, diags, definedIn(doc))
	}
}

// The types only a block's own declarations name are in the write too, at
// any depth.
func TestWriteHasTheTypesOnlyABlockUses(t *testing.T) {
	types := "TYPE\n  Inner : STRUCT\n    n : DINT;\n  END_STRUCT;\n  Pack : STRUCT\n    i : Inner;\n  END_STRUCT;\n  Unused : STRUCT\n    n : DINT;\n  END_STRUCT;\nEND_TYPE\n"
	fill := "FUNCTION_BLOCK Fill\nVAR_IN_OUT P : Pack; END_VAR\nVAR_INPUT N : DINT; END_VAR\nVAR_OUTPUT Out : DINT; END_VAR\nP.i.n := N;\nOut := P.i.n;\nEND_FUNCTION_BLOCK\n"
	hold := "FUNCTION_BLOCK Hold\nVAR_INPUT N : DINT; END_VAR\nVAR_OUTPUT Out : DINT; END_VAR\nVAR mine : Pack; f : Fill; END_VAR\nf(P := mine, N := N);\nOut := f.Out;\nEND_FUNCTION_BLOCK\n"
	outer := "FUNCTION_BLOCK Outer\nVAR_INPUT N : DINT; END_VAR\nVAR_OUTPUT Out : DINT; END_VAR\nVAR h : Hold; END_VAR\nh(N := N);\nOut := h.Out;\nEND_FUNCTION_BLOCK\n"
	own := "FUNCTION_BLOCK Own\nVAR_INPUT N : DINT; END_VAR\nVAR_OUTPUT Out : DINT; END_VAR\nVAR mine : Pack; END_VAR\nmine.i.n := N;\nOut := mine.i.n;\nEND_FUNCTION_BLOCK\n"
	for _, c := range []struct{ block, call, want string }{
		{"Own", "b(N := Cnt);\n", "Inner Pack Own"},    // a local tag alone
		{"Fill", "Cnt := b.Out;\n", "Inner Pack Fill"}, // a parameter alone: never called, so no tag is passed
		{"Hold", "b(N := Cnt);\n", "Inner Pack Fill Hold"},
		{"Outer", "b(N := Cnt);\n", "Inner Pack Fill Hold Outer"},
	} {
		src := "PROGRAM P\nVAR_EXTERNAL Cnt : DINT; END_VAR\nVAR b : " + c.block + "; END_VAR\n" + c.call + "END_PROGRAM\n"
		doc, diags, err := WriteProgram("p.st", src, Options{Controller: "C", Libs: []string{types, fill, hold, outer, own}})
		if err != nil || len(diags) > 0 {
			t.Fatal(c.block, err, diags)
		}
		if got := definedIn(doc); got != c.want {
			t.Errorf("%s: defines %q, want %q", c.block, got, c.want)
		}
	}
}

// The preset of a timer in a block only another block uses is a code value
// like any other: an online edit reads the list for the ones the controller
// must have already.
func TestCodeValuesHaveANestedBlocksPreset(t *testing.T) {
	const scaler = "FUNCTION_BLOCK Scaler\nVAR_INPUT Raw : REAL; END_VAR\nVAR_OUTPUT Out : REAL; END_VAR\nVAR t1 : TON; END_VAR\nLD\n  RUNG wait\n    GT(Raw, 1.0) t1:TON(PT := T#3S)\n  RUNG scale\n    { Out := Raw * 2.0 }\nEND_LD\nEND_FUNCTION_BLOCK\n"
	const src = "PROGRAM P\nVAR_EXTERNAL Lvl : REAL; END_VAR\nVAR a : Alarm; END_VAR\na(Value := Lvl);\nEND_PROGRAM\n"
	got, err := CodeValues("p.st", src, Options{Controller: "C", Libs: []string{baseAlarm, baseWatch, scaler}})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].AOI != "Scaler" || got[0].Tag != "t1" || got[0].Member != "PRE" || got[0].Value != "3000" {
		t.Errorf("code values %+v, want Scaler's t1.PRE at 3000", got)
	}
}
