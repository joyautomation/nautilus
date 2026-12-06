package l5x

import (
	"strings"
	"testing"
)

// An FBD routine is logic too: before, LogicOf kept only rungs and ST
// text, so any two FBD routines compared the same and an FBD online edit
// would have read "the controller already runs this logic" and verified
// against nothing.

const fbdBase = `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<Description><![CDATA[scale]]></Description>
<IRef ID="0" X="60" Y="100" Operand="Raw" HideDesc="false"/>
<IRef ID="1" X="60" Y="160" Operand="3" HideDesc="false"/>
<ORef ID="2" X="400" Y="100" Operand="Scaled" HideDesc="false"/>
<Block Type="MUL" ID="3" X="200" Y="100" Operand="MUL_01" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="0" ToID="3" ToParam="SourceA"/>
<Wire FromID="1" ToID="3" ToParam="SourceB"/>
<Wire FromID="3" FromParam="Dest" ToID="2"/>
</Sheet>
</FBDContent>`

// Studio's import renumbers the IDs and sorts the elements by kind: the
// same routine.
const fbdRenumbered = `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<Description><![CDATA[scale]]></Description>
<IRef ID="7" X="60" Y="160" Operand="3.0" HideDesc="false"/>
<IRef ID="5" X="60" Y="100" Operand="Raw" HideDesc="false"/>
<ORef ID="9" X="400" Y="100" Operand="Scaled" HideDesc="false"/>
<Block Type="MUL" ID="2" X="200" Y="100" Operand="MUL_01" VisiblePins="SourceA Dest SourceB" HideDesc="false"/>
<Wire FromID="2" FromParam="Dest" ToID="9"/>
<Wire FromID="7" ToID="2" ToParam="SourceB"/>
<Wire FromID="5" ToID="2" ToParam="SourceA"/>
</Sheet>
</FBDContent>`

func fbdRoutine(typ, raw string) *Logic {
	r := &Routine{Name: "Scale", Type: typ, Raw: []byte(raw)}
	return &Logic{Tags: map[string]string{}, Routines: map[string]*RoutineLogic{"P/Scale": routineLogic(r)}}
}

func TestFBDLogicIgnoresIDsAndElementOrder(t *testing.T) {
	if d := LogicDiff(fbdRoutine("FBD", fbdBase), fbdRoutine("FBD", fbdRenumbered)); len(d) > 0 {
		t.Errorf("the same routine renumbered differs:\n%s", strings.Join(d, "\n"))
	}
}

// A partial export carries its target routine without Type: its body
// is still compared as FBD.
func TestFBDLogicReadsAnUntypedPartialBody(t *testing.T) {
	a, b := fbdRoutine("", fbdBase), fbdRoutine("", strings.Replace(fbdBase, `Operand="Raw"`, `Operand="Raw2"`, 1))
	a.Routines["P/Scale"].Type, b.Routines["P/Scale"].Type = "FBD", "FBD" // as deploy's verify sets it
	if d := LogicDiff(a, b); len(d) == 0 {
		t.Error("an untyped partial body with another operand compared the same")
	}
}

