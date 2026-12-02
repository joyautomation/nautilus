package l5x

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

// FBDBody is a Logix FBD routine's <FBDContent> as the export carries
// it: what the importer translates (logix/importer) and what the
// round-trip compare reads back. FBD (fbd.go) draws the same body;
// this is its data, element by element, nothing resolved.
type FBDBody struct {
	SheetSize        string
	SheetOrientation string
	Sheets           []FBDSheet
}

// FBDSheet is one <Sheet>: its elements in export order (Studio's own
// element-kind order), its wires, and its one-line Description, if any.
type FBDSheet struct {
	Number      int
	Description string
	Elements    []FBDElement
	Wires       []FBDWire
}

// FBDElement is one element of a sheet. Kind is the element name: IRef,
// ORef, ICon, OCon, Block, AddOnInstruction, JSR, TextBox, or one this
// reader has not met (kept, so a caller can refuse it by name).
type FBDElement struct {
	Kind string
	ID   string
	X, Y int
	// Operand is an IRef's or ORef's operand (a tag reference or a
	// literal) and a Block's or AddOnInstruction's backing tag.
	Operand string
	// Type is a Block's instruction (BAND, TONR, ...).
	Type string
	// Name is an ICon's or OCon's connector name and an
	// AddOnInstruction's definition.
	Name        string
	VisiblePins []string
	Routine     string // a JSR's
	Text        string // a TextBox's
	HideDesc    string
}

// FBDWire is one <Wire> or <FeedbackWire>. A pin is "" on an element
// with a single connection point (IRef, ORef, ICon, OCon).
type FBDWire struct {
	FromID, FromParam string
	ToID, ToParam     string
	Feedback          bool
}

// ParseFBD reads an FBD routine's body. A routine that is not FBD, or a
// body that is not <FBDContent>, is an error.
func ParseFBD(r *Routine) (*FBDBody, error) {
	if r.Type != "FBD" {
		return nil, fmt.Errorf("l5x: %s is %s, not FBD", r.Name, r.Type)
	}
	var content struct {
		XMLName          xml.Name
		SheetSize        string `xml:"SheetSize,attr"`
		SheetOrientation string `xml:"SheetOrientation,attr"`
		Sheets           []struct {
			Number string    `xml:"Number,attr"`
			Items  []fbdItem `xml:",any"`
		} `xml:"Sheet"`
	}
	body := &FBDBody{}
	if len(r.Raw) == 0 {
		return body, nil
	}
	if err := xml.Unmarshal(r.Raw, &content); err != nil {
		return nil, fmt.Errorf("l5x: %s: %w", r.Name, err)
	}
	if content.XMLName.Local != "FBDContent" {
		return nil, fmt.Errorf("l5x: %s: the body is <%s>, not <FBDContent>", r.Name, content.XMLName.Local)
	}
	body.SheetSize, body.SheetOrientation = content.SheetSize, content.SheetOrientation
	for i, sh := range content.Sheets {
		s := FBDSheet{Number: i + 1}
		if n, err := strconv.Atoi(sh.Number); err == nil {
			s.Number = n
		}
		for _, it := range sh.Items {
			switch it.XMLName.Local {
			case "Description":
				s.Description = strings.TrimSpace(it.Body)
			case "Wire", "FeedbackWire":
				s.Wires = append(s.Wires, FBDWire{
					FromID: it.FromID, FromParam: it.FromParam,
					ToID: it.ToID, ToParam: it.ToParam,
					Feedback: it.XMLName.Local == "FeedbackWire",
				})
			default:
				x, _ := strconv.Atoi(it.X)
				y, _ := strconv.Atoi(it.Y)
				s.Elements = append(s.Elements, FBDElement{
					Kind: it.XMLName.Local, ID: it.ID, X: x, Y: y,
					Operand: strings.TrimSpace(it.Operand), Type: it.Type, Name: it.Name,
					VisiblePins: strings.Fields(it.VisiblePins), Routine: it.Routine,
					Text: strings.TrimSpace(it.Text), HideDesc: it.HideDesc,
				})
			}
		}
		body.Sheets = append(body.Sheets, s)
	}
	return body, nil
}
