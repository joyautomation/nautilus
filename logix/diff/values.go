package diff

import (
	"bytes"
	"encoding/xml"
)

// valueFormats are the Data formats that hold a tag's value. Any other
// (Message, an alarm's, an axis's) is configuration.
var valueFormats = map[string]bool{"": true, "L5K": true, "Decorated": true, "String": true}

// withoutValues is doc with the value Data of every controller- and
// program-scope tag cut out, all other bytes as they were. A document that
// does not read comes back as it is: the parse that follows says why.
func withoutValues(doc []byte) []byte {
	bom := 0
	if bytes.HasPrefix(doc, []byte("\xef\xbb\xbf")) {
		bom = 3
	}
	dec := xml.NewDecoder(bytes.NewReader(doc[bom:]))
	var stack []string
	var out bytes.Buffer
	at, start := 0, -1
	for {
		off := int(dec.InputOffset()) + bom
		tok, err := dec.Token()
		if err != nil {
			if len(stack) > 0 || at == 0 {
				return doc
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := len(stack)
			if start < 0 && t.Name.Local == "Data" && n >= 3 && stack[n-1] == "Tag" && stack[n-2] == "Tags" &&
				(stack[n-3] == "Controller" || stack[n-3] == "Program") {
				format := ""
				for _, a := range t.Attr {
					if a.Name.Local == "Format" {
						format = a.Value
					}
				}
				if valueFormats[format] {
					start = off
					out.Write(doc[at:start])
				}
			}
			stack = append(stack, t.Name.Local)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
			n := len(stack)
			if start >= 0 && t.Name.Local == "Data" && n >= 2 && stack[n-1] == "Tag" && stack[n-2] == "Tags" {
				at, start = int(dec.InputOffset())+bom, -1
			}
		}
	}
	out.Write(doc[at:])
	return out.Bytes()
}
