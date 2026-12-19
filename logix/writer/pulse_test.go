package writer

import (
	"fmt"
	"strings"
	"testing"
)

const pulseRung = "RUNG r (* @logix ONS Edge1=Os1 *)\n  A B Edge1:R_TRIG() "

// pulseProg is onsProg with an R_TRIG and a user block's library beside it.
func pulseProg(rungs string) string {
	return strings.Replace(onsProg(rungs), "  Cnt : CTU;\n", "  Cnt : CTU; Off : TOF; Edge1 : R_TRIG; Edge2 : R_TRIG; g : Gate;\n", 1)
}

const pulseLib = "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : DINT; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"

// dropUnused takes the declarations a case does not call out of its source:
// an R_TRIG no rung marks has no Logix form.
func dropUnused(src string) string {
	for _, v := range []string{"Edge1 : R_TRIG;", "Edge2 : R_TRIG;"} {
		if name, _, _ := strings.Cut(v, " "); strings.Count(src, name) == 1 {
			src = strings.Replace(src, v, "", 1)
		}
	}
	return src
}

// An R_TRIG on the rung with its storage bit in the header is the ONS of the
// rung's condition; the instance has no Logix tag, so its name is free.
func TestPulseWritesAnONS(t *testing.T) {
	for _, c := range []struct{ name, rungs, want string }{
		{"a box", pulseRung + "{ N := 1 }", "XIC(A)XIC(B)ONS(Os1)MOVE(1,N);"},
		{"a counter", pulseRung + "Cnt:CTU(PV := 5)", "XIC(A)XIC(B)ONS(Os1)CTU(Cnt,?,?);"},
		{"a bit of a word", strings.Replace(pulseRung, "Os1", "Shots.3", 1) + "( S Y )", "XIC(A)XIC(B)ONS(Shots.3)OTL(Y);"},
		{"a name longer than Logix takes", strings.ReplaceAll(pulseRung, "Edge1", "A_name_of_more_than_forty_characters_is_fine") + "( S Y )", "XIC(A)XIC(B)ONS(Os1)OTL(Y);"},
		{"a block call after the split a TOF makes", pulseRung + "Off:TOF(PT := T#1S) g:Gate(Level := N) ( Y )", "XIC(A)XIC(B)ONS(Os1)TOF(Off,?,?);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := pulseProg(c.rungs)
			if strings.Contains(src, "A_name") {
				src = strings.Replace(src, "Edge1 : R_TRIG", "A_name_of_more_than_forty_characters_is_fine : R_TRIG", 1)
			}
			src = dropUnused(src)
			opts := Options{Controller: "C", Libs: []string{pulseLib}}
			out, diags, err := Write(src, opts)
			if err != nil || len(diags) > 0 {
				t.Fatalf("%v %v", err, diags)
			}
			if !strings.Contains(string(out), "<![CDATA["+c.want+"]]>") {
				t.Errorf("want %s in\n%s", c.want, out)
			}
			if strings.Contains(string(out), "Edge1") || strings.Contains(string(out), "A_name") || strings.Contains(string(out), "@logix") {
				t.Errorf("the instance or its marker reached the controller:\n%s", out)
			}
			if strings.Contains(c.rungs, "g:Gate") {
				return // RoundTrip does not follow a block call after a TOF's split
			}
			if _, problems, err := RoundTrip(src, opts); err != nil || len(problems) > 0 {
				t.Errorf("round trip: %v %v", err, problems)
			}
		})
	}
}

