package l5x

import (
	"os"
	"testing"
)

// ParseFBD keeps the body element by element: positions, pins, the
// sheet's Description, a TextBox's text, and which wires are feedback.
func TestParseFBDKeepsTheBody(t *testing.T) {
	raw, err := os.ReadFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	f, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	var r *Routine
	for _, p := range f.Controller.Programs {
		for _, rr := range p.Routines {
			if rr.Name == "FlowLogic" {
				r = rr
			}
		}
	}
	b, err := ParseFBD(r)
	if err != nil {
		t.Fatal(err)
	}
	if b.SheetSize != "Letter - 8.5 x 11 in" || b.SheetOrientation != "Landscape" || len(b.Sheets) != 2 {
		t.Fatalf("body = %q %q, %d sheets", b.SheetSize, b.SheetOrientation, len(b.Sheets))
	}
	s1 := b.Sheets[0]
	if s1.Number != 1 || len(s1.Elements) != 7 || len(s1.Wires) != 5 {
		t.Fatalf("sheet 1: number %d, %d elements, %d wires", s1.Number, len(s1.Elements), len(s1.Wires))
	}
	if e := s1.Elements[0]; e.Kind != "IRef" || e.ID != "0" || e.X != 80 || e.Y != 120 || e.Operand != "FlowRaw" {
		t.Errorf("first element = %+v", e)
	}
	var gt, tb FBDElement
	for _, e := range s1.Elements {
		switch e.Kind {
		case "Block":
			gt = e
		case "TextBox":
			tb = e
		}
	}
	if gt.Type != "GT" || gt.Operand != "GT_01" || len(gt.VisiblePins) != 3 || gt.VisiblePins[2] != "Dest" {
		t.Errorf("GT block = %+v", gt)
	}
	if tb.Text != "Sheet 1: scale the transmitter and compare against the setpoint." {
		t.Errorf("TextBox text = %q", tb.Text)
	}
	if w := s1.Wires[1]; w.FromID != "1" || w.FromParam != "Value" || w.ToID != "3" || w.ToParam != "SourceA" || w.Feedback {
		t.Errorf("wire 2 = %+v", w)
	}
	s2 := b.Sheets[1]
	if last := s2.Wires[len(s2.Wires)-1]; !last.Feedback || last.ToParam != "In3" {
		t.Errorf("sheet 2's FeedbackWire = %+v", last)
	}
}

func TestParseFBDReadsTheDescription(t *testing.T) {
	r := &Routine{Name: "R", Type: "FBD", Raw: []byte(`<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape"><Sheet Number="3"><Description>
Pump start
</Description><IRef ID="0" X="1" Y="2" Operand="A" HideDesc="false"/></Sheet></FBDContent>`)}
	b, err := ParseFBD(r)
	if err != nil {
		t.Fatal(err)
	}
	if s := b.Sheets[0]; s.Number != 3 || s.Description != "Pump start" || len(s.Elements) != 1 {
		t.Errorf("sheet = %+v", s)
	}
	if _, err := ParseFBD(&Routine{Name: "R", Type: "RLL"}); err == nil {
		t.Errorf("an RLL routine should be refused")
	}
}
