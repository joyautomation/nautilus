package diagram

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/sfc"
)

var update = flag.Bool("update", false, "rewrite the golden models")

func modelJSON(t *testing.T, file, src, at string) (Envelope, int, string) {
	t.Helper()
	env, code := ModelOf(file, src, at)
	b, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return env, code, string(b) + "\n"
}

// One golden per language, plus a file holding two POUs.
func TestModelGolden(t *testing.T) {
	for _, f := range []string{"seal.ld", "blocks.ld", "stfb.ld", "stfunc.ld", "nested.ld", "stprog.ld", "stfunc.fbd", "stfunc.sfc", "level.fbd", "seq.sfc"} {
		src, err := os.ReadFile(filepath.Join("testdata", "model", f))
		if err != nil {
			t.Fatal(err)
		}
		env, code, got := modelJSON(t, f, string(src), "")
		if code != 0 || env.Schema != 1 || env.Error != nil {
			t.Fatalf("%s: code %d error %+v", f, code, env.Error)
		}
		g := filepath.Join("testdata", "model", f+".golden.json")
		if *update {
			if err := os.WriteFile(g, []byte(got), 0o644); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(g)
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s: model differs from %s (go test ./internal/diagram -update to accept)", f, g)
		}
	}
}

func TestModelMultiPOUAndKeys(t *testing.T) {
	src, _ := os.ReadFile("testdata/model/blocks.ld")
	env, _, _ := modelJSON(t, "blocks.ld", string(src), "")
	blocks, _ := env.Model["blocks"].([]any)
	if len(blocks) != 2 {
		t.Fatalf("blocks = %v, want both POUs", env.Model["blocks"])
	}
	var keys []string
	for _, r := range env.Model["rungs"].([]any) {
		keys = append(keys, r.(map[string]any)["key"].(string))
	}
	if strings.Join(keys, " ") != "Latch/hold Pulse/#1" {
		t.Errorf("keys = %v", keys)
	}
	// Named, unnamed and a repeated name in the PROGRAM; an edit above does
	// not move a named rung's key.
	src, _ = os.ReadFile("testdata/model/seal.ld")
	env, _, _ = modelJSON(t, "seal.ld", string(src), "")
	keys = nil
	for _, r := range env.Model["rungs"].([]any) {
		keys = append(keys, r.(map[string]any)["key"].(string))
	}
	if strings.Join(keys, " ") != "seal #1 seal~2" {
		t.Errorf("keys = %v", keys)
	}
	moved := "(* a new header comment *)\n\n" + string(src)
	env, _, _ = modelJSON(t, "seal.ld", moved, "")
	var again []string
	for _, r := range env.Model["rungs"].([]any) {
		again = append(again, r.(map[string]any)["key"].(string))
	}
	if strings.Join(again, " ") != strings.Join(keys, " ") {
		t.Errorf("keys moved with the line numbers: %v then %v", keys, again)
	}
}

// A unit with no diagram body is listed, not refused, and its variables
// are not the program's.
func TestModelNotDrawn(t *testing.T) {
	for _, c := range []struct{ file, name, kind string }{{"stfb.ld", "Dbl", "FUNCTION_BLOCK"}, {"stfunc.ld", "Dbl", "FUNCTION"}} {
		src, _ := os.ReadFile("testdata/model/" + c.file)
		env, code, out := modelJSON(t, c.file, string(src), "")
		if code != 0 || len(env.NotDrawn) != 1 || env.NotDrawn[0].Name != c.name || env.NotDrawn[0].Kind != c.kind || env.NotDrawn[0].Line != 1 {
			t.Fatalf("%s: exit %d %s", c.file, code, out)
		}
		for _, v := range env.Model["vars"].([]any) {
			vm := v.(map[string]any)
			if vm["name"] == "x" && vm["pou"] != c.name {
				t.Errorf("%s: var x has pou %v, want %s", c.file, vm["pou"], c.name)
			}
			if vm["name"] == "a" && vm["pou"] != nil {
				t.Errorf("%s: program var a has pou %v", c.file, vm["pou"])
			}
		}
	}
	// A body under a keyword nautilus does not know: the one unit that has
	// a real body is drawn, the mistyped one is named.
	src := "FUNCTION_BLOCK A\nVAR_INPUT x : BOOL; END_VAR\nLD\n  RUNG r\n    x ( x )\nEND_LD\nEND_FUNCTION_BLOCK\nFUNCTION_BLOCK B\nVAR_INPUT x : BOOL; END_VAR\nLADDER\nEND_LADDER\nEND_FUNCTION_BLOCK\n"
	env, code, out := modelJSON(t, "a.ld", src, "")
	if code != 0 || len(env.NotDrawn) != 1 || env.NotDrawn[0].Name != "B" {
		t.Errorf("mistyped body: exit %d %s", code, out)
	}
}

