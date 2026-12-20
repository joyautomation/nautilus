package writer

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/pragma"
)

// echoCase is one rung of lang/ld/testdata/midrung_echo.json: the Logix
// text that ran on a v38 controller, every row recorded, and whether the
// writer emits exactly that text (lang/ld's test runs the nautilus scan
// over the same rows).
type echoCase struct {
	Name    string           `json:"name"`
	Rung    string           `json:"rung"`
	Ins     []string         `json:"ins"`
	Outs    []string         `json:"outs"`
	Logix   []string         `json:"logix"`
	Consts  map[string]int64 `json:"consts"`
	Emitted bool             `json:"emitted"`
	Refused string           `json:"refused"`
}

func loadEchoCases(t *testing.T) []echoCase {
	t.Helper()
	b, err := os.ReadFile("../../lang/ld/testdata/midrung_echo.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct{ Cases []echoCase }
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Cases) == 0 {
		t.Fatal("no cases")
	}
	return doc.Cases
}

func echoProg(c echoCase) string {
	var decl strings.Builder
	for _, v := range append(append([]string{}, c.Ins...), c.Outs...) {
		fmt.Fprintf(&decl, "%s : BOOL; ", v)
	}
	for _, k := range echoConstKeys(c.Consts) {
		fmt.Fprintf(&decl, "%s : DINT; ", k)
	}
	var local string
	switch {
	case strings.Contains(c.Rung, ":CTU("):
		local = "VAR c1 : CTU; END_VAR\n"
	case strings.Contains(c.Rung, ":TOF("):
		local = "VAR t : TOF; END_VAR\n"
	case strings.Contains(c.Rung, ":TON("):
		local = "VAR t : TON; END_VAR\n"
	}
	return "PROGRAM p\nVAR_EXTERNAL " + decl.String() + "END_VAR\n" + local + "LD\n  RUNG r " + c.Rung + "\nEND_LD\nEND_PROGRAM\n"
}

// The writer's text for each measured rung is the text that ran on the
// controller, byte for byte, so the measurement is of the ladder the
// writer emits; the structural round trip reads it back to the source's
// shape. The Logix spellings the writer does not use (ONS mid-rung, ONS
// in a leg) are written another, measured, way, and the rung whose
// helper rung would run out of order is refused by name.
func TestMidRungCoilsWrittenAsMeasured(t *testing.T) {
	for _, c := range loadEchoCases(t) {
		t.Run(c.Name, func(t *testing.T) {
			src := echoProg(c)
			doc, diags, err := Write(src, Options{Controller: "C"})
			if err != nil {
				t.Fatal(err)
			}
			if c.Refused != "" {
				if got := fmt.Sprint(diags); !strings.Contains(got, c.Refused) {
					t.Fatalf("want %s, got %v", c.Refused, diags)
				}
				return
			}
			if len(diags) > 0 {
				t.Fatalf("diagnostics: %v", diags)
			}
			var got []string
			for _, rg := range writtenRungs(t, doc, "p") {
				got = append(got, strings.TrimSuffix(rg.Text, ";"))
			}
			same := strings.Join(got, "\n") == strings.Join(c.Logix, "\n")
			if c.Emitted && !same {
				t.Fatalf("written:\n%s\nmeasured:\n%s", strings.Join(got, "\n"), strings.Join(c.Logix, "\n"))
			}
			if !c.Emitted && same {
				t.Fatalf("written as the spelling the writer must not use:\n%s", strings.Join(got, "\n"))
			}
			_, problems, err := RoundTrip(src, Options{Controller: "C"})
			if err != nil || len(problems) > 0 {
				t.Fatalf("round trip: %v %v\n%s", err, problems, strings.Join(got, "\n"))
			}
		})
	}
}