func TestFBDLogicSeesEachChange(t *testing.T) {
	cases := []struct{ name, from, to, want string }{
		{"rewired", `<Wire FromID="0" ToID="3" ToParam="SourceA"/>`, `<Wire FromID="0" ToID="3" ToParam="SourceB"/>`,
			"[IRef Raw @60,100]. -> [Block MUL MUL_01 @200,100].SourceA: only on the first side"},
		{"operand", `Operand="Scaled"`, `Operand="Scaled2"`, "[ORef Scaled2 @400,100]: only on the second side"},
		{"literal", `Operand="3"`, `Operand="4"`, "[IRef 4 @60,160]: only on the second side"},
		{"instruction", `Type="MUL"`, `Type="ADD"`, "[Block ADD MUL_01 @200,100]: only on the second side"},
		{"moved", `X="400" Y="100" Operand="Scaled"`, `X="420" Y="100" Operand="Scaled"`, "[ORef Scaled @420,100]: only on the second side"},
		{"feedback", `<Wire FromID="3" FromParam="Dest" ToID="2"/>`, `<FeedbackWire FromID="3" FromParam="Dest" ToID="2"/>`, "feedback [Block MUL MUL_01 @200,100].Dest -> [ORef Scaled @400,100].: only on the second side"},
		{"description", `[CDATA[scale]]`, `[CDATA[scale it]]`, `sheet 1 "scale it"`},
		{"sheet", `</Sheet>
</FBDContent>`, `</Sheet>
<Sheet Number="2">
<IRef ID="10" X="60" Y="100" Operand="Raw" HideDesc="false"/>
</Sheet>
</FBDContent>`, "sheet 2: [IRef Raw @60,100]: only on the second side"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(fbdBase, c.from) {
				t.Fatalf("fixture has no %q", c.from)
			}
			d := LogicDiff(fbdRoutine("FBD", fbdBase), fbdRoutine("FBD", strings.Replace(fbdBase, c.from, c.to, 1)))
			got := strings.Join(d, "\n")
			if !strings.Contains(got, c.want) {
				t.Errorf("diff:\n%s\nwant a line with %q", got, c.want)
			}
		})
	}
}

// Two of the same element at the same place are two elements: one more
// is a difference.
func TestFBDLogicCountsADuplicateElement(t *testing.T) {
	dup := strings.Replace(fbdBase, `<Wire FromID="0"`, `<IRef ID="20" X="60" Y="100" Operand="Raw" HideDesc="false"/>
<Wire FromID="0"`, 1)
	if d := LogicDiff(fbdRoutine("FBD", fbdBase), fbdRoutine("FBD", dup)); len(d) == 0 {
		t.Error("a second IRef Raw at the same place compared the same")
	}
	// Which of two twins a wire ends on is not a difference: Studio's
	// import may list them in the other order.
	twins := strings.Replace(fbdBase, `<IRef ID="0" X="60" Y="100" Operand="Raw" HideDesc="false"/>`,
		`<IRef ID="0" X="60" Y="100" Operand="Raw" HideDesc="false"/>
<IRef ID="20" X="60" Y="100" Operand="Raw" HideDesc="false"/>`, 1)
	swapped := strings.Replace(twins, `<Wire FromID="0" ToID="3"`, `<Wire FromID="20" ToID="3"`, 1)
	if d := LogicDiff(fbdRoutine("FBD", twins), fbdRoutine("FBD", swapped)); len(d) > 0 {
		t.Errorf("a wire moved to the other twin differs:\n%s", strings.Join(d, "\n"))
	}
}

// Logix names are case-blind: an operand spelled START is tag Start, and
// an edit that only respells it runs the same logic. A text box's words
// are not names: their case is compared.
func TestFBDLogicComparesNamesWithoutCase(t *testing.T) {
	if d := LogicDiff(fbdRoutine("FBD", fbdBase), fbdRoutine("FBD", strings.ReplaceAll(fbdBase, `Operand="Raw"`, `Operand="RAW"`))); len(d) > 0 {
		t.Errorf("RAW and Raw differ:\n%s", strings.Join(d, "\n"))
	}
	box := strings.Replace(fbdBase, `</Sheet>`, `<TextBox ID="30" X="60" Y="300" Width="0"><Text><![CDATA[Pump ON]]></Text></TextBox>
</Sheet>`, 1)
	if d := LogicDiff(fbdRoutine("FBD", box), fbdRoutine("FBD", strings.Replace(box, "Pump ON", "Pump on", 1))); len(d) == 0 {
		t.Error("a text box's case change compared the same")
	}
}

// Only a number literal compares by value: tags named Inf and Infinity
// are two tags, though ParseFloat reads both as +Inf.
func TestFBDLogicReadsOnlyNumberLiteralsAsNumbers(t *testing.T) {
	a := strings.Replace(fbdBase, `Operand="Raw"`, `Operand="Inf"`, 1)
	b := strings.Replace(fbdBase, `Operand="Raw"`, `Operand="Infinity"`, 1)
	if d := LogicDiff(fbdRoutine("FBD", a), fbdRoutine("FBD", b)); len(d) == 0 {
		t.Error("tags Inf and Infinity compared the same")
	}
}