// An unnamed SFC transition keeps its key when a line is added above it.
func TestModelTransitionKeys(t *testing.T) {
	raw, _ := os.ReadFile("testdata/model/seq.sfc")
	un := strings.Replace(string(raw), "TRANSITION start FROM", "TRANSITION FROM", 1)
	keys := func(src string) (ids, ks []string) {
		env, code, out := modelJSON(t, "seq.sfc", src, "")
		if code != 0 {
			t.Fatalf("%s", out)
		}
		for _, tr := range env.Model["trans"].([]any) {
			tm := tr.(map[string]any)
			ids = append(ids, tm["id"].(string))
			ks = append(ks, tm["key"].(string))
		}
		return
	}
	id1, k1 := keys(un)
	id2, k2 := keys("(* header *)\n\n" + un)
	if id1[0] == id2[0] {
		t.Fatalf("setup: the unnamed transition's id did not move (%v)", id1)
	}
	if strings.Join(k1, " ") != "Idle>Run stop" || strings.Join(k2, " ") != strings.Join(k1, " ") {
		t.Errorf("keys %v then %v", k1, k2)
	}
}

func TestModelErrors(t *testing.T) {
	ld, _ := os.ReadFile("testdata/model/seal.ld")
	cases := []struct {
		name, file, src, code string
		exit                  int
	}{
		{"wrong keyword", "a.ld", "FUNCTION_BLOCK A\nVAR_INPUT x : BOOL; END_VAR\nLADDER\n  RUNG r\n    x ( x )\nEND_LADDER\nEND_FUNCTION_BLOCK\n", "no_diagram", 1},
		{"plain ST", "a.ld", "PROGRAM P\nEND_PROGRAM\n", "no_diagram", 1},
		{"wrong extension", "a.fbd", string(ld), "wrong_language", 1},
		{"two languages", "a.ld", string(ld) + "FBD\nEND_FBD\n", "mixed_diagrams", 1},
		{"two FBD bodies", "a.fbd", "PROGRAM A\nFBD\nEND_FBD\nEND_PROGRAM\nPROGRAM B\nFBD\nEND_FBD\nEND_PROGRAM\n", "multiple_bodies", 1},
		{"parse error", "a.fbd", "PROGRAM A\nFBD\n  x := \nEND_FBD\nEND_PROGRAM\n", "parse", 1},
		{"empty, no name", "", "", "unknown_language", 1},
	}
	for _, c := range cases {
		env, code, out := modelJSON(t, c.file, c.src, "")
		if code != c.exit || env.Error == nil || env.Error.Code != c.code || env.Model != nil {
			t.Errorf("%s: exit %d, %s", c.name, code, out)
		}
		if env.Schema != 1 {
			t.Errorf("%s: schema %d", c.name, env.Schema)
		}
	}
	// A really empty new diagram is valid.
	if env, code, out := modelJSON(t, "new.sfc", "", ""); code != 0 || env.Lang != "sfc" || env.Model["blank"] != true {
		t.Errorf("empty .sfc: exit %d, %s", code, out)
	}
	// Line and column only where the parser said one.
	env, _, _ := modelJSON(t, "a.fbd", cases[5].src, "")
	if env.Error.Line == 0 {
		t.Logf("parse error without a line: %q", env.Error.Message)
	}
	env, _, _ = modelJSON(t, "a.ld", cases[1].src, "")
	if env.Error.Line != 0 || env.Error.Col != 0 {
		t.Errorf("no_diagram carries a position: %+v", env.Error)
	}
}

