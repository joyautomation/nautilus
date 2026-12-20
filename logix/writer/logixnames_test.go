package writer

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/lang/st"
)

// Names that are IEC keywords (logix-def-source-faults, PR 2a).
//
// The fixture below is written twice: once with every name in «» a keyword
// with the import's underscore (retain_), once with an ordinary name of the
// same length that sorts in the same place (retaim). What the writer says of
// the two must be the same, letter for letter, once the ordinary name is
// spelled as the keyword: whatever the writer looks up by a name (an
// initial value, an attribute, a preset, a setting) is then found for the
// one as for the other, and the controller gets its own name.

var markedName = regexp.MustCompile(`«(\w+)»`)

// keywordForm is the fixture as a project has it, ordinaryForm the same with
// names that are no keywords; spelled turns the second's output into what
// the first must give.
func keywordForm(s string) string { return markedName.ReplaceAllString(s, "${1}_") }

func ordinaryForm(s string) string {
	return markedName.ReplaceAllStringFunc(s, func(m string) string { return ordinary(markedName.FindStringSubmatch(m)[1]) })
}

func ordinary(kw string) string {
	last := kw[len(kw)-1]
	if last == 'a' {
		return kw[:len(kw)-1] + "b"
	}
	return kw[:len(kw)-1] + string(last-1)
}

func spelled(out, fixture string) string {
	for _, m := range markedName.FindAllStringSubmatch(fixture, -1) {
		out = strings.ReplaceAll(out, ordinary(m[1]), m[1])
	}
	return out
}

const kwLib = `TYPE
Short : STRING; (* @logix STRING 12 *)
«Struct» : STRUCT (* the nested type *)
  «repeat» : REAL := 2.5;
  «while» : BOOL; (* @logix bit: ZZZZZZZZZZHost0.0 *)
  Plain : DINT;
END_STRUCT;
«Type» : STRUCT (* the outer type *)
  «function» : DINT := 7; (* @logix radix: Hex *)
  Sub : «Struct»;
  «case» : ARRAY[0..1] OF «Struct»;
  «program» : ARRAY[0..2] OF INT;
  «Constant» : Short;
END_STRUCT;
END_TYPE
`

const kwLadderBlock = `FUNCTION_BLOCK «Retain»
VAR_INPUT «array» : BOOL; «Var_input» : REAL := 4.5; END_VAR
VAR_OUTPUT «bool» : BOOL; END_VAR
VAR_IN_OUT «type» : «Type»; END_VAR
VAR «real» : TON; Fi : DINT := 3; Other : «Struct»; «lreal» : CTU; END_VAR
LD
  RUNG none «array» «lreal»:CTU(PV := Fi) ( «bool» )
  RUNG one «array» «real»:TON(PT := T#3S) ( «bool» )
  RUNG two «type».Sub.«while» { Fi := «type».«function» }
END_LD
END_FUNCTION_BLOCK
`

const kwSTBlock = `FUNCTION_BLOCK «Continue»
VAR_INPUT «constant» : REAL; END_VAR
VAR_OUTPUT «struct» : REAL; END_VAR
VAR «real» : REAL := 1.25; END_VAR
(* «constant» is the raw value *)
«struct» := «constant» * «real»; // «real»
END_FUNCTION_BLOCK
`

const kwLadder = `PROGRAM «Main»
VAR_EXTERNAL
  «constant» : «Type»; «End_type» : «Type»;
  «array» : DINT; Line_Other : REAL; Line_Plain : BOOL; «var» : BOOL; Thence : BOOL; «end_program» : Short;
END_VAR
VAR
  «real» : TON; «bool» : «Retain»;
  «string» : BOOL; (* @logix radix: Binary *)
  «dint» : BOOL; «END_FUNCTION» : BOOL; «lreal» : BOOL; «end_type» : R_TRIG;
  Sel : REAL; Cnt : CTU; «function» : READ; Wend : DINT; Rend : ARRAY[0..2] OF TON;
  Loopy : «Continue» := («constant» := 9.5);
END_VAR
LD
  RUNG «r1» (* «retain» in a comment *)
    «var» «real»:TON(PT := T#2S) ( «string» )
  RUNG r2 «constant».Sub.«while» «bool»:«Retain»(«Var_input» := Line_Other, «type» := «constant») ( Thence )
  RUNG r3 «real».Q +«var» { «array» := «constant».«case»[1].Plain }
  RUNG r4 «var» «function»:READ(ID := 'line2', VAR_1 := '«retain»', RD_1 := «array») ( Line_Plain )
  RUNG r5 «var» Rend[Wend]:TON(PT := T#4S) ( Thence )
  RUNG r5b «var» Rend[1]:TON(PT := T#5S) ( Thence )
  RUNG r6 «KEEP»
  RUNG r7 Loopy:«Continue»(«constant» := Sel)
  RUNG r9 (* @logix ONS «var»=«dint» *) +«var» ( Thence )
  RUNG r10 (* @logix ONS «end_type»=«END_FUNCTION» *) «var» Thence «end_type»:R_TRIG() { «array» := 4 }
  RUNG r11 (* @logix OSR «lreal» *) «var» ( P Thence ) ( «lreal» )
  RUNG r8 { Line_Other := Loopy.«struct» * Sel }
END_LD
END_PROGRAM
`

