package writer

import (
	"reflect"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbcatalog"
	"github.com/joyautomation/nautilus/lang/l5x"
)

// scalerLib is a synthetic block with every kind of parameter an
// instance's data has: inputs and outputs in two VAR_INPUT runs (its
// definition order interleaves them), declared initial values, a TIME
// input (a DINT of milliseconds in Logix) and a local (no member).
const scalerLib = `FUNCTION_BLOCK Scaler
VAR_INPUT
  Go : BOOL;
  Raw : REAL;
  RawMax : REAL := 27648.0;
END_VAR
VAR_OUTPUT
  Value : REAL;
  Fault : BOOL;
END_VAR
VAR_INPUT
  Hold : TIME := T#2s;
  Bias : INT := -3;
END_VAR
VAR span : REAL; END_VAR
span := RawMax;
Value := Raw / span * 100.0;
Fault := Raw > span;
END_FUNCTION_BLOCK
`

// scalerData is the instance data the initializer
// (Raw := 1.5, Hold := T#5s, Fault := TRUE) gives: definition order, the
// initializer over the declared value over zero.
const scalerData = `<Structure DataType="Scaler">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="Go" DataType="BOOL" Value="0"/>
<DataValueMember Name="Raw" DataType="REAL" Radix="Float" Value="1.5"/>
<DataValueMember Name="RawMax" DataType="REAL" Radix="Float" Value="27648.0"/>
<DataValueMember Name="Value" DataType="REAL" Radix="Float" Value="0.0"/>
<DataValueMember Name="Fault" DataType="BOOL" Value="1"/>
<DataValueMember Name="Hold" DataType="DINT" Radix="Decimal" Value="5000"/>
<DataValueMember Name="Bias" DataType="INT" Radix="Decimal" Value="-3"/>
</Structure>`

const scalerInit = "(Raw := 1.5, Hold := T#5s, Fault := TRUE)"

func TestParseInit(t *testing.T) {
	for _, c := range []struct {
		in   string
		want map[string]string
		err  string
	}{
		{"(Raw := 0.0, RawMax := 27648.0)", map[string]string{"Raw": "0.0", "RawMax": "27648.0"}, ""},
		{" ( Big := 1.0E6 , T := T#1h30m, B := TRUE, N := -16#FF, ) ", map[string]string{"Big": "1.0E6", "T": "T#1h30m", "B": "TRUE", "N": "-16#FF"}, ""},
		{"()", map[string]string{}, ""},
		{"(A := 1, a := 2)", nil, "a is given twice (1 and 2)"},
		{"(P := (X := 1))", nil, "P: a nested structure value"},
		{"(A = 1)", nil, `initializer entry "A = 1" is not Name := value`},
		{"(A :=)", nil, `initializer entry "A :=" is not Name := value`},
		{"(1A := 2)", nil, "is not Name := value"},
		{"5.0", nil, `initial value "5.0" is not a (Name := value, ...) list`},
	} {
		got, err := ParseInit(c.in)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("ParseInit(%q) err = %v, want %q", c.in, err, c.err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("ParseInit(%q) = %v, %v; want %v", c.in, got, err, c.want)
		}
	}
}

func testAOI() *aoiDef {
	return &aoiDef{Name: "Blk", Params: []aoiParam{
		{Name: "Go", DataType: "BOOL", Usage: "Input", IEC: "BOOL"},
		{Name: "Buf", DataType: "REAL", Usage: "InOut", Dim: 4, IEC: "REAL"},
		{Name: "SP", DataType: "REAL", Usage: "Input", IEC: "REAL", Init: "50.0"},
		{Name: "Done", DataType: "BOOL", Usage: "Output", IEC: "BOOL"},
		{Name: "Cnt", DataType: "SINT", Usage: "Output", IEC: "SINT"},
		{Name: "Dly", DataType: "DINT", Usage: "Input", IEC: "TIME"},
	}}
}

