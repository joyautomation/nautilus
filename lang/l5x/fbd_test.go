package l5x

import (
	"os"
	"path/filepath"
	"regexp"

	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/fbd"
)

func nodeByLabel(t *testing.T, m *fbd.Model, label string) *fbd.Node {
	t.Helper()
	for _, n := range m.Nodes {
		if n.Label == label {
			return n
		}
	}
	t.Fatalf("no node labelled %q", label)
	return nil
}

// checkDrawable is what the FBD preview needs of any model: every wire's
// ends exist, a named pin is one the box has on that side, and the
// columns run left to right along every wire that is not feedback.
// It returns problems without naming anything, so the corpus check can
// report them without printing a site's names.
func checkDrawable(m *fbd.Model) []string {
	var bad []string
	byID := map[string]*fbd.Node{}
	for _, n := range m.Nodes {
		if byID[n.ID] != nil {
			bad = append(bad, "duplicate node id")
		}
		byID[n.ID] = n
	}
	has := func(list []string, p string) bool {
		for _, x := range list {
			if x == p {
				return true
			}
		}
		return false
	}
	for _, e := range m.Edges {
		from, to := byID[e.From], byID[e.To]
		if from == nil || to == nil {
			bad = append(bad, "wire end missing")
			continue
		}
		if e.FromPin != "" && !has(from.Outputs, e.FromPin) {
			bad = append(bad, "wire from a pin the box does not have as an output")
		}
		if e.ToPin != "" && !has(to.Inputs, e.ToPin) {
			bad = append(bad, "wire to a pin the box does not have as an input")
		}
		if (from.Kind == "fb" || from.Kind == "block") && e.FromPin == "" {
			bad = append(bad, "wire from a box with no pin")
		}
		if (to.Kind == "fb" || to.Kind == "block") && e.ToPin == "" {
			bad = append(bad, "wire into a box with no pin")
		}
		if !e.Feedback && from.Layer >= to.Layer {
			bad = append(bad, "wire runs right to left without being feedback")
		}
		if from.Net != to.Net {
			bad = append(bad, "wire crosses sheets")
		}
	}
	return bad
}

