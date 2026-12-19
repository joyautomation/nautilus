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
VAR «return» : TON; «end_if» : DINT := 3; «Else» : «Struct»; END_VAR
LD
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
  RUNG r6 «KEEP»
  RUNG r7 «repeat»:«Continue»(«constant» := «case»)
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
