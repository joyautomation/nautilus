package l5x

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
)

// OnlineEdits says where a controller's export holds an online edit that is
// accepted and not assembled, one sentence each. Such an export has the old
// and the new rung of the edit side by side, so its routines are not the
// logic of the controller. nil when there is none.
func OnlineEdits(src []byte) ([]string, error) {
	dec := xml.NewDecoder(bytes.NewReader(bytes.TrimPrefix(src, []byte("\xef\xbb\xbf"))))
	var out, testing []string
	var owner, routine string
	said := map[string]bool{}
	say := func(format string, a ...any) {
		if k := owner + "/" + routine; !said[k] {
			said[k] = true
			out = append(out, fmt.Sprintf("routine %s ", k)+fmt.Sprintf(format, a...))
		}
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch se.Name.Local {
		case "Program", "AddOnInstructionDefinition":
			owner, routine = attr(se, "Name"), ""
			if attr(se, "TestEdits") == "true" {
				testing = append(testing, fmt.Sprintf("program %s is testing edits", owner))
			}
		case "Routine":
			routine = attr(se, "Name")
		case "Rung":
			if t := attr(se, "Type"); t != "" && t != "N" {
				say("has rung %s in an edit zone (%s)", attr(se, "Number"), t)
			}
		}
		if v := attr(se, "OnlineEditType"); v != "" {
			say("has an online edit in it")
		}
	}
	if out == nil {
		out = testing
	}
	return out, nil
}