const kwST = `PROGRAM «Main»
VAR_EXTERNAL
  «constant» : «Type»; «type» : DINT; Line_«struct» : REAL; «var» : BOOL;
END_VAR
VAR «real» : TON; «function» : DINT; «end_var» : «Continue» := («constant» := 9.5); END_VAR
(* «constant» stays in a comment,
   over two lines *)
IF «var» AND «constant».Sub.«while» THEN // «var» too
  «type» := «constant».«case»[«function»].Plain + 1;
  Line_«struct» := «constant».Sub.«repeat»;
END_IF;
«real»(IN := «var», PT := T#2S);
«end_var»(«constant» := Line_«struct»);
Line_«struct» := «end_var».«struct»;
END_PROGRAM
`

const kwFBD = `PROGRAM «Main»
VAR_EXTERNAL
  «var» : BOOL; «constant» : «Type»; Line_Other : REAL; «array» : REAL; «end_struct» : «Continue»;
END_VAR
VAR
  «real» : TON := (PT := T#2S); Loopy : «Continue» := («constant» := 9.5);
  «string» : BOOL; (* @logix radix: Binary *)
  Sel : REAL := 1.5; «program» : ARRAY[0..2] OF REAL;
END_VAR
FBD
  NETWORK
  «real»(IN := «var»)
  «string» := «real».Q
  NETWORK
  Loopy(«constant» := Line_Other)
  «array» := Loopy.«struct»
  NETWORK
  «end_struct»()
  Sel := «constant».Sub.«repeat»
  NETWORK
  «program»[1] := «end_struct».«struct»
END_FBD
END_PROGRAM
`

// kwRun is one way through the writer, its result as text.
type kwRun struct {
	name string
	out  func(form func(string) string, o Options) (string, error)
}

func kwOptions(form func(string) string) Options {
	one := func(s string) string { return form(s) }
	tags := map[string]string{}
	for _, d := range []string{"«constant» «Type»", "«array» DINT", "«type» DINT", "Line_«struct» REAL", "Line_Other REAL", "Line_Plain BOOL", "«var» BOOL", "Thence BOOL", "«end_program» Short", "«End_type» «Type»", "Flagf DINT", "«end_struct» «Continue»", "Flagd REAL", "Line_Flagd «Type»", "Other_«dint» DINT"} {
		n, typ, _ := strings.Cut(one(d), " ")
		tags[n] = typ
	}
	marked := map[string]ProgramTag{}
	own := func(name string) string { return l5x.LogixName(one(name)) }
	marked[strings.ToLower(one("Line_Other"))] = ProgramTag{"Line", own("Other")}
	marked[strings.ToLower(one("Line_«struct»"))] = ProgramTag{"Line", own("«struct»")}
	marked["line_plain"] = ProgramTag{"Line", "Plain"}
	marked[strings.ToLower(one("Line_Flagd"))] = ProgramTag{"Line", own("Flagd")}
	marked[strings.ToLower(one("Other_«dint»"))] = ProgramTag{"Other", own("«dint»")}
	return Options{
		Controller: "C", Program: "Line", Routine: "R", Tags: tags, ProgramTags: marked, Channels: line2,
		Libs: []string{one(kwLib), one(kwLadderBlock), one(kwSTBlock)},
		Inits: map[string]any{
			one("«constant»"):    map[string]any{one("«function»"): 11, "Sub": map[string]any{one("«repeat»"): 3.5, one("«while»"): true}, one("«program»"): []any{1, 2}, one("«case»"): []any{nil, map[string]any{one("«repeat»"): 8.5}}},
			one("«array»"):       42,
			one("Line_Other"):    6.5,
			one("Line_Flagd"):    map[string]any{one("«function»"): 12},
			one("«end_program»"): "text",
			one("«end_struct»"):  map[string]any{one("«constant»"): 5.5},
			one("Flagf"):         3,
			one("«End_type»"):    nil,
		},
		Descs:      map[string]string{one("«array»"): "the count", one("Line_Other"): "the speed", one("Flagf"): "unnamed"},
		Aliases:    map[string]string{one("Thence"): one("«constant».Sub.«while»")},
		LogixAttrs: map[string]TagAttrs{one("«array»"): {Radix: "Hex", ExternalAccess: "Read Only", Constant: false}, one("Line_Other"): {ExternalAccess: "None"}},
	}
}

