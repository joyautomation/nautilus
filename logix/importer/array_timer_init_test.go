package importer

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

const recType = `<DataTypes><DataType Name="Rec" Family="NoFamily" Class="User"><Members>
<Member Name="Cnt" DataType="DINT" Dimension="0" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
<Member Name="Vals" DataType="DINT" Dimension="3" Radix="Decimal" Hidden="false" ExternalAccess="Read/Write"/>
</Members></DataType></DataTypes>`

func recElem(i, cnt int, vals ...int) string {
	s := fmt.Sprintf(`<Element Index="[%d]"><Structure DataType="Rec"><DataValueMember Name="Cnt" DataType="DINT" Radix="Decimal" Value="%d"/><ArrayMember Name="Vals" DataType="DINT" Dimensions="3" Radix="Decimal">`, i, cnt)
	for j, v := range vals {
		s += fmt.Sprintf(`<Element Index="[%d]" Value="%d"/>`, j, v)
	}
	return s + `</ArrayMember></Structure></Element>`
}

func timerTagXML(name string, pre, acc, en, tt, dn int) string {
	return fmt.Sprintf(`<Tag Name="%s" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="%d"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="%d"/><DataValueMember Name="EN" DataType="BOOL" Value="%d"/><DataValueMember Name="TT" DataType="BOOL" Value="%d"/><DataValueMember Name="DN" DataType="BOOL" Value="%d"/></Structure></Data></Tag>`+"\n", name, pre, acc, en, tt, dn)
}

// writeBackL5X writes the imported project's controller tags back as
// `naut logix write` does and parses the result.
func writeBackL5X(t *testing.T, p *Project) *l5x.File {
	t.Helper()
	return writeBackWith(t, p, writer.Write)
}

func writeBackWith(t *testing.T, p *Project, write func(string, writer.Options) ([]byte, []writer.Diag, error)) *l5x.File {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	m, err := project.ReadManifest(fsys, "")
	if err != nil {
		t.Fatal(err)
	}
	o := writer.Options{Libs: libsOf(p), AllTags: true, ExportDate: "(pinned)",
		Inits: map[string]any{}, Tags: map[string]string{}, Aliases: map[string]string{}}
	for _, tg := range m.Tags {
		if tg.Type != "" {
			o.Tags[tg.Name] = tg.Type
		}
		if tg.Init != nil {
			o.Inits[tg.Name] = tg.Init
		}
	}
	out, diags, err := write(string(p.Files[m.Tasks[0].Program]), o)
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v", err, diags)
	}
	back, err := l5x.Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	return back
}

func tagValue(f *l5x.File, name string) (any, bool) {
	for _, tg := range f.Controller.Tags {
		if tg.Name == name {
			return tg.Value, true
		}
	}
	return nil, false
}

// #1844: an array of structures starts at the export's values, member
// arrays included, and the writer sends the same values back.
func TestArrayOfStructuresInitRoundTrips(t *testing.T) {
	doc := strings.Replace(string(miniL5X([]string{"a:BOOL"}, "XIC(a)OTE(a);")), "<DataTypes/>", recType, 1)
	doc = strings.Replace(doc, "<Tags>\n", `<Tags>
<Tag Name="rs" TagType="Base" DataType="Rec" Dimensions="3" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Array DataType="Rec" Dimensions="3">`+
		recElem(0, 1, 1, 2, 3)+recElem(1, 0, 0, 0, 0)+recElem(2, 2, 0, 0, 4)+`</Array></Data></Tag>
`, 1)
	p := mustImport(t, []byte(doc))
	for _, n := range p.Notes {
		if strings.Contains(n.String(), "rs") {
			t.Errorf("note: %s", n)
		}
	}
	if want := `init: [{ Cnt: 1, Vals: [1, 2, 3] }, ~, { Cnt: 2, Vals: [0, 0, 4] }]`; !strings.Contains(string(p.Files["tags/logix.yaml"]), want) && !strings.Contains(string(p.Files["tags/logix.yaml"]), "Cnt: 2, Vals: [0, 0, 4]") {
		t.Errorf("tags/logix.yaml:\n%s", p.Files["tags/logix.yaml"])
	}
	want, _ := tagValue(mustParse(t, doc), "rs")
	got, ok := tagValue(writeBackL5X(t, p), "rs")
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("rs written back as %v, want %v", got, want)
	}
}

