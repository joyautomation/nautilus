package diagram

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// lines is the items of a diff, one "kind key change [fields] @pou" each.
func diffLines(t *testing.T, file, base, head string) []string {
	t.Helper()
	res, code := Diff(DiffSource{File: file, Src: base}, DiffSource{File: file, Src: head})
	if code != 0 {
		t.Fatalf("exit %d: %s %+v", code, res.Side, res.Error)
	}
	if res.Changed != (len(res.Items) > 0) {
		t.Errorf("changed = %v with %d items", res.Changed, len(res.Items))
	}
	out := []string{}
	for _, i := range res.Items {
		s := i.Kind + " " + i.Key + " " + i.Change
		if len(i.Fields) > 0 {
			s += " [" + strings.Join(i.Fields, ",") + "]"
		}
		if i.Pou != "" {
			s += " @" + i.Pou
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return out
}

func ldProg(vars, rungs string) string {
	return "PROGRAM P\nVAR\n" + vars + "\nEND_VAR\nLD\n" + rungs + "\nEND_LD\nEND_PROGRAM\n"
}

const (
	ldVars = "  a : BOOL;\n  b : BOOL;\n  c : BOOL;\n  t1 : TON;"
	rungR  = "  RUNG r\n    a ( b )"
	rungS  = "  RUNG s\n    b ( c )"
	rungT  = "  RUNG t\n    c ( a )"
)

func block(kind, pins, body string) string {
	head := kind + " F"
	if kind == "FUNCTION" {
		head += " : BOOL"
	}
	return head + "\n" + pins + "\n" + body + "\nEND_" + kind + "\n"
}

const fbLD = "LD\n  RUNG q\n    x ( y )\nEND_LD"

func sfcProg(body string) string {
	return "PROGRAM S\nVAR\n  go : BOOL;\n  done : BOOL;\nEND_VAR\nSFC\n" + body + "\nEND_SFC\nEND_PROGRAM\n"
}

const (
	sA   = "  INITIAL_STEP A:\n    Fill(N);\n  END_STEP\n"
	sB   = "  STEP B:\n  END_STEP\n"
	sC   = "  STEP C:\n  END_STEP\n"
	tAB  = "  TRANSITION T1 FROM A TO B := go; END_TRANSITION\n"
	tAC  = "  TRANSITION T2 FROM A TO C := done; END_TRANSITION\n"
	tBA  = "  TRANSITION FROM B TO A := done; END_TRANSITION\n"
	act  = "  ACTION Fill:\n    done := go;\n  END_ACTION\n"
	sfc0 = sA + sB + sC + tAB + tAC + tBA + act
)

func fbdProg(body string) string {
	return "PROGRAM D\nVAR\n  a : BOOL;\n  b : BOOL;\n  x : BOOL;\n  y : BOOL;\n  z : BOOL;\nEND_VAR\nFBD\n" + body + "\nEND_FBD\nEND_PROGRAM\n"
}

func TestDiff(t *testing.T) {
	base := ldProg(ldVars, rungR+"\n"+rungS+"\n"+rungT)
	swap := func(src, old, new string) string {
		if !strings.Contains(src, old) {
			t.Fatalf("%q not in %q", old, src)
		}
		return strings.Replace(src, old, new, 1)
	}
	fb := func(pins string) string { return block("FUNCTION_BLOCK", pins, fbLD) }
	pins := "VAR_INPUT\n  x : BOOL;\n  w : INT;\nEND_VAR\nVAR_OUTPUT\n  y : BOOL;\nEND_VAR"
	stUnit := block("FUNCTION", "VAR_INPUT\n  x : BOOL;\nEND_VAR", "F := x; // why\n")
	unnamed := func(rungs ...string) string {
		var b strings.Builder
		for _, r := range rungs {
			b.WriteString("  RUNG\n    " + r + "\n")
		}
		return ldProg(ldVars, b.String())
	}
	d0 := fbdProg("  x := AND(a, b);\n  y := a;\n  z := b;")

	for _, c := range []struct {
		name, file, base, head string
		want                   []string
	}{
		{"same", "p.ld", base, base, nil},
		{"positions, comments, case and spacing", "p.ld", base,
			swap(swap("(* about *)\n\n"+base, "a : BOOL;", "A  :  bool; (* why *)"), "a ( b )", "A   ( B )"), nil},

		{"var type", "p.ld", base, swap(base, "c : BOOL", "c : INT"), []string{"var c changed [type]"}},
		{"var init", "p.ld", base, swap(base, "c : BOOL;", "c : BOOL := TRUE;"), []string{"var c changed [init]"}},
		{"var retain", "p.ld", base, swap(base, "VAR\n", "VAR RETAIN\n"),
			[]string{"var a changed [section]", "var b changed [section]", "var c changed [section]", "var t1 changed [section]"}},
		{"var address", "p.ld", base, swap(base, "c : BOOL", "c AT %QX0.0 : BOOL"), []string{"var c changed [declaration]"}},
		{"var added", "p.ld", base, swap(base, "c : BOOL;", "c : BOOL;\n  d : BOOL;"), []string{"var d added"}},
		{"var removed", "p.ld", base, swap(base, "  t1 : TON;", ""), []string{"var t1 removed"}},
		{"var order outside a block", "p.ld", base, swap(base, "a : BOOL;\n  b : BOOL;", "b : BOOL;\n  a : BOOL;"), nil},

		{"pin order", "f.ld", fb(pins), fb(swap(pins, "x : BOOL;\n  w : INT;", "w : INT;\n  x : BOOL;")),
			[]string{"var x moved @F"}},
		{"a program's inputs have no order", "p.ld", swap(base, "VAR\n", "VAR_INPUT\n"),
			swap(swap(base, "VAR\n", "VAR_INPUT\n"), "a : BOOL;\n  b : BOOL;", "b : BOOL;\n  a : BOOL;"), nil},
		{"pin type", "f.ld", fb(pins), fb(swap(pins, "w : INT", "w : DINT")), []string{"var w changed [type] @F"}},

		{"rung inserted", "p.ld", base, swap(base, rungR, "  RUNG n\n    a ( c )\n"+rungR), []string{"rung n added"}},
		{"rung removed", "p.ld", base, swap(base, rungS+"\n", ""), []string{"rung s removed"}},
		{"rung element", "p.ld", base, swap(base, "a ( b )", "/a ( b )"), []string{"rung r changed [elements]"}},
		{"rung coil", "p.ld", base, swap(base, "a ( b )", "a ( S b )"), []string{"rung r changed [coils]"}},
		{"rung comment", "p.ld", base, swap(base, "RUNG r", "RUNG r (* seal *)"), []string{"rung r changed [comment]"}},
		{"rung order", "p.ld", base, ldProg(ldVars, rungT+"\n"+rungR+"\n"+rungS), []string{"rung t moved"}},
		{"unnamed inserted above two", "p.ld", unnamed("a ( b )", "b ( c )"), unnamed("c ( a )", "a ( b )", "b ( c )"),
			[]string{"rung #1 added"}},
		{"unnamed edited", "p.ld", unnamed("a ( b )", "b ( c )"), unnamed("a ( b )", "/b ( c )"),
			[]string{"rung #2 changed [elements]"}},
		{"unnamed swapped", "p.ld", unnamed("a ( b )", "b ( c )"), unnamed("b ( c )", "a ( b )"), []string{"rung #2 moved"}},
		{"edge contact moved down the file", "p.ld", unnamed("+a ( b )"), "\n\n" + unnamed("+a ( b )"), nil},

		{"free comment added", "p.ld", base, swap(base, rungS, "  // pumps\n"+rungS), []string{"comment pumps added"}},
		{"free comment removed", "p.ld", swap(base, rungS, "  // pumps\n"+rungS), base, []string{"comment pumps removed"}},

		{"undrawn body", "p.ld", base + stUnit, base + swap(stUnit, "F := x;", "F := NOT x;"),
			[]string{"unit F changed [body]"}},
		{"undrawn comment and spacing", "p.ld", base + stUnit, base + swap(stUnit, "F := x; // why", "F   :=   x; (* because *)"), nil},
		{"string after slashes", "p.ld", base + block("FUNCTION", "", "s := 'http://a';"),
			base + block("FUNCTION", "", "s := 'http://b';"), []string{"unit F changed [body]"}},
		{"return type", "p.ld", base + stUnit, base + swap(stUnit, "F : BOOL", "F : INT"), []string{"unit F changed [body]"}},
		{"type declaration", "p.ld", "TYPE E : (ONE, TWO); END_TYPE\n" + base, "TYPE E : (TWO, ONE); END_TYPE\n" + base,
			[]string{"unit  changed [declarations]"}},
		{"unit order", "f.ld", base + fb(pins), fb(pins) + base, []string{"unit P moved"}},

		{"pragma", "p.ld", swap(base, "c : BOOL;", "c : BOOL; (* @logix constant: true *)"),
			swap(base, "c : BOOL;", "c : BOOL; (* @logix constant: false *)"), []string{"unit P changed [pragmas]"}},
		{"pragma moved to another name", "p.ld", swap(base, "c : BOOL;", "c : BOOL; (* @logix hidden: true *)"),
			swap(base, "b : BOOL;", "b : BOOL; (* @logix hidden: true *)"), []string{"unit P changed [pragmas]"}},
		{"other marks and strings are not pragmas", "p.ld", base + stUnit,
			base + swap(stUnit, "// why", "(* @allow x/y: fine *) // (* @logix pre: t *)"), nil},

		{"a string's letter case", "p.ld", base + block("FUNCTION", "", "s := 'A';"),
			base + block("FUNCTION", "", "s := 'a';"), []string{"unit F changed [body]"}},
		{"one of two equal comments removed", "p.ld", swap(swap(base, rungS, "  // pumps\n"+rungS), rungT, "  // pumps\n"+rungT),
			swap(base, rungS, "  // pumps\n"+rungS), []string{"comment pumps removed"}},
		{"sfc step names in another case", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, "FROM A TO B", "FROM a TO b")), nil},
		{"fbd ghost chip", "d.fbd", d0, fbdProg("  (* @layout\n    g:in.q 10,20\n  *)\n  x := AND(a, b);\n  y := a;\n  z := b;"), nil},
		{"fbd pin names in another case", "d.fbd", fbdProg("  t : TON(IN := a, PT := T#1s)"),
			fbdProg("  t : TON(in := A, pt := T#1s)"), nil},

		{"sfc same", "s.sfc", sfcProg(sfc0), sfcProg(sfc0), nil},
		{"sfc step order is nothing", "s.sfc", sfcProg(sfc0), sfcProg(sA + sC + sB + tAB + tAC + tBA + act), nil},
		{"sfc priority", "s.sfc", sfcProg(sfc0), sfcProg(sA + sB + sC + tAC + tAB + tBA + act), []string{"transition T1 moved"}},
		{"sfc condition", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, ":= go;", ":= NOT go;")),
			[]string{"transition T1 changed [cond]"}},
		{"sfc association", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, "Fill(N)", "Fill(S)")), []string{"step A changed [actions]"}},
		{"sfc action body", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, "done := go;", "done := NOT go;")),
			[]string{"action Fill changed [body]"}},
		{"sfc step added", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, sC, sC+"  STEP D:\n  END_STEP\n")), []string{"step D added"}},
		{"sfc comment", "s.sfc", sfcProg(sfc0), sfcProg("  // start\n" + sfc0), []string{"comment start added"}},

		{"sfc initial step", "s.sfc", sfcProg(sfc0),
			sfcProg(swap(swap(sfc0, "INITIAL_STEP A:", "STEP A:"), "  STEP B:", "  INITIAL_STEP B:")),
			[]string{"step A changed [initial]", "step B changed [initial]"}},
		{"sfc step attribute", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, "STEP B:", "STEP B (MAXTIME := T#5s):")),
			[]string{"step B changed [attrs]"}},
		{"sfc target", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, "FROM A TO B", "FROM A TO C")),
			[]string{"transition T1 changed [to]"}},
		{"sfc source", "s.sfc", sfcProg(sfc0), sfcProg(swap(sfc0, "T1 FROM A", "T1 FROM C")),
			[]string{"transition T1 changed [from]"}},

		{"fbd same", "d.fbd", d0, d0, nil},
		{"fbd statement order", "d.fbd", d0, fbdProg("  x := AND(a, b);\n  z := b;\n  y := a;"), []string{"node c:y moved"}},
		{"fbd comment", "d.fbd", d0, swap(d0, "FBD\n", "FBD\n  // note\n"), []string{"comment note added"}},
		{"fbd network title", "d.fbd", fbdProg("  NETWORK 'one'\n  x := a;"), fbdProg("  NETWORK 'two'\n  x := a;"),
			[]string{"comment one removed", "comment two added"}},
		{"fbd network order", "d.fbd", fbdProg("  NETWORK\n  x := a;\n  NETWORK\n  y := b;"),
			fbdProg("  NETWORK\n  y := b;\n  NETWORK\n  x := a;"), []string{"node c:x moved"}},
		{"fbd call written after its reader", "d.fbd", fbdProg("  t : TON(IN := a, PT := T#1s)\n  x := t.Q;"),
			fbdProg("  x := t.Q;\n  t : TON(IN := a, PT := T#1s)"), nil},
	} {
		want := c.want
		if want == nil {
			want = []string{}
		}
		if got := diffLines(t, c.file, c.base, c.head); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, want)
		}
	}
}

