package diff

import (
	"strings"
	"testing"
)

// --- documentation text (follow-up 4) ---

func taskWith(extra string) string {
	return `<Task Name="T" Type="PERIODIC" Rate="10" Priority="10" Watchdog="500" InhibitTask="false" DisableUpdateOutputs="false">` + extra +
		`<ScheduledPrograms><ScheduledProgram Name="P"/></ScheduledPrograms></Task>`
}

func moduleWith(extra string) string {
	return `<Module Name="M" CatalogNumber="1756-IB16" Vendor="1" ProductType="7" ProductCode="1" Major="3" Minor="1" ParentModule="Local" ParentModPortId="1" Inhibited="false">` + extra + `<Ports><Port Id="1" Address="2" Type="ICP" Upstream="true"/></Ports></Module>`
}

// A task's or module's Description is not read by the structured pass: the
// text still shows, as EQUIVALENT-TEXT, never as SAME.
func TestDescriptionOfKindsTheStructuredPassSkipsIsEquivalentText(t *testing.T) {
	d := func(s string) string { return `<Description><![CDATA[` + s + `]]></Description>` }
	r := cmpXML(t, sections{tasks: taskWith(d("fast"))}, sections{tasks: taskWith(d("quick"))})
	want(t, verdictOf(t, r, "task", "T"), EquivalentText)
	r = cmpXML(t, sections{tasks: taskWith(d("fast"))}, sections{tasks: taskWith("")})
	want(t, verdictOf(t, r, "task", "T"), EquivalentText)
	r = cmpXML(t, sections{modules: moduleWith(d("a"))}, sections{modules: moduleWith(d("b"))})
	want(t, verdictOf(t, r, "module", "M"), EquivalentText)
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d", r.ExitCode())
	}
	r = cmpXML(t, sections{tasks: taskWith(d("fast"))}, sections{tasks: taskWith(d("fast"))})
	want(t, verdictOf(t, r, "task", "T"), Same)
}

// Only the documenting Description is dropped. One nested where it is
// data (a configuration tag's) differs: CHANGED.
func TestNestedDescriptionIsNotDroppedByName(t *testing.T) {
	m := func(s string) string {
		return moduleWith(`<Communications><ConfigTag ConfigSize="4"><Description><![CDATA[` + s + `]]></Description></ConfigTag></Communications>`)
	}
	r := cmpXML(t, sections{modules: m("a")}, sections{modules: m("b")})
	want(t, verdictOf(t, r, "module", "M"), Changed)
}

// --- Type against body (follow-up 5) ---

func TestRoutineTypeThatDoesNotMatchItsBodyIsRefused(t *testing.T) {
	bad := progWith(`<Routine Name="R" Type="ST"><RLLContent><Rung Number="0" Type="N"><Text>XIC(a)OTE(b);</Text></Rung></RLLContent></Routine>`)
	ok := progWith(`<Routine Name="R" Type="ST"><STContent><Line Number="0"><![CDATA[x := 1;]]></Line></STContent></Routine>`)
	r := cmpXML(t, sections{programs: bad}, sections{programs: bad})
	want(t, verdictOf(t, r, "routine", "P/R"), Refused)
	if r.ExitCode() != ExitRefused {
		t.Fatalf("exit %d", r.ExitCode())
	}
	// The project's side too.
	r = cmpXML(t, sections{programs: ok}, sections{programs: bad})
	want(t, verdictOf(t, r, "routine", "P/R"), Refused)
	// A body that matches is compared.
	r = cmpXML(t, sections{programs: ok}, sections{programs: ok})
	want(t, verdictOf(t, r, "routine", "P/R"), Same)
	none := progWith(`<Routine Name="R" Type="ST"></Routine>`)
	want(t, verdictOf(t, cmpXML(t, sections{programs: none}, sections{programs: none}), "routine", "P/R"), Refused)
}

// --- string whitespace (follow-up 6) ---