func TestAOIData(t *testing.T) {
	got, err := aoiData(testAOI(), map[string]string{"cnt": "SINT#7", "DLY": "T#250ms", "Done": "TRUE"})
	if err != nil {
		t.Fatal(err)
	}
	want := []aoiMember{{"EnableIn", "BOOL", "1"}, {"EnableOut", "BOOL", "0"}, {"Go", "BOOL", "0"}, {"SP", "REAL", "50.0"},
		{"Done", "BOOL", "1"}, {"Cnt", "SINT", "7"}, {"Dly", "DINT", "250"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("aoiData =\n%v\nwant\n%v", got, want)
	}
	// No initializer: every member from the definition.
	got, err = aoiData(testAOI(), nil)
	if err != nil || len(got) != 7 || got[3].Value != "50.0" || got[6].Value != "0" {
		t.Errorf("aoiData(nil) = %v, %v", got, err)
	}
	// Never partial: the error names the first thing it cannot fill.
	for _, c := range []struct {
		init map[string]string
		want string
	}{
		{map[string]string{"Zed": "1", "Alpha": "2"}, "Blk has no input or output Alpha (it has Go, SP, Done, Cnt, Dly)"},
		{map[string]string{"Buf": "1.0"}, "Blk parameter Buf is VAR_IN_OUT, a reference the call binds"},
		{map[string]string{"SP": "high"}, `Blk parameter SP: initial value "high" is not a REAL literal`},
		{map[string]string{"Cnt": "300"}, `Blk parameter Cnt: initial value "300" is not a SINT literal`},
		{map[string]string{"Dly": "5"}, `Blk parameter Dly: initial value "5" is not a TIME literal`},
		{map[string]string{"Go": "2"}, `Blk parameter Go: initial value "2" is not a BOOL literal`},
		{map[string]string{"Dly": "T#30d"}, `Blk parameter Dly: initial value: the time literal T#30d is beyond the DINT of milliseconds`},                // past a DINT of ms
		{map[string]string{"Dly": "T#-5s"}, `Blk parameter Dly: initial value: the time literal T#-5s is negative, which a Logix timer preset cannot be`}, // #1812 B1
		{map[string]string{"Dly": "T#1.5ms"}, `Blk parameter Dly: initial value: the time literal T#1.5ms is finer than the millisecond`},
		{map[string]string{"SP": "1e40"}, `Blk parameter SP: initial value "1e40" is not a REAL literal`}, // past a REAL
		{map[string]string{"SP": "NaN"}, `Blk parameter SP: initial value "NaN" is not a REAL literal`},
		{map[string]string{"SP": "-Inf"}, `Blk parameter SP: initial value "-Inf" is not a REAL literal`},
	} {
		if _, err := aoiData(testAOI(), c.init); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("aoiData(%v) err = %v, want %q", c.init, err, c.want)
		}
	}
	bad := testAOI()
	bad.Params[2].Init = "nope"
	if _, err := aoiData(bad, nil); err == nil || !strings.Contains(err.Error(), `SP: declared initial value "nope"`) {
		t.Errorf("bad declared default: err = %v", err)
	}
}

// tagXML is the <Tag> element of one tag in a written document.
func tagXML(doc, name string) string {
	i := strings.Index(doc, `<Tag Name="`+name+`"`)
	if i < 0 {
		return ""
	}
	rest := doc[i:]
	if j := strings.Index(rest, "/>\n"); j >= 0 && j < strings.Index(rest, ">\n") {
		return rest[:j+2] // self-closing
	}
	return rest[:strings.Index(rest, "</Tag>")+len("</Tag>")]
}

const scalerLD = `PROGRAM P
VAR_EXTERNAL Run : BOOL; Lvl : REAL; END_VAR
VAR
  s : Scaler := ` + scalerInit + `;
END_VAR
LD
  RUNG r
    Run s:Scaler(Raw := Lvl, RawMax := Lvl, Hold := Lvl, Bias := Lvl)
END_LD
END_PROGRAM
`

const scalerST = `PROGRAM P
VAR_EXTERNAL Run : BOOL; Lvl : REAL; Pct : REAL; END_VAR
VAR s : Scaler := ` + scalerInit + `; END_VAR
s(Go := Run, Raw := Lvl);
Pct := s.Value;
END_PROGRAM
`

