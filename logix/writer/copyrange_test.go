package writer

import (
	"strings"
	"testing"
)

const rangeLibTypes = "TYPE Pt : STRUCT x : DINT; y : REAL; END_STRUCT; END_TYPE\n"

// A member of an element of an array of structures, Pts[i].x, is a
// reference the writer sends as it is; before, only a whole array element
// or a member of a plain structure resolved (#1844).
func TestMemberOfArrayElementWrites(t *testing.T) {
	src := `PROGRAM Main
VAR_EXTERNAL
    Go : BOOL;
    i : DINT;
    Pts : ARRAY [0..2] OF Pt;
    out : DINT;
END_VAR
LD
  RUNG r1
    Go { out := Pts[i].x }
  RUNG r2
    Go { Pts[1].x := 5 }
END_LD
END_PROGRAM
`
	f := mustWrite(t, src, Options{Controller: "C", Libs: []string{rangeLibTypes}})
	var got []string
	for _, r := range f.Controller.Programs[0].Routines[0].Rungs {
		got = append(got, r.Text)
	}
	want := "XIC(Go)MOVE(Pts[i].x,out);\nXIC(Go)MOVE(5,Pts[1].x);"
	if strings.Join(got, "\n") != want {
		t.Errorf("rungs:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}
	// A member the structure does not have is still refused.
	bad := strings.Replace(src, "Pts[i].x", "Pts[i].zz", 1)
	if _, diags, _ := Write(bad, Options{Controller: "C", Libs: []string{rangeLibTypes}}); len(diags) == 0 {
		t.Errorf("a member Pt does not have was not refused")
	}
}

// The import's member-by-member byte range folds back into the one COP or
// CPS only while it is exactly what the import wrote: its signature binds
// the assignments, the length and both structures' members. Each edit
// below is refused, never folded into another copy (#1844).
func TestCopyRangePragmaFolds(t *testing.T) {
	const head = `PROGRAM Main
VAR_EXTERNAL
    Go : BOOL;
    a : Pt;
    b : Pt;
    c : Pt;
    arr : ARRAY [0..2] OF Pt;
END_VAR
LD
`
	cls := []string{"x:DINT", "y:REAL"}
	sig := rangeSig("COP", 8, cls, cls, []string{"b.x := a.x", "b.y := a.y"})
	sigC := rangeSig("CPS", 8, cls, cls, []string{"c.x := a.x", "c.y := a.y"})
	good := head + "  RUNG r1\n    Go { b.x := a.x; b.y := a.y (* @logix COPRANGE 2 8 " + sig + " *) }\n" +
		"  RUNG r2\n    Go { c.x := a.x; c.y := a.y (* @logix CPSRANGE 2 8 " + sigC + " *) }\nEND_LD\nEND_PROGRAM\n"
	f := mustWrite(t, good, Options{Controller: "C", Libs: []string{rangeLibTypes}})
	var got []string
	for _, r := range f.Controller.Programs[0].Routines[0].Rungs {
		got = append(got, r.Text)
	}
	if want := "XIC(Go)COP(a.x,b.x,8);\nXIC(Go)CPS(a.x,c.x,8);"; strings.Join(got, "\n") != want {
		t.Errorf("rungs:\n%s\nwant:\n%s", strings.Join(got, "\n"), want)
	}
	for name, body := range map[string]string{
		"one assignment, a longer length": "Go { b.x := a.x (* @logix COPRANGE 1 16 " + sig + " *) }",
		"an assignment edited":            "Go { b.x := a.x; b.y := a.x (* @logix COPRANGE 2 8 " + sig + " *) }",
		"reordered":                       "Go { b.y := a.y; b.x := a.x (* @logix COPRANGE 2 8 " + sig + " *) }",
		"a member dropped":                "Go { b.y := a.y (* @logix COPRANGE 2 8 " + sig + " *) }",
		"a value that is no tag":          "Go { b.x := a.x; b.y := 5 (* @logix COPRANGE 2 8 " + sig + " *) }",
		"two different targets":           "Go { b.x := a.x; c.y := a.y (* @logix COPRANGE 2 8 " + sig + " *) }",
		"two different sources":           "Go { b.x := a.x; b.y := c.y (* @logix COPRANGE 2 8 " + sig + " *) }",
		"array elements mixed":            "Go { arr[1].x := a.x; arr[2].y := a.y (* @logix COPRANGE 2 8 " + sig + " *) }",
		"a length edited past the type":   "Go { b.x := a.x; b.y := a.y (* @logix COPRANGE 2 800 " + sig + " *) }",
		"the mnemonic swapped":            "Go { b.x := a.x; b.y := a.y (* @logix CPSRANGE 2 8 " + sig + " *) }",
		"no signature":                    "Go { b.x := a.x; b.y := a.y (* @logix COPRANGE 2 8 *) }",
	} {
		src := head + "  RUNG r1\n    " + body + "\nEND_LD\nEND_PROGRAM\n"
		_, diags, _ := Write(src, Options{Controller: "C", Libs: []string{rangeLibTypes}})
		found := false
		for _, d := range diags {
			found = found || strings.Contains(d.Message, "RANGE")
		}
		if !found {
			t.Errorf("%s: not refused: %v", name, diags)
		}
	}
	// A member added to the structure after the import: the copy no longer
	// moves what the assignments say.
	grown := "TYPE Pt : STRUCT x : DINT; y : REAL; z : DINT; END_STRUCT; END_TYPE\n"
	if _, diags, _ := Write(good, Options{Controller: "C", Libs: []string{grown}}); len(diags) == 0 {
		t.Errorf("a member added to the type after the import was folded")
	}
	// The same names with other types: the 8 bytes no longer match the two
	// assignments, so a retyped structure or a tag retyped to a look-alike
	// is refused too.
	retyped := "TYPE Pt : STRUCT x : INT; y : LREAL; END_STRUCT; END_TYPE\n"
	if _, diags, _ := Write(good, Options{Controller: "C", Libs: []string{retyped}}); len(diags) == 0 {
		t.Errorf("members retyped after the import were folded")
	}
	look := "TYPE Pt : STRUCT x : DINT; y : REAL; END_STRUCT; END_TYPE\nTYPE Qt : STRUCT x : SINT; y : SINT; END_STRUCT; END_TYPE\n"
	other := strings.Replace(good, "    b : Pt;", "    b : Qt;", 1)
	if _, diags, _ := Write(other, Options{Controller: "C", Libs: []string{look}}); len(diags) == 0 {
		t.Errorf("a tag retyped to a same-named all-SINT structure was folded")
	}
}