func TestWhitespaceInsideL5KStringDataIsExact(t *testing.T) {
	tag := func(data string) string {
		return `<Tag Name="S" TagType="Base" DataType="STRING"><Data Format="L5K"><![CDATA[` + data + `]]></Data></Tag>`
	}
	r := cmpXML(t, sections{tags: tag("[3,'a b']")}, sections{tags: tag("[3,'a  b']")})
	want(t, verdictOf(t, r, "tag", "S"), Changed)
	r = cmpXML(t, sections{tags: tag("[3,'a b ']")}, sections{tags: tag("[3,'a b']")})
	want(t, verdictOf(t, r, "tag", "S"), Changed)
	// An escaped quote does not end the string.
	r = cmpXML(t, sections{tags: tag("[3,'a$' b']")}, sections{tags: tag("[3,'a$'  b']")})
	want(t, verdictOf(t, r, "tag", "S"), Changed)
	// Outside a string whitespace is still not behaviour.
	r = cmpXML(t, sections{tags: tag("[3,'a b']")}, sections{tags: tag("[ 3 ,  'a b' ]")})
	want(t, verdictOf(t, r, "tag", "S"), Same)
}

// --- FBD ---

func fbdRoutine(body string) string {
	return progWith(`<Routine Name="R" Type="FBD"><FBDContent SheetSize="A4">` + body + `</FBDContent></Routine>`)
}

const fbdBase = `<Sheet Number="1"><Description><![CDATA[main]]></Description>
<IRef ID="0" X="10" Y="10" Operand="a" HideDesc="false"/>
<IRef ID="1" X="10" Y="30" Operand="16#10" HideDesc="false"/>
<Block Type="ADD" ID="2" X="100" Y="10" Operand="ADD_01" VisiblePins="Source_A Source_B Dest" HideDesc="false"/>
<AddOnInstruction Name="Pump" ID="3" X="200" Y="10" Operand="p1" VisiblePins="x" HideDesc="false"><InOutParameter Name="io" Argument="tagA"/></AddOnInstruction>
<ORef ID="4" X="300" Y="10" Operand="out" HideDesc="false"/>
<Wire FromID="0" ToID="2" ToParam="Source_A"/>
<Wire FromID="1" ToID="2" ToParam="Source_B"/>
<Wire FromID="2" FromParam="Dest" ToID="4"/>
</Sheet>`

func fbdVerdict(t *testing.T, up, pr string) Item {
	t.Helper()
	return verdictOf(t, cmpXML(t, sections{programs: fbdRoutine(up)}, sections{programs: fbdRoutine(pr)}), "routine", "P/R")
}

func TestFBDLayoutAndIDsAreIgnored(t *testing.T) {
	want(t, fbdVerdict(t, fbdBase, fbdBase), Same)
	moved := strings.NewReplacer(`X="100" Y="10"`, `X="5" Y="7"`, `SheetSize="A4"`, `SheetSize="A4"`,
		`VisiblePins="Source_A Source_B Dest"`, `VisiblePins="Dest"`).Replace(fbdBase)
	want(t, fbdVerdict(t, fbdBase, moved), Same)
	// Renumbered IDs (consistently), and everything on another sheet number.
	renum := strings.NewReplacer(`ID="0"`, `ID="10"`, `FromID="0"`, `FromID="10"`, `Sheet Number="1"`, `Sheet Number="2"`).Replace(fbdBase)
	want(t, fbdVerdict(t, fbdBase, renum), Same)
}

func TestFBDWiresAndBlocksAreCompared(t *testing.T) {
	cases := map[string]string{
		"rewired":                 strings.Replace(fbdBase, `ToID="2" ToParam="Source_B"`, `ToID="2" ToParam="Source_A"`, 1),
		"swapped source operands": strings.NewReplacer(`Operand="a"`, `Operand="b"`).Replace(fbdBase),
		"another block type":      strings.Replace(fbdBase, `Type="ADD"`, `Type="SUB"`, 1),
		"another AOI":             strings.Replace(fbdBase, `Name="Pump"`, `Name="Valve"`, 1),
		"another InOut argument":  strings.Replace(fbdBase, `Argument="tagA"`, `Argument="tagB"`, 1),
		"another literal":         strings.Replace(fbdBase, `Operand="16#10"`, `Operand="17"`, 1),
		"a wire fewer":            strings.Replace(fbdBase, `<Wire FromID="2" FromParam="Dest" ToID="4"/>`, "", 1),
		"another from-pin":        strings.Replace(fbdBase, `FromParam="Dest"`, `FromParam="Other"`, 1),
		"an element fewer":        strings.Replace(strings.Replace(fbdBase, `<ORef ID="4" X="300" Y="10" Operand="out" HideDesc="false"/>`, "", 1), `<Wire FromID="2" FromParam="Dest" ToID="4"/>`, "", 1),
	}
	for name, mod := range cases {
		t.Run(name, func(t *testing.T) {
			want(t, fbdVerdict(t, fbdBase, mod), Changed)
			want(t, fbdVerdict(t, mod, fbdBase), Changed)
		})
	}
}