// A Logix FBD routine draws, element by element, as the FBD preview's
// model: the routine the Logix view could not show at all before (an
// FBD-heavy program looked like its one NOP rung).
func TestFBDDrawsEveryElement(t *testing.T) {
	f, err := ParseFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	m, err := FBD(f, "Program:MainProgram/FlowLogic")
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "FlowLogic" || m.Scope != "Program:MainProgram" || m.Block {
		t.Errorf("model = name %q scope %q block %v", m.Name, m.Scope, m.Block)
	}
	if len(m.Networks) != 2 || m.Networks[0].Number != 1 || m.Networks[1].Title != "Sheet 2" {
		t.Errorf("networks = %+v, want one per sheet", m.Networks)
	}

	kinds := map[string]string{}
	for _, n := range m.Nodes {
		kinds[n.Label] = n.Kind
	}
	want := map[string]string{
		"FlowRaw": "input", "FlowHiSP": "input", "PumpRun": "input", // IRef
		"FlowHigh": "coil", "Started": "coil", // ORef
		"FlowScale": "fb",                                                                        // AddOnInstruction
		"GT_01":     "fb", "BNOT_01": "fb", "BAND_01": "fb", "StartDelay": "fb", "OSRI_01": "fb", // Block
		"JSR Totals": "block", // JSR
		"Sheet 1: scale the transmitter and compare against the setpoint.": "comment", // TextBox
	}
	for label, kind := range want {
		if kinds[label] != kind {
			t.Errorf("%q is %q, want %q", label, kinds[label], kind)
		}
	}
	// The connector pair: a coil on sheet 1, an input on sheet 2, neither
	// a name a tag could have.
	var cons []string
	for _, n := range m.Nodes {
		if strings.HasPrefix(n.Label, "▷ ") {
			cons = append(cons, n.Kind+"@"+string(rune('0'+n.Net))+" "+n.Label)
		}
	}
	sort.Strings(cons)
	if strings.Join(cons, "; ") != "coil@1 ▷ HighFlow; input@2 ▷ HighFlow" {
		t.Errorf("connectors = %v", cons)
	}

	// Pins: an AOI's from its definition, a block's from its wires, then
	// from the instruction's output names.
	fs := nodeByLabel(t, m, "FlowScale")
	if fs.Type != "Scaler" || strings.Join(fs.Inputs, ",") != "Raw,RawMax,EUMax" || strings.Join(fs.Outputs, ",") != "Value,Fault" {
		t.Errorf("AOI box = type %q in %v out %v", fs.Type, fs.Inputs, fs.Outputs)
	}
	gt := nodeByLabel(t, m, "GT_01")
	if gt.Type != "GT" || strings.Join(gt.Inputs, ",") != "SourceA,SourceB" || strings.Join(gt.Outputs, ",") != "Dest" {
		t.Errorf("GT box = in %v out %v (Dest is wired as a source, and hidden on the sheet)", gt.Inputs, gt.Outputs)
	}
	tonr := nodeByLabel(t, m, "StartDelay")
	if strings.Join(tonr.Inputs, ",") != "TimerEnable,PRE" || strings.Join(tonr.Outputs, ",") != "DN,ACC" {
		t.Errorf("TONR box = in %v out %v (PRE unwired input, ACC unwired output)", tonr.Inputs, tonr.Outputs)
	}

	// Wires, the feedback one marked, and every one drawable.
	var feedback []string
	for _, e := range m.Edges {
		if e.Feedback {
			feedback = append(feedback, e.From+"."+e.FromPin+"→"+e.To+"."+e.ToPin)
		}
	}
	if strings.Join(feedback, ",") != "s2.12.OutputBit→s2.10.In3" {
		t.Errorf("feedback wires = %v", feedback)
	}
	if len(m.Edges) != 12 {
		t.Errorf("%d wires, want the 12 on the two sheets", len(m.Edges))
	}
	if bad := checkDrawable(m); len(bad) > 0 {
		t.Errorf("not drawable: %v", bad)
	}
	// An input chip sits one column left of the box it feeds.
	if sp := nodeByLabel(t, m, "FlowHiSP"); sp.Layer != gt.Layer-1 {
		t.Errorf("FlowHiSP at column %d, the GT it feeds at %d", sp.Layer, gt.Layer)
	}
	// Outputs in each sheet's last column.
	if c, osri := nodeByLabel(t, m, "Started"), nodeByLabel(t, m, "OSRI_01"); c.Layer != osri.Layer+1 {
		t.Errorf("Started at column %d, its source OSRI at %d", c.Layer, osri.Layer)
	}
}

// Selecting a routine that is not FBD, or none, or more than one, says so.
func TestFBDSelection(t *testing.T) {
	f, err := ParseFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	for sel, want := range map[string]string{
		"Program:MainProgram/Totals": "is ST, not FBD",
		"Program:Aux/Nope":           "no routine matches",
		"MainProgram/FlowLogic":      "", // owner form
		"FlowLogic":                  "", // bare, unambiguous
	} {
		_, err := FBD(f, sel)
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: %v", sel, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: error %v, want %q", sel, err, want)
		}
	}
	if _, err := findRoutine(f, "Count", true); err == nil {
		t.Error("a tag's name, which no routine has, matched a routine")
	}
}