// A rung kept as another tool's text is compared by that text.
func TestDiffVerbatimRung(t *testing.T) {
	rung := func(text string) string {
		return ldProg(ldVars, "  RUNG r (* @logix verbatim text: '"+text+"', operands: 'a', reason: 'x' *)")
	}
	got := diffLines(t, "p.ld", rung("XIC(a)JSR(x,0);"), rung("XIC(a)JSR(y,0);"))
	if fmt.Sprint(got) != "[rung r changed [verbatim]]" {
		t.Errorf("%q", got)
	}
}

// The statements of an FBD are compared in the order a scan runs them,
// not the order they are written.
func TestDiffFBDRunOrder(t *testing.T) {
	// A call runs before the call that reads it, wherever it is written.
	first := "  t1 : TON(IN := a, PT := T#1s)\n"
	second := "  t2 : TON(IN := t1.Q, PT := T#1s)\n"
	if got := diffLines(t, "d.fbd", fbdProg(first+second+"  x := t2.Q;"), fbdProg(second+first+"  x := t2.Q;")); len(got) != 0 {
		t.Errorf("calls written the other way round: %q", got)
	}
	// Moving a statement into the network above runs it sooner.
	got := diffLines(t, "d.fbd",
		fbdProg("  NETWORK\n  x := a;\n  NETWORK\n  y := b;\n  z := a;"),
		fbdProg("  NETWORK\n  x := a;\n  z := a;\n  NETWORK\n  y := b;"))
	if len(got) != 1 || !strings.HasSuffix(got[0], " moved") {
		t.Errorf("across networks: %q", got)
	}
}