func TestFBDSpellingAndTextAreEquivalentText(t *testing.T) {
	want(t, fbdVerdict(t, fbdBase, strings.Replace(fbdBase, `Operand="16#10"`, `Operand="16"`, 1)), EquivalentText)
	want(t, fbdVerdict(t, fbdBase, strings.Replace(fbdBase, `Operand="a"`, `Operand="A"`, 1)), EquivalentText)
	want(t, fbdVerdict(t, fbdBase, strings.Replace(fbdBase, `main`, `other`, 1)), EquivalentText)
}

// Two blocks swap places in the file: the order they execute in changed.
func TestFBDExecutionOrderIsCompared(t *testing.T) {
	two := func(a, b string) string {
		return `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="` + a + `"/><Block Type="ADD" ID="1" Operand="` + b + `"/></Sheet>`
	}
	want(t, fbdVerdict(t, two("x", "y"), two("y", "x")), Changed)
	want(t, fbdVerdict(t, two("x", "y"), two("x", "y")), Same)
}

// What the comparison does not know is never SAME.
func TestFBDUnknownPartsAreRefused(t *testing.T) {
	for name, mod := range map[string]string{
		"an element":      strings.Replace(fbdBase, `</Sheet>`, `<OCon ID="9" X="0" Y="0" Name="c"/></Sheet>`, 1),
		"an attribute":    strings.Replace(fbdBase, `Operand="ADD_01"`, `Operand="ADD_01" Mystery="1"`, 1),
		"a child":         strings.Replace(fbdBase, `<Block Type="ADD" ID="2" X="100" Y="10" Operand="ADD_01" VisiblePins="Source_A Source_B Dest" HideDesc="false"/>`, `<Block Type="ADD" ID="2" Operand="ADD_01"><Extra/></Block>`, 1),
		"a dangling wire": strings.Replace(fbdBase, `ToID="4"/>`, `ToID="77"/>`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			it := fbdVerdict(t, mod, mod)
			want(t, it, Refused)
		})
	}
}

// --- pieces: a project rendered task by task ---

func pieceDoc(tags, programs string) []byte {
	return sections{tags: tags, programs: programs}.xml()
}

func tagX(name string) string {
	return `<Tag Name="` + name + `" TagType="Base" DataType="DINT"><Data Format="Decorated"><DataValue DataType="DINT" Radix="Decimal" Value="0"/></Data></Tag>`
}

func rung(text string) string {
	return `<Routine Name="R" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text>` + text + `</Text></Rung></RLLContent></Routine>`
}

func routineIn(name, text string) string {
	return `<Routine Name="` + name + `" Type="RLL"><RLLContent><Rung Number="0" Type="N"><Text>` + text + `</Text></Rung></RLLContent></Routine>`
}

func prog2(routines string) string {
	return `<Program Name="P" MainRoutineName="R"><Tags/><Routines>` + routines + `</Routines></Program>`
}