const aoiFBD = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" TargetName="A" TargetType="Controller" ContainsContext="true">
<Controller Use="Target" Name="A">
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Gate" Revision="1.0">
<Parameters>
<Parameter Name="In" TagType="Base" DataType="BOOL" Usage="Input"/>
<Parameter Name="Out" TagType="Base" DataType="BOOL" Usage="Output"/>
</Parameters>
<Routines>
<Routine Name="Logic" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="40" Y="40" Operand="In" HideDesc="false"/>
<Block Type="BNOT" ID="1" X="140" Y="40" Operand="n1" VisiblePins="In Out" HideDesc="false"/>
<Block Type="BNOT" ID="2" X="240" Y="40" Operand="n2" VisiblePins="In Out" HideDesc="false"/>
<Function Type="ABS" ID="3" X="240" Y="140"/>
<Block Type="SETD" ID="5" X="140" Y="140" Operand="latch" VisiblePins="Set Reset Out OutNot" HideDesc="false"/>
<Block Type="XFER" ID="6" X="140" Y="240" Operand="x1" VisiblePins="Q R" HideDesc="false"/>
<ORef ID="4" X="340" Y="40" Operand="Out" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>
<Wire FromID="1" ToID="2"/>
<Wire FromID="2" ToID="1"/>
<Wire FromID="2" ToID="4"/>
<Wire FromID="0" ToID="6" ToParam="Q"/>
<Wire FromID="6" FromParam="R" ToID="4"/>
</Sheet>
</FBDContent>
</Routine>
</Routines>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Programs>
<Program Name="Logic" MainRoutineName="Logic">
<Routines><Routine Name="Logic" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine></Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`

// An AOI's FBD body draws as a block body in the AOI's scope. A wire with
// no pin named lands on the box's first pin on that side, an element this
// reader does not know still draws as a box, and a loop of plain wires
// (no FeedbackWire marking it) terminates instead of growing forever.
func TestFBDInsideAnAOI(t *testing.T) {
	f, err := Parse([]byte(aoiFBD))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FBD(f, "Logic"); err == nil || !strings.Contains(err.Error(), "more than one routine") {
		t.Errorf("bare Logic names the program's and the AOI's: %v", err)
	}
	m, err := FBD(f, "AOI:Gate/Logic")
	if err != nil {
		t.Fatal(err)
	}
	if m.Scope != "AOI:Gate" || !m.Block {
		t.Errorf("scope %q block %v, want AOI:Gate and a block body", m.Scope, m.Block)
	}
	n1 := nodeByLabel(t, m, "n1")
	for _, e := range m.Edges {
		if e.To == n1.ID && e.ToPin != "In" {
			t.Errorf("an unnamed wire end into n1 = %q, want its first input In", e.ToPin)
		}
		if e.From == n1.ID && e.FromPin != "Out" {
			t.Errorf("an unnamed wire end out of n1 = %q, want its first output Out", e.FromPin)
		}
	}
	// A wire says a pin's side before any name list does: Q wired in is an
	// input, R wired out an output.
	if x := nodeByLabel(t, m, "x1"); strings.Join(x.Inputs, ",") != "Q" || strings.Join(x.Outputs, ",") != "R" {
		t.Errorf("x1 = in %v out %v, want Q in and R out, as wired", x.Inputs, x.Outputs)
	}
	// An unwired pin's side comes from the instruction's output names.
	if l := nodeByLabel(t, m, "latch"); strings.Join(l.Inputs, ",") != "Set,Reset" || strings.Join(l.Outputs, ",") != "Out,OutNot" {
		t.Errorf("SETD = in %v out %v, want Set,Reset in and Out,OutNot out", l.Inputs, l.Outputs)
	}
	if abs := nodeByLabel(t, m, "Function ABS"); abs.Kind != "block" {
		t.Errorf("unknown element = %+v, want a box", abs)
	}
	var loop int
	for _, e := range m.Edges {
		if e.Feedback {
			loop++
		}
	}
	if loop != 1 {
		t.Errorf("%d wires marked feedback, want the one closing the n1↔n2 loop", loop)
	}
	if bad := checkDrawable(m); len(bad) > 0 {
		t.Errorf("not drawable: %v", bad)
	}
	if n2 := nodeByLabel(t, m, "n2"); n2.Layer != n1.Layer+1 {
		t.Errorf("n1 at %d, n2 at %d: the loop is laid out by its forward wire", n1.Layer, n2.Layer)
	}
}

func TestFBDRefusesAWireToNothing(t *testing.T) {
	src := strings.Replace(aoiFBD, `<Wire FromID="2" ToID="4"/>`, `<Wire FromID="2" ToID="9"/>`, 1)
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FBD(f, "AOI:Gate/Logic"); err == nil || !strings.Contains(err.Error(), "names an element the sheet does not have") {
		t.Errorf("err = %v", err)
	}
}

// The local-only corpus check (NAUTILUS_L5X_CORPUS, as TestCorpus): every
// FBD routine in every export draws, with every wire's ends and pins
// resolved. It prints counts and a file index only — never a file,
// routine, tag or AOI name — because the corpus is client work.
func TestCorpusFBD(t *testing.T) {
	dir := os.Getenv("NAUTILUS_L5X_CORPUS")
	if dir == "" {
		t.Skip("set NAUTILUS_L5X_CORPUS to a directory of .L5X exports")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal("cannot read the corpus directory")
	}
	var files, routines, nodes, wires, failed int
	idx := 0
	for _, e := range ents {
		if !strings.EqualFold(filepath.Ext(e.Name()), ".L5X") {
			continue
		}
		idx++
		f, err := ParseFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Errorf("file #%d: does not parse", idx)
			continue
		}
		files++
		for ri, o := range allRoutines(f, true) {
			if o.r.Type != "FBD" {
				continue
			}
			routines++
			m, err := FBD(f, o.scope+"/"+o.r.Name)
			if err != nil {
				failed++
				t.Errorf("file #%d routine #%d: does not draw", idx, ri)
				continue
			}
			nodes += len(m.Nodes)
			wires += len(m.Edges)
			if bad := checkDrawable(m); len(bad) > 0 {
				failed++
				// bad[0] is one of checkDrawable's constant problem kinds;
				// keep it so — nothing from the export may reach this line.
				t.Errorf("file #%d routine #%d: %d problems, first: %s", idx, ri, len(bad), bad[0])
			}
		}
	}
	t.Logf("%d files, %d FBD routines, %d elements, %d wires, %d failed", files, routines, nodes, wires, failed)
}

// A FeedbackWire is drawn as feedback because the export says so, not
// because a loop search happened to pick the same wire: here the search,
// starting from the first element listed, would pick the other one.
func TestFBDHonoursTheExportedFeedbackWire(t *testing.T) {
	src := strings.NewReplacer(
		`<IRef ID="0" X="40" Y="40" Operand="In" HideDesc="false"/>`, ``,
		`<ORef ID="4" X="340" Y="40" Operand="Out" HideDesc="false"/>`, ``,
		`<Wire FromID="0" ToID="1"/>`, ``,
		`<Wire FromID="1" ToID="2"/>`, `<FeedbackWire FromID="2" FromParam="Out" ToID="1" ToParam="In"/>`,
		`<Wire FromID="2" ToID="1"/>`, `<Wire FromID="1" FromParam="Out" ToID="2" ToParam="In"/>`,
		`<Wire FromID="2" ToID="4"/>`, ``,
		`<Wire FromID="0" ToID="6" ToParam="Q"/>`, ``,
		`<Wire FromID="6" FromParam="R" ToID="4"/>`, ``,
		`<Block Type="BNOT" ID="1" X="140" Y="40" Operand="n1" VisiblePins="In Out" HideDesc="false"/>