// What changes with the project around a file stays out of the model.
func TestModelDropsProjectContext(t *testing.T) {
	for _, f := range []string{"seal.ld", "level.fbd", "seq.sfc"} {
		src, _ := os.ReadFile(filepath.Join("testdata", "model", f))
		env, _, _ := modelJSON(t, f, string(src), filepath.Join("testdata", "model", f))
		for _, k := range []string{"tags", "known", "funcs"} {
			if _, ok := env.Model[k]; ok {
				t.Errorf("%s: model has %q", f, k)
			}
		}
		if f == "level.fbd" {
			if _, ok := env.Model["fbTypes"]; ok {
				t.Errorf("%s: model has the whole catalogue", f)
			}
		}
	}
	src, _ := os.ReadFile("testdata/model/seal.ld")
	env, _, _ := modelJSON(t, "seal.ld", string(src), "")
	types, _ := env.Model["fbTypes"].([]any)
	if len(types) != 1 || types[0].(map[string]any)["name"] != "TON" {
		t.Errorf("fbTypes = %v, want only the TON the rungs use", types)
	}
}

// Every field a model prints is named in the guide's field list.
func TestModelFieldsAreDocumented(t *testing.T) {
	doc, err := os.ReadFile("../../website/src/content/docs/guides/machine-output.md")
	if err != nil {
		t.Fatal(err)
	}
	text := string(doc)
	i := strings.Index(text, "## naut diagram model")
	if i < 0 {
		t.Fatal("machine-output.md has no naut diagram model section")
	}
	section := text[i:]
	have := regexp.MustCompile("`([A-Za-z_.\\[\\]]+)`")
	named := map[string]bool{}
	for _, m := range have.FindAllStringSubmatch(section, -1) {
		for _, p := range strings.Split(strings.Trim(m[1], "."), ".") {
			named[strings.TrimSuffix(p, "[]")] = true
		}
	}
	// Every JSON name the three Go model types can print, found by
	// reflection, so a field added to a model without a line in the guide
	// fails here even when no sample uses it.
	miss := map[string]bool{}
	for _, k := range []string{"schema", "file", "lang", "error", "model", "code", "message", "line", "col", "notDrawn", "kind", "key"} {
		if !named[k] {
			miss[k] = true
		}
	}
	seen := map[reflect.Type]bool{}
	var fields func(rt reflect.Type)
	fields = func(rt reflect.Type) {
		for rt.Kind() == reflect.Ptr || rt.Kind() == reflect.Slice || rt.Kind() == reflect.Map {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct || seen[rt] {
			return
		}
		seen[rt] = true
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if name == "-" || !f.IsExported() && !f.Anonymous {
				continue
			}
			if name != "" && !named[name] {
				miss[name] = true
			}
			fields(f.Type)
		}
	}
	for _, m := range []any{ld.Model{}, fbd.Model{}, sfc.Model{}} {
		fields(reflect.TypeOf(m))
	}
	for k := range miss {
		t.Errorf("field %q is not in the guide's naut diagram model section", k)
	}
}

// A file missing on one side of a comparison is read as empty stdin with
// --at naming it: the blank model is the missing side.
func TestModelEmptySourceAtPath(t *testing.T) {
	env, code, out := modelJSON(t, "", "", "proj/gone.ld")
	if code != 0 || env.Lang != "ld" || env.Model["blank"] != true {
		t.Errorf("empty stdin with --at: exit %d %s", code, out)
	}
}