// Every AOI instance tag a download writes carries the instance's data,
// in ladder and ST alike; an online edit's partial carries none, so the
// controller's values stand (aoidata.go).
func TestAOIInstanceDataDownloadOnly(t *testing.T) {
	for _, c := range []struct{ path, src string }{{"p.ld", scalerLD}, {"p.st", scalerST}} {
		opts := Options{Controller: "C", Libs: []string{scalerLib}}
		full, diags, err := WriteProgram(c.path, c.src, opts)
		if err != nil || len(diags) > 0 {
			t.Fatalf("%s: %v %v", c.path, err, diags)
		}
		want := `<Data Format="Decorated">` + "\n" + scalerData + "\n</Data>"
		if got := tagXML(string(full), "s"); !strings.Contains(got, want) {
			t.Errorf("%s: download tag s =\n%s\nwant data\n%s", c.path, got, want)
		}
		f, err := l5x.Parse(full)
		if err != nil {
			t.Fatal(err)
		}
		if v, _ := f.Controller.Programs[0].Tags[0].Value.(map[string]any); v == nil || v["Raw"] != 1.5 || v["Hold"] != int64(5000) {
			t.Errorf("%s: parsed s = %#v", c.path, f.Controller.Programs[0].Tags[0].Value)
		}
		// The program partial of a two-step download carries it too.
		part, _, err := WriteProgramPartial(c.path, c.src, opts)
		if err != nil || !strings.Contains(tagXML(string(part), "s"), want) {
			t.Errorf("%s: WriteProgramPartial tag s =\n%s", c.path, tagXML(string(part), "s"))
		}
		// The online partials: the tag, no data.
		online := map[string][]byte{}
		online["WriteRoutine"], _, err = WriteRoutine(c.path, c.src, opts)
		if err != nil {
			t.Fatal(err)
		}
		if c.path == "p.ld" {
			online["WriteRungs"], _, err = WriteRungs(c.src, opts)
			if err != nil {
				t.Fatal(err)
			}
		}
		for name, doc := range online {
			got := tagXML(string(doc), "s")
			if got == "" || strings.Contains(got, "<Data") {
				t.Errorf("%s %s: tag s =\n%s\nwant the tag with no data", c.path, name, got)
			}
		}
	}
}