<Block Type="BNOT" ID="2" X="240" Y="40" Operand="n2" VisiblePins="In Out" HideDesc="false"/>`,
		`<Block Type="BNOT" ID="2" X="240" Y="40" Operand="n2" VisiblePins="In Out" HideDesc="false"/>
<Block Type="BNOT" ID="1" X="140" Y="40" Operand="n1" VisiblePins="In Out" HideDesc="false"/>`,
	).Replace(aoiFBD)
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	m, err := FBD(f, "AOI:Gate/Logic")
	if err != nil {
		t.Fatal(err)
	}
	var fb []string
	for _, e := range m.Edges {
		if e.Feedback {
			fb = append(fb, e.From+"→"+e.To)
		}
	}
	if strings.Join(fb, ",") != "s1.2→s1.1" {
		t.Errorf("feedback = %v, want only the exported FeedbackWire n2→n1", fb)
	}
}

const edgeFBD = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" TargetName="E" TargetType="Controller" ContainsContext="true">
<Controller Use="Target" Name="E">
<AddOnInstructionDefinitions>
<AddOnInstructionDefinition Name="Shared" Revision="1.0">
<Parameters>
<Parameter Name="Buf" TagType="Base" DataType="DINT" Usage="InOut"/>
<Parameter Name="Done" TagType="Base" DataType="BOOL" Usage="Output"/>
</Parameters>
<Routines/>
</AddOnInstructionDefinition>
</AddOnInstructionDefinitions>
<Programs>
<Program Name="P" MainRoutineName="Main">
<Routines>
<Routine Name="Main" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="40" Y="40" Operand="Data" HideDesc="false"/>
<AddOnInstruction Name="Shared" ID="1" X="140" Y="40" Operand="sh1" VisiblePins="Buf Done" HideDesc="false"/>
<Block Type="ADD" ID="2" X="240" Y="40" Operand="" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<ORef ID="3" X="340" Y="40" Operand="Total" HideDesc="false"/>
<IRef ID="4" X="40" Y="140" Operand="Spare" HideDesc="false"/>
<Wire FromID="0" ToID="1" ToParam="buf"/>
<Wire FromID="1" FromParam="BUF" ToID="2" ToParam="sourcea"/>
<Wire FromID="2" FromParam="Dest" ToID="3"/>
</Sheet>
<Sheet Number="1">
<IRef ID="5" X="40" Y="40" Operand="Again" HideDesc="false"/>
<ORef ID="6" X="140" Y="40" Operand="Out" HideDesc="false"/>
<Wire FromID="5" ToID="6"/>
</Sheet>
</FBDContent>
</Routine>
</Routines>
</Program>
<Program Name="Q" MainRoutineName="Main">
<Routines><Routine Name="Main" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text><![CDATA[NOP();]]></Text></Rung></RLLContent></Routine></Routines>
</Program>
</Programs>
</Controller>
</RSLogix5000Content>
`

