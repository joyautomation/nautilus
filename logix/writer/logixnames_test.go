package writer

import (
	"encoding/json"
	"fmt"
	"regexp"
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
«Elsif» : STRING; (* @logix STRING 12 *)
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
  «Constant» : «Elsif»;
END_STRUCT;
END_TYPE
`

const kwLadderBlock = `FUNCTION_BLOCK «Retain»
VAR_INPUT «until» : BOOL; «Var_input» : REAL := 4.5; END_VAR
VAR_OUTPUT «exit» : BOOL; END_VAR
VAR_IN_OUT «type» : «Type»; END_VAR
VAR «return» : TON; «end_if» : DINT := 3; «Else» : «Struct»; «end_case» : CTU; END_VAR
LD
  RUNG none «until» «end_case»:CTU(PV := «end_if») ( «exit» )
  RUNG one «until» «return»:TON(PT := T#3S) ( «exit» )
  RUNG two «type».Sub.«while» { «end_if» := «type».«function» }
END_LD
END_FUNCTION_BLOCK
`

const kwSTBlock = `FUNCTION_BLOCK «Continue»
VAR_INPUT «constant» : REAL; END_VAR
VAR_OUTPUT «struct» : REAL; END_VAR
VAR «return» : REAL := 1.25; END_VAR
(* «constant» is the raw value *)
«struct» := «constant» * «return»; // «return»
END_FUNCTION_BLOCK
`

const kwLadder = `PROGRAM «Main»
VAR_EXTERNAL
  «constant» : «Type»; «End_type» : «Type»;
  «until» : DINT; Line_«else» : REAL; Line_Plain : BOOL; «var» : BOOL; «then» : BOOL; «end_program» : «Elsif»;
END_VAR
VAR
  «return» : TON; «exit» : «Retain»;
  «while» : BOOL; (* @logix radix: Binary *)
  «end_for» : BOOL; «END_FUNCTION» : BOOL; «end_case» : BOOL; «end_type» : R_TRIG;
  «case» : REAL; Cnt : CTU; «function» : READ; «end_while» : DINT; «end_repeat» : ARRAY[0..2] OF TON;
  «repeat» : «Continue» := («constant» := 9.5);
END_VAR
LD
  RUNG «r1» (* «retain» in a comment *)
    «var» «return»:TON(PT := T#2S) ( «while» )
  RUNG r2 «constant».Sub.«while» «exit»:«Retain»(«Var_input» := Line_«else», «type» := «constant») ( «then» )
  RUNG r3 «return».Q +«var» { «until» := «constant».«case»[1].Plain }
  RUNG r4 «var» «function»:READ(ID := 'line2', VAR_1 := '«retain»', RD_1 := «until») ( Line_Plain )
  RUNG r5 «var» «end_repeat»[«end_while»]:TON(PT := T#4S) ( «then» )
  RUNG r5b «var» «end_repeat»[1]:TON(PT := T#5S) ( «then» )
  RUNG r6 «KEEP»
  RUNG r7 «repeat»:«Continue»(«constant» := «case»)
  RUNG r9 (* @logix ONS «var»=«end_for» *) +«var» ( «then» )
  RUNG r10 (* @logix ONS «end_type»=«END_FUNCTION» *) «var» «then» «end_type»:R_TRIG() { «until» := 4 }
  RUNG r11 (* @logix OSR «end_case» *) «var» ( P «then» ) ( «end_case» )
  RUNG r8 { Line_«else» := «repeat».«struct» * «case» }
END_LD
END_PROGRAM
`

const kwST = `PROGRAM «Main»
VAR_EXTERNAL
  «constant» : «Type»; «type» : DINT; Line_«struct» : REAL; «var» : BOOL;
END_VAR
VAR «return» : TON; «function» : DINT; «end_var» : «Continue» := («constant» := 9.5); END_VAR
(* «constant» stays in a comment,
   over two lines *)
IF «var» AND «constant».Sub.«while» THEN // «var» too
  «type» := «constant».«case»[«function»].Plain + 1;
  Line_«struct» := «constant».Sub.«repeat»;
END_IF;
«return»(IN := «var», PT := T#2S);
«end_var»(«constant» := Line_«struct»);
Line_«struct» := «end_var».«struct»;
END_PROGRAM
`

const kwFBD = `PROGRAM «Main»
VAR_EXTERNAL
  «var» : BOOL; «constant» : «Type»; Line_«else» : REAL; «until» : REAL; «end_struct» : «Continue»;
END_VAR
VAR
  «return» : TON := (PT := T#2S); «repeat» : «Continue» := («constant» := 9.5);
  «while» : BOOL; (* @logix radix: Binary *)
  «case» : REAL := 1.5; «program» : ARRAY[0..2] OF REAL;
END_VAR
FBD
  NETWORK
  «return»(IN := «var»)
  «while» := «return».Q
  NETWORK
  «repeat»(«constant» := Line_«else»)
  «until» := «repeat».«struct»
  NETWORK
  «end_struct»()
  «case» := «constant».Sub.«repeat»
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
	for _, d := range []string{"«constant» «Type»", "«until» DINT", "«type» DINT", "Line_«struct» REAL", "Line_«else» REAL", "Line_Plain BOOL", "«var» BOOL", "«then» BOOL", "«end_program» «Elsif»", "«End_type» «Type»", "«for» DINT", "«end_struct» «Continue»", "«do» REAL", "Line_«do» «Type»", "Other_«end_for» DINT"} {
		n, typ, _ := strings.Cut(one(d), " ")
		tags[n] = typ
	}
	marked := map[string]ProgramTag{}
	own := func(name string) string { return l5x.LogixName(one(name)) }
	marked[strings.ToLower(one("Line_«else»"))] = ProgramTag{"Line", own("«else»")}
	marked[strings.ToLower(one("Line_«struct»"))] = ProgramTag{"Line", own("«struct»")}
	marked["line_plain"] = ProgramTag{"Line", "Plain"}
	marked[strings.ToLower(one("Line_«do»"))] = ProgramTag{"Line", own("«do»")}
	marked[strings.ToLower(one("Other_«end_for»"))] = ProgramTag{"Other", own("«end_for»")}
	return Options{
		Controller: "C", Program: "Line", Routine: "R", Tags: tags, ProgramTags: marked, Channels: line2,
		Libs: []string{one(kwLib), one(kwLadderBlock), one(kwSTBlock)},
		Inits: map[string]any{
			one("«constant»"):    map[string]any{one("«function»"): 11, "Sub": map[string]any{one("«repeat»"): 3.5, one("«while»"): true}, one("«program»"): []any{1, 2}, one("«case»"): []any{nil, map[string]any{one("«repeat»"): 8.5}}},
			one("«until»"):       42,
			one("Line_«else»"):   6.5,
			one("Line_«do»"):     map[string]any{one("«function»"): 12},
			one("«end_program»"): "text",
			one("«end_struct»"):  map[string]any{one("«constant»"): 5.5},
			one("«for»"):         3,
			one("«End_type»"):    nil,
		},
		Descs:      map[string]string{one("«until»"): "the count", one("Line_«else»"): "the speed", one("«for»"): "unnamed"},
		Aliases:    map[string]string{one("«then»"): one("«constant».Sub.«while»")},
		LogixAttrs: map[string]TagAttrs{one("«until»"): {Radix: "Hex", ExternalAccess: "Read Only", Constant: false}, one("Line_«else»"): {ExternalAccess: "None"}},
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
	keep := ld.Verbatim{Text: "AVE(«end_while»,0,«constant».Sub.«repeat»,«case»,3,0);", Operands: []string{"«end_while»", "«constant»", "«case»"}, Reason: "AVE"}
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
			return kwDocument(Write(f(strings.NewReplacer("«Main»", "«Return»", "Line_«else»", "«do»").Replace(ladder)), o))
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
			o.Upload = &UploadTags{controller: map[string]string{}, programs: map[string]map[string]string{"line": {strings.ToLower(name("«else»")): name("«else»")}}}
			return kwDocument(WriteRoutine("p.fbd", f(kwFBD), o))
		}},
	)
}

func TestKeywordNamesAreWrittenAsTheControllerHasThem(t *testing.T) {
	fixture := kwLib + kwLadderBlock + kwSTBlock + kwLadder + kwST + kwFBD + "«for» «do» «end_for» «Return» «end_struct»"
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
	tags := map[string]ProgramTag{"line_by_": {"Line", "By"}} // in the one row that names it
	for _, c := range []struct{ name, path, src, lib, want string }{
		{"an operator, ladder", "p.ld", ladder("Mod_ : BOOL;", "( Mod_ )"), "", "Mod_: on the controller this would be called MOD" + operator},
		{"an operator, ST", "p.st", text("true_ : BOOL;", "true_ := a;"), "", "true_: on the controller this would be called TRUE" + operator},
		{"an operator, FBD", "p.fbd", chart("and_ : BOOL;", "and_ := a"), "", "and_: on the controller this would be called AND" + operator},
		{"a member", "p.ld", ladder("t : T;", "( t.not_ )"), "TYPE T : STRUCT\n not_ : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "not_: on the controller this would be called NOT" + operator},
		{"a type", "p.ld", ladder("t : Dint_;", "( t.x )"), "TYPE Dint_ : STRUCT\n x : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "type Dint_: on the controller this would be called DINT, which is a type of Logix's own"},
		{"a type, FBD", "p.fbd", chart("t : Real_;", "t.x := a"), "TYPE Real_ : STRUCT\n x : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "t: type Real_: on the controller this would be called REAL, which is a type of Logix's own"},
		{"an array's type, FBD", "p.fbd", chart("t : ARRAY[0..3] OF Real_;", "t[1].x := a"), "TYPE Real_ : STRUCT\n x : BOOL;\nEND_STRUCT;\nEND_TYPE\n", "t: type Real_: on the controller this would be called REAL, which is a type of Logix's own"},
		{"a string type", "p.ld", ladder("t : String_;", "( a )"), "TYPE String_ : STRING; (* @logix STRING 12 *)\nEND_TYPE\n", "type String_: on the controller this would be called STRING, which is a type of Logix's own"},
		{"a block", "p.ld", ladder("b : For_;", "b:For_()"), block("For_"), "block For_: on the controller this would be called FOR, which is an instruction of Logix's own"},
		{"a word of ST", "p.st", text("If_ : BOOL;", "If_ := a;\nIf_ := If_;"), "", "If_: on the controller this would be called If, which Logix's structured text reads as a word of its own, and the routine names it in structured text"},
		{"a word of ST, a program's own tag", "p.st", "PROGRAM P\nVAR_EXTERNAL\n  a : BOOL; Line_by_ : DINT;\nEND_VAR\nIF a THEN Line_by_ := Line_by_ + 1; END_IF;\nEND_PROGRAM\n", "", "Line_by_ (program Line's tag By): on the controller this would be called By, which Logix's structured text reads as a word of its own, and the routine names it in structured text"},
		{"a word of ST in a block", "p.ld", ladder("b : B;", "b:B()"), strings.ReplaceAll(block("B"), "x", "to_"), "to_: on the controller this would be called to, which Logix's structured text reads as a word of its own, and block B names it in structured text"},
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
	// A program's own tag only where the text names it: not declared and
	// unused, nor in a comment, and not beside the statement's own BY.
	src := "PROGRAM P\nVAR_EXTERNAL\n  i : DINT; Line_by_ : DINT;\nEND_VAR\nFOR i := 0 TO 4 BY 2 DO (* Line_by_ *)\n  i := i;\nEND_FOR;\nEND_PROGRAM\n"
	if _, diags, err := WriteRoutine("p.st", src, Options{Controller: "C", Program: "Line", ProgramTags: tags}); err != nil || len(diags) > 0 {
		t.Errorf("a program's tag the text does not name: %v\n%s", err, joinDiags(diags))
	}
	// On a rung, and as a member in ST, such a word is a name like any other.
	for path, src := range map[string]string{"p.ld": ladder("if_ : BOOL;", "( if_ )"), "p.st": text("t : T;", "t.to_ := a;")} {
		if _, diags, err := WriteRoutine(path, src, Options{Controller: "C", Libs: []string{"TYPE T : STRUCT\n to_ : BOOL;\nEND_STRUCT;\nEND_TYPE\n"}}); err != nil || len(diags) > 0 {
			t.Errorf("%s: %v\n%s", path, err, joinDiags(diags))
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
	src := "PROGRAM P\nVAR_EXTERNAL\n  type_ : BOOL; Out : BOOL;\nEND_VAR\nVAR\n  retain_ : TON; var_ : DINT; struct_ : TONR; by_ : CTU;\nEND_VAR\nLD\n" +
		"  RUNG a type_ retain_:TON(PT := T#2S) ( Out )\n  RUNG b retain_.Q GT(var_, 3) ( S Out )\n  RUNG c type_ struct_:TONR(PT := T#3S, RESET := Out) ( Out )\n  RUNG d type_ by_:CTU(PV := var_, R := type_) ( Out )\nEND_LD\nEND_PROGRAM\n"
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