func kwDocument(doc []byte, diags []Diag, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if len(diags) > 0 {
		return "", fmt.Errorf("refused: %s", joinDiags(diags))
	}
	return string(doc), nil
}

func kwRuns() []kwRun {
	keep := ld.Verbatim{Text: "AVE(Wend,0,«constant».Sub.«repeat»,Sel,3,0);", Operands: []string{"Wend", "«constant»", "Sel"}, Reason: "AVE"}
	ladder := strings.Replace(kwLadder, "«KEEP»", "(* "+keep.Pragma()+" *)", 1)
	js := func(v any, err error) (string, error) {
		if err != nil {
			return "", err
		}
		b, err := json.MarshalIndent(v, "", " ")
		return string(b), err
	}
	var runs []kwRun
	for _, l := range []struct{ path, src string }{{"p.ld", ladder}, {"p.st", kwST}} {
		runs = append(runs,
			kwRun{"Write " + l.path, func(f func(string) string, o Options) (string, error) {
				return kwDocument(WriteProgram(l.path, f(l.src), o))
			}},
			kwRun{"Write all tags " + l.path, func(f func(string) string, o Options) (string, error) {
				o.AllTags = true
				return kwDocument(WriteProgram(l.path, f(l.src), o))
			}},
			kwRun{"WriteRoutine " + l.path, func(f func(string) string, o Options) (string, error) {
				return kwDocument(WriteRoutine(l.path, f(l.src), o))
			}},
			kwRun{"WriteSkeleton " + l.path, func(f func(string) string, o Options) (string, error) {
				return kwDocument(WriteSkeleton(l.path, f(l.src), o))
			}},
			kwRun{"WriteProgramPartial " + l.path, func(f func(string) string, o Options) (string, error) {
				return kwDocument(WriteProgramPartial(l.path, f(l.src), o))
			}},
			kwRun{"CodeValues " + l.path, func(f func(string) string, o Options) (string, error) {
				v, err := CodeValues(l.path, f(l.src), o)
				return js(v, err)
			}},
			kwRun{"AOIPresetsOf " + l.path, func(f func(string) string, o Options) (string, error) {
				v, err := AOIPresetsOf(l.path, f(l.src), o)
				return js(v, err)
			}},
		)
	}
	return append(runs,
		kwRun{"WriteRungs", func(f func(string) string, o Options) (string, error) {
			return kwDocument(WriteRungs(f(ladder), o))
		}},
		kwRun{"Write under the program's own name", func(f func(string) string, o Options) (string, error) {
			o.Program, o.Controller, o.ProgramTags = "", "", nil
			return kwDocument(Write(f(strings.NewReplacer("«Main»", "«Real»", "Line_Other", "Flagd").Replace(ladder)), o))
		}},
		kwRun{"WriteRoutine FBD", func(f func(string) string, o Options) (string, error) {
			return kwDocument(WriteRoutine("p.fbd", f(kwFBD), o))
		}},
		kwRun{"WriteFBDOnline", func(f func(string) string, o Options) (string, error) {
			doc, vals, diags, err := WriteFBDOnline(f(kwFBD), o)
			out, err := kwDocument(doc, diags, err)
			if err != nil {
				return "", err
			}
			v, err := js(vals, nil)
			return out + v, err
		}},
		kwRun{"FBDTimerPresets", func(f func(string) string, o Options) (string, error) {
			v, err := FBDTimerPresets(f(kwFBD), o)
			return js(v, err)
		}},
		kwRun{"FBD against an upload", func(f func(string) string, o Options) (string, error) {
			name := func(s string) string { return l5x.LogixName(f(s)) }
			o.Upload = &UploadTags{controller: map[string]string{}, programs: map[string]map[string]string{"line": {strings.ToLower(name("Other")): name("Other")}}}
			return kwDocument(WriteRoutine("p.fbd", f(kwFBD), o))
		}},
	)
}