// The review's edge cases: an InOut pin wired both ways has a pin on each
// side; pins are spelled as the box spells them whatever the wire says; a
// block with no backing tag is a box; an input that feeds nothing sits far
// left; a repeated sheet number never makes two sheets share node ids.
func TestFBDEdgeCases(t *testing.T) {
	f, err := Parse([]byte(edgeFBD))
	if err != nil {
		t.Fatal(err)
	}
	m, err := FBD(f, "Program:P/Main")
	if err != nil {
		t.Fatal(err)
	}
	if bad := checkDrawable(m); len(bad) > 0 {
		t.Errorf("not drawable: %v", bad)
	}
	sh := nodeByLabel(t, m, "sh1")
	if strings.Join(sh.Inputs, ",") != "Buf" || strings.Join(sh.Outputs, ",") != "Buf,Done" {
		t.Errorf("InOut box = in %v out %v, want Buf in, Buf and Done out", sh.Inputs, sh.Outputs)
	}
	add := nodeByLabel(t, m, "ADD")
	if add.Kind != "block" || add.Type != "" {
		t.Errorf("a block with no backing tag = %+v, want a box labelled ADD", add)
	}
	for _, e := range m.Edges {
		if e.To == sh.ID && e.ToPin != "Buf" || e.From == sh.ID && e.FromPin != "Buf" || e.To == add.ID && e.ToPin != "SourceA" {
			t.Errorf("edge %+v: pins not spelled as the box spells them", e)
		}
	}
	if sp := nodeByLabel(t, m, "Spare"); sp.Layer != 0 {
		t.Errorf("an input feeding nothing at column %d, want 0", sp.Layer)
	}
	if len(m.Networks) != 2 || m.Networks[0].Number == m.Networks[1].Number {
		t.Errorf("networks = %+v: two sheets numbered 1 must stay two networks", m.Networks)
	}
	if again := nodeByLabel(t, m, "Again"); again.Net != m.Networks[1].Number {
		t.Errorf("the second sheet's node is in network %d", again.Net)
	}

	// "Main" is P's FBD routine and Q's ladder one: drawing only the
	// ladder would hide the FBD; the error names both.
	if _, err := Draw(f, LadderOptions{Routine: "Main"}); err == nil || !strings.Contains(err.Error(), "Program:P/Main (FBD)") || !strings.Contains(err.Error(), "Program:Q/Main (RLL)") {
		t.Errorf("bare Main: %v", err)
	}
	if v, err := Draw(f, LadderOptions{Routine: "Q/Main"}); err != nil || v == nil {
		t.Errorf("Q/Main: %v", err)
	}
}

// A routine typed FBD whose kept body is not <FBDContent> says so rather
// than drawing an empty diagram.
func TestFBDRefusesABodyThatIsNotFBD(t *testing.T) {
	src := strings.Replace(edgeFBD, `<Routine Name="Main" Type="FBD">`, `<Routine Name="Main" Type="FBD"><SFCContent/>`, 1)
	src = strings.Replace(src, "<FBDContent SheetSize=\"Letter - 8.5 x 11 in\" SheetOrientation=\"Landscape\">", "<Ignored>", 1)
	src = strings.Replace(src, "</FBDContent>", "</Ignored>", 1)
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := FBD(f, "Program:P/Main"); err == nil || !strings.Contains(err.Error(), "not <FBDContent>") {
		t.Errorf("err = %v", err)
	}
}

