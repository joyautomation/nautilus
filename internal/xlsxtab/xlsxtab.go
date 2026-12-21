// Package xlsxtab reads and writes one worksheet of text cells as an xlsx
// file, on the standard library alone (archive/zip, encoding/xml). It is a
// leaf: the I/O list's CSV path rides on it so engineers can swap lists as
// Excel files. It reads what Excel, LibreOffice and Google Sheets write
// (shared strings with rich-text runs, inline strings, sparse cells, the
// sheet found through workbook.xml); it refuses what it cannot carry
// faithfully (merged cells, formulas with no cached value, error cells,
// dates) with an error naming the cell, never a silent guess.
package xlsxtab

import (
	"archive/zip"
	"bytes"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
)

// MaxPart caps the uncompressed size of any one part read from the zip, so
// a zip bomb cannot eat memory.
const MaxPart = 50 << 20

// Magic reports whether data starts like a zip (an xlsx is one).
func Magic(data []byte) bool { return bytes.HasPrefix(data, []byte("PK\x03\x04")) }

// Sniff reports whether data is a workbook by its first bytes: a zip (xlsx)
// or an OLE container (an old .xls or an encrypted workbook).
func Sniff(data []byte) bool { return Magic(data) || bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0")) }

// MaxCells caps the cells one sheet may hold, blanks the reader pads in
// included, so a few bytes naming column XFD on a thousand rows cannot
// allocate a gigabyte.
const MaxCells = 2_000_000

// Sheet is what Read found.
type Sheet struct {
	Name  string     // the sheet read
	Rows  [][]string // blank rows dropped, trailing empty cells trimmed
	Notes []string   // things worth telling the user (ignored sheets)
}

// Write returns an xlsx holding rows on one sheet called name. Every cell
// is text, so "007" and "1e3" arrive as typed.
func Write(name string, rows [][]string) ([]byte, error) {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	put := func(p, body string) error {
		w, err := zw.Create(p)
		if err == nil {
			_, err = io.WriteString(w, body)
		}
		return err
	}
	var esc bytes.Buffer
	xml.EscapeText(&esc, []byte(name))
	hdr := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	parts := []struct{ p, body string }{
		{"[Content_Types].xml", hdr + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/><Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/></Types>`},
		{"_rels/.rels", hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/></Relationships>`},
		{"xl/workbook.xml", hdr + `<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="` + esc.String() + `" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", hdr + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/></Relationships>`},
	}
	for _, p := range parts {
		if err := put(p.p, p.body); err != nil {
			return nil, err
		}
	}
	var s strings.Builder
	s.WriteString(hdr + `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>`)
	for i, row := range rows {
		fmt.Fprintf(&s, `<row r="%d">`, i+1)
		for j, v := range row {
			if v == "" {
				continue
			}
			var t bytes.Buffer
			xml.EscapeText(&t, []byte(encodeText(v)))
			fmt.Fprintf(&s, `<c r="%s%d" t="inlineStr"><is><t xml:space="preserve">%s</t></is></c>`, colName(j), i+1, t.String())
		}
		s.WriteString(`</row>`)
	}
	s.WriteString(`</sheetData></worksheet>`)
	if err := put("xl/worksheets/sheet1.xml", s.String()); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// encodeText escapes what XML text cannot hold as Excel does: a character
// XML 1.0 forbids becomes _xHHHH_, and a literal "_xHHHH_" keeps its
// underscore as _x005F_.
func encodeText(s string) string {
	var b strings.Builder
	for i, r := range s {
		switch {
		case r == '_' && hexEscapeAt(s[i:]):
			b.WriteString("_x005F_")
		case r == '\t' || r == '\n' || r == '\r' || r >= 0x20 && r <= 0xD7FF || r >= 0xE000 && r <= 0xFFFD || r >= 0x10000 && r <= 0x10FFFF:
			b.WriteRune(r)
		default:
			fmt.Fprintf(&b, "_x%04X_", r&0xFFFF)
		}
	}
	return b.String()
}

func hexEscapeAt(s string) bool {
	if len(s) < 7 || s[0] != '_' || s[1] != 'x' || s[6] != '_' {
		return false
	}
	_, err := strconv.ParseUint(s[2:6], 16, 32)
	return err == nil && !strings.ContainsAny(s[2:6], "+-")
}

// decodeText undoes encodeText: _xHHHH_ is the character HHHH.
func decodeText(s string) string {
	if !strings.Contains(s, "_x") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		if hexEscapeAt(s[i:]) {
			n, _ := strconv.ParseUint(s[i+2:i+6], 16, 32)
			b.WriteRune(rune(n))
			i += 7
			continue
		}
		b.WriteByte(s[i])
		i++
	}
	return b.String()
}

func colName(i int) string {
	s := ""
	for i++; i > 0; i = (i - 1) / 26 {
		s = string(rune('A'+(i-1)%26)) + s
	}
	return s
}

// colIndex turns "C5" into 2 (column) and 5 (row); ok is false when the
// reference is not a column of letters then a row number.
func colIndex(ref string) (col, row int, ok bool) {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		col = col*26 + int(ref[i]-'A') + 1
		i++
	}
	if i == 0 || i == len(ref) {
		return 0, 0, false
	}
	n, err := strconv.Atoi(ref[i:])
	if err != nil || n < 1 {
		return 0, 0, false
	}
	return col - 1, n, true
}