func TestKeywordNamesAreWrittenAsTheControllerHasThem(t *testing.T) {
	fixture := kwLib + kwLadderBlock + kwSTBlock + kwLadder + kwST + kwFBD + "Flagf Flagd «dint» «Real» «end_struct»"
	for _, r := range kwRuns() {
		t.Run(r.name, func(t *testing.T) {
			want, err := r.out(ordinaryForm, kwOptions(ordinaryForm))
			if err != nil {
				t.Fatalf("the fixture with ordinary names: %v", err)
			}
			got, err := r.out(keywordForm, kwOptions(keywordForm))
			if err != nil {
				t.Fatal(err)
			}
			wantLines, gotLines := kwCode(spelled(want, fixture)), kwCode(got)
			for i := range max(len(wantLines), len(gotLines)) {
				g, w := "(end)", "(end)"
				if i < len(gotLines) {
					g = gotLines[i]
				}
				if i < len(wantLines) {
					w = wantLines[i]
				}
				if g != w {
					t.Fatalf("line %d\n got %s\nwant %s", i+1, g, w)
				}
			}
			if strings.HasSuffix(r.name, "AOIPresetsOf p.st") {
				return
			}
			for _, kw := range st.KeywordNames() {
				if m := regexp.MustCompile(`(?i)\b` + kw + `_\b`).FindString(strings.Join(gotLines, "\n")); m != "" {
					t.Errorf("%s is left in what is written", m)
				}
			}
		})
	}
}

// kwCode is the lines of a result without its comments: a comment keeps the
// project's words, so the two forms differ in it as they should.
func kwCode(s string) []string {
	s = regexp.MustCompile(`("RemoteElement",\n *"Value": )"[^"]*"`).ReplaceAllString(s, "$1")
	s = regexp.MustCompile(`(?s)<(Comment|Description)>.*?</(Comment|Description)>`).ReplaceAllString(s, "")
	var out []string
	inBlock := false
	for _, l := range strings.Split(s, "\n") {
		switch {
		case strings.Contains(l, "(*") && !strings.Contains(l, "*)"):
			inBlock = true
			continue
		case inBlock:
			inBlock = !strings.Contains(l, "*)")
			continue
		}
		// A comment is the author's words, kept as written: the names in
		// it are not the controller's.
		l = regexp.MustCompile(`\(\*.*?\*\)`).ReplaceAllString(l, "")
		if i := strings.Index(l, "//"); i >= 0 {
			l = l[:i]
		}
		if strings.Contains(l, "RemoteElement") { // another controller's tag, as written
			l = regexp.MustCompile(`RemoteElement="[^"]*"`).ReplaceAllString(l, "RemoteElement")
		}
		if strings.Contains(l, `"Pin":`) { // the source's word for it, for the message
			l = ""
		}
		out = append(out, l)
	}
	return out
}

