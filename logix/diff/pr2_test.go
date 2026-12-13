package diff

import (
	"regexp"
	"strconv"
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

// renumbered gives every element a new ID, as the writer does: the same
// routine, placed differently, so the identical-placement allowance is off.
func renumbered(body string) string {
	return regexp.MustCompile(`\b(From|To)?ID="(\d+)"`).ReplaceAllStringFunc(body, func(m string) string {
		i := strings.Index(m, `"`)
		n, _ := strconv.Atoi(m[i+1 : len(m)-1])
		return m[:i+1] + strconv.Itoa(n+50) + `"`
	})
}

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

// File order is not run order (Studio sorts on import): two blocks that no
// wire orders and that share no tag read the same either way round; the
// same two sharing a tag have an order no wire proves: REFUSED.
func TestFBDExecutionOrder(t *testing.T) {
	two := func(a, b string) string {
		return `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="` + a + `"/><Block Type="ADD" ID="1" Operand="` + b + `"/></Sheet>`
	}
	want(t, fbdVerdict(t, two("x", "y"), two("y", "x")), Same)
	want(t, fbdVerdict(t, two("x", "x"), renumbered(two("x", "x"))), Refused)
	// The same tied pair placed identically on both sides runs the same way.
	want(t, fbdVerdict(t, two("x", "x"), two("x", "x")), Same)
	// ...but not when X or Y differ for one of them.
	moved := strings.Replace(two("x", "x"), `ID="1"`, `ID="1" X="5"`, 1)
	want(t, fbdVerdict(t, two("x", "x"), moved), Refused)
	// A wire between them states the order: no refusal.
	wired := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="x"/><Block Type="ADD" ID="1" Operand="x"/><Wire FromID="0" FromParam="Dest" ToID="1" ToParam="Source_A"/></Sheet>`
	want(t, fbdVerdict(t, wired, wired), Same)
	// Through a shared tag read by one and written by the other.
	viaTag := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="p"/><ORef ID="2" Operand="t"/><Wire FromID="0" FromParam="Dest" ToID="2"/>` +
		`<Block Type="ADD" ID="1" Operand="q"/><IRef ID="3" Operand="t"/><Wire FromID="3" ToID="1" ToParam="Source_A"/></Sheet>`
	// An IRef is latched at the start of the routine, so a reader through an
	// IRef and a writer through an ORef run in either order to one effect.
	want(t, fbdVerdict(t, viaTag, renumbered(viaTag)), Same)
	// Reader as a wired block operand instead of an IRef: not latched.
	opReader := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="p"/><ORef ID="2" Operand="t"/><Wire FromID="0" FromParam="Dest" ToID="2"/>` +
		`<Block Type="ADD" ID="1" Operand="t"/></Sheet>`
	want(t, fbdVerdict(t, opReader, renumbered(opReader)), Refused)
	// The same with the reader listed first (pair order is by ID).
	opReader2 := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="q"/><IRef ID="3" Operand="t"/><Wire FromID="3" ToID="0" ToParam="Source_A"/><Block Type="ADD" ID="1" Operand="t"/></Sheet>`
	want(t, fbdVerdict(t, opReader2, renumbered(opReader2)), Refused)
	// Two writers of one tag.
	twoW := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="p"/><ORef ID="2" Operand="t"/><Wire FromID="0" FromParam="Dest" ToID="2"/>` +
		`<Block Type="ADD" ID="1" Operand="q"/><ORef ID="3" Operand="t"/><Wire FromID="1" FromParam="Dest" ToID="3"/></Sheet>`
	want(t, fbdVerdict(t, twoW, renumbered(twoW)), Refused)
	// A reader that is also wired as a writer of the same tag is not a pure reader.
	both := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="p"/><ORef ID="2" Operand="t"/><Wire FromID="0" FromParam="Dest" ToID="2"/>` +
		`<Block Type="ADD" ID="1" Operand="q"/><IRef ID="3" Operand="t"/><Wire FromID="3" ToID="1" ToParam="Source_A"/>` +
		`<ORef ID="4" Operand="t"/><Wire FromID="1" FromParam="Dest" ToID="4"/></Sheet>`
	want(t, fbdVerdict(t, both, renumbered(both)), Refused)
	// An instance listed before a block, in the other file order: not a difference.
	ab := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="p"/><AddOnInstruction Name="Pump" ID="1" Operand="q"/></Sheet>`
	ba := `<Sheet Number="1"><AddOnInstruction Name="Pump" ID="1" Operand="q"/><Block Type="ADD" ID="0" Operand="p"/></Sheet>`
	want(t, fbdVerdict(t, ab, ba), Same)
}

// A routine with two FBD bodies, or text inside a block, is not read whole.
func TestFBDHiddenBodiesAreRefused(t *testing.T) {
	two := progWith(`<Routine Name="R" Type="FBD"><FBDContent><Sheet Number="1"><IRef ID="0" Operand="a"/></Sheet></FBDContent><FBDContent><Sheet Number="1"><IRef ID="0" Operand="b"/></Sheet></FBDContent></Routine>`)
	want(t, verdictOf(t, cmpXML(t, sections{programs: two}, sections{programs: two}), "routine", "P/R"), Refused)
	txt := `<Sheet Number="1"><Block Type="ADD" ID="0" Operand="x">hidden</Block></Sheet>`
	want(t, fbdVerdict(t, txt, txt), Refused)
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

// --- review findings ---

// An Add-On Instruction instance's L5K carries what Decorated does not (its
// local members): identical Decorated with different L5K is never SAME.
func TestL5KIsNeverRedundantForAStructure(t *testing.T) {
	inst := func(l5k string) string {
		return `<Tag Name="dly" TagType="Base" DataType="Delay"><Data Format="L5K"><![CDATA[` + l5k + `]]></Data>` +
			`<Data Format="Decorated"><Structure DataType="Delay"><DataValueMember Name="Lim" DataType="DINT" Radix="Decimal" Value="7"/></Structure></Data></Tag>`
	}
	want(t, verdictOf(t, cmpXML(t, sections{tags: inst("[3,7,[0,5000,0]]")}, sections{tags: inst("[3,7,[0,9999,0]]")}), "tag", "dly"), Changed)
	want(t, verdictOf(t, cmpXML(t, sections{tags: inst("[3,7,[0,5000,0]]")}, sections{tags: inst("[3,7,[0,5000,0]]")}), "tag", "dly"), Same)
	// The STRING tail: bytes past LEN only in L5K.
	str := func(l5k string) string {
		return `<Tag Name="S" TagType="Base" DataType="STRING"><Data Format="L5K"><![CDATA[` + l5k + `]]></Data>` +
			`<Data Format="Decorated"><Structure DataType="STRING"><DataValueMember Name="LEN" DataType="DINT" Value="2"/><DataValueMember Name="DATA" DataType="STRING" Value="ab"/></Structure></Data></Tag>`
	}
	want(t, verdictOf(t, cmpXML(t, sections{tags: str("[2,'ab$00$00xx']")}, sections{tags: str("[2,'ab$00$00yy']")}), "tag", "S"), Changed)
	// Empty Decorated on both sides hides nothing.
	empty := func(l5k string) string {
		return `<Tag Name="E" TagType="Base" DataType="T"><Data Format="L5K"><![CDATA[` + l5k + `]]></Data><Data Format="Decorated"/></Tag>`
	}
	want(t, verdictOf(t, cmpXML(t, sections{tags: empty("[1]")}, sections{tags: empty("[2]")}), "tag", "E"), Changed)
	// L5K on one side only, the other's Decorated not covering it: REFUSED.
	bare := `<Tag Name="dly" TagType="Base" DataType="Delay"><Data Format="Decorated"><Structure DataType="Delay"><DataValueMember Name="Lim" DataType="DINT" Radix="Decimal" Value="7"/></Structure></Data></Tag>`
	r := cmpXML(t, sections{tags: inst("[3,7,[0,5000,0]]")}, sections{tags: bare})
	want(t, verdictOf(t, r, "tag", "dly"), Refused)
	if r.ExitCode() != ExitRefused {
		t.Fatalf("exit %d", r.ExitCode())
	}
}

// Items 5 and 6 and the documentation text reach the report through
// CompareRenders too (the CLI always uses it).
func TestRendersCarryTextAndBodyChecks(t *testing.T) {
	d := func(s string) string { return `<Description><![CDATA[` + s + `]]></Description>` }
	up := sections{tasks: taskWith(d("fast"))}.xml()
	pr := sections{tasks: taskWith("")}.xml()
	r, err := CompareRenders(up, []Piece{{XML: pr}}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "task", "T"), EquivalentText)
	r, _ = CompareRenders(pr, []Piece{{XML: up}}, Options{}) // the description on the project side only
	want(t, verdictOf(t, r, "task", "T"), EquivalentText)
	bad := progWith(`<Routine Name="R" Type="ST"><RLLContent><Rung Number="0" Type="N"><Text>XIC(a)OTE(b);</Text></Rung></RLLContent></Routine>`)
	r, _ = CompareRenders(sections{programs: bad}.xml(), []Piece{{XML: sections{programs: bad}.xml()}}, Options{})
	want(t, verdictOf(t, r, "routine", "P/R"), Refused)
	// The project side of a piece too.
	ok := progWith(`<Routine Name="R" Type="ST"><STContent><Line Number="0"><![CDATA[x := 1;]]></Line></STContent></Routine>`)
	r, _ = CompareRenders(sections{programs: ok}.xml(), []Piece{{XML: sections{programs: bad}.xml()}}, Options{})
	want(t, verdictOf(t, r, "routine", "P/R"), Refused)
}

// Two pieces that carry a routine with different code disagree, though the
// canonical XML leaves the code out.
func TestPiecesDisagreeOnCode(t *testing.T) {
	up := sections{programs: prog2(routineIn("R", "XIC(a)OTE(b);"))}.xml()
	a := Piece{XML: sections{programs: prog2(routineIn("R", "XIC(a)OTE(b);"))}.xml()}
	b := Piece{XML: sections{programs: prog2(routineIn("r", "XIC(a)OTL(b);"))}.xml()}
	r, err := CompareRenders(up, []Piece{a, b}, Options{Partial: "p"})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "routine", "P/R"), Refused)
}

// A routine partial (FBD) speaks for its routine only: its context tags
// are stubs, and declarations are REFUSED (Partial), never CHANGED.
func TestRoutinePartialCarriesOnlyItsRoutine(t *testing.T) {
	up := sections{tags: tagX("A"), programs: prog2(routineIn("R", "XIC(A)OTE(A);"))}.xml()
	stub := strings.Replace(tagX("A"), `Value="0"`, `Value="9"`, 1)
	piece := Piece{XML: pieceDoc(stub, prog2(routineIn("R", "XIC(A)OTE(A);"))), Part: PartRoutine}
	r, err := CompareRenders(up, []Piece{piece}, Options{Partial: "fbd offline"})
	if err != nil {
		t.Fatal(err)
	}
	want(t, verdictOf(t, r, "routine", "P/R"), Same)
	want(t, verdictOf(t, r, "tag", "A"), Refused)
}

// A radix is an attribute the project carries (@logix radix, the tag's
// logix: radix), so a lost or changed one is CHANGED, on a tag and on a UDT
// member; an unstated radix and the type's default are one.
func TestRadixDifferenceIsChanged(t *testing.T) {
	tag := func(radix string) string {
		return `<Tag Name="X" TagType="Base" DataType="DINT" ` + radix + `><Data Format="Decorated"><DataValue DataType="DINT" Value="5"/></Data></Tag>`
	}
	r := cmpXML(t, sections{tags: tag("")}, sections{tags: tag(`Radix="Decimal"`)})
	want(t, verdictOf(t, r, "tag", "X"), Same)
	r = cmpXML(t, sections{tags: tag(`Radix="Hex"`)}, sections{tags: tag(`Radix="Decimal"`)})
	want(t, verdictOf(t, r, "tag", "X"), Changed)
	if r.ExitCode() != 1 {
		t.Fatalf("exit %d", r.ExitCode())
	}
	udt := func(radix string) string {
		return `<DataType Name="U" Family="NoFamily" Class="User"><Members><Member Name="m" DataType="DINT" Dimension="0" Radix="` + radix + `" Hidden="false"/></Members></DataType>`
	}
	r = cmpXML(t, sections{udts: udt("Hex")}, sections{udts: udt("Decimal")})
	want(t, verdictOf(t, r, "udt-member", "U.m"), Changed)
}

// Shared-tag detection is by BASE tag: members, bits, indices stripped, and
// a tag an index reads counts. Each pair below has no wire between them and
// an order no one proves: REFUSED.
func TestFBDSharedTagByBase(t *testing.T) {
	blk := func(id, op string) string {
		return `<Block Type="ADD" ID="` + id + `" Operand="` + op + `"/>`
	}
	ref := func(kind, id, op string) string { return `<` + kind + ` ID="` + id + `" Operand="` + op + `"/>` }
	wireIn := `<Wire FromID="9" ToID="1" ToParam="Source_A"/>` // IRef 9 feeds block 1
	wireOut := `<Wire FromID="0" FromParam="Dest" ToID="8"/>`  // block 0 feeds ORef 8
	sheet := func(s string) string { return `<Sheet Number="1">` + s + `</Sheet>` }
	cases := map[string]string{
		"TONR t1 vs IRef t1.DN":  sheet(blk("0", "t1") + blk("1", "q") + ref("IRef", "9", "t1.DN") + wireIn),
		"a[0] vs a[i]":           sheet(blk("0", "a[0]") + blk("1", "a[i]")),
		"i vs a[i]":              sheet(blk("0", "i") + blk("1", "a[i]")),
		"InOut tagA.m vs ORef A": sheet(`<AddOnInstruction Name="P" ID="0" Operand="p"><InOutParameter Name="io" Argument="tagA.m"/></AddOnInstruction>` + blk("1", "q") + ref("ORef", "8", "tagA") + `<Wire FromID="1" FromParam="Dest" ToID="8"/>`),
		"unwired JSR vs block":   sheet(`<JSR ID="0" Routine="Other"/>` + blk("1", "x")),
		"tagless block vs JSR":   sheet(`<Block Type="ADD" ID="0" Operand=""/><JSR ID="1" Routine="Other"/>`),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) { want(t, fbdVerdict(t, body, renumbered(body)), Refused) })
	}
	// A member write against a whole-tag IRef read is a latched read.
	lat := sheet(blk("0", "p") + ref("ORef", "8", "t.x") + wireOut + blk("1", "q") + ref("IRef", "9", "t") + wireIn)
	want(t, fbdVerdict(t, lat, renumbered(lat)), Same)
	// Different base tags stay fine.
	ok := sheet(blk("0", "a[0]") + blk("1", "b[1]"))
	want(t, fbdVerdict(t, ok, ok), Same)
}

// A single DataValue covers the tag's L5K only when it has the tag's own
// type: a DINT tag whose DataValue says REAL hides nothing.
func TestL5KRedundantNeedsTheTagsOwnType(t *testing.T) {
	tag := func(dv, l5k string) string {
		return `<Tag Name="X" TagType="Base" DataType="DINT"><Data Format="L5K"><![CDATA[` + l5k + `]]></Data>` +
			`<Data Format="Decorated"><DataValue DataType="` + dv + `" Value="5"/></Data></Tag>`
	}
	want(t, verdictOf(t, cmpXML(t, sections{tags: tag("DINT", "5")}, sections{tags: tag("DINT", "05")}), "tag", "X"), Same)
	want(t, verdictOf(t, cmpXML(t, sections{tags: tag("REAL", "5")}, sections{tags: tag("REAL", "6")}), "tag", "X"), Changed)
}

// The latch rule (an IRef read against a write is order-independent) and the
// identical-graph allowance, each pinned by a case that goes red without it.
func TestFBDLatchAndIdenticalGraph(t *testing.T) {
	sheet := func(s string) string { return `<Sheet Number="1">` + s + `</Sheet>` }
	blk := func(id, op string) string {
		return `<Block Type="ADD" ID="` + id + `" X="1" Y="` + id + `" Operand="` + op + `"/>`
	}
	iref := func(id, op string) string { return `<IRef ID="` + id + `" Operand="` + op + `"/>` }
	oref := func(id, op string) string { return `<ORef ID="` + id + `" Operand="` + op + `"/>` }
	in := func(from, to string) string {
		return `<Wire FromID="` + from + `" ToID="` + to + `" ToParam="Source_A"/>`
	}
	out := func(from, to string) string {
		return `<Wire FromID="` + from + `" FromParam="Dest" ToID="` + to + `"/>`
	}

	// Reader (IRef) and writer (ORef), the reader at the lower and at the higher ID.
	lowReader := sheet(blk("0", "p") + iref("3", "t") + in("3", "0") + blk("1", "q") + oref("4", "t") + out("1", "4"))
	highReader := sheet(blk("0", "q") + oref("4", "t") + out("0", "4") + blk("1", "p") + iref("3", "t") + in("3", "1"))
	twoReaders := sheet(blk("0", "p") + iref("3", "t") + in("3", "0") + blk("1", "q") + iref("4", "t") + in("4", "1"))
	for name, body := range map[string]string{"reader low": lowReader, "reader high": highReader, "two readers": twoReaders} {
		t.Run(name, func(t *testing.T) { want(t, fbdVerdict(t, body, renumbered(body)), Same) })
	}
	// A block that both reads (IRef) and writes (ORef) the tag is not a pure
	// reader, against another writer of it.
	rw := sheet(blk("0", "p") + iref("3", "t") + in("3", "0") + oref("4", "t") + out("0", "4") + blk("1", "q") + oref("5", "t") + out("1", "5"))
	want(t, fbdVerdict(t, rw, renumbered(rw)), Refused)
	// The same tie inside an AOI's FBD logic is not latched: not measured there.
	aoi := func(body string) string {
		return `<AddOnInstructionDefinition Name="A" Revision="1.0"><Routines><Routine Name="Logic" Type="FBD"><FBDContent SheetSize="A4">` + body + `</FBDContent></Routine></Routines></AddOnInstructionDefinition>`
	}
	r := cmpXML(t, sections{aois: aoi(lowReader)}, sections{aois: aoi(renumbered(lowReader))})
	want(t, verdictOf(t, r, "routine", "AOI:A/Logic"), Refused)

	// Identical graph: a tied pair, the same on both sides, is not a difference...
	tie := sheet(blk("0", "x") + blk("1", "x"))
	want(t, fbdVerdict(t, tie, tie), Same)
	// ...but any change of ID, position, file order or wiring is.
	for name, mod := range map[string]string{
		"Y moved":     strings.Replace(tie, `Y="1" Operand="x"/></Sheet>`, `Y="9" Operand="x"/></Sheet>`, 1),
		"file order":  sheet(blk("1", "x") + blk("0", "x")),
		"other sheet": strings.Replace(tie, `Sheet Number="1"`, `Sheet Number="2"`, 1),
	} {
		t.Run(name, func(t *testing.T) { want(t, fbdVerdict(t, tie, mod), Refused) })
	}
	// Two same-key blocks with their wires swapped: same elements, same wires
	// by key, a different graph by ID.
	w1 := sheet(blk("0", "x") + blk("1", "x") + iref("3", "a") + oref("2", "o") + out("0", "2") + in("3", "1"))
	w2 := sheet(blk("0", "x") + blk("1", "x") + iref("3", "a") + oref("2", "o") + out("1", "2") + in("3", "0"))
	want(t, fbdVerdict(t, w1, w2), Refused)
	// An IRef moved: part of the graph.
	ir1 := sheet(blk("0", "x") + blk("1", "x") + `<IRef ID="3" X="1" Operand="a"/>` + in("3", "0"))
	ir2 := strings.Replace(ir1, `X="1" Operand="a"`, `X="7" Operand="a"`, 1)
	want(t, fbdVerdict(t, ir1, ir2), Refused)
}

// Wire and sheet file order are part of the identical graph.
func TestFBDIdenticalGraphKeepsWireAndSheetOrder(t *testing.T) {
	blk := func(id string) string { return `<Block Type="ADD" ID="` + id + `" X="1" Y="` + id + `" Operand="x"/>` }
	w1 := `<Wire FromID="0" FromParam="Dest" ToID="2" ToParam="Source_A"/>`
	w2 := `<Wire FromID="1" FromParam="Dest" ToID="3" ToParam="Source_A"/>`
	body := func(a, b string) string {
		return `<Sheet Number="1">` + blk("0") + blk("1") + blk("2") + blk("3") + a + b + `</Sheet>`
	}
	want(t, fbdVerdict(t, body(w1, w2), body(w1, w2)), Same)
	want(t, fbdVerdict(t, body(w1, w2), body(w2, w1)), Refused)
	s1 := `<Sheet Number="1">` + blk("0") + blk("1") + `</Sheet>`
	s2 := `<Sheet Number="2">` + blk("2") + blk("3") + `</Sheet>`
	want(t, fbdVerdict(t, s1+s2, s1+s2), Same)
	want(t, fbdVerdict(t, s1+s2, s2+s1), Refused)
}

// An FBD boolean backing tag's L5K is its Decorated members packed into two
// words (measured on Echo): with Studio's L5K on one side and Decorated only
// on the other, the same members are the same data.
func TestFBDBackingTagL5KIsItsDecoratedMembers(t *testing.T) {
	tag := func(l5k, in2, out string) string {
		d := ""
		if l5k != "" {
			d = `<Data Format="L5K"><![CDATA[` + l5k + `]]></Data>`
		}
		return `<Tag Name="X_1" TagType="Base" DataType="FBD_BOOLEAN_XOR">` + d +
			`<Data Format="Decorated"><Structure DataType="FBD_BOOLEAN_XOR">` +
			`<DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/><DataValueMember Name="In1" DataType="BOOL" Value="0"/>` +
			`<DataValueMember Name="In2" DataType="BOOL" Value="` + in2 + `"/><DataValueMember Name="EnableOut" DataType="BOOL" Value="1"/>` +
			`<DataValueMember Name="Out" DataType="BOOL" Value="` + out + `"/></Structure></Data></Tag>`
	}
	v := func(up, pr string) Verdict {
		return verdictOf(t, cmpXML(t, sections{tags: up}, sections{tags: pr}), "tag", "X_1").Verdict
	}
	good := "[1,1,5.60519386e-045]"
	if got := v(tag(good, "0", "0"), tag("", "0", "0")); got != Same {
		t.Errorf("L5K vs Decorated only: %v, want SAME", got)
	}
	if got := v(tag("", "0", "0"), tag(good, "0", "0")); got != Same {
		t.Errorf("Decorated only vs L5K: %v, want SAME", got)
	}
	if got := v(tag("[5,1,5.60519386e-045]", "1", "0"), tag("", "1", "0")); got != Same {
		t.Errorf("In2 set: %v, want SAME", got)
	}
	// An L5K that says something else than its Decorated is never redundant.
	if got := v(tag("[1,3,5.60519386e-045]", "0", "0"), tag("", "0", "0")); got != Refused {
		t.Errorf("L5K disagrees with Decorated: %v, want REFUSED", got)
	}
	if got := v(tag(good, "0", "0"), tag("", "1", "0")); got < Changed {
		t.Errorf("members differ: %v, want CHANGED or worse", got)
	}
	// A member the packing does not know is not covered.
	extra := strings.Replace(tag(good, "0", "0"), `</Structure>`, `<DataValueMember Name="Hidden" DataType="BOOL" Value="1"/></Structure>`, 1)
	if got := v(extra, tag("", "0", "0")); got < Changed {
		t.Errorf("extra member: %v, want CHANGED or worse", got)
	}
	// A third element that is not Studio's constant is not redundant.
	if got := v(tag("[1,1,0.0]", "0", "0"), tag("", "0", "0")); got != Refused {
		t.Errorf("odd third element: %v, want REFUSED", got)
	}
}

// An element that reads a tag through an IRef and writes it through an ORef
// (X := X + 1, the writer measured on Echo for #1871) against an unwired
// reader of the tag through an IRef is order-independent: the latch keeps
// both reads at the routine-start value and only one of them writes. A
// reader that is an Add-On Instruction's input pin is the same IRef. Any
// other use (an InOut argument, an operand) or a second writer stays
// REFUSED, and so does the shape inside Add-On Instruction logic.
func TestFBDLatchReadWriteAgainstReader(t *testing.T) {
	sheet := func(s string) string { return `<Sheet Number="1">` + s + `</Sheet>` }
	blk := func(id, op string) string {
		return `<Block Type="ADD" ID="` + id + `" X="1" Y="` + id + `" Operand="` + op + `"/>`
	}
	iref := func(id, op string) string { return `<IRef ID="` + id + `" Operand="` + op + `"/>` }
	oref := func(id, op string) string { return `<ORef ID="` + id + `" Operand="` + op + `"/>` }
	in := func(from, to, pin string) string {
		return `<Wire FromID="` + from + `" ToID="` + to + `" ToParam="` + pin + `"/>`
	}
	out := func(from, to string) string {
		return `<Wire FromID="` + from + `" FromParam="Dest" ToID="` + to + `"/>`
	}
	// Block 0 reads t (IRef 3) and writes it (ORef 4).
	rw := blk("0", "w") + iref("3", "t") + in("3", "0", "Source_A") + oref("4", "t") + out("0", "4")
	aoiCall := func(extra string) string {
		return `<AddOnInstruction Name="P" ID="1" X="1" Y="1" Operand="p" VisiblePins="Go">` + extra + `</AddOnInstruction>`
	}
	same := map[string]string{
		"block reader":         sheet(rw + blk("1", "r") + iref("5", "t") + in("5", "1", "Source_A")),
		"block reader first":   sheet(blk("1", "r") + iref("5", "t") + in("5", "1", "Source_A") + rw),
		"AOI input pin reader": sheet(rw + aoiCall("") + iref("5", "t") + in("5", "1", "Go")),
		"shared IRef":          sheet(rw + blk("1", "r") + in("3", "1", "Source_A")),
	}
	for name, body := range same {
		t.Run(name, func(t *testing.T) { want(t, fbdVerdict(t, body, renumbered(body)), Same) })
	}
	refused := map[string]string{
		"AOI InOut reader":    sheet(rw + aoiCall(`<InOutParameter Name="io" Argument="t"/>`)),
		"operand reader":      sheet(rw + blk("1", "t")),
		"two read-writers":    sheet(rw + blk("1", "r") + iref("5", "t") + in("5", "1", "Source_A") + oref("6", "t") + out("1", "6")),
		"read-writer, writer": sheet(rw + blk("1", "q") + oref("6", "t") + out("1", "6")),
	}
	for name, body := range refused {
		t.Run(name, func(t *testing.T) { want(t, fbdVerdict(t, body, renumbered(body)), Refused) })
	}
	aoi := func(body string) string {
		return `<AddOnInstructionDefinition Name="A" Revision="1.0"><Routines><Routine Name="Logic" Type="FBD"><FBDContent SheetSize="A4">` + body + `</FBDContent></Routine></Routines></AddOnInstructionDefinition>`
	}
	inAOI := same["block reader"]
	r := cmpXML(t, sections{aois: aoi(inAOI)}, sections{aois: aoi(renumbered(inAOI))})
	want(t, verdictOf(t, r, "routine", "AOI:A/Logic"), Refused)
}