type zipFiles map[string]*zip.File

func (z zipFiles) read(name string) ([]byte, error) {
	f := z[strings.TrimPrefix(path.Clean("/"+name), "/")]
	if f == nil {
		return nil, nil
	}
	rc, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, MaxPart+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxPart {
		return nil, fmt.Errorf("%s is over %d MB uncompressed", name, MaxPart>>20)
	}
	return data, nil
}

// Read returns the worksheet called want (case-insensitive) or, when there
// is none, the first sheet of the workbook.
func Read(data []byte, want string) (*Sheet, error) {
	if !Magic(data) {
		if bytes.HasPrefix(data, []byte("\xd0\xcf\x11\xe0")) {
			return nil, errors.New("not an .xlsx file (an old .xls or an encrypted workbook); save it as .xlsx or CSV")
		}
		return nil, errors.New("not an .xlsx file (not a zip)")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("not a readable .xlsx file: %w", err)
	}
	z := zipFiles{}
	for _, f := range zr.File {
		z[f.Name] = f
	}
	wb, err := z.read("xl/workbook.xml")
	if err != nil {
		return nil, err
	}
	if wb == nil {
		return nil, errors.New("not an .xlsx workbook (no xl/workbook.xml)")
	}
	var book struct {
		Sheets []struct {
			Name string `xml:"name,attr"`
			RID  string `xml:"id,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(wb, &book); err != nil {
		return nil, fmt.Errorf("xl/workbook.xml: %w", err)
	}
	if len(book.Sheets) == 0 {
		return nil, errors.New("the workbook has no sheets")
	}
	pick := 0
	for i, s := range book.Sheets {
		if strings.EqualFold(s.Name, want) {
			pick = i
			break
		}
	}
	rels, err := z.read("xl/_rels/workbook.xml.rels")
	if err != nil {
		return nil, err
	}
	var rl struct {
		R []struct {
			ID     string `xml:"Id,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if rels != nil {
		if err := xml.Unmarshal(rels, &rl); err != nil {
			return nil, fmt.Errorf("xl/_rels/workbook.xml.rels: %w", err)
		}
	}
	target := ""
	for _, r := range rl.R {
		if r.ID == book.Sheets[pick].RID {
			target = r.Target
		}
	}
	if target == "" {
		return nil, fmt.Errorf("sheet %q has no worksheet part", book.Sheets[pick].Name)
	}
	if strings.HasPrefix(target, "/") {
		target = target[1:]
	} else {
		target = path.Join("xl", target)
	}
	sh := &Sheet{Name: book.Sheets[pick].Name}
	for i, s := range book.Sheets {
		if i != pick {
			sh.Notes = append(sh.Notes, fmt.Sprintf("sheet %q ignored (read sheet %q)", s.Name, sh.Name))
		}
	}
	sst, err := sharedStrings(z)
	if err != nil {
		return nil, err
	}
	dates, err := dateStyles(z)
	if err != nil {
		return nil, err
	}
	body, err := z.read(target)
	if err != nil {
		return nil, err
	}
	if body == nil {
		return nil, fmt.Errorf("sheet %q: %s is missing from the file", sh.Name, target)
	}
	sh.Rows, err = readSheet(body, sst, dates, sh.Name)
	return sh, err
}

func sharedStrings(z zipFiles) ([]string, error) {
	data, err := z.read("xl/sharedStrings.xml")
	if err != nil || data == nil {
		return nil, err
	}
	var doc struct {
		SI []struct {
			T string `xml:"t"`
			R []struct {
				T string `xml:"t"`
			} `xml:"r"`
		} `xml:"si"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("xl/sharedStrings.xml: %w", err)
	}
	out := make([]string, len(doc.SI))
	for i, si := range doc.SI {
		s := si.T
		for _, r := range si.R {
			s += r.T
		}
		out[i] = decodeText(s)
	}
	return out, nil
}

// dateStyles returns, per cell style index, whether its number format is a
// date or time: built-in ids 14-22 and 45-47, and custom formats with a
// y, m, d, h or s outside quotes and [brackets].
func dateStyles(z zipFiles) ([]bool, error) {
	data, err := z.read("xl/styles.xml")
	if err != nil || data == nil {
		return nil, err
	}
	var st struct {
		Fmts []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Xfs []struct {
			ID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if err := xml.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("xl/styles.xml: %w", err)
	}
	custom := map[int]bool{}
	for _, f := range st.Fmts {
		custom[f.ID] = isDateFormat(f.Code)
	}
	out := make([]bool, len(st.Xfs))
	for i, x := range st.Xfs {
		if c, ok := custom[x.ID]; ok {
			out[i] = c
		} else {
			out[i] = x.ID >= 14 && x.ID <= 22 || x.ID >= 27 && x.ID <= 36 || x.ID >= 45 && x.ID <= 47 || x.ID >= 50 && x.ID <= 58
		}
	}
	return out, nil
}

func isDateFormat(code string) bool {
	in, br := false, false
	for i := 0; i < len(code); i++ {
		switch c := code[i]; {
		case c == '\\' || c == '_' || c == '*':
			i++
		case c == '"':
			in = !in
		case in:
		case c == '[':
			br = true
		case c == ']':
			br = false
		case br:
		case strings.ContainsRune("ymdhsYMDHS", rune(c)):
			return true
		}
	}
	return false
}

type xmlCell struct {
	R  string  `xml:"r,attr"`
	T  string  `xml:"t,attr"`
	S  int     `xml:"s,attr"`
	F  *string `xml:"f"`
	V  *string `xml:"v"`
	IS struct {
		T string `xml:"t"`
		R []struct {
			T string `xml:"t"`
		} `xml:"r"`
	} `xml:"is"`
}

func readSheet(body []byte, sst []string, dates []bool, name string) ([][]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	var rows [][]string
	rowNo, cells := 0, 0
	where := func(ref string) string { return fmt.Sprintf("sheet %q cell %s", name, ref) }
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("sheet %q: %w", name, err)
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "mergeCell":
			for _, a := range se.Attr {
				if a.Name.Local == "ref" {
					return nil, fmt.Errorf("sheet %q has merged cells (%s): unmerge them, one value per cell", name, a.Value)
				}
			}
		case "row":
			rowNo++
			for _, a := range se.Attr {
				if a.Name.Local == "r" {
					if n, err := strconv.Atoi(a.Value); err == nil && n > 0 {
						rowNo = n
					}
				}
			}
		case "c":
			var c xmlCell
			if err := dec.DecodeElement(&c, &se); err != nil {
				return nil, fmt.Errorf("sheet %q: %w", name, err)
			}
			if rowNo == 0 && c.R == "" {
				return nil, fmt.Errorf("sheet %q has a cell outside any row", name)
			}
			col, r := -1, rowNo
			if cc, rr, ok := colIndex(c.R); ok {
				col, r = cc, rr
			}
			if col < 0 {
				// no r=: the next column of the current row
				if n := len(rows); n >= rowNo && len(rows[rowNo-1]) > 0 {
					col = len(rows[rowNo-1])
				} else {
					col = 0
				}
			}
			ref := c.R
			if ref == "" {
				ref = colName(col) + strconv.Itoa(r)
			}
			text, err := cellText(c, sst, dates, where(ref))
			if err != nil {
				return nil, err
			}
			if r < 1 {
				return nil, fmt.Errorf("%s is outside any row", where(ref))
			}
			if col > 16383 || r > 1048576 {
				return nil, fmt.Errorf("%s is outside the sheet", where(ref))
			}
			for len(rows) < r {
				rows = append(rows, nil)
			}
			if pad := col + 1 - len(rows[r-1]); pad > 0 {
				if cells += pad; cells > MaxCells {
					return nil, fmt.Errorf("sheet %q is too sparse or too big (%s would take it past %d cells, blanks included): remove the stray cells", name, ref, MaxCells)
				}
				rows[r-1] = append(rows[r-1], make([]string, pad)...)
			}
			rows[r-1][col] = text
		}
	}
	out := rows[:0]
	for _, row := range rows {
		for len(row) > 0 && row[len(row)-1] == "" {
			row = row[:len(row)-1]
		}
		if len(row) > 0 {
			out = append(out, row)
		}
	}
	return out, nil
}

func cellText(c xmlCell, sst []string, dates []bool, where string) (string, error) {
	v0 := ""
	if c.V != nil {
		v0 = *c.V
	}
	// an empty result is <v></v> (Excel) on a str cell; no <v> at all is a
	// formula nobody calculated
	if c.F != nil && c.V == nil && c.T != "inlineStr" {
		return "", fmt.Errorf("%s holds a formula with no saved value: open the file, save it, and try again (or paste values)", where)
	}
	switch c.T {
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(v0))
		if err != nil || i < 0 || i >= len(sst) {
			return "", fmt.Errorf("%s points at a missing shared string", where)
		}
		return sst[i], nil
	case "inlineStr":
		s := c.IS.T
		for _, r := range c.IS.R {
			s += r.T
		}
		return decodeText(s), nil
	case "str":
		return decodeText(v0), nil
	case "b":
		if strings.TrimSpace(v0) == "1" {
			return "TRUE", nil
		}
		return "FALSE", nil
	case "e":
		return "", fmt.Errorf("%s holds the error value %s", where, v0)
	case "d":
		return "", fmt.Errorf("%s holds a date: write dates as text", where)
	}
	// number (t="n" or none)
	v := strings.TrimSpace(v0)
	if v == "" {
		return "", nil
	}
	if c.S >= 0 && c.S < len(dates) && dates[c.S] {
		return "", fmt.Errorf("%s holds a date or time: format the cell as text", where)
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return v, nil
	}
	if f == math.Trunc(f) || strings.ContainsAny(v, "eE") {
		return strconv.FormatFloat(f, 'f', -1, 64), nil // 1E+15 and 1.0E-5 as digits
	}
	return v, nil
}

// ToCSV renders rows as CSV text.
func ToCSV(rows [][]string) ([]byte, error) {
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	w.WriteAll(rows)
	return b.Bytes(), w.Error()
}

// FromCSV parses CSV text (with or without a byte-order mark) into rows.
func FromCSV(data []byte) ([][]string, error) {
	r := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))))
	r.FieldsPerRecord = -1
	return r.ReadAll()
}