// A signal read in several places is matched by what it feeds, not by which
// of its reads comes first.
func TestDiffFBDSharedSignal(t *testing.T) {
	x, call, y, z := "  x := a;\n", "  t : TON(IN := a, PT := T#1s)\n", "  y := a;\n", "  z := a;\n"
	base := fbdProg(x + call + y)
	want := []string{"edge v:a -> c:z added", "node c:z added"}
	if got := diffLines(t, "d.fbd", base, fbdProg(z+x+call+y)); !slices.Equal(got, want) {
		t.Errorf("a read inserted first: %q", got)
	}
	got := diffLines(t, "d.fbd", fbdProg(x+y), fbdProg(y+x))
	if len(got) != 1 || !strings.HasPrefix(got[0], "node c:") || !strings.HasSuffix(got[0], " moved") {
		t.Errorf("two readers swapped: %q", got)
	}
	// Reading a signal no one read before adds its node too.
	got = diffLines(t, "d.fbd", base, fbdProg(x+call+y+"  z := b;\n"))
	if !slices.Equal(got, []string{"edge v:b -> c:z added", "node c:z added", "node v:b added"}) {
		t.Errorf("a new signal: %q", got)
	}
}

// An FBD edit is told by its nodes and wires.
func TestDiffFBDWires(t *testing.T) {
	d0 := fbdProg("  x := AND(a, b);")
	got := diffLines(t, "d.fbd", d0, fbdProg("  x := AND(a, NOT b);"))
	if len(got) != 1 || !strings.HasPrefix(got[0], "edge ") || !strings.HasSuffix(got[0], "changed [negated]") {
		t.Errorf("negation: %q", got)
	}
	fb := func(typ, out string) string {
		return fbdProg("  t : " + typ + "(IN := a, PT := T#1s)\n" + out)
	}
	// A block's type.
	got = diffLines(t, "d.fbd", fb("TON", "  x := t.Q;"), fb("TOF", "  x := t.Q;"))
	if fmt.Sprint(got) != "[node f:t changed [type]]" {
		t.Errorf("block type: %q", got)
	}
	// The name a wire gives the signal between the same two pins.
	got = diffLines(t, "d.fbd", fb("TON", "  x := t.Q;"), fb("TON", "  w = t.Q\n  x := w;"))
	if !slices.Contains(got, "edge f:t.Q -> c:x changed [wire]") {
		t.Errorf("wire: %q", got)
	}
	got = diffLines(t, "d.fbd", d0, fbdProg("  x := OR(a, b);"))
	if len(got) != 1 || !strings.HasPrefix(got[0], "node ") || !strings.HasSuffix(got[0], "changed [label]") {
		t.Errorf("operator: %q", got)
	}
}