// A routine with pending test edits carries its sheet twice; the view
// draws the original, which is what the controller runs unless the
// edits are being tested — in either order in the export.
func TestFBDDrawsTheOriginalNotTheTestEdits(t *testing.T) {
	orig := `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape" OnlineEditType="Original">
<Sheet Number="1"><IRef ID="0" X="40" Y="40" Operand="Running" HideDesc="false"/><ORef ID="1" X="140" Y="40" Operand="Lamp" HideDesc="false"/><Wire FromID="0" ToID="1"/></Sheet>
</FBDContent>`
	edit := `<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape" OnlineEditType="TestEdits">
<Sheet Number="1"><IRef ID="0" X="40" Y="40" Operand="Edited" HideDesc="false"/><ORef ID="1" X="140" Y="40" Operand="Lamp" HideDesc="false"/><Wire FromID="0" ToID="1"/></Sheet>
</FBDContent>`
	for name, body := range map[string]string{"original first": orig + edit, "test edits first": edit + orig} {
		src := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<RSLogix5000Content SchemaRevision="1.0" TargetName="E" TargetType="Controller" ContainsContext="true">
<Controller Use="Target" Name="E"><Programs><Program Name="P" MainRoutineName="F" TestEdits="false">
<Routines><Routine Name="F" Type="FBD">` + body + `</Routine></Routines></Program></Programs></Controller></RSLogix5000Content>`
		f, err := Parse([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		m, err := FBD(f, "F")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if m.Nodes[0].Label != "Running" {
			t.Errorf("%s: drew %q, want the original's Running", name, m.Nodes[0].Label)
		}
		if r := f.Controller.Programs[0].Routines[0]; !strings.Contains(string(r.TestEditsRaw), "Edited") {
			t.Errorf("%s: the test edits are not kept", name)
		}
	}
}

// The fixture stays importable into Logix Designer, which refuses a sheet
// whose elements are out of ITS order — grouped by kind, not by place on
// the sheet (XMLSrv_E_ELEMENT_OUT_OF_ORDER; found on the Echo VM): IRef,
// ORef, ICon, OCon, the blocks, the wires, then text boxes.
func TestFixtureSheetsAreInStudioOrder(t *testing.T) {
	raw, err := os.ReadFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	rank := map[string]int{"Description": 0, "IRef": 1, "ORef": 2, "ICon": 3, "OCon": 4, "Block": 5, "AddOnInstruction": 6, "JSR": 7, "Wire": 8, "FeedbackWire": 9, "TextBox": 10}
	sheets := regexp.MustCompile(`(?s)<Sheet Number="\d+">(.*?)</Sheet>`).FindAllStringSubmatch(string(raw), -1)
	if len(sheets) == 0 {
		t.Fatal("no sheets")
	}
	el := regexp.MustCompile(`(?m)^<(\w+)\b`)
	for i, sh := range sheets {
		last := -1
		for _, m := range el.FindAllStringSubmatch(sh[1], -1) {
			r, known := rank[m[1]]
			if !known {
				continue // a TextBox's own <Text> child
			}
			if r < last {
				t.Errorf("sheet %d: <%s> after a later kind: Logix Designer refuses it", i+1, m[1])
			}
			last = r
		}
	}
}

// The fixture also BUILDS in Logix Designer, not just imports: an AOI call
// in ST passes the instance and every Required parameter, or Studio
// refuses it (RxSTX_E_MORE_OPERANDS).
func TestFixtureAOICallsInSTPassRequiredParameters(t *testing.T) {
	raw, err := os.ReadFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	defs := regexp.MustCompile(`(?s)<AddOnInstructionDefinition Name="(\w+)".*?</AddOnInstructionDefinition>`).FindAllStringSubmatch(s, -1)
	if len(defs) == 0 {
		t.Fatal("no AOI definitions")
	}
	calls := 0
	for _, d := range defs {
		required := strings.Count(regexp.MustCompile(`(?s)<Parameters>.*?</Parameters>`).FindString(d[0]), `Required="true"`)
		for _, c := range regexp.MustCompile(`\b`+d[1]+`\(([^)]*)\)`).FindAllStringSubmatch(s, -1) {
			calls++
			if args := len(strings.Split(c[1], ",")); args < 1+required {
				t.Errorf("%s(%s): %d arguments, want the instance and %d required", d[1], c[1], args, required)
			}
		}
	}
	if calls == 0 {
		t.Fatal("no AOI call in the fixture's ST: the test checks nothing")
	}
}

// Every pin a wire starts or ends on is among its element's VisiblePins:
// Logix Designer silently drops a wire on a hidden pin (found when GT's
// Dest wires vanished and the build failed, RxFBD_E_INVALID_CONNECTION_TYPE).
func TestFixtureWiredPinsAreVisible(t *testing.T) {
	raw, err := os.ReadFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	sheets := regexp.MustCompile(`(?s)<Sheet Number="\d+">(.*?)</Sheet>`).FindAllStringSubmatch(string(raw), -1)
	elem := regexp.MustCompile(`<(?:Block|AddOnInstruction)\b[^>]*\bID="(\d+)"[^>]*\bVisiblePins="([^"]*)"`)
	wire := regexp.MustCompile(`<(?:Feedback)?Wire\b[^>]*/>`)
	attr := func(s, name string) string {
		m := regexp.MustCompile(`\b` + name + `="([^"]*)"`).FindStringSubmatch(s)
		if m == nil {
			return ""
		}
		return m[1]
	}
	checked := 0
	for i, sh := range sheets {
		visible := map[string]map[string]bool{}
		for _, m := range elem.FindAllStringSubmatch(sh[1], -1) {
			visible[m[1]] = map[string]bool{}
			for _, p := range strings.Fields(m[2]) {
				visible[m[1]][p] = true
			}
		}
		for _, w := range wire.FindAllString(sh[1], -1) {
			for _, end := range [][2]string{{"FromID", "FromParam"}, {"ToID", "ToParam"}} {
				id, pin := attr(w, end[0]), attr(w, end[1])
				pins, isBlock := visible[id]
				if pin == "" || !isBlock {
					continue
				}
				checked++
				if !pins[pin] {
					t.Errorf("sheet %d: %s wires pin %s of element %s, not in its VisiblePins: Logix Designer drops the wire", i+1, w, pin, id)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no wired block pins: the test checks nothing")
	}
}

// An ST routine comes out as its text in its scope, for a read-only view:
// a program's and an AOI's alike.
func TestDrawGivesAnSTRoutinesText(t *testing.T) {
	f, err := ParseFile("testdata/logixview.L5X")
	if err != nil {
		t.Fatal(err)
	}
	v, err := Draw(f, LadderOptions{Routine: "Program:MainProgram/Totals", AOIs: true})
	if err != nil {
		t.Fatal(err)
	}
	st, ok := v.(*STView)
	if !ok {
		t.Fatalf("Draw gave %T, want *STView", v)
	}
	if st.Name != "Totals" || st.Scope != "Program:MainProgram" || st.Language != "st" || st.Line == 0 {
		t.Errorf("view = %+v", st)
	}
	if !slices.Contains(st.Locals, "Count") || !slices.Contains(st.Locals, "TankScale") {
		t.Errorf("locals = %v: a program routine names its program's tags", st.Locals)
	}
	if !strings.Contains(st.Text, "\nTankScale.Raw := FlowRaw;\n") || !strings.Contains(st.Text, "\n    Count := Count + 1;\nEND_IF;") {
		t.Errorf("text = %q", st.Text)
	}
	v, err = Draw(f, LadderOptions{Routine: "AOI:Scaler/Prescan", AOIs: true})
	if err != nil {
		t.Fatal(err)
	}
	if st := v.(*STView); st.Scope != "AOI:Scaler" || !strings.Contains(st.Text, "Span := EUMax;") {
		t.Errorf("AOI ST = %+v", st)
	}
}

// An ST line keeps the author's indentation; the export's formatting
// newlines around its CDATA go, CRLF included.
func TestSTLinesKeepTheirIndentation(t *testing.T) {
	src := "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>\r\n" +
		"<RSLogix5000Content SchemaRevision=\"1.0\" TargetName=\"I\" TargetType=\"Controller\">\r\n" +
		"<Controller Use=\"Target\" Name=\"I\"><Programs><Program Name=\"P\" MainRoutineName=\"R\"><Routines>\r\n" +
		"<Routine Name=\"R\" Type=\"ST\"><STContent>\r\n" +
		"<Line Number=\"0\">\r\n<![CDATA[IF a THEN]]>\r\n</Line>\r\n" +
		"<Line Number=\"1\">\r\n<![CDATA[    b := 1;   ]]>\r\n</Line>\r\n" +
		"<Line Number=\"2\">\r\n<![CDATA[END_IF;]]>\r\n</Line>\r\n" +
		"</STContent></Routine></Routines></Program></Programs></Controller></RSLogix5000Content>\r\n"
	f, err := Parse([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := f.Controller.Programs[0].Routines[0].Text, "IF a THEN\n    b := 1;\nEND_IF;\n"; got != want {
		t.Errorf("text = %q, want %q", got, want)
	}
}
