package importer

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A REAL's negative zero survives import and write-back: -0.0 compares
// equal to 0.0 but is another value, and dropping it changes the
// controller (#2296 review).
func TestNegativeZeroSurvivesRoundTrip(t *testing.T) {
	neg := "-0.00000000e+000"
	pos := "0.00000000e+000"
	l5k := func(vals ...string) string {
		var out []string
		for _, v := range vals {
			switch v {
			case "-0.0":
				out = append(out, neg)
			case "0.0":
				out = append(out, pos)
			default:
				out = append(out, v+"e+000")
			}
		}
		return "[" + strings.Join(out, ",") + "]"
	}
	arrays := map[string][]string{
		"Mid":   {"1.0", "-0.0", "2.0"},
		"Only":  {"0.0", "-0.0", "0.0"},
		"Run":   {"-0.0", "-0.0", "-0.0", "-0.0", "1.0"},
		"Trail": {"1.0", "-0.0"},
	}
	scalar := func(name string) string {
		return fmt.Sprintf(`<Tag Name="%s" TagType="Base" DataType="REAL" Radix="Float" Constant="false" ExternalAccess="Read/Write">`+"\n"+
			`<Data Format="L5K"><![CDATA[%s]]></Data><Data Format="Decorated"><DataValue DataType="REAL" Radix="Float" Value="-0.0"/></Data></Tag>`+"\n", name, neg)
	}
	// Controller tags go to the tag file's init:, program tags to the
	// program's VAR (or a promoted tag).
	var ctrl, prog, st strings.Builder
	st.WriteString("x := x;")
	for _, pre := range []string{"C", "P"} {
		b := &ctrl
		if pre == "P" {
			b = &prog
		}
		for _, n := range []string{"Mid", "Only", "Run", "Trail"} {
			v := arrays[n]
			b.WriteString(arrayTagXML(pre+n, "REAL", l5k(v...), v...))
			fmt.Fprintf(&st, " x := %s%s[1];", pre, n)
		}
		b.WriteString(scalar(pre + "Scalar"))
		fmt.Fprintf(&st, " x := %sScalar;", pre)
	}
	doc := string(miniL5X([]string{"x:REAL"}, "NOP();"))
	doc = strings.Replace(doc, "</Tags>\n<Programs>", ctrl.String()+"</Tags>\n<Programs>", 1)
	doc = strings.Replace(doc, "<Tags/>", "<Tags>\n"+prog.String()+"</Tags>", 1)
	i := strings.Index(doc, `<Routine Name="MainRoutine" Type="RLL">`)
	j := strings.Index(doc, "</Routine>") + len("</Routine>")
	doc = doc[:i] + `<Routine Name="MainRoutine" Type="ST"><STContent><Line Number="0"><![CDATA[` + st.String() + `]]></Line></STContent></Routine>` + doc[j:]

	p := mustImport(t, []byte(doc))
	back := writeBackST(t, p)
	got := map[string]any{}
	for _, tg := range back.Controller.Tags {
		got[tg.Name] = tg.Value
	}
	for _, pg := range back.Controller.Programs {
		for _, tg := range pg.Tags {
			got[tg.Name] = tg.Value
		}
	}
	dump := func() string {
		var b strings.Builder
		for n, f := range p.Files {
			fmt.Fprintf(&b, "--- %s\n%s\n", n, f)
		}
		return b.String()
	}
	check := func(name string, v any, want string) {
		f, ok := v.(float64)
		if !ok || math.Signbit(f) != strings.HasPrefix(want, "-") {
			t.Errorf("%s = %v (%T), want %s", name, v, v, want)
		}
	}
	for _, pre := range []string{"C", "P"} {
		for n, want := range arrays {
			v := got[pre+n]
			if v == nil {
				v = got["Main_"+pre+n]
			}
			list, _ := v.([]any)
			if len(list) != len(want) {
				t.Errorf("%s%s = %v, want %v\n%s", pre, n, v, want, dump())
				continue
			}
			for k := range want {
				check(fmt.Sprintf("%s%s[%d]", pre, n, k), list[k], want[k])
			}
		}
		check(pre+"Scalar", got[pre+"Scalar"], "-0.0")
	}
}

func writeBackST(t *testing.T, p *Project) *l5x.File {
	t.Helper()
	return writeBackWith(t, p, writer.WriteST)
}