func TestDiffSides(t *testing.T) {
	ld := ldProg(ldVars, rungR)
	// A file that does not exist on one side.
	res, code := Diff(DiffSource{}, DiffSource{File: "p.ld", Src: ld})
	if code != 0 || res.Lang != "ld" || !slices.ContainsFunc(res.Items, func(i DiffItem) bool { return i.Kind == "rung" && i.Change == "added" }) {
		t.Errorf("added file: %d %+v", code, res)
	}
	res, code = Diff(DiffSource{File: "p.ld", Src: ld}, DiffSource{})
	if code != 0 || !slices.ContainsFunc(res.Items, func(i DiffItem) bool { return i.Kind == "unit" && i.Change == "removed" }) {
		t.Errorf("removed file: %d %+v", code, res)
	}
	res, code = Diff(DiffSource{File: "p.ld", Src: ld}, DiffSource{File: "p.ld", Src: "PROGRAM P\nLD\n  nonsense\nEND_LD\nEND_PROGRAM\n"})
	if code != 1 || res.Side != "head" || res.Error == nil || res.Error.Code != "parse" || res.Changed {
		t.Errorf("parse error: %d %+v", code, res)
	}
	res, code = Diff(DiffSource{File: "p.ld", Src: ld}, DiffSource{File: "d.fbd", Src: fbdProg("  x := a;")})
	if code != 1 || res.Error == nil || res.Error.Code != "language_mismatch" {
		t.Errorf("two languages: %d %+v", code, res)
	}
}