// The upload has two routines and three controller tags; each piece carries
// only what its task uses.
func TestPiecesGuards(t *testing.T) {
	up := sections{
		tags:     tagX("A") + tagX("B") + tagX("Ghost"),
		programs: prog2(routineIn("R1", "XIC(A)OTE(B);") + routineIn("R2", "XIC(B)OTE(A);") + routineIn("Main", "JSR(R1,0);")),
	}.xml()
	pieces := []Piece{
		{XML: pieceDoc(tagX("A")+tagX("B"), prog2(routineIn("R1", "XIC(A)OTE(B);")))},
		{XML: pieceDoc(tagX("B"), prog2(routineIn("R2", "XIC(B)OTE(A);")))}, // lacks A: not one-sided, A is in the first
	}
	cause := "project-wide: more than one task"
	r, err := CompareRenders(up, pieces, Options{Partial: cause})
	if err != nil {
		t.Fatal(err)
	}
	// (1) an item missing from one piece is carried by the other.
	want(t, verdictOf(t, r, "tag", "A"), Same)
	want(t, verdictOf(t, r, "tag", "B"), Same)
	// ... and one no piece carries is REFUSED with the cause, not CHANGED.
	g := verdictOf(t, r, "tag", "Ghost")
	want(t, g, Refused)
	if !strings.Contains(strings.Join(g.Details, " "), "more than one task") {
		t.Fatalf("the cause is missing: %v", g.Details)
	}
	want(t, verdictOf(t, r, "routine", "P/Main"), Refused)
	want(t, verdictOf(t, r, "routine", "P/R1"), Same)
	want(t, verdictOf(t, r, "routine", "P/R2"), Same)
	// (2) tasks and scheduling are never built from the pieces, though
	// every piece carries a Task element.
	want(t, verdictOf(t, r, "task", "T"), Refused)
	want(t, verdictOf(t, r, "program", "P"), Refused)
	if r.ExitCode() != ExitRefused {
		t.Fatalf("exit %d, want 3", r.ExitCode())
	}
	// A routine that really changed in one piece is still CHANGED.
	pieces[1] = Piece{XML: pieceDoc(tagX("B"), prog2(routineIn("R2", "XIC(B)OTL(A);")))}
	r, _ = CompareRenders(up, pieces, Options{Partial: cause})
	want(t, verdictOf(t, r, "routine", "P/R2"), Changed)
	want(t, verdictOf(t, r, "routine", "P/R1"), Same)
	// A tag only a piece has is one-sided: CHANGED.
	pieces[1] = Piece{XML: pieceDoc(tagX("B")+tagX("Extra"), prog2(routineIn("R2", "XIC(B)OTE(A);")))}
	r, _ = CompareRenders(up, pieces, Options{Partial: cause})
	want(t, verdictOf(t, r, "tag", "Extra"), Changed)
}

// Two pieces that carry the same tag differently: nothing is claimed.
func TestPiecesThatDisagreeAreRefused(t *testing.T) {
	up := sections{tags: tagX("A")}.xml()
	other := strings.Replace(tagX("A"), `Value="0"`, `Value="5"`, 1)
	r, err := CompareRenders(up, []Piece{{XML: pieceDoc(tagX("A"), "")}, {XML: pieceDoc(other, "")}}, Options{Partial: "p"})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "tag", "A"), Refused)
}

// A split render (declarations and program as two documents) is one project.
func TestSplitPartsAreOneProject(t *testing.T) {
	up := sections{tags: tagX("A"), programs: prog2(routineIn("R", "XIC(A)OTE(A);"))}.xml()
	decls := pieceDoc(tagX("A"), prog2(routineIn("R", "NOP();"))) // the skeleton's placeholder
	// The program partial's controller tags are context: stubs, not values.
	program := pieceDoc(strings.Replace(tagX("A"), `Value="0"`, `Value="9"`, 1), prog2(routineIn("R", "XIC(A)OTE(A);")))
	r, err := CompareRenders(up, []Piece{{XML: program, Part: PartProgram}, {XML: decls, Part: PartDecls}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "tag", "A"), Same)
	want(t, verdictOf(t, r, "routine", "P/R"), Same)
	want(t, verdictOf(t, r, "task", "T"), Same)
	if r.ExitCode() != 0 {
		t.Fatalf("exit %d: %+v", r.ExitCode(), r.Items)
	}
}

// A tag's L5K data is the Decorated data in another spelling: an upload
// that has both reads the same as a render that has one.
func TestL5KDataBesideDecoratedIsRedundant(t *testing.T) {
	both := strings.Replace(tagX("A"), `</Data></Tag>`, `</Data><Data Format="L5K"><![CDATA[0]]></Data></Tag>`, 1)
	r := cmpXML(t, sections{tags: both}, sections{tags: tagX("A")})
	want(t, verdictOf(t, r, "tag", "A"), Same)
	// Alone, it is data like any other.
	l5k := func(v string) string {
		return `<Tag Name="A" TagType="Base" DataType="DINT"><Data Format="L5K"><![CDATA[` + v + `]]></Data></Tag>`
	}
	want(t, verdictOf(t, cmpXML(t, sections{tags: l5k("1")}, sections{tags: l5k("2")}), "tag", "A"), Changed)
}
