package xlsxtab

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	rows := [][]string{{"signal", "desc"}, {"A.B", "007"}, {"", "x <&> \"q\"  "}, {"C.D", "line\nbreak"}}
	data, err := Write("io", rows)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := Read(data, "io")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"signal", "desc"}, {"A.B", "007"}, {"", "x <&> \"q\"  "}, {"C.D", "line\nbreak"}}
	if !reflect.DeepEqual(sh.Rows, want) {
		t.Errorf("got %q", sh.Rows)
	}
}

// A file saved by LibreOffice (shared strings, styles, a blank row, a
// number in a text column, reordered columns).
func TestReadLibreOfficeFile(t *testing.T) {
	data, err := os.ReadFile("testdata/libreoffice-edited.xlsx")
	if err != nil {
		t.Fatal(err)
	}
	sh, err := Read(data, "io")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{
		{"at", "signal", "desc", "tag"},
		{"RIO.AI0", "WetWell.Level", "Wet-well level, ft", "LIT101_Level"},
		{"RIO.DI0", "WetWell.HiHi", "42", "LSHH101"},
	}
	if !reflect.DeepEqual(sh.Rows, want) {
		t.Errorf("got %q", sh.Rows)
	}
}

// build makes a workbook from raw parts so tests can shape what real
// programs write.
func build(t *testing.T, parts map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for n, body := range parts {
		w, _ := zw.Create(n)
		io.WriteString(w, body)
	}
	zw.Close()
	return b.Bytes()
}

const (
	ns   = `xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	rels = `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId9" Target="/xl/worksheets/data.xml"/><Relationship Id="rId2" Target="worksheets/other.xml"/></Relationships>`
)

func wb(sheets string) map[string]string {
	return map[string]string{
		"xl/workbook.xml":            `<workbook ` + ns + `><sheets>` + sheets + `</sheets></workbook>`,
		"xl/_rels/workbook.xml.rels": rels,
	}
}

func TestReadShapes(t *testing.T) {
	p := wb(`<sheet name="Notes" sheetId="1" r:id="rId2"/><sheet name="IO" sheetId="2" r:id="rId9"/>`)
	p["xl/worksheets/other.xml"] = `<worksheet ` + ns + `><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>wrong</t></is></c></row></sheetData></worksheet>`
	p["xl/sharedStrings.xml"] = `<sst ` + ns + `><si><r><t>Wet</t></r><r><t xml:space="preserve"> well</t></r></si><si><t>b</t><rPh><t>PHONETIC</t></rPh></si></sst>`
	p["xl/worksheets/data.xml"] = `<worksheet ` + ns + `><sheetData>
<row r="1"><c r="A1" t="s"><v>0</v></c><c r="C1" t="s"><v>1</v></c></row>
<row r="3"><c t="str"><f>A1</f><v>from formula</v></c><c><v>2.0</v></c><c><v>0.25</v></c><c t="b"><v>1</v></c></row>
</sheetData></worksheet>`
	sh, err := Read(build(t, p), "io")
	if err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"Wet well", "", "b"}, {"from formula", "2", "0.25", "TRUE"}}
	if sh.Name != "IO" || !reflect.DeepEqual(sh.Rows, want) {
		t.Errorf("sheet %q rows %q", sh.Name, sh.Rows)
	}
	if len(sh.Notes) != 1 || !strings.Contains(sh.Notes[0], `"Notes" ignored`) {
		t.Errorf("notes %q", sh.Notes)
	}
	// no sheet named io: the first one
	sh, err = Read(build(t, p), "nope")
	if err != nil || sh.Name != "Notes" || sh.Rows[0][0] != "wrong" {
		t.Errorf("first sheet: %v %+v", err, sh)
	}
}

func TestReadRefuses(t *testing.T) {
	one := func(sheet string, extra map[string]string) []byte {
		p := wb(`<sheet name="io" sheetId="1" r:id="rId9"/>`)
		p["xl/worksheets/data.xml"] = `<worksheet ` + ns + `>` + sheet + `</worksheet>`
		for k, v := range extra {
			p[k] = v
		}
		return build(t, p)
	}
	styles := map[string]string{"xl/styles.xml": `<styleSheet ` + ns + `><numFmts count="2"><numFmt numFmtId="164" formatCode="yyyy\-mm\-dd"/><numFmt numFmtId="165" formatCode="0.0&quot;d&quot;"/></numFmts><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="164"/><xf numFmtId="165"/></cellXfs></styleSheet>`}
	cases := []struct {
		name string
		data []byte
		want string
	}{
		{"merged", one(`<sheetData/><mergeCells count="1"><mergeCell ref="A1:B2"/></mergeCells>`, nil), "merged cells (A1:B2)"},
		{"formula without value", one(`<sheetData><row r="2"><c r="B2"><f>A1+1</f></c></row></sheetData>`, nil), "cell B2 holds a formula with no saved value"},
		{"error value", one(`<sheetData><row r="1"><c r="C1" t="e"><v>#REF!</v></c></row></sheetData>`, nil), "cell C1 holds the error value #REF!"},
		{"builtin date", one(`<sheetData><row r="1"><c r="A1" s="1"><v>45000</v></c></row></sheetData>`, styles), "cell A1 holds a date"},
		{"custom date", one(`<sheetData><row r="1"><c r="A1" s="2"><v>45000</v></c></row></sheetData>`, styles), "cell A1 holds a date"},
		{"custom number with a quoted d", one(`<sheetData><row r="1"><c r="A1" s="3"><v>45000</v></c></row></sheetData>`, styles), ""},
		{"not a zip", []byte("a,b\n1,2\n"), "not an .xlsx file"},
		{"old xls", []byte("\xd0\xcf\x11\xe0rest"), "old .xls or an encrypted"},
		{"no workbook", build(t, map[string]string{"x": "y"}), "no xl/workbook.xml"},
		{"bad shared string", one(`<sheetData><row><c t="s"><v>9</v></c></row></sheetData>`, nil), "missing shared string"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Read(c.data, "io")
			if c.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err %v, want %q", err, c.want)
			}
		})
	}
}