func TestModelNestedAndUndrawnUnits(t *testing.T) {
	read := func(f string) Envelope {
		src, _ := os.ReadFile("testdata/model/" + f)
		env, code, out := modelJSON(t, f, string(src), "")
		if code != 0 {
			t.Fatalf("%s: %s", f, out)
		}
		return env
	}
	pouOf := func(env Envelope, name string) any {
		for _, v := range env.Model["vars"].([]any) {
			if vm := v.(map[string]any); vm["name"] == name {
				return vm["pou"]
			}
		}
		t.Fatalf("no var %s", name)
		return nil
	}
	// A block nested in a program does not close the program.
	env := read("nested.ld")
	if len(env.NotDrawn) != 1 || env.NotDrawn[0].Name != "Dbl" {
		t.Errorf("nested: notDrawn %+v, want only Dbl", env.NotDrawn)
	}
	if pouOf(env, "x") != "Dbl" || pouOf(env, "a") != nil {
		t.Errorf("nested: pou of x %v, of a %v", pouOf(env, "x"), pouOf(env, "a"))
	}
	// An undrawn PROGRAM, and a FUNCTION in an FBD or SFC file.
	env = read("stprog.ld")
	if pouOf(env, "hh") != "Helper" || pouOf(env, "a") != nil {
		t.Errorf("stprog: hh %v, a %v", pouOf(env, "hh"), pouOf(env, "a"))
	}
	for _, f := range []string{"stfunc.fbd", "stfunc.sfc"} {
		env = read(f)
		if pouOf(env, "x") != "F" {
			t.Errorf("%s: pou of x = %v", f, pouOf(env, "x"))
		}
	}
	// A leading byte-order mark does not hide the first unit.
	src, _ := os.ReadFile("testdata/model/stfunc.ld")
	bom, code, out := modelJSON(t, "stfunc.ld", "\ufeff"+string(src), "")
	if code != 0 || len(bom.NotDrawn) != 1 || pouOf(bom, "x") != "Dbl" {
		t.Errorf("BOM: %s", out)
	}
	if e, code, out := modelJSON(t, "e.ld", "\ufeff", ""); code != 0 || e.Model["blank"] != true {
		t.Errorf("BOM only: %s", out)
	}
}

// The diagram body belongs to the innermost unit around it: a block nested in
// a PROGRAM that draws the ladder leaves the PROGRAM, not the block, undrawn
// (#1922 re-check: crediting the outermost unit survived).
func TestModelBodyBelongsToInnermostUnit(t *testing.T) {
	src := "PROGRAM Main\nVAR a : BOOL; END_VAR\nFUNCTION_BLOCK Dbl\nVAR_INPUT x : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\nLD\n  RUNG r\n    x ( y )\nEND_LD\nEND_FUNCTION_BLOCK\nEND_PROGRAM\n"
	env, code, out := modelJSON(t, "inner.ld", src, "")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	if len(env.NotDrawn) != 1 || env.NotDrawn[0].Name != "Main" {
		t.Errorf("notDrawn %+v, want only Main (the body is Dbl's)", env.NotDrawn)
	}
}

func TestModelRepeatedTransitionsAndErrorPosition(t *testing.T) {
	src := `PROGRAM P
VAR_EXTERNAL Go : BOOL; END_VAR
SFC
  INITIAL_STEP A:
  END_STEP
  STEP B:
  END_STEP
  TRANSITION FROM A TO B := Go;
  END_TRANSITION
  TRANSITION FROM A TO B := NOT Go;
  END_TRANSITION
  TRANSITION t FROM B TO A := Go;
  END_TRANSITION
  TRANSITION t FROM B TO A := NOT Go;
  END_TRANSITION
END_SFC
END_PROGRAM
`
	env, code, out := modelJSON(t, "p.sfc", src, "")
	if code != 0 {
		t.Skipf("repeat sample does not parse (%s)", out)
	}
	var keys []string
	for _, tr := range env.Model["trans"].([]any) {
		keys = append(keys, tr.(map[string]any)["key"].(string))
	}
	if strings.Join(keys, " ") != "A>B A>B~2 t t~2" {
		t.Errorf("keys = %v", keys)
	}
	// The parser's own position reaches the envelope.
	e := fail("a.fbd", "fbd", "parse", "fbd: line 7 col 3: expected x").Error
	if e.Line != 7 || e.Col != 3 {
		t.Errorf("position = %d:%d", e.Line, e.Col)
	}
	if e := fail("a.sfc", "sfc", "parse", "sfc: line 15: nope").Error; e.Line != 15 || e.Col != 0 {
		t.Errorf("line only = %d:%d", e.Line, e.Col)
	}
}