// The same for what is not a plain REAL tag: a UDT member, an Add-On
// Instruction parameter's default and an instance's stored value.
func TestNegativeZeroInStructuresAndAOIs(t *testing.T) {
	t.Run("UDT member", func(t *testing.T) {
		doc := strings.Replace(string(miniL5X([]string{"a:BOOL"}, "XIC(a)OTE(a);")), "<DataTypes/>",
			`<DataTypes><DataType Name="U" Family="NoFamily" Class="User"><Members><Member Name="R" DataType="REAL" Dimension="0" Radix="Float" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType></DataTypes>`, 1)
		doc = strings.Replace(doc, "<Tags>\n", `<Tags>
<Tag Name="u" TagType="Base" DataType="U" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="U"><DataValueMember Name="R" DataType="REAL" Radix="Float" Value="-0.0"/></Structure></Data></Tag>
`, 1)
		p := mustImport(t, []byte(doc))
		v, _ := tagValue(writeBackL5X(t, p), "u")
		m, _ := v.(map[string]any)
		if f, ok := m["R"].(float64); !ok || !math.Signbit(f) {
			t.Errorf("u written back as %v\n%s", v, p.Files["tags/logix.yaml"])
		}
	})
	// A member array, alone and in an array of structures: the trim of
	// trailing zeros stops at a -0.0.
	t.Run("UDT member array", func(t *testing.T) {
		doc := strings.Replace(string(miniL5X([]string{"a:BOOL"}, "XIC(a)OTE(a);")), "<DataTypes/>",
			`<DataTypes><DataType Name="U" Family="NoFamily" Class="User"><Members><Member Name="R" DataType="REAL" Dimension="3" Radix="Float" Hidden="false" ExternalAccess="Read/Write"/></Members></DataType></DataTypes>`, 1)
		st := func(vals ...string) string {
			s := `<Structure DataType="U"><ArrayMember Name="R" DataType="REAL" Dimensions="3" Radix="Float">`
			for i, v := range vals {
				s += fmt.Sprintf(`<Element Index="[%d]" Value="%s"/>`, i, v)
			}
			return s + `</ArrayMember></Structure>`
		}
		doc = strings.Replace(doc, "<Tags>\n", `<Tags>
<Tag Name="u" TagType="Base" DataType="U" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated">`+st("1.0", "0.0", "-0.0")+`</Data></Tag>
<Tag Name="us" TagType="Base" DataType="U" Dimensions="2" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Array DataType="U" Dimensions="2"><Element Index="[0]">`+st("0.0", "0.0", "0.0")+`</Element><Element Index="[1]">`+st("-0.0", "0.0", "0.0")+`</Element></Array></Data></Tag>
`, 1)
		p := mustImport(t, []byte(doc))
		back := writeBackL5X(t, p)
		signAt := func(v any, i int) bool {
			m, _ := v.(map[string]any)
			l, _ := m["R"].([]any)
			if i >= len(l) {
				return false
			}
			f, ok := l[i].(float64)
			return ok && math.Signbit(f)
		}
		u, _ := tagValue(back, "u")
		us, _ := tagValue(back, "us")
		list, _ := us.([]any)
		if !signAt(u, 2) || len(list) != 2 || !signAt(list[1], 0) {
			t.Errorf("written back u = %v, us = %v\n%s", u, us, p.Files["tags/logix.yaml"])
		}
	})
	real := func(name, v string) string {
		return `<DataValueMember Name="` + name + `" DataType="REAL" Radix="Float" Value="` + v + `"/>`
	}
	// Gain defaults to +0.0 and the instance stores -0.0; Count defaults to
	// -0.0 and the instance stores +0.0.
	doc := strings.NewReplacer(
		"@GAIN@", real("Gain", "-0.0"), "@COUNT@", real("Count", "0.0"),
		`Name="Gain" TagType="Base" DataType="DINT" Usage="Input" Radix="Decimal"`, `Name="Gain" TagType="Base" DataType="REAL" Usage="Input" Radix="Float"`,
		`Name="Count" TagType="Base" DataType="DINT" Usage="Output" Radix="Decimal"`, `Name="Count" TagType="Base" DataType="REAL" Usage="Output" Radix="Float"`,
		"Seen := Beat2.Count + Beat2.Gain;", "Seen := Seen;",
	).Replace(gainAOI)
	i := strings.Index(doc, `<Parameter Name="Gain"`)
	j := strings.Index(doc, `<Parameter Name="Q"`)
	params := doc[i:j]
	gain, count, _ := strings.Cut(params, `<Parameter Name="Count"`)
	dflt := func(s, v string) string {
		s = strings.Replace(s, `<DefaultData Format="L5K"><![CDATA[27648]]></DefaultData>`, "", 1)
		return strings.Replace(s, `<DataValue DataType="DINT" Radix="Decimal" Value="27648"/>`, `<DataValue DataType="REAL" Radix="Float" Value="`+v+`"/>`, 1)
	}
	doc = doc[:i] + dflt(gain, "0.0") + `<Parameter Name="Count"` + dflt(count, "-0.0") + doc[j:]
	t.Run("AOI", func(t *testing.T) {
		p := mustImport(t, []byte(doc))
		opts := writer.Options{Controller: "Tank", Libs: libsOf(p)}
		out, diags, err := writer.WriteProgram("Calc.st", string(p.Files["Calc.st"]), opts)
		if err != nil || len(diags) > 0 {
			t.Fatalf("writer: %v %v", err, diags)
		}
		src := fmt.Sprintf("%s", p.Files)
		for _, w := range []struct{ member, want string }{{"Gain", "-0.0"}, {"Count", "0.0"}} {
			if got := dataOf(string(out), "Beat2", w.member); got != w.want {
				t.Errorf("written Beat2.%s = %q, want %q\n%s\n%s", w.member, got, w.want, p.Files["Calc.st"], src)
			}
		}
		s := string(out)
		k := strings.Index(s, `<Parameter Name="Count"`)
		if k < 0 || !strings.Contains(s[k:k+strings.Index(s[k:], "</Parameter>")], `Value="-0.0"`) {
			t.Errorf("the written AOI lost the Count default's sign:\n%s", s)
		}
	})
}