// What the writer cannot give the controller as one ONS is refused, with
// what to write instead.
func TestPulseRefused(t *testing.T) {
	for _, c := range []struct{ name, rungs, rule, want string }{
		{"no marker", "RUNG r\n  A B Edge1:R_TRIG() ( Y )", ruleType, "(* @logix ONS Edge1=<storage bit> *)"},
		{"a falling block", strings.Replace(pulseRung, "R_TRIG", "F_TRIG", 1) + "( Y )", "", "F_TRIG"},
		{"a pin bound", "RUNG r (* @logix ONS Edge1=Os1 *)\n  A B Edge1:R_TRIG(Q => Z) ( Y )", ruleONSStorage, "don't bind a pin"},
		{"in a leg", "RUNG r (* @logix ONS Edge1=Os1 *)\n  A [ B Edge1:R_TRIG() | C ] ( Y )", ruleONSStorage, "inside a branch leg"},
		{"nothing ahead", "RUNG r (* @logix ONS Edge1=Os1 *)\n  Edge1:R_TRIG() ( Y )", ruleONSStorage, "nothing ahead of it"},
		{"only a box ahead", "RUNG r (* @logix ONS Edge1=Os1 *)\n  { N := 1 } Edge1:R_TRIG() ( Y )", ruleONSStorage, "nothing ahead of it"},
		{"at the rail", "RUNG r (* @logix ONS Edge1=Os1 *)\n  A B Edge1:R_TRIG()", ruleONSStorage, "drives nothing"},
		{"a second one", "RUNG r (* @logix ONS Edge1=Os1 @logix ONS Edge2=Os2 *)\n  A Edge1:R_TRIG() B Edge2:R_TRIG() ( Y )", ruleONSStorage, "is a second one-shot"},
		{"an edge contact beside it", "RUNG r (* @logix ONS Edge1=Os1 @logix ONS A=Os2 *)\n  +A B Edge1:R_TRIG() { N := 1 }", ruleONSStorage, "+A is a second one-shot"},
		{"an edge coil beside it", pulseRung + "( P Y )", ruleONSStorage, "( P Y ) is a second one-shot"},
		{"its pin read elsewhere", pulseRung + "( Y )\n  RUNG s\n  Edge1.Q ( Z )", ruleONSStorage, "rung s also names Edge1"},
		{"its pin read in a box", pulseRung + "( Y )\n  RUNG s\n  B { Arr[0] := Edge1.Q }", ruleONSStorage, "rung s also names Edge1"},
		{"called twice", pulseRung + "( Y )\n  RUNG s\n  C Edge1:R_TRIG() ( Z )", ruleONSStorage, "a second call on rung s"},
		{"named by a rung kept as Logix text", pulseRung + "( Y )\n  RUNG s (* @logix verbatim text: 'XIC(Edge1)JSR(Sub,0);', operands: 'A', reason: 'JSR: no nautilus form' *)", ruleONSStorage, "kept as Logix text"},
		{"a block call behind it", pulseRung + "g:Gate(Level := N) ( Y )", ruleONSStorage, "g:Gate behind a one-shot"},
		{"a marker that fits nothing", "RUNG r (* @logix ONS Edge1=Os1 *)\n  A B ( Y )", ruleONSStorage, "fits no edge on this rung"},
		{"its storage bit read elsewhere", pulseRung + "( Y )\n  RUNG s\n  Os1 ( Z )", ruleONSStorage, "rung s also names Os1"},
		{"its storage word written", strings.Replace(pulseRung, "Os1", "Shots.3", 1) + "( Y )\n  RUNG s\n  B { Shots := 0 }", ruleONSStorage, "rung s also names Shots.3"},
		{"its storage element through an index", strings.Replace(pulseRung, "Os1", "Arr[1]", 1) + "( Y )\n  RUNG s\n  Arr[I] ( Z )", ruleONSStorage, "rung s also names Arr[1]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := dropUnused(pulseProg(c.rungs))
			if strings.Contains(c.rungs, "F_TRIG") {
				src = strings.Replace(src, "Edge1 : R_TRIG", "Edge1 : F_TRIG", 1)
			}
			_, diags, err := Write(src, Options{Controller: "C", Libs: []string{pulseLib}})
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, d := range diags {
				if (c.rule == "" || d.Rule == c.rule) && strings.Contains(d.Message, c.want) {
					return
				}
				got = append(got, d.String())
			}
			t.Errorf("want a %s refusal saying %q, got %v", c.rule, c.want, got)
		})
	}
	for _, c := range []struct{ name, from, to, want string }{
		{"a project tag", "Edge1 : R_TRIG;", "END_VAR\nVAR_EXTERNAL\n  Edge1 : R_TRIG;\nEND_VAR\nVAR\n", "R_TRIG"},
		{"a start value", "Edge1 : R_TRIG;", "Edge1 : R_TRIG := (CLK := TRUE);", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := strings.Replace(dropUnused(pulseProg(pulseRung+"( Y )")), c.from, c.to, 1)
			if out, diags, err := Write(src, Options{Controller: "C", Libs: []string{pulseLib}}); err == nil && len(diags) == 0 {
				t.Errorf("want it refused, wrote\n%s", out)
			}
		})
	}
}