func TestReadCapsPartSize(t *testing.T) {
	p := wb(`<sheet name="io" sheetId="1" r:id="rId9"/>`)
	p["xl/worksheets/data.xml"] = `<worksheet ` + ns + `><sheetData>` + strings.Repeat(" ", MaxPart+10) + `</sheetData></worksheet>`
	_, err := Read(build(t, p), "io")
	if err == nil || !strings.Contains(err.Error(), "uncompressed") {
		t.Errorf("err %v", err)
	}
}

func TestIsDateFormat(t *testing.T) {
	for code, want := range map[string]bool{"yyyy-mm-dd": true, "h:mm:ss": true, "[$-409]d-mmm": true, "0.00": false, `0.0"days"`: false, "[Red]0.0": false, `\d0`: false, "General": false} {
		if got := isDateFormat(code); got != want {
			t.Errorf("%q: %v", code, got)
		}
	}
}

func sheetOf(t *testing.T, sheetXML string, extra map[string]string) ([][]string, error) {
	t.Helper()
	p := wb(`<sheet name="io" sheetId="1" r:id="rId9"/>`)
	p["xl/worksheets/data.xml"] = `<worksheet ` + ns + `>` + sheetXML + `</worksheet>`
	for k, v := range extra {
		p[k] = v
	}
	sh, err := Read(build(t, p), "io")
	if err != nil {
		return nil, err
	}
	return sh.Rows, nil
}

// 1000 rows each naming column XFD is ~70 KB of XML and would pad 16 M cells.
func TestReadCapsPaddedCells(t *testing.T) {
	var b strings.Builder
	b.WriteString(`<sheetData>`)
	for i := 1; i <= 1000; i++ {
		fmt.Fprintf(&b, `<row r="%d"><c r="XFD%d" t="inlineStr"><is><t>x</t></is></c></row>`, i, i)
	}
	b.WriteString(`</sheetData>`)
	_, err := sheetOf(t, b.String(), nil)
	if err == nil || !strings.Contains(err.Error(), "too sparse or too big") {
		t.Errorf("err %v", err)
	}
}

func TestReadCellOutsideRow(t *testing.T) {
	_, err := sheetOf(t, `<sheetData><c t="inlineStr"><is><t>x</t></is></c></sheetData>`, nil)
	if err == nil || !strings.Contains(err.Error(), "outside any row") {
		t.Errorf("err %v", err)
	}
}

func TestReadFormulaResults(t *testing.T) {
	rows, err := sheetOf(t, `<sheetData><row r="1"><c r="A1" t="str"><f>""</f><v></v></c><c r="B1" t="inlineStr"><is><t>k</t></is></c></row></sheetData>`, nil)
	if err != nil || !reflect.DeepEqual(rows, [][]string{{"", "k"}}) {
		t.Errorf("empty formula result: %v %q", err, rows)
	}
}

func TestControlCharsAndEscapes(t *testing.T) {
	in := [][]string{{"a\x01b", "_x0041_", "_x", "tab\there"}}
	data, err := Write("io", in)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := Read(data, "io")
	if err != nil || !reflect.DeepEqual(sh.Rows, in) {
		t.Errorf("%v %q", err, sh.Rows)
	}
	rows, err := sheetOf(t, `<sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>a_x000D_b</t></is></c></row></sheetData>`, nil)
	if err != nil || rows[0][0] != "a\rb" {
		t.Errorf("%v %q", err, rows)
	}
}

func TestReadNumberForms(t *testing.T) {
	st := map[string]string{"xl/styles.xml": `<styleSheet ` + ns + `><cellXfs><xf numFmtId="0"/><xf numFmtId="30"/></cellXfs></styleSheet>`}
	rows, err := sheetOf(t, `<sheetData><row r="1"><c r="A1"><v>1E+15</v></c><c r="B1"><v>1.0E-5</v></c><c r="C1"><v>1.5</v></c></row></sheetData>`, st)
	if err != nil || !reflect.DeepEqual(rows, [][]string{{"1000000000000000", "0.00001", "1.5"}}) {
		t.Errorf("%v %q", err, rows)
	}
	_, err = sheetOf(t, `<sheetData><row r="1"><c r="A1" s="1"><v>45000</v></c></row></sheetData>`, st)
	if err == nil || !strings.Contains(err.Error(), "date") {
		t.Errorf("built-in id 30: %v", err)
	}
}
