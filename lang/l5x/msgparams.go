package l5x

import (
	"encoding/xml"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// A MESSAGE tag's <MessageParameters/>, carried as text.
//
// A message nautilus has no form for (a CIP Generic message, or any message
// no MSG sends) is kept whole: the import writes the element into the tag
// file (logix: { message: '<MessageParameters …/>' }) and the writer gives
// it back as it was. The text is canonical, so it is a faithful copy and not
// a paraphrase: the attributes in export order, one space between them, the
// five characters XML reserves written as Logix Designer writes them. Text
// that is not canonical is refused rather than normalised, since a write-back
// that quietly changed one byte of a message's service code or path is a
// message the controller no longer sends.

// MessageParametersXML spells the attributes of a <MessageParameters/> in
// the canonical form. It refuses attributes it cannot spell so that
// ParseMessageParameters reads them back identically: a namespaced or
// repeated name, a character XML 1.0 has no spelling for, bytes that are not
// UTF-8.
func MessageParametersXML(attrs []xml.Attr) (string, error) {
	if len(attrs) == 0 {
		return "", fmt.Errorf("no attributes")
	}
	var b strings.Builder
	b.WriteString("<MessageParameters")
	seen := map[string]bool{}
	for _, a := range attrs {
		n := a.Name.Local
		if a.Name.Space != "" || n == "" || strings.ContainsAny(n, " \t\r\n=\"'<>&/:") || n == "xmlns" {
			return "", fmt.Errorf("attribute name %q cannot be spelled back", a.Name.Space+":"+n)
		}
		if seen[n] {
			return "", fmt.Errorf("attribute %s is repeated", n)
		}
		seen[n] = true
		v, err := escapeMsgAttr(a.Value)
		if err != nil {
			return "", fmt.Errorf("attribute %s: %w", n, err)
		}
		b.WriteString(" " + n + `="` + v + `"`)
	}
	b.WriteString("/>")
	return b.String(), nil
}

// ParseMessageParameters reads the canonical text MessageParametersXML
// writes, and refuses text that is anything else, naming what differs: the
// writer checks every carried message with it, so a hand-edited one is
// refused, never written half right.
func ParseMessageParameters(s string) ([]xml.Attr, error) {
	dec := xml.NewDecoder(strings.NewReader(s))
	dec.Strict = true
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("not XML: %v", err)
	}
	se, ok := tok.(xml.StartElement)
	if !ok || se.Name.Local != "MessageParameters" || se.Name.Space != "" {
		return nil, fmt.Errorf("not a <MessageParameters …/> element")
	}
	attrs := append([]xml.Attr(nil), se.Attr...)
	if tok, err = dec.Token(); err != nil {
		return nil, fmt.Errorf("the element is not closed: %v", err)
	}
	if _, ok := tok.(xml.EndElement); !ok {
		return nil, fmt.Errorf("<MessageParameters> has content; it is an empty element")
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("text after the element")
	}
	want, err := MessageParametersXML(attrs)
	if err != nil {
		return nil, err
	}
	if want != s {
		return nil, fmt.Errorf("it is not spelled the way the import writes it (attributes in export order, one space apart, \" & < > and tab, line feed, carriage return as &quot; &amp; &lt; &gt; &#x9; &#xA; &#xD;); would be written back as %s", clip(want))
	}
	return attrs, nil
}

func clip(s string) string {
	if len(s) > 80 {
		return s[:80] + "…"
	}
	return s
}

func escapeMsgAttr(v string) (string, error) {
	if !utf8.ValidString(v) {
		return "", fmt.Errorf("not valid UTF-8")
	}
	var b strings.Builder
	for _, r := range v {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\t':
			b.WriteString("&#x9;")
		case '\n':
			b.WriteString("&#xA;")
		case '\r':
			b.WriteString("&#xD;")
		default:
			if r < 0x20 || r == 0x7f || r == 0xFFFE || r == 0xFFFF || (r >= 0xD800 && r <= 0xDFFF) {
				return "", fmt.Errorf("the character U+%04X has no XML spelling", r)
			}
			b.WriteRune(r)
		}
	}
	return b.String(), nil
}