// RungTexts gives each rung of a program or block as the writer spells it.
func TestRungTexts(t *testing.T) {
	prog, err := RungTexts(dropUnused(strings.Replace(pulseProg(pulseRung+"{ N := 1 }"), " g : Gate;", "", 1)), "", "", nil)
	if err != nil || strings.Join(prog, "|") != "XIC(A)XIC(B)ONS(Os1)MOVE(1,N);" {
		t.Errorf("program: %q %v", prog, err)
	}
	block, err := RungTexts(pulseLib, "Gate", "", nil)
	if err != nil || strings.Join(block, "|") != "XIC(Open)GT(Level,1)OTE(Pass);" {
		t.Errorf("block: %q %v", block, err)
	}
	if _, err := RungTexts(onsProg("RUNG r\n  A X:R_TRIG() ( Y )"), "", "", nil); err == nil {
		t.Error("want the writer's refusal")
	}
	if _, err := RungTexts(strings.Replace(pulseLib, "Level : DINT", "Level : LINT", 1), "Gate", "", nil); err == nil {
		t.Error("want the writer's refusal of the block")
	}
}

// No document or list the writer makes for a controller names the instance:
// the whole project, what an online edit sends, the two steps of a project
// with Add-On Instructions, and the values the logic decides, for a one-shot
// in the program and one in a block it calls.
func TestPulseInstanceNeverReachesTheController(t *testing.T) {
	lib := strings.Replace(strings.Replace(pulseLib, "LD\n", "VAR Edge2 : R_TRIG; held : BOOL; END_VAR\nLD\n", 1), "RUNG p Open GT(Level, 1) (", "RUNG p (* @logix ONS Edge2=held *)\n    Open GT(Level, 1) Edge2:R_TRIG() ( S", 1)
	src := strings.Replace(dropUnused(pulseProg(pulseRung+"Cnt:CTU(PV := 5)\n  RUNG s\n  A g:Gate(Level := N) ( Y )")), " Off : TOF;", "", 1)
	opts := Options{Controller: "C", Libs: []string{lib}}
	write := map[string]func() ([]byte, []Diag, error){
		"project":  func() ([]byte, []Diag, error) { return Write(src, opts) },
		"rungs":    func() ([]byte, []Diag, error) { return WriteRungs(src, opts) },
		"routine":  func() ([]byte, []Diag, error) { return WriteRoutine("P.ld", src, opts) },
		"skeleton": func() ([]byte, []Diag, error) { return WriteSkeleton("P.ld", src, opts) },
		"program":  func() ([]byte, []Diag, error) { return WriteProgramPartial("P.ld", src, opts) },
		"code values": func() ([]byte, []Diag, error) {
			v, err := CodeValues("P.ld", src, opts)
			return []byte(fmt.Sprintf("%+v", v)), nil, err
		},
	}
	for name, f := range write {
		out, diags, err := f()
		if err != nil || len(diags) > 0 || len(out) == 0 {
			t.Fatalf("%s: %v %v", name, err, diags)
		}
		if strings.Contains(string(out), "Edge") || strings.Contains(string(out), "R_TRIG") {
			t.Errorf("%s names the instance:\n%s", name, out)
		}
		if name == "project" && (!strings.Contains(string(out), "ONS(Os1)CTU(Cnt,?,?);") || !strings.Contains(string(out), "ONS(held)OTL(Pass);")) {
			t.Errorf("want both one-shots:\n%s", out)
		}
	}
}

// hasFold only rules a text out: what holds the name, in any case, is looked
// at again (namer).
func TestHasFold(t *testing.T) {
	for _, c := range []struct {
		text, name string
		want       bool
	}{
		{"XIC(a)XIC(OS1)", "os1", true}, {"Os1", "os1", true}, {"xOs1", "os1", true}, {"Os", "os1", false}, {"", "os1", false}, {"Os2 := 1", "os1", false}, {"OOs1", "os1", true},
	} {
		if got := hasFold(c.text, c.name); got != c.want {
			t.Errorf("hasFold(%q, %q) = %v", c.text, c.name, got)
		}
	}
}