func mustParse(t *testing.T, doc string) *l5x.File {
	t.Helper()
	f, err := l5x.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// #1844: a TIMER tag no program declares is a global TON that starts as
// the export holds it: PRE, ACC and the EN, TT and DN bits written back
// exactly. A state a TON never shows (TT without EN, DONE with TT, an
// ACC or PRE beyond a TIME) stays untyped and is named.
func TestTimerTagTypedAndRoundTrips(t *testing.T) {
	cases := []struct {
		name                 string
		pre, acc, en, tt, dn int
		typed                bool
	}{
		{"idle", 1500, 0, 0, 0, 0, true},
		{"timing", 1500, 700, 1, 1, 0, true},
		{"done", 1500, 1500, 1, 0, 1, true},
		{"droppedDone", 2000, 2000, 0, 0, 1, true},
		{"noPreset", 0, 0, 0, 0, 0, true},
		{"bigPre", 2147483647, 2147483646, 1, 1, 0, true},
		{"ttNoEn", 1500, 0, 0, 1, 0, false},
		{"enNoTt", 1500, 0, 1, 0, 0, false},
		{"allThree", 1500, 0, 1, 1, 1, false},
		{"ttDone", 1500, 0, 0, 1, 1, false},
		{"negPre", -1, 0, 0, 0, 0, false},
	}
	doc := strings.Replace(string(miniL5X([]string{"a:BOOL"}, "XIC(a)OTE(a);")), "<Tags>\n", "<Tags>\n", 1)
	var tags string
	for _, c := range cases {
		tags += timerTagXML(c.name, c.pre, c.acc, c.en, c.tt, c.dn)
	}
	doc = strings.Replace(doc, "<Tags>\n", "<Tags>\n"+tags, 1)
	p := mustImport(t, []byte(doc))
	orig := mustParse(t, doc)
	back := writeBackL5X(t, p)
	notes := ""
	for _, n := range p.Notes {
		notes += n.String() + "\n"
	}
	yaml := string(p.Files["tags/logix.yaml"])
	for _, c := range cases {
		row := "name: " + c.name + ","
		typed := strings.Contains(yaml, row+" role: state, type: TON")
		if typed != c.typed {
			t.Errorf("%s: typed TON = %v, want %v\n%s", c.name, typed, c.typed, yaml)
		}
		if !c.typed {
			if !strings.Contains(notes, "tag: "+c.name+" (TIMER)") {
				t.Errorf("%s: no note naming it:\n%s", c.name, notes)
			}
			continue
		}
		want, _ := tagValue(orig, c.name)
		got, ok := tagValue(back, c.name)
		if !ok || !reflect.DeepEqual(got, want) {
			t.Errorf("%s written back as %v, want %v", c.name, got, want)
		}
	}
	// The project loads (a TON state tag is a global instance).
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	if _, err := project.Load(fsys, ""); err != nil {
		t.Errorf("the imported project does not load: %v", err)
	}
}

// #1844: SIZE of a fixed array is its length, a literal; an SSV and a
// COP the import cannot carry say what they would have done.
func TestSizeImportsAndRefusalsNameTheirOperands(t *testing.T) {
	doc := strings.Replace(string(miniL5X([]string{"a:BOOL", "n:DINT", "r:Rec", "f:REAL", "b:SINT[8]", "d:DINT[2]", "s:DINT[3]"},
		"XIC(a)SIZE(r.Vals,0,n);",
		"XIC(a)SIZE(r.Vals,1,n);",
		"XIC(a)SIZE(r.Vals,0,f);",
		"XIC(a)SSV(WallClockTime,,CSTOffset,d[0]);",
		"XIC(a)COP(n,d[0],3);",
		"XIC(a)SIZE(s,0,n);",
	)), "<DataTypes/>", recType, 1)
	p := mustImport(t, []byte(doc))
	ld := string(p.Files["Main.ld"])
	for _, want := range []string{
		"RUNG r0\n    a { n := 3 (* @logix SIZE r.Vals *) }", // SIZE of a UDT's member array
		"RUNG r5\n    a { n := 3 (* @logix SIZE s *) }",      // SIZE of a controller array
	} {
		if !strings.Contains(ld, want) {
			t.Errorf("Main.ld lacks %q:\n%s", want, ld)
		}
	}
	for _, want := range []string{
		"SIZE: dimension 1 of r.Vals: only dimension 0",
		"SIZE: the destination f is not a DINT",
		"SSV: no nautilus form: sets attribute CSTOffset of the controller object WallClockTime (instance none) from d[0]",
		"COP: COP(n, d[0], 3): a length of 3 from or into a single DINT",
	} {
		if !refusedAs(ld, want) {
			t.Errorf("Main.ld lacks %q:\n%s", want, ld)
		}
	}
	// Written back, the two imported SIZEs are SIZE again; an edited
	// length is refused, not written.
	sdoc := strings.Replace(string(miniL5X([]string{"a:BOOL", "n:DINT", "r:Rec", "s:DINT[3]"},
		"XIC(a)SIZE(r.Vals,0,n);",
		"XIC(a)SIZE(s,0,n);",
	)), "<DataTypes/>", recType, 1)
	sp := mustImport(t, []byte(sdoc))
	ld = string(sp.Files["Main.ld"])
	out, diags, err := writer.Write(ld, writer.Options{Controller: "Mini", Libs: libsOf(sp)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	back, _ := l5x.Parse(out)
	got := strings.Join(rungTexts(back, "Main", "MainRoutine"), "\n")
	for _, want := range []string{"XIC(a)SIZE(r.Vals,0,n);", "XIC(a)SIZE(s,0,n);"} {
		if !strings.Contains(got, want) {
			t.Errorf("written back lacks %q:\n%s", want, got)
		}
	}
	_, edited, _ := writer.Write(strings.Replace(ld, "n := 3 (* @logix SIZE s *)", "n := 4 (* @logix SIZE s *)", 1), writer.Options{Controller: "Mini", Libs: libsOf(sp)})
	found := false
	for _, d := range edited {
		found = found || strings.Contains(d.Message, "@logix SIZE")
	}
	if !found {
		t.Errorf("an edited SIZE length was not refused: %v", edited)
	}
}