// Each side reads the library blocks of its own project.
func TestDiffLibraryPins(t *testing.T) {
	project := func(file, src, lib string) DiffSource {
		dir := t.TempDir()
		for name, text := range map[string]string{"nautilus.yaml": "name: x\n", "lib.st": lib, file: src} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return DiffSource{File: file, Src: src, At: filepath.Join(dir, file)}
	}
	lib := func(in, out string) string {
		return "FUNCTION_BLOCK Valve\nVAR_INPUT\n  " + in + "\nEND_VAR\nVAR_OUTPUT\n  " + out + "\nEND_VAR\nEND_FUNCTION_BLOCK\n"
	}
	two := lib("Open : BOOL;", "Opened : BOOL;")
	more := lib("Open : BOOL;\n  Stop : BOOL;", "Opened : BOOL;\n  Fault : BOOL;")

	fbd := fbdProg("  v : Valve(Open := a)\n  x := v.Opened;")
	res, code := Diff(project("d.fbd", fbd, two), project("d.fbd", fbd, more))
	if code != 0 || len(res.Items) != 1 || res.Items[0].Kind != "node" ||
		!slices.Equal(res.Items[0].Fields, []string{"inputs", "outputs"}) {
		t.Errorf("fbd: %d %+v", code, res)
	}

	ld := ldProg("  a : BOOL;\n  x : BOOL;", "  RUNG r\n    a v:Valve() ( x )")
	res, code = Diff(project("p.ld", ld, two), project("p.ld", ld, lib("Start : BOOL;", "Opened : BOOL;")))
	if code != 0 || len(res.Items) != 1 || !slices.Equal(res.Items[0].Fields, []string{"elements"}) {
		t.Errorf("ld: %d %+v", code, res)
	}
}