// The names with no place on the controller are refused by name, as the
// project spells them, by the check as by the write.
func TestNamesLogixDoesNotTake(t *testing.T) {
	ladder := func(decl, rung string) string {
		return "PROGRAM P\nVAR\n  a : BOOL; " + decl + "\nEND_VAR\nLD\n  RUNG r a " + rung + "\nEND_LD\nEND_PROGRAM\n"
	}
	text := func(decl, body string) string {
		return "PROGRAM P\nVAR\n  a : BOOL; " + decl + "\nEND_VAR\n" + body + "\nEND_PROGRAM\n"
	}
	chart := func(decl, body string) string {
		return "PROGRAM P\nVAR\n  a : BOOL; " + decl + "\nEND_VAR\nFBD\n  NETWORK\n  " + body + "\nEND_FBD\nEND_PROGRAM\n"
	}
	block := func(name string) string {
		return "FUNCTION_BLOCK " + name + "\nVAR_INPUT x : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\ny := x;\nEND_FUNCTION_BLOCK\n"
	}
	const operator = ", which Logix reads as its own operator or literal; give it another name"
	tags := map[string]ProgramTag{"line_by_": {"Line", "By"}, "line_if_": {"Line", "If"}}
	for _, c := range []struct{ name, path, src, lib, want string }{
		{"an operator, ladder", "p.ld", ladder("Mod_ : BOOL;", "( Mod_ )"), "", "Mod_: on the controller this would be called MOD" + operator},
		{"an operator, ST", "p.st", text("true_ : BOOL;", "true_ := a;"), "", "true_: on the controller this would be called TRUE" + operator},
		{"an operator, FBD", "p.fbd", chart("and_ : BOOL;", "and_ := a"), "", "and_: on the controller this would be called AND" + operator},
		{"a member that is a literal", "p.ld", ladder("t : T;", "( t.true_ )"), "TYPE T : STRUCT\n true_ : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "true_: on the controller this would be called TRUE" + operator},
		{"a type", "p.ld", ladder("t : Dint_;", "( t.x )"), "TYPE Dint_ : STRUCT\n x : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "type Dint_: on the controller this would be called DINT, which is a type of Logix's own"},
		{"a type, FBD", "p.fbd", chart("t : Real_;", "t.x := a"), "TYPE Real_ : STRUCT\n x : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "t: type Real_: on the controller this would be called REAL, which is a type of Logix's own"},
		{"an array's type, FBD", "p.fbd", chart("t : ARRAY[0..3] OF Real_;", "t[1].x := a"), "TYPE Real_ : STRUCT\n x : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "t: type Real_: on the controller this would be called REAL, which is a type of Logix's own"},
		{"a string type", "p.ld", ladder("t : String_;", "( a )"), "TYPE String_ : STRING; (* @logix STRING 12 *)\nEND_TYPE\n", "type String_: on the controller this would be called STRING, which is a type of Logix's own"},
		{"a block", "p.ld", ladder("b : For_;", "b:For_()"), block("For_"), "block For_: on the controller this would be called FOR, which is an instruction of Logix's own"},
		{"a word of ST", "p.st", text("If_ : BOOL;", "If_ := a;\nIf_ := If_;"), "", "If_: on the controller this would be called If, which Logix's structured text reads as a word of its own, and the routine names it in structured text"},
		{"a word of ST, a program's own tag", "p.st", "PROGRAM P\nVAR_EXTERNAL\n  a : BOOL; Line_by_ : DINT;\nEND_VAR\nIF a THEN Line_by_ := Line_by_ + 1; END_IF;\nEND_PROGRAM\n", "", "Line_by_ (program Line's tag By): on the controller this would be called BY, a word Logix does not take as the name of a tag, type, block, parameter or local; rename it"},
		{"a program's own tag, a rung names it", "p.ld", "PROGRAM P\nVAR_EXTERNAL\n  a : BOOL; Line_if_ : BOOL;\nEND_VAR\nLD\n  RUNG r a ( Line_if_ )\nEND_LD\nEND_PROGRAM\n", "", "Line_if_ (program Line's tag If): on the controller this would be called IF, a word Logix does not take"},
		{"a program's own tag, nothing names it", "p.ld", "PROGRAM P\nVAR_EXTERNAL\n  a : BOOL; Line_if_ : BOOL;\nEND_VAR\nLD\n  RUNG r a ( a )\nEND_LD\nEND_PROGRAM\n", "", "Line_if_ (program Line's tag If): on the controller this would be called IF, a word Logix does not take"},
		{"a word of ST in a block", "p.ld", ladder("b : B;", "b:B()"), strings.ReplaceAll(block("B"), "x", "to_"), "to_: on the controller this would be called TO, a word Logix does not take as the name of a tag, type, block, parameter or local; rename it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var libs []string
			if c.lib != "" {
				libs = []string{c.lib}
			}
			_, written, err := WriteRoutine(c.path, c.src, Options{Controller: "C", Program: "Line", ProgramTags: tags, Libs: libs})
			if err != nil {
				t.Fatal(err)
			}
			checked, _, err := CheckProgramWarnings(c.path, c.src, tags, libs...)
			if err != nil {
				t.Fatal(err)
			}
			for how, diags := range map[string][]Diag{"write": written, "check": checked} {
				n, others := 0, 0
				for _, d := range diags {
					if d.Rule != ruleName && d.Rule != ruleMember { // the use of a refused type's member
						others++
					}
					if d.Rule == ruleName && strings.Contains(d.Message, c.want) {
						n++
					}
				}
				if n != 1 || others > 0 {
					t.Errorf("%s: want one %s saying %q, got:\n%s", how, ruleName, c.want, joinDiags(diags))
				}
			}
		})
	}
	// As a member, such a word is a name like any other, in ST and on a rung,
	// the operators included.
	for path, src := range map[string]string{
		"p.st": text("t : T;", "t.to_ := a;\nt.mod_ := a;"),
		"p.ld": ladder("t : T;", "( t.and_ )"),
	} {
		lib := "TYPE T : STRUCT\n to_ : BOOL; mod_ : BOOL; and_ : BOOL;\nEND_STRUCT;\nEND_TYPE\n"
		doc, diags, err := WriteRoutine(path, src, Options{Controller: "C", Libs: []string{lib}})
		if err != nil || len(diags) > 0 {
			t.Errorf("%s: %v\n%s", path, err, joinDiags(diags))
		}
		for _, bad := range []string{"to_", "mod_", "and_", "And_"} {
			if strings.Contains(string(doc), bad) {
				t.Errorf("%s: %s is left in what is written", path, bad)
			}
		}
	}
}

// A Logix program's own tag is judged by its name there, in every language.
func TestProgramTagOfALogixOperator(t *testing.T) {
	opts := Options{Controller: "C", Program: "Line", ProgramTags: map[string]ProgramTag{"line_mod_": {"Line", "mod_"}}}
	for path, body := range map[string]string{
		"p.ld": "LD\n  RUNG r ( Line_mod_ )\nEND_LD", "p.st": "Line_mod_ := TRUE;", "p.fbd": "FBD\n  NETWORK\n  Line_mod_ := TRUE\nEND_FBD",
	} {
		_, diags, err := WriteRoutine(path, "PROGRAM P\nVAR_EXTERNAL\n  Line_mod_ : BOOL;\nEND_VAR\n"+body+"\nEND_PROGRAM\n", opts)
		if err != nil || len(diags) != 1 || diags[0].Rule != ruleName || !strings.Contains(diags[0].Message, "on the controller this would be called MOD") {
			t.Errorf("%s: %v\n%s", path, err, joinDiags(diags))
		}
	}
}

// Two of the manifest's tags that are one on the controller, which a caller
// that does not check the project (an emulation) would otherwise write as
// two tags of one name.
func TestTwoTagsOfOneControllerName(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL\n  retain_ : BOOL;\nEND_VAR\nLD\n  RUNG r ( retain_ )\nEND_LD\nEND_PROGRAM\n"
	_, diags, err := Write(src, Options{Controller: "C", AllTags: true, Tags: map[string]string{"retain_": "BOOL", "Retain": "BOOL"}})
	if err != nil || len(diags) != 1 || diags[0].Rule != ruleName || !strings.Contains(diags[0].Message, "tags Retain and retain_ are both the controller's") {
		t.Errorf("%v\n%s", err, joinDiags(diags))
	}
}

// A routine that names a controller tag and its program's tag of the same
// name would name the program's twice: refused, keyword or not.
func TestProgramTagHidesAControllerTagOfItsName(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL\n  retain_ : BOOL; Line_retain_ : BOOL;\nEND_VAR\nLD\n  RUNG r retain_ ( Line_retain_ )\nEND_LD\nEND_PROGRAM\n"
	opts := Options{Controller: "C", Program: "Line", ProgramTags: map[string]ProgramTag{"line_retain_": {"Line", "retain"}}}
	_, diags, err := Write(src, opts)
	if err != nil || len(diags) != 1 || diags[0].Rule != ruleProgramTag || !strings.Contains(diags[0].Message, "the routine names controller tag retain_ and Line_retain_, which is program Line's tag retain") {
		t.Errorf("%v\n%s", err, joinDiags(diags))
	}
	src = strings.Replace(src, "VAR_EXTERNAL\n  retain_ : BOOL;", "VAR retain_ : BOOL; END_VAR\nVAR_EXTERNAL\n ", 1)
	_, diags, err = Write(src, opts)
	if err != nil || len(diags) != 1 || diags[0].Rule != ruleProgramTag || !strings.Contains(diags[0].Message, "which the routine also declares as retain_") {
		t.Errorf("a VAR: %v\n%s", err, joinDiags(diags))
	}
	fbd := "PROGRAM P\nVAR_EXTERNAL\n  Line_retain_ : BOOL;\nEND_VAR\nVAR retain_ : BOOL; END_VAR\nFBD\n  NETWORK\n  retain_ := Line_retain_\nEND_FBD\nEND_PROGRAM\n"
	_, diags, err = WriteRoutine("p.fbd", fbd, opts)
	if err != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, "which the routine also declares as retain_") {
		t.Errorf("FBD: %v\n%s", err, joinDiags(diags))
	}
}

// The round-trip comparator reads the controller's names, and still sees a
// tag left under the project's.
func TestRoundTripOfKeywordNames(t *testing.T) {
	src := "PROGRAM P\nVAR_EXTERNAL\n  type_ : BOOL; Out : BOOL;\nEND_VAR\nVAR\n  retain_ : TON; var_ : DINT; struct_ : TONR; program_ : CTU;\nEND_VAR\nLD\n" +
		"  RUNG a type_ retain_:TON(PT := T#2S) ( Out )\n  RUNG b retain_.Q GT(var_, 3) ( S Out )\n  RUNG c type_ struct_:TONR(PT := T#3S, RESET := Out) ( Out )\n  RUNG d type_ program_:CTU(PV := var_, R := type_) ( Out )\nEND_LD\nEND_PROGRAM\n"
	doc, probs, err := RoundTrip(src, Options{})
	if err != nil || len(probs) > 0 {
		t.Fatalf("%v\n%s\n%s", err, strings.Join(probs, "\n"), doc)
	}
	for _, r := range [][2]string{{`Name="var"`, `Name="var_"`}, {"XIC(type)", "XIC(type_)"}} {
		bad := strings.Replace(string(doc), r[0], r[1], 1)
		if bad == string(doc) {
			t.Fatalf("no %s in\n%s", r[0], doc)
		}
		if _, probs, err := roundTripAgainst(src, Options{}, []byte(bad)); err != nil || len(probs) == 0 {
			t.Errorf("%s passes as %s (%v)", r[1], r[0], err)
		}
	}
}

// Which names Logix takes, by kind of name, as measured on a controller (v38):
// 25 words are refused for a tag, a type, a block, a parameter and a local,
// a type's member takes every word, every other word of the language is free
// everywhere, and a type or block cannot have a system type's name. A
// refusal names the word and what to do; nothing is refused that Logix takes.
func TestWhichNamesLogixTakesByKind(t *testing.T) {
	spell := func(w string) string {
		if st.IsKeyword(w) {
			return w + "_"
		}
		return w
	}
	// kinds: the source that declares and uses a name n, and the library it needs.
	kinds := []struct {
		name, path string
		lib, src   func(n string) string
	}{
		{"member", "p.ld", func(n string) string { return "TYPE T : STRUCT\n " + n + " : BOOL;\nEND_STRUCT;\nEND_TYPE\n" }, func(n string) string {
			return "PROGRAM P\nVAR t : T; END_VAR\nLD\n  RUNG r t." + n + " ( t." + n + " )\nEND_LD\nEND_PROGRAM\n"
		}},
		{"controller tag", "p.ld", nil, func(n string) string {
			return "PROGRAM P\nVAR_EXTERNAL " + n + " : BOOL; END_VAR\nLD\n  RUNG r " + n + " ( " + n + " )\nEND_LD\nEND_PROGRAM\n"
		}},
		{"program tag", "p.ld", nil, func(n string) string {
			return "PROGRAM P\nVAR " + n + " : BOOL; END_VAR\nLD\n  RUNG r " + n + " ( " + n + " )\nEND_LD\nEND_PROGRAM\n"
		}},
		{"type", "p.ld", func(n string) string { return "TYPE " + n + " : STRUCT\n x : BOOL;\nEND_STRUCT;\nEND_TYPE\n" }, func(n string) string {
			return "PROGRAM P\nVAR t : " + n + "; END_VAR\nLD\n  RUNG r t.x ( t.x )\nEND_LD\nEND_PROGRAM\n"
		}},
		{"block", "p.ld", func(n string) string {
			return "FUNCTION_BLOCK " + n + "\nVAR_INPUT x : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\ny := x;\nEND_FUNCTION_BLOCK\n"
		}, func(n string) string {
			return "PROGRAM P\nVAR b : " + n + "; a : BOOL; END_VAR\nLD\n  RUNG r a b:" + n + "() ( a )\nEND_LD\nEND_PROGRAM\n"
		}},
		{"parameter", "p.ld", func(n string) string {
			return "FUNCTION_BLOCK B\nVAR_INPUT " + n + " : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\ny := " + n + ";\nEND_FUNCTION_BLOCK\n"
		}, func(string) string {
			return "PROGRAM P\nVAR b : B; a : BOOL; END_VAR\nLD\n  RUNG r a b:B() ( a )\nEND_LD\nEND_PROGRAM\n"
		}},
		{"local", "p.ld", func(n string) string {
			return "FUNCTION_BLOCK B\nVAR_INPUT x : BOOL; END_VAR\nVAR_OUTPUT y : BOOL; END_VAR\nVAR " + n + " : BOOL; END_VAR\n" + n + " := x;\ny := " + n + ";\nEND_FUNCTION_BLOCK\n"
		}, func(string) string {
			return "PROGRAM P\nVAR b : B; a : BOOL; END_VAR\nLD\n  RUNG r a b:B() ( a )\nEND_LD\nEND_PROGRAM\n"
		}},
	}
	// refused reports whether the writer refuses name n of the kind, by the
	// rule for names.
	refused := func(k int, n string) (bool, string) {
		c := kinds[k]
		var libs []string
		if c.lib != nil {
			libs = []string{c.lib(n)}
		}
		src := c.src(n)
		_, diags, err := WriteRoutine(c.path, src, Options{Controller: "C", Program: "Line", Libs: libs})
		if err != nil {
			t.Fatalf("%s %s: %v", c.name, n, err)
		}
		for _, d := range diags {
			if d.Rule == ruleName {
				return true, d.Message
			}
		}
		return false, ""
	}
	words := strings.Fields("IF THEN ELSIF ELSE END_IF FOR TO BY DO END_FOR WHILE END_WHILE REPEAT UNTIL END_REPEAT CASE OF END_CASE RETURN EXIT AND OR NOT XOR MOD")
	if len(words) != 25 {
		t.Fatalf("the list has %d words", len(words))
	}
	free := strings.Fields("PROGRAM END_PROGRAM FUNCTION END_FUNCTION FUNCTION_BLOCK END_FUNCTION_BLOCK VAR VAR_INPUT VAR_OUTPUT VAR_IN_OUT VAR_TEMP VAR_GLOBAL VAR_EXTERNAL END_VAR CONTINUE TYPE END_TYPE STRUCT END_STRUCT ARRAY RETAIN CONSTANT")
	for _, w := range words {
		for k, c := range kinds {
			n := spell(strings.ToUpper(w[:1]) + strings.ToLower(w[1:]))
			got, msg := refused(k, n)
			if member := c.name == "member"; got == member {
				t.Errorf("%s %s: refused %v; Logix refuses it for every kind but a member", c.name, n, got)
			}
			if got && !strings.Contains(msg, "rename it") && !strings.Contains(msg, "give it another name") {
				t.Errorf("%s %s: the refusal does not say what to do: %s", c.name, n, msg)
			}
		}
	}
	for _, w := range free {
		for k, c := range kinds {
			n := spell(strings.ToUpper(w[:1]) + strings.ToLower(w[1:]))
			if got, msg := refused(k, n); got {
				t.Errorf("%s %s is taken by Logix: %s", c.name, n, msg)
			}
		}
	}
	// A type or block cannot have a system type's name, whatever else may.
	for _, w := range []string{"Timer", "Counter", "Time", "Sint", "Lint", "Uint", "Int", "Real", "Bool", "String", "Dint", "Lreal"} {
		for k, c := range kinds {
			n := spell(w)
			got, msg := refused(k, n)
			if c.name == "type" && slices.Contains([]string{"Time", "Sint", "Lint", "Uint"}, w) {
				continue // nautilus reads the name as the builtin: no type is declared
			}
			if want := c.name == "type" || c.name == "block"; got != want {
				t.Errorf("%s %s: refused %v, want %v (%s)", c.name, n, got, want, msg)
			}
		}
	}
	// A type may be called like an instruction, a block may not.
	for _, n := range []string{"Xic", "Ons"} {
		if got, msg := refused(3, n); got {
			t.Errorf("type %s is taken by Logix: %s", n, msg)
		}
		if got, _ := refused(4, n); !got {
			t.Errorf("block %s is not refused, and a call of it reads as the instruction", n)
		}
	}
}