// The AOI definition's parameter defaults are the declared initial values.
func TestAOIParameterDefaults(t *testing.T) {
	full, diags, err := WriteProgram("p.st", scalerST, Options{Controller: "C", Libs: []string{scalerLib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	doc := string(full)
	for name, want := range map[string]string{
		"RawMax": `<DataValue DataType="REAL" Radix="Float" Value="27648.0"/>`,
		"Hold":   `<DataValue DataType="DINT" Radix="Decimal" Value="2000"/>`,
		"Bias":   `<DataValue DataType="INT" Radix="Decimal" Value="-3"/>`,
		"Raw":    `<DataValue DataType="REAL" Radix="Float" Value="0.0"/>`,
	} {
		i := strings.Index(doc, `<Parameter Name="`+name+`"`)
		if i < 0 || !strings.Contains(doc[i:i+strings.Index(doc[i:], "</Parameter>")], want) {
			t.Errorf("parameter %s: want %s", name, want)
		}
	}
	if !strings.Contains(doc, "<![CDATA[2.76480000e+004]]>") {
		t.Errorf("RawMax's L5K default is not 27648")
	}
	// A declared value that is no constant is refused by name, with
	// nautilus's reason (#1816).
	bad := strings.Replace(scalerLib, "RawMax : REAL := 27648.0;", "RawMax : REAL := Limit;", 1)
	_, diags, _ = WriteProgram("p.st", scalerST, Options{Controller: "C", Libs: []string{bad}})
	if !hasDiag(diags, ruleInit, `block Scaler: RawMax: initial value: undeclared identifier "Limit"`) {
		t.Errorf("diags = %v", diags)
	}
}

// An instance inside a block (an AOI local) gets the same data as its
// DefaultData.
func TestNestedAOIInstanceDefaultData(t *testing.T) {
	outer := `FUNCTION_BLOCK Outer
VAR_INPUT Go : BOOL; In : REAL; END_VAR
VAR_OUTPUT Out : REAL; END_VAR
VAR inner : Scaler := ` + scalerInit + `; END_VAR
inner(Go := Go, Raw := In);
Out := inner.Value;
END_FUNCTION_BLOCK
`
	src := `PROGRAM P
VAR_EXTERNAL Run : BOOL; Lvl : REAL; Pct : REAL; END_VAR
VAR o : Outer; END_VAR
o(Go := Run, In := Lvl);
Pct := o.Out;
END_PROGRAM
`
	full, diags, err := WriteProgram("p.st", src, Options{Controller: "C", Libs: []string{scalerLib, outer}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	doc := string(full)
	i := strings.Index(doc, `<LocalTag Name="inner"`)
	if i < 0 {
		t.Fatal("no local inner")
	}
	local := doc[i : i+strings.Index(doc[i:], "</LocalTag>")]
	if !strings.Contains(local, `<DefaultData Format="Decorated">`+"\n"+scalerData) {
		t.Errorf("local inner =\n%s", local)
	}
	// And o, with no initializer, starts at Outer's defaults.
	if got := tagXML(doc, "o"); !strings.Contains(got, `<DataValueMember Name="In" DataType="REAL" Radix="Float" Value="0.0"/>`) {
		t.Errorf("tag o =\n%s", got)
	}
}

// An initializer the instance cannot carry refuses the write by name: the
// writer never writes part of an instance.
func TestAOIInitializerRefusals(t *testing.T) {
	for _, c := range []struct{ path, src, want string }{
		{"p.st", strings.Replace(scalerST, scalerInit, "(Rwa := 1.0)", 1), "s: Scaler has no input or output Rwa"},
		{"p.ld", strings.Replace(scalerLD, scalerInit, "(Raw := fast)", 1), `s: Scaler parameter Raw: initial value "fast" is not a REAL literal`},
		{"p.st", strings.Replace(scalerST, scalerInit, "(Raw := 1.0 + 2.0)", 1), `s: initializer entry "Raw :=" is not Name := value`},
	} {
		_, diags, err := WriteProgram(c.path, c.src, Options{Controller: "C", Libs: []string{scalerLib}})
		if err != nil {
			t.Fatal(err)
		}
		if !hasDiag(diags, ruleInit, c.want) {
			t.Errorf("%s: diags = %v, want %q", c.path, diags, c.want)
		}
	}
}

// The FBD writer reads a block's interface from the palette's catalog, the
// ST writer from the parsed block it downloads as the definition: both
// give an instance the same data, qualifiers and multi-name declarations
// included (`X, Y : REAL := 1.0` initializes both, IEC 61131-3).
func TestCatalogAOIAgreesWithTheDefinition(t *testing.T) {
	lib := `FUNCTION_BLOCK Blk
VAR_INPUT RETAIN K : DINT := 5; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
VAR_INPUT X, Y : REAL := 1.0; END_VAR
Q := K > 0 AND X > Y;
END_FUNCTION_BLOCK
`
	st := "PROGRAM P\nVAR_EXTERNAL L : REAL; Out : BOOL; END_VAR\nVAR b : Blk; END_VAR\nb(X := L);\nOut := b.Q;\nEND_PROGRAM\n"
	full, diags, err := WriteProgram("p.st", st, Options{Controller: "C", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	fbdSrc := "PROGRAM P\nVAR_EXTERNAL L : REAL; Out : BOOL; END_VAR\nVAR b : Blk; END_VAR\nFBD\n  b(X := L)\n  Out := b.Q\nEND_FBD\nEND_PROGRAM\n"
	routine, diags, err := WriteRoutine("p.fbd", fbdSrc, Options{Controller: "C", Program: "P", Routine: "Main", Libs: []string{lib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	structure := func(doc string) string {
		tag := tagXML(doc, "b")
		i := strings.Index(tag, "<Structure")
		if i < 0 {
			return ""
		}
		return tag[i : strings.Index(tag, "</Structure>")+len("</Structure>")]
	}
	want := `<Structure DataType="Blk">
<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/>
<DataValueMember Name="EnableOut" DataType="BOOL" Value="0"/>
<DataValueMember Name="K" DataType="DINT" Radix="Decimal" Value="5"/>
<DataValueMember Name="Q" DataType="BOOL" Value="0"/>
<DataValueMember Name="X" DataType="REAL" Radix="Float" Value="1.0"/>
<DataValueMember Name="Y" DataType="REAL" Radix="Float" Value="1.0"/>
</Structure>`
	if got := structure(string(full)); got != want {
		t.Errorf("ST download:\n%s\nwant\n%s", got, want)
	}
	if got := structure(string(routine)); got != want {
		t.Errorf("FBD routine:\n%s\nwant\n%s", got, want)
	}
	// A catalog that lost the declaration order is refused, never guessed.
	if _, err := catalogAOI(fbcatalog.Type{Name: "B", User: true, Pins: []fbcatalog.Pin{{Name: "A", Type: "BOOL", Dir: "in"}, {Name: "Z", Type: "BOOL", Dir: "out"}}}); err == nil ||
		!strings.Contains(err.Error(), "the declaration order of B's parameters is not known") {
		t.Errorf("order-less catalog: %v", err)
	}
}