// A block at the end of a leg ends the rung only when the leg touches the
// right rail. A rung that ends in an output branch has no trailing coils,
// and a timer in an earlier branch's leg still passes its done bit on,
// not its rung-in: [TON(t) XIC(t.DN) ,…]. (It used to read "no trailing
// coils" as "at the rail" and drop XIC(t.DN).)
func TestBlockInALegBeforeAnOutputBranch(t *testing.T) {
	src := "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; Y : BOOL; END_VAR\nVAR t : TON; END_VAR\nLD\n  RUNG r A [ t:TON(PT := T#1S) | B ] [ ( X ) | ( Y ) ]\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := Write(src, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	rungs := writtenRungs(t, doc, "p")
	if want := "XIC(A)[TON(t,?,?) XIC(t.DN) ,XIC(B) ][OTE(X) ,OTE(Y) ];"; len(rungs) != 1 || rungs[0].Text != want {
		t.Fatalf("written %+v, want %s", rungs, want)
	}
	if _, problems, err := RoundTrip(src, Options{Controller: "C"}); err != nil || len(problems) > 0 {
		t.Fatalf("round trip: %v %v", err, problems)
	}
	// The same for a rung that ends in an assignment: main wrote the leg
	// without XIC(t.DN), so MOVE ran on A alone (RELEASING.md, Upgrading).
	src = strings.NewReplacer("[ ( X ) | ( Y ) ]", "{ N := 3 }", "Y : BOOL;", "Y : BOOL; N : DINT;").Replace(src)
	doc, diags, err = Write(src, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	rungs = writtenRungs(t, doc, "p")
	if want := "XIC(A)[TON(t,?,?) XIC(t.DN) ,XIC(B) ]MOVE(3,N);"; len(rungs) != 1 || rungs[0].Text != want {
		t.Fatalf("written %+v, want %s", rungs, want)
	}
	// A block ahead of the last element of a rung without coils is not at
	// the rail either: its done bit is the next element's rung-in.
	src = strings.Replace(src, "A [ t:TON(PT := T#1S) | B ] { N := 3 }", "A t:TON(PT := T#1S) { N := 3 }", 1)
	doc, diags, err = Write(src, Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("%v %v", err, diags)
	}
	rungs = writtenRungs(t, doc, "p")
	if want := "XIC(A)TON(t,?,?)XIC(t.DN)MOVE(3,N);"; len(rungs) != 1 || rungs[0].Text != want {
		t.Fatalf("written %+v, want %s", rungs, want)
	}
}

// Logix builds no rung with an input instruction at the right rail
// (RxCMP_E_AUDIT_OUTPUTS, measured on v38: XIC(A)XIC(X) and the legs
// below): a rung, or a leg there, that ends in a contact, an edge or a
// compare is refused by name, at any depth, also after a mid-rung coil,
// after a TOF or CTU split, and when a branch folds into LIMIT. Nautilus
// runs such a series as a no-op. One that ends in a coil, a block or an
// assignment is written.
func TestLegAtTheRailEndsInAnOutput(t *testing.T) {
	prog := func(rung string) string {
		return "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; Y : BOOL; N : DINT; L : DINT; H : DINT; END_VAR\nVAR t : TON; tf : TOF; c1 : CTU; END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM\n"
	}
	// A LIMIT folds only where the rung's header names it (pragma.LimitMarker).
	marked := "(* " + pragma.LimitMarker([][4]string{{"branch", "L", "N", "H"}}) + " *) "
	pair := "(* " + pragma.LimitMarker([][4]string{{"pair", "1", "N", "3"}}) + " *) "
	const limit = "[ LE(L, H) GE(N, L) LE(N, H) | GT(L, H) GE(N, L) | GT(L, H) LE(N, H) ]"
	for rung, ends := range map[string]string{
		"A [ B | t:TON(PT := T#1S) ]":          "a branch leg at the rung's right end ends in B,",
		"A [ ( X ) | B ]":                      "a branch leg at the rung's right end ends in B,",
		"A ( X ) [ B ( Y ) | /X ]":             "a branch leg at the rung's right end ends in /X,",
		"A [ B ( X ) | [ ( Y ) | +B ] ]":       "a branch leg at the rung's right end ends in +B,",
		"A [ ( X ) | GT(N, 3) ]":               "a branch leg at the rung's right end ends in GT(N, 3),",
		marked + "A [ ( X ) | " + limit + " ]": "a branch leg at the rung's right end ends in LIMIT(L,N,H),",
		pair + "A ( X ) GE(N, 1) LE(N, 3)":     "the rung ends in LIMIT(1,N,3),",
		"A B":                                  "the rung ends in B,",
		"A ( X ) B":                            "the rung ends in B,",
		"A ( X ) /B":                           "the rung ends in /B,",
		"A ( X ) GT(N, 3)":                     "the rung ends in GT(N, 3),",
		"A ( X ) +B":                           "the rung ends in +B,",
		"A ( X ) tf:TOF(PT := T#1S) B":         "the rung ends in B,",
		"A c1:CTU(PV := 2) B":                  "the rung ends in B,",
		marked + "A ( X ) " + limit:            "the rung ends in LIMIT(L,N,H),",
	} {
		_, diags, err := Write(prog(rung), Options{Controller: "C"})
		if got := fmt.Sprint(diags); err != nil || !strings.Contains(got, ruleRail) || !strings.Contains(got, ends) {
			t.Errorf("%s: want %s naming what it %s got %v %v", rung, ruleRail, ends, diags, err)
		}
	}
	for _, rung := range []string{
		"A [ B ( X ) | t:TON(PT := T#1S) ]",
		"A [ ( X ) | B { N := 3 } ]",
		"A [ B | ( X ) ] ( Y )",
		"A [ B [ ( X ) | ( Y ) ] | ( Y ) ]",
		"A ( X ) B ( Y )",
		"A ( X ) tf:TOF(PT := T#1S) B ( Y )",
		marked + "A ( X ) " + limit + " ( Y )",
		"A ( X ) t:TON(PT := T#1S)",
		"A ( X ) B { N := 3 }",
	} {
		if _, diags, err := Write(prog(rung), Options{Controller: "C"}); err != nil || len(diags) > 0 {
			t.Errorf("%s: want it written, got %v %v", rung, diags, err)
		}
	}
}

func echoConstKeys(m map[string]int64) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// A mid-rung coil on a tag that a helper rung names is refused: a counter
// reset (RES, after the rung) and an output copy (after the rung) would
// read or write the tag out of the rung's order. A helper that names
// other tags leaves the coil written. A mid-rung edge coil inside a
// ladder FUNCTION_BLOCK keeps its storage bit in the Add-On Instruction's
// local tags.
func TestMidRungCoilAndHelperRungs(t *testing.T) {
	prog := func(rung string) string {
		return "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; Y : BOOL; END_VAR\nVAR c1 : CTU; t : TON; END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM\n"
	}
	for rung, helper := range map[string]string{
		"A ( X ) c1:CTU(PV := 2, R := X) ( Y )":     "( X ) is a coil mid-rung on X, which the helper rung XIC(X)CLR(c1.ACC)OTU(c1.DN) names",
		"A ( X ) t:TON(PT := T#1S, Q => X) B ( Y )": "( X ) is a coil mid-rung on X, which the helper rung XIC(t.DN)OTE(X) names",
		"A ( P X ) +X ( Y )":                        "( P X ) is a coil mid-rung on X, which the helper rung XIC(X)OSR(rt_r_X_2,rt_r_X_2_Q) names",
	} {
		_, diags, err := Write(prog(rung), Options{Controller: "C"})
		if got := fmt.Sprint(diags); err != nil || !strings.Contains(got, ruleCoilPosition) || !strings.Contains(got, helper) {
			t.Errorf("%s: want the coil refused naming %q, got %v %v", rung, helper, diags, err)
		}
	}
	doc, diags, err := Write(prog("A ( X ) c1:CTU(PV := 2, R := B) ( Y )"), Options{Controller: "C"})
	if err != nil || len(diags) > 0 {
		t.Fatalf("a reset on another tag: %v %v", err, diags)
	}
	var got []string
	for _, rg := range writtenRungs(t, doc, "p") {
		got = append(got, rg.Text)
	}
	if want := "XIC(A)OTE(X)CTU(c1,?,?);\nXIC(B)CLR(c1.ACC)OTU(c1.DN);\nXIC(c1.DN)OTE(Y);"; strings.Join(got, "\n") != want {
		t.Errorf("written:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}

	lib := "FUNCTION_BLOCK Blk\nVAR_INPUT In : BOOL; END_VAR\nVAR_OUTPUT Q : BOOL; M : BOOL; END_VAR\nLD\n  RUNG r0 In ( P M ) In ( Q )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	caller := "PROGRAM p\nVAR_EXTERNAL go : BOOL; END_VAR\nVAR bk : Blk; END_VAR\nLD\n  RUNG r0 go bk:Blk()\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err = Write(caller, Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatalf("block: %v %v", err, diags)
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	var aoi *l5x.AddOnInstruction
	for _, a := range f.Controller.AOIs {
		if a.Name == "Blk" {
			aoi = a
		}
	}
	if aoi == nil {
		t.Fatalf("no Blk definition in\n%s", doc)
	}
	local := false
	for _, lt := range aoi.LocalTags {
		local = local || lt.Name == "rt_r0_M"
	}
	if !local || !strings.Contains(string(doc), "XIC(In)OSR(rt_r0_M,M)XIC(In)OTE(Q);") {
		t.Errorf("the block's edge coil: want OSR(rt_r0_M,M) with rt_r0_M a local tag (%v), got\n%s", local, doc)
	}
	for _, p := range f.Controller.Programs {
		for _, tg := range p.Tags {
			if tg.Name == "rt_r0_M" {
				t.Errorf("the block's storage bit leaked into program %s", p.Name)
			}
		}
	}
}

// operandBases reads the tags a helper rung names: no mnemonic, no member
// after a dot, no exponent of a number.
func TestOperandBases(t *testing.T) {
	for text, want := range map[string]string{
		"XIC(X)OSR(rt_r_X_2,rt_r_X_2_Q)": "X rt_r_X_2 rt_r_X_2_Q",
		"MOVE(cfg.PRE,t.PRE)":            "cfg t",
		"XIC(c1.DN)RES(c1)":              "c1 c1",
		"MOVE(2.5e3,arr[idx].ACC)":       "arr idx",
	} {
		if got := strings.Join(operandBases(text), " "); got != want {
			t.Errorf("%s: got %q, want %q", text, got, want)
		}
	}
}

// A lone trailing edge coil reads back from the written ladder: ( P X ) is
// ONS(st)OTE(X), ( N X ) is OSF(st,X), with st named after the mid-rung
// edge coils ahead of it (_2 for a repeat of the tag). The comparator used
// to read the ONS as an unexpected element and the OTE as a plain coil.
func TestRoundTripTrailingEdgeCoil(t *testing.T) {
	prog := func(rung string) string {
		return "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; Y : BOOL; END_VAR\nLD\n  RUNG r " + rung + "\nEND_LD\nEND_PROGRAM\n"
	}
	for _, rung := range []string{
		"A ( P X )",
		"A ( N X )",
		"A ( P X ) B ( P X )",
		"A ( N X ) B ( N X )",
		"A ( P Y ) B ( P X )",
		"+B ( P B )",
		"A ( X ) B ( N X )",
	} {
		if _, problems, err := RoundTrip(prog(rung), Options{Controller: "C"}); err != nil || len(problems) > 0 {
			t.Errorf("%s: round trip %v %v", rung, err, problems)
		}
	}
}

// Generated storage bits are refused by name when two instructions would
// get the same one: a rung name and a reference that run together across
// rungs (r with a_X, r_a with X), a reference that ends in the repeat
// suffix (X_2 after two ( P X )), and an edge contact's output bit that a
// coil's storage repeats. Logix would run two one-shots on one bit.
func TestGeneratedStorageNamesNeverShared(t *testing.T) {
	prog := func(rungs string) string {
		return "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; C : BOOL; X : BOOL; X_2 : BOOL; a_X : BOOL; B_Q : BOOL; Y : BOOL; END_VAR\nLD\n" + rungs + "END_LD\nEND_PROGRAM\n"
	}
	for rungs, tag := range map[string]string{
		"  RUNG r A ( P a_X )\n  RUNG r_a B ( P X )\n":       "rt_r_a_X",
		"  RUNG r A ( P X ) B ( P X ) C ( P X_2 ) B ( Y )\n": "rt_r_X_2",
		"  RUNG r A +B C ( P B_Q )\n":                        "rt_r_B_Q",
		"  RUNG r A ( N a_X )\n  RUNG r_a B ( N X )\n":       "ft_r_a_X",
	} {
		_, diags, err := Write(prog(rungs), Options{Controller: "C"})
		if got := fmt.Sprint(diags); err != nil || !strings.Contains(got, ruleName) || !strings.Contains(got, "generated tag "+tag+" is already the storage") {
			t.Errorf("%q: want %s naming %s, got %v %v", rungs, ruleName, tag, diags, err)
		}
	}
	if _, diags, err := Write(prog("  RUNG r A ( P X )\n  RUNG r_a B ( P X )\n"), Options{Controller: "C"}); err != nil || len(diags) > 0 {
		t.Errorf("distinct names: %v %v", diags, err)
	}
}

// A rung's edge-rung marker names its edge bits after another rung, so a
// copied rung, or a marker naming a rung with the same edge, would give two
// one-shots one bit: refused by name, and the diagnostic names the marker
// to change, which a person who copied the rung cannot see in the bit's name.
func TestEdgeRungMarkerClashNamesTheMarker(t *testing.T) {
	prog := func(rungs string) string {
		return "PROGRAM p\nVAR_EXTERNAL A : BOOL; B : BOOL; X : BOOL; Y : BOOL; END_VAR\nLD\n" + rungs + "END_LD\nEND_PROGRAM\n"
	}
	for _, c := range []struct{ rungs, tag, want string }{
		// a copied rung: both headers name nested
		{"  RUNG r3 (* @logix edge-rung nested *)\n    +X ( Y )\n  RUNG r4 (* @logix edge-rung nested *)\n    +X ( A )\n",
			"rt_nested_X", "rung r3's (* @logix edge-rung nested *) or rung r4's (* @logix edge-rung nested *)"},
		// a marker naming a rung with the same edge
		{"  RUNG nested\n    +X ( Y )\n  RUNG r4 (* @logix edge-rung nested *)\n    +X ( A )\n",
			"rt_nested_X", "rung r4's (* @logix edge-rung nested *)"},
		{"  RUNG r3 (* @logix edge-rung nested *)\n    A ( P X )\n  RUNG nested\n    B ( P X )\n",
			"rt_nested_X", "rung r3's (* @logix edge-rung nested *)"},
	} {
		_, diags, err := Write(prog(c.rungs), Options{Controller: "C"})
		got := fmt.Sprint(diags)
		if err != nil || !strings.Contains(got, "generated tag "+c.tag+" is already the storage") || !strings.Contains(got, "edge-rung marker") || !strings.Contains(got, c.want) {
			t.Errorf("%q: want %s naming %s and %s, got %v %v", c.rungs, ruleName, c.tag, c.want, diags, err)
		}
	}
	// a clash with no marker in it says nothing of markers
	_, diags, _ := Write(prog("  RUNG r A ( P X )\n  RUNG r B ( P X )\n"), Options{Controller: "C"})
	if got := fmt.Sprint(diags); strings.Contains(got, "edge-rung") {
		t.Errorf("no marker: %v", got)
	}
}
