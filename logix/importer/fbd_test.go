package importer

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/fbd"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/st"
)

// testdata/fbd.L5X is synthetic: program Line, whose main routine is an
// FBD sheet of JSRs (a dispatcher), an FBD routine Logic with every
// element kind and every instruction the importer maps, a ladder
// routine, and an FBD routine nothing calls.
func fbdFixture(t *testing.T) []byte {
	t.Helper()
	doc, err := os.ReadFile("testdata/fbd.L5X")
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func loads(t *testing.T, p *Project) {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, raw := range p.Files {
		fsys[name] = &fstest.MapFile{Data: raw}
	}
	if _, err := project.Load(fsys, ""); err != nil {
		t.Fatalf("the imported project does not load: %v", err)
	}
}

func TestFBDRoutineImportsAsANetlist(t *testing.T) {
	p := mustImport(t, fbdFixture(t))
	src := string(p.Files["Line_Logic.fbd"])
	for _, want := range []string{
		"NETWORK 'Scale and compare'",
		// An AOI call; its output read as a pin.
		"LevelScale : Scaler(Raw := Level, RawMax := 27648.0, EUMax := 100.0)",
		"GT_01 = GT(LevelScale.Value, LevelHi)",
		"Alarm := GT_01",
		// FBD_MATH and FBD_COMPARE compute in REAL: integers converted
		// explicitly, and back where an integer tag takes the result.
		"MUL_01 = MUL(DINT_TO_REAL(Count), 2.5)",
		"Scaled := REAL_TO_DINT(MUL_01)",
		"EQ_01 = EQ(DINT_TO_REAL(Mode), REAL#3)",
		// An OCon: a wire, read by a later network.
		"HighLevel = GT_01",
		"BNOT_01 = NOT(HighLevel)",
		// The feedback wire: the one-shot's output read ahead of its call.
		"BAND_01 = AND(BNOT_01, Permit, OSRI_01.Q)",
		// TONR, Reset not wired: IEC's TON, PRE in ms as the PT literal.
		"StartDelay : TON(IN := BAND_01, PT := T#5S)",
		"OSRI_01 : R_TRIG(CLK := StartDelay.Q)",
		"Run := OSRI_01.Q",
		// SETD set-dominant SR; OutNot is the negated Q1.
		"SETD_01 : SR(S1 := Cmd, R := BOR_01)",
		"Line_Latched := SETD_01.Q1",
		"Line_NotLatched := NOT SETD_01.Q1",
		// RESD reset-dominant RS; the unwired Set is left out (the
		// instance keeps it, as the backing tag does).
		"RESD_01 : RS(R1 := Stop)",
		// An unwired In1 stored FALSE is kept (it disables the AND); the
		// other unwired inputs hold TRUE and change nothing.
		"BAND_02 = AND(FALSE, Permit)",
		"BXOR_01 = XOR(Cmd, Permit)",
		// TONR with Reset wired: the dialect's TONR; a DINT preset tag.
		"HoldTmr : TONR(IN := Permit, PT := TO_TIME(Count), Reset := Stop)",
		// Logix SEL(In1, In2, SelectorIn) is IEC SEL(G, IN0, IN1).
		"SEL_01 = SEL(Permit, Level, LevelHi)",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	for _, decl := range []string{"StartDelay : TON;", "OSRI_01    : R_TRIG;", "SETD_01    : SR;", "RESD_01    : RS;", "HoldTmr    : TONR;"} {
		if !strings.Contains(src, decl) {
			t.Errorf("missing declaration %q", decl)
		}
	}
	// Data-flow order, not export order: the export lists the AOI after
	// the Blocks (Studio's kind order), but GT reads its output, so the
	// call runs first; likewise the timer before the one-shot it feeds.
	for _, pair := range [][2]string{
		{"LevelScale : Scaler(Raw := Level, ", "GT_01 = GT("},
		{"StartDelay : TON(IN := ", "OSRI_01 : R_TRIG(CLK := "},
		{"OSRI_01 : R_TRIG(CLK := ", "Run := OSRI_01.Q"},
		// Free of each other, they run left to right, then top down —
		// not in the export's kind order (ORefs ahead of OCons).
		{"MUL_01 = MUL(", "Alarm := GT_01"},
		{"HighLevel = GT_01", "Scaled := REAL_TO_DINT(MUL_01)"},
	} {
		if strings.Index(src, pair[0]) > strings.Index(src, pair[1]) {
			t.Errorf("%q must come before %q", pair[0], pair[1])
		}
	}
	// A sheet with no Description is an untitled network.
	if !strings.Contains(src, "\n  NETWORK\n") {
		t.Errorf("sheet 2 should be an untitled NETWORK:\n%s", src)
	}
	// Function backing tags are wire names, never declarations.
	for _, fn := range []string{"GT_01 :", "BAND_01 :", "MUL_01 :"} {
		if strings.Contains(src, fn) {
			t.Errorf("%q: a function's backing tag was declared", fn)
		}
	}
	if !strings.Contains(string(p.Files["nautilus.yaml"]), "dialect: logix") {
		t.Errorf("a TONR with Reset needs the logix dialect")
	}
	loads(t, p)
}

func TestFBDDispatcherIsTheTaskOrder(t *testing.T) {
	p := mustImport(t, fbdFixture(t))
	if _, ok := p.Files["Line_Main.fbd"]; ok {
		t.Errorf("the dispatcher became a file")
	}
	m := string(p.Files["nautilus.yaml"])
	// The dispatcher calls Ladder, then Logic: the reverse of the
	// export's routine order.
	logic, ladder := strings.Index(m, "program: Line_Logic.fbd"), strings.Index(m, "program: Line_Ladder.ld")
	if logic < 0 || ladder < 0 || ladder > logic {
		t.Errorf("tasks should run Ladder then Logic, the dispatcher's order:\n%s", m)
	}
	if strings.Contains(m, "program: Line_Unused") {
		t.Errorf("a routine the dispatcher never calls is in a task:\n%s", m)
	}
	// The record says it is the program's routine all the same, and that
	// the main routine never calls it (target.logix.programs).
	if !strings.Contains(m, `- { name: Unused, file: "Line_Unused.fbd", unscheduled: true }`) {
		t.Errorf("the record should list the uncalled routine as unscheduled:\n%s", m)
	}
	if _, ok := p.Files["Line_Unused.fbd"]; !ok {
		t.Errorf("the uncalled routine should still be imported")
	}
	got := map[string]RoutineResult{}
	for _, r := range p.RoutineResults {
		got[r.Routine] = r
	}
	if r := got["Main"]; r.File != "" || r.Language != "fbd" || !r.Complete {
		t.Errorf("Main = %+v, want a complete dispatcher with no file", r)
	}
	if r := got["Logic"]; r.File != "Line_Logic.fbd" || r.Language != "fbd" || !r.Complete || len(r.Reasons) != 0 {
		t.Errorf("Logic = %+v", r)
	}
	if r := got["Ladder"]; r.Language != "ld" || !r.Complete {
		t.Errorf("Ladder = %+v", r)
	}
	if len(p.RoutineResults) != 4 {
		t.Errorf("%d routine results, want 4", len(p.RoutineResults))
	}
}

// The latch count: a read of a tag the routine writes earlier. In the
// fixture sheet 2 reads Alarm (through BNOT_02 into BOR_01, which two
// statements evaluate, and directly into AlarmSeen) and Cmd (into SETD
// and BXOR) after sheet 1 wrote them: five reads. The reads of tags
// no statement writes before them (Level, Permit …) do not count.
func TestFBDCountsTheReadsLogixLatches(t *testing.T) {
	p := mustImport(t, fbdFixture(t))
	for _, r := range p.RoutineResults {
		if r.Routine == "Logic" && r.LatchReads != 5 {
			t.Errorf("Logic latch reads = %d, want 5", r.LatchReads)
		}
		if r.Routine == "Unused" && r.LatchReads != 0 {
			t.Errorf("Unused latch reads = %d, want 0", r.LatchReads)
		}
	}
	// Moving the read of Alarm ahead of the sheet that writes it: the
	// read is then before the write in both, so it does not count.
	doc := strings.Replace(string(fbdFixture(t)), `<ORef ID="10" X="700" Y="100" Operand="Alarm" HideDesc="false"/>`, `<ORef ID="10" X="700" Y="100" Operand="Lamp" HideDesc="false"/>`, 1)
	p = mustImport(t, []byte(doc))
	for _, r := range p.RoutineResults {
		if r.Routine == "Logic" && r.LatchReads != 2 {
			t.Errorf("with Alarm no longer written: latch reads = %d, want 2 (Cmd only)", r.LatchReads)
		}
	}
}

// A function with one input wired and the rest holding the identity
// value still gets the two arguments IEC's OR takes.
func TestFBDFunctionKeepsTwoArguments(t *testing.T) {
	doc := strings.Replace(string(fbdFixture(t)), `<Wire FromID="81" FromParam="Out" ToID="75" ToParam="In2"/>`, ``, 1)
	p := mustImport(t, []byte(doc))
	if src := string(p.Files["Line_Logic.fbd"]); !strings.Contains(src, "BOR_01 = OR(Stop, FALSE)") {
		t.Errorf("want BOR_01 = OR(Stop, FALSE) in\n%s", src)
	}
	loads(t, p)
}

// A function pin no wire feeds reads its backing tag's stored value; with
// no backing tag in the export there is none to read, and the routine is
// refused rather than given a guess.
func TestFBDUnwiredPinWithNoStoredValueIsRefused(t *testing.T) {
	doc := strings.NewReplacer(
		`<Block Type="BXOR" ID="78" X="600" Y="660" Operand="BXOR_01"`, `<Block Type="BXOR" ID="78" X="600" Y="660" Operand="BXOR_09"`,
		`<Wire FromID="40" ToID="78" ToParam="In2"/>`, ``,
	).Replace(string(fbdFixture(t)))
	p := mustImport(t, []byte(doc))
	for _, r := range p.RoutineResults {
		if r.Routine == "Logic" && (r.Complete || len(r.Reasons) == 0 || !strings.Contains(r.Reasons[0], "pin In2 is not wired and the export stores no value")) {
			t.Errorf("Logic = %+v", r)
		}
	}
}

// Every shape with no nautilus form makes the routine incomplete, says
// why, and keeps the project loadable: the refused sheet is a comment.
func TestFBDRefusalsMakeTheRoutineIncomplete(t *testing.T) {
	base := string(fbdFixture(t))
	for _, c := range []struct {
		name, from, to, why string
	}{
		{"unknown instruction",
			`<Block Type="BXOR" ID="78"`, `<Block Type="PIDE" ID="78"`, "instruction PIDE has no nautilus form"},
		{"wired pin with no home",
			`<Wire FromID="72" FromParam="DN" ToID="73" ToParam="InputBit"/>`, `<Wire FromID="72" FromParam="TT" ToID="73" ToParam="InputBit"/>`, "pin TT of Block StartDelay has no nautilus form"},
		{"wired input with no home",
			`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="40" ToID="78" ToParam="EnableIn"/>`, "pin EnableIn has no nautilus form"},
		{"feedback from a function",
			`<FeedbackWire FromID="73" FromParam="OutputBit" ToID="71" ToParam="In3"/>`, `<FeedbackWire FromID="74" FromParam="Out" ToID="71" ToParam="In3"/>`, "a feedback wire from a function"},
		{"a loop with no feedback wire",
			`<FeedbackWire FromID="73"`, `<Wire FromID="73"`, "a loop of wires with no feedback wire"},
		{"two wires into one pin",
			`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="40" ToID="78" ToParam="In1"/>`, "two wires feed 78.In1"},
		{"a JSR among logic",
			`<TextBox ID="90" X="60" Y="900" Width="0"/>`, `<JSR ID="90" X="60" Y="900" Routine="Ladder"/>`, "a JSR to Ladder in a routine with logic"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(base, c.from) {
				t.Fatalf("fixture edit does not apply: %s", c.from)
			}
			p := mustImport(t, []byte(strings.Replace(base, c.from, c.to, 1)))
			var logic RoutineResult
			for _, r := range p.RoutineResults {
				if r.Routine == "Logic" {
					logic = r
				}
			}
			if logic.Complete {
				t.Fatalf("Logic is complete; want refused for %q", c.why)
			}
			if len(logic.Reasons) == 0 || !strings.Contains(logic.Reasons[0], c.why) {
				t.Errorf("reasons = %q, want one containing %q", logic.Reasons, c.why)
			}
			src := string(p.Files["Line_Logic.fbd"])
			if !strings.Contains(src, "// not imported (") {
				t.Errorf("the refused sheet is not marked:\n%s", src)
			}
			// Sheet 1 has nothing refused and is still carried.
			if !strings.Contains(src, "GT_01 = GT(LevelScale.Value, LevelHi)") {
				t.Errorf("sheet 1 was lost with sheet 2:\n%s", src)
			}
			loads(t, p)
		})
	}
}

// The local-only corpus check (NAUTILUS_L5X_CORPUS, as TestCorpus): every
// FBD routine in every export imports, and every imported project loads.
// It prints counts and refusal kinds only — the kinds are the constant
// formats refusals are written from, never a file, routine or tag name —
// because the corpus is client work.
func TestCorpusFBDImport(t *testing.T) {
	dir := os.Getenv("NAUTILUS_L5X_CORPUS")
	if dir == "" {
		t.Skip("set NAUTILUS_L5X_CORPUS to a directory of .L5X exports")
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal("cannot read the corpus directory")
	}
	var files, fbdRoutines, complete, dispatchers, latched, latchReads, loadFail int
	var mergedRoutines, mergedWires, unplaced, lostRoutines, lostTotal, keptTotal, uncounted int
	kinds := map[string]int{}
	for _, e := range ents {
		if !strings.EqualFold(filepath.Ext(e.Name()), ".L5X") {
			continue
		}
		f, err := l5x.ParseFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		p, err := Import(f, Options{})
		if err != nil {
			t.Errorf("file #%d: the import fails", files)
			continue
		}
		files++
		hasFBD := false
		lost, kept := lostBoxes(t, f, p)
		for _, r := range p.RoutineResults {
			if r.Language != "fbd" {
				continue
			}
			hasFBD = true
			if r.File == "" {
				dispatchers++
				continue
			}
			fbdRoutines++
			if r.Complete {
				complete++
			}
			for _, k := range r.kinds {
				kinds[k]++
			}
			if r.LatchReads > 0 {
				latched++
				latchReads += r.LatchReads
			}
			if r.LayoutMerged > 0 {
				mergedRoutines++
				mergedWires += r.LayoutMerged
			}
			// The ground truth: a Studio box drawn nowhere is kept (the
			// @own-boxes block) or counted (LayoutMerged).
			if n := lost[r.File]; n > 0 {
				lostRoutines++
				lostTotal += n
				keptTotal += kept[r.File]
				if n > kept[r.File] && r.LayoutMerged == 0 {
					uncounted++
				}
			}
			// A complete routine's variable chips all keep a Studio
			// position (a literal may be a stored pin value: no element).
			if m, err := fbd.Graph(string(p.Files[r.File])); err == nil && r.Complete {
				for _, n := range m.Nodes {
					if n.Kind == "input" && !n.Ghost && n.X == nil && strings.HasPrefix(n.ID, "v:") {
						unplaced++
					}
				}
			}
		}
		if hasFBD {
			fsys := fstest.MapFS{}
			for name, raw := range p.Files {
				fsys[name] = &fstest.MapFile{Data: raw}
			}
			if _, err := project.Load(fsys, ""); err != nil {
				loadFail++
			}
		}
	}
	t.Logf("%d files; %d FBD routines, %d complete; %d dispatchers; %d routines with %d latched reads; %d projects with FBD fail to load",
		files, fbdRoutines, complete, dispatchers, latched, latchReads, loadFail)
	t.Logf("%d routines with %d wires drawn on another element (LayoutMerged); %d variable chips in complete routines without a position",
		mergedRoutines, mergedWires, unplaced)
	t.Logf("ground truth: %d routines with %d Studio boxes drawn as no chip; %d kept in @own-boxes; %d routines losing one neither kept nor counted by LayoutMerged",
		lostRoutines, lostTotal, keptTotal, uncounted)
	if uncounted > 0 {
		t.Errorf("%d routine(s) lose a Studio box that neither @own-boxes keeps nor LayoutMerged counts", uncounted)
	}
	for k, n := range kinds {
		t.Logf("  refused %4d: %s", n, k)
	}
}

// edit applies string replacements to the fixture, failing when one does
// not apply (a fixture change would otherwise pass a test vacuously).
func edit(t *testing.T, doc string, pairs ...string) []byte {
	t.Helper()
	for i := 0; i+1 < len(pairs); i += 2 {
		if !strings.Contains(doc, pairs[i]) {
			t.Fatalf("fixture edit does not apply: %s", pairs[i])
		}
		doc = strings.Replace(doc, pairs[i], pairs[i+1], 1)
	}
	return []byte(doc)
}

func logicResult(p *Project) RoutineResult {
	for _, r := range p.RoutineResults {
		if r.Routine == "Logic" {
			return r
		}
	}
	return RoutineResult{}
}

// Fable review of #1651: shapes that were translated wrong are refused
// now, by name, with the project still loading.
func TestFBDReviewRefusals(t *testing.T) {
	base := string(fbdFixture(t))
	for _, c := range []struct {
		name  string
		edits []string
		why   string
	}{
		// BAND_01 is fed back through OSRI_01; a second reader after
		// OSRI_01 runs would see this scan's output in nautilus.
		{"feedback value read after its block runs", []string{`<Wire FromID="81" FromParam="Out" ToID="75" ToParam="In2"/>`, `<Wire FromID="71" FromParam="Out" ToID="75" ToParam="In2"/>`},
			"a value read through a feedback wire is used after the block it loops through runs"},
		// An identity pin is not guessed when the stored value is gone.
		{"function backing tag missing", []string{`Operand="BAND_02"`, `Operand="BAND_09"`},
			"BAND BAND_09: pin In1 is not wired and the export stores no value for it"},
		// Other logic writing an unwired pin's stored value.
		{"unwired pin written elsewhere", []string{`<![CDATA[XIC(Run)OTE(Lamp);]]>`, `<![CDATA[XIC(Run)OTE(BAND_02.In1);]]>`},
			"pin In1 is not wired, and other logic names BAND_02.In1"},
		// Other logic sharing an instance's backing tag.
		{"instance shared with other logic", []string{`<ORef ID="1" X="300" Y="100" Operand="Lamp" HideDesc="false"/>`, `<ORef ID="1" X="300" Y="100" Operand="StartDelay.PRE" HideDesc="false"/>`},
			"TONR StartDelay: other logic names its backing tag"},
		{"member backing tag", []string{`Operand="OSRI_01"`, `Operand="OSRI_01.Grp"`},
			"a backing tag that is a member or an array element"},
		// Re-check: a connector named for a tag the routine reads later
		// would shadow it (lang/fbd reads the name as the wire).
		{"connector named like a tag", []string{`<OCon ID="13" X="700" Y="160" Name="HighLevel"/>`, `<OCon ID="13" X="700" Y="160" Name="Stop"/>`,
			`<ICon ID="60" X="60" Y="100" Name="HighLevel"/>`, `<ICon ID="60" X="60" Y="100" Name="Stop"/>`},
			"Stop names both a block or connector and a tag"},
		// Other logic using an AOI instance the FBD routine calls.
		{"AOI instance named elsewhere", []string{`<![CDATA[XIC(Run)OTE(Lamp);]]>`, `<![CDATA[XIC(LevelScale.Fault)OTE(Lamp);]]>`},
			"Scaler LevelScale: other logic names the instance"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, edit(t, base, c.edits...))
			r := logicResult(p)
			if r.Complete || !strings.Contains(strings.Join(r.Reasons, "\n"), c.why) {
				t.Errorf("Logic = complete %v, reasons %q; want refused for %q", r.Complete, r.Reasons, c.why)
			}
			if !strings.Contains(string(p.Files["Line_Logic.fbd"]), "NOT deployable") {
				t.Errorf("an incomplete .fbd must say so in its header")
			}
			loads(t, p)
		})
	}
}

// An instance pin no wire feeds runs on its stored setting in Logix:
// the instance starts there, through IEC structured initialization.
func TestFBDStoredSettingsAreInitializers(t *testing.T) {
	base := string(fbdFixture(t))
	for _, c := range []struct {
		name  string
		edits []string
		decl  string
	}{
		{"AOI configuration", []string{`<Wire FromID="6" ToID="30" ToParam="RawMax"/>`, ``},
			"LevelScale : Scaler := (RawMax := 27648.0);"},
		{"TONR preset", []string{`<Wire FromID="41" ToID="72" ToParam="PRE"/>`, ``},
			"StartDelay : TON := (PT := T#5S);"},
		{"TONR stored Reset", []string{"Value=\"5000\"/>\n<DataValueMember Name=\"Reset\" DataType=\"BOOL\" Value=\"0\"/>", "Value=\"5000\"/>\n<DataValueMember Name=\"Reset\" DataType=\"BOOL\" Value=\"1\"/>"},
			"StartDelay : TONR := (Reset := TRUE);"},
		{"latch stored set", []string{"<DataValueMember Name=\"Out\" DataType=\"BOOL\" Value=\"0\"/>\n<DataValueMember Name=\"OutNot\" DataType=\"BOOL\" Value=\"1\"/>", "<DataValueMember Name=\"Out\" DataType=\"BOOL\" Value=\"1\"/>\n<DataValueMember Name=\"OutNot\" DataType=\"BOOL\" Value=\"0\"/>"},
			"SETD_01 : SR := (Q1 := TRUE);"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, edit(t, base, c.edits...))
			src := string(p.Files["Line_Logic.fbd"])
			flat := strings.Join(strings.Fields(src), " ")
			if r := logicResult(p); !r.Complete {
				t.Fatalf("reasons %q", r.Reasons)
			}
			if !strings.Contains(flat, c.decl) {
				t.Errorf("missing %q in\n%s", c.decl, src)
			}
			loads(t, p)
		})
	}
}

func TestInitLiteral(t *testing.T) {
	for _, c := range []struct {
		v        any
		typ, lit string
		zero, ok bool
	}{
		{true, "BOOL", "TRUE", false, true},
		{int64(0), "BOOL", "FALSE", true, true},
		{int64(5000), "TIME_MS", "T#5S", false, true},
		{int64(3), "REAL", "3.0", false, true},
		{2.5, "REAL", "2.5", false, true},
		{int64(7), "DINT", "7", false, true},
		{2.5, "DINT", "", false, false},
		{"abc", "STRING", "", false, false},
	} {
		lit, zero, ok := initLiteral(c.v, c.typ)
		if lit != c.lit || zero != c.zero || ok != c.ok {
			t.Errorf("initLiteral(%v, %s) = %q %v %v", c.v, c.typ, lit, zero, ok)
		}
	}
}

// A refused sheet defines nothing: sheet 1's connector is not read by
// sheet 2 (refused in turn), and the project still loads.
func TestFBDRefusedSheetLeaksNoConnector(t *testing.T) {
	// Refused at the ORef that runs after the OCon (same X, lower): the
	// connector was already met when the sheet was given up.
	p := mustImport(t, edit(t, string(fbdFixture(t)), `<ORef ID="12" X="700" Y="440" Operand="Cmd"`, `<ORef ID="12" X="700" Y="440" Operand="Nope"`))
	src := string(p.Files["Line_Logic.fbd"])
	if strings.Contains(src, "HighLevel =") || strings.Contains(src, "NOT(HighLevel)") {
		t.Errorf("the refused sheet's connector leaked:\n%s", src)
	}
	r := logicResult(p)
	if len(r.Reasons) != 2 || !strings.Contains(r.Reasons[1], "connector HighLevel is read before (or without) the sheet that writes it") {
		t.Errorf("reasons = %q", r.Reasons)
	}
	loads(t, p)
}

// A Description over lines (and with IEC string escapes in it) is one
// NETWORK title that still parses.
func TestFBDMultiLineDescriptionIsOneTitle(t *testing.T) {
	p := mustImport(t, edit(t, string(fbdFixture(t)), `<![CDATA[Scale and compare]]>`, "<![CDATA[Scale and\ncompare 'tank' $5]]>"))
	if src := string(p.Files["Line_Logic.fbd"]); !strings.Contains(src, "NETWORK 'Scale and compare $'tank$' $$5'") {
		t.Errorf("title not escaped onto one line:\n%s", src)
	}
	loads(t, p)
}

// A dispatcher calls each routine once, each one the program has; a main
// routine that calls one twice (or one that is not there) is not a task
// order, and its JSRs are refused like any JSR among logic.
func TestFBDDispatcherMustCallEachRoutineOnce(t *testing.T) {
	for name, jsr := range map[string]string{
		"twice":   `<JSR ID="2" X="100" Y="200" Routine="Ladder"/>`,
		"missing": `<JSR ID="2" X="100" Y="200" Routine="Nowhere"/>`,
	} {
		t.Run(name, func(t *testing.T) {
			p := mustImport(t, edit(t, string(fbdFixture(t)), `<JSR ID="2" X="100" Y="200" Routine="Logic"/>`, jsr))
			var main RoutineResult
			for _, r := range p.RoutineResults {
				if r.Routine == "Main" {
					main = r
				}
			}
			if main.File == "" || main.Complete {
				t.Errorf("Main = %+v, want an imported, incomplete routine", main)
			}
		})
	}
}

// Unwired JSRs run left to right (measured on Echo), whatever their
// export order: the task order follows X.
func TestFBDDispatchOrderIsLeftToRight(t *testing.T) {
	p := mustImport(t, edit(t, string(fbdFixture(t)),
		`<JSR ID="1" X="100" Y="100" Routine="Ladder"/>`, `<JSR ID="1" X="400" Y="100" Routine="Ladder"/>`))
	m := string(p.Files["nautilus.yaml"])
	if strings.Index(m, "Line_Logic.fbd") > strings.Index(m, "Line_Ladder.ld") {
		t.Errorf("Logic (X=100) should run before Ladder (X=400):\n%s", m)
	}
}

// fbdMini is miniL5X with its one routine an FBD routine of one sheet,
// and the program's own tags (backing tags with their data).
func fbdMini(tags []string, progTags, sheet string) []byte {
	doc := string(miniL5X(tags))
	doc = strings.Replace(doc, "<Tags/>", "<Tags>\n"+progTags+"</Tags>", 1)
	i := strings.Index(doc, `<Routine Name="MainRoutine" Type="RLL">`)
	j := strings.Index(doc, "</Routine>") + len("</Routine>")
	return []byte(doc[:i] + `<Routine Name="MainRoutine" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
` + sheet + `
</Sheet>
</FBDContent>
</Routine>` + doc[j:])
}

func backing(name, dt string, members ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<Tag Name=%q TagType=\"Base\" DataType=%q Constant=\"false\" ExternalAccess=\"Read/Write\">\n<Data Format=\"Decorated\">\n<Structure DataType=%q>\n", name, dt, dt)
	for _, m := range members {
		n, v, _ := strings.Cut(m, "=")
		typ := "BOOL"
		if _, err := strconv.Atoi(v); err == nil && v != "0" && v != "1" {
			typ = "DINT"
		}
		fmt.Fprintf(&b, "<DataValueMember Name=%q DataType=%q Value=%q/>\n", n, typ, v)
	}
	b.WriteString("</Structure>\n</Data>\n</Tag>\n")
	return b.String()
}

type scanHost struct {
	vals map[string]ir.Value
	now  int64
}

func (h *scanHost) ReadGlobal(name string) (ir.Value, error)  { return h.vals[name], nil }
func (h *scanHost) WriteGlobal(name string, v ir.Value) error { h.vals[name] = v; return nil }
func (h *scanHost) NowMs() int64                              { return h.now }

// The import computes what Logix computes, scan by scan: a feedback loop
// reads last scan's value (Out alternates), TONR times its stored preset
// (PRE not wired: the instance starts at it), SETD latches set-dominant.
// Expected values are Logix's, worked by hand from the instruction
// definitions and the Echo measurements (OSRI's first scan; IRef latching
// does not arise: no tag is written and read).
func TestFBDImportRunsLikeLogix(t *testing.T) {
	doc := fbdMini([]string{"Go:BOOL", "Stop:BOOL", "Out:BOOL", "Done:BOOL", "Held:BOOL"},
		backing("BXOR_01", "FBD_BOOLEAN_XOR", "EnableIn=1", "In1=0", "In2=0", "EnableOut=1", "Out=0")+
			backing("OSRI_01", "FBD_ONESHOT", "EnableIn=1", "InputBit=0", "EnableOut=1", "OutputBit=0")+
			backing("T1", "FBD_TIMER", "EnableIn=1", "TimerEnable=0", "PRE=50", "Reset=0", "EnableOut=1", "ACC=0", "DN=0")+
			backing("SETD_01", "DOMINANT_SET", "EnableIn=1", "Set=0", "Reset=0", "EnableOut=1", "Out=0", "OutNot=1"),
		`<IRef ID="0" X="20" Y="20" Operand="Go" HideDesc="false"/>
<IRef ID="2" X="20" Y="300" Operand="Stop" HideDesc="false"/>
<ORef ID="3" X="600" Y="20" Operand="Out" HideDesc="false"/>
<ORef ID="4" X="600" Y="200" Operand="Done" HideDesc="false"/>
<ORef ID="5" X="600" Y="300" Operand="Held" HideDesc="false"/>
<Block Type="BXOR" ID="6" X="200" Y="20" Operand="BXOR_01" VisiblePins="In1 In2 Out" HideDesc="false"/>
<Block Type="OSRI" ID="7" X="400" Y="20" Operand="OSRI_01" VisiblePins="InputBit OutputBit" HideDesc="false"/>
<Block Type="TONR" ID="8" X="400" Y="200" Operand="T1" VisiblePins="TimerEnable PRE DN" HideDesc="false"/>
<Block Type="SETD" ID="9" X="400" Y="300" Operand="SETD_01" VisiblePins="Set Reset Out" HideDesc="false"/>
<Wire FromID="0" ToID="6" ToParam="In1"/>
<Wire FromID="6" FromParam="Out" ToID="7" ToParam="InputBit"/>
<Wire FromID="7" FromParam="OutputBit" ToID="3"/>
<Wire FromID="0" ToID="8" ToParam="TimerEnable"/>
<Wire FromID="8" FromParam="DN" ToID="4"/>
<Wire FromID="0" ToID="9" ToParam="Set"/>
<Wire FromID="2" ToID="9" ToParam="Reset"/>
<Wire FromID="9" FromParam="Out" ToID="5"/>
<FeedbackWire FromID="7" FromParam="OutputBit" ToID="6" ToParam="In2"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Main.fbd"])
	if r := p.RoutineResults[0]; !r.Complete {
		t.Fatalf("not complete: %q\n%s", r.Reasons, src)
	}
	prog, err := fbd.Compile(src)
	if err != nil {
		t.Fatalf("compile: %v\n%s", err, src)
	}
	frame := ir.NewFrame(prog)
	h := &scanHost{vals: map[string]ir.Value{"Go": ir.BoolVal(false), "Stop": ir.BoolVal(true)}, now: 1000}
	// Go FALSE on the first scan (Logix's OSRI never fires on a first
	// scan, measured on Echo; R_TRIG would on a TRUE), then held TRUE, 20
	// ms a scan. Out: the XOR of Go and last scan's one-shot, one-shot:
	// FALSE, TRUE, FALSE, TRUE, FALSE. Done: 50 ms after the enable on
	// scan 1 (true on scan 4, 60 ms on). Held: Stop is held TRUE, so it
	// follows Set (SETD is set-dominant).
	wantOut := []bool{false, true, false, true, false}
	wantDone := []bool{false, false, false, false, true}
	wantHeld := []bool{false, true, true, true, true}
	for i := range wantOut {
		if err := ir.Run(prog, frame, h); err != nil {
			t.Fatalf("scan %d: %v", i, err)
		}
		if got := h.vals["Out"].B; got != wantOut[i] {
			t.Errorf("scan %d: Out = %v, want %v\n%s", i, got, wantOut[i], src)
		}
		if got := h.vals["Done"].B; got != wantDone[i] {
			t.Errorf("scan %d: Done = %v, want %v", i, got, wantDone[i])
		}
		if got := h.vals["Held"].B; got != wantHeld[i] {
			t.Errorf("scan %d: Held = %v, want %v (SETD is set-dominant)", i, got, wantHeld[i])
		}
		h.vals["Go"] = ir.BoolVal(true)
		h.now += 20
	}
}

// An Add-On Instruction whose Logic is FBD imports as an FBD
// FUNCTION_BLOCK, with a routine result of its own: incomplete when a
// sheet is refused, and its file says so.
func TestFBDAddOnInstructionBody(t *testing.T) {
	doc := string(fbdFixture(t))
	// The fixture's Prescan routine is not carried and marks the AOI NOT
	// deployable (aoi_scan_test.go); this test is about the FBD body alone.
	if k := strings.Index(doc, `<Routine Name="Prescan" Type="ST">`); k >= 0 {
		doc = doc[:k] + doc[k+strings.Index(doc[k:], "</Routine>")+len("</Routine>"):]
	}
	i := strings.Index(doc, `<Routine Name="Logic" Type="RLL">`)
	j := strings.Index(doc[i:], "</Routine>") + i + len("</Routine>")
	body := func(typ string) string {
		return `<Routine Name="Logic" Type="FBD">
<FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape">
<Sheet Number="1">
<IRef ID="0" X="20" Y="20" Operand="Raw" HideDesc="false"/>
<IRef ID="1" X="20" Y="60" Operand="EUMax" HideDesc="false"/>
<ORef ID="2" X="400" Y="20" Operand="Value" HideDesc="false"/>
<Block Type="` + typ + `" ID="3" X="200" Y="20" Operand="MUL_01" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="0" ToID="3" ToParam="SourceA"/>
<Wire FromID="1" ToID="3" ToParam="SourceB"/>
<Wire FromID="3" FromParam="Dest" ToID="2"/>
</Sheet>
</FBDContent>
</Routine>`
	}
	for _, c := range []struct {
		typ      string
		complete bool
	}{{"MUL", true}, {"PIDE", false}} {
		p := mustImport(t, []byte(doc[:i]+body(c.typ)+doc[j:]))
		var r RoutineResult
		for _, rr := range p.RoutineResults {
			if rr.Program == "AOI:Scaler" {
				r = rr
			}
		}
		if r.File != "lib/Scaler.fbd" || r.Complete != c.complete {
			t.Errorf("%s: AOI result = %+v", c.typ, r)
		}
		src := string(p.Files["lib/Scaler.fbd"])
		if c.complete && !strings.Contains(src, "Value := MUL_01") {
			t.Errorf("AOI body:\n%s", src)
		}
		if !c.complete && !strings.Contains(src, "NOT deployable") {
			t.Errorf("an incomplete AOI body must say so:\n%s", src)
		}
	}
}

// A connector read on its own sheet (Logix allows one there too).
func TestFBDConnectorOnItsOwnSheet(t *testing.T) {
	doc := fbdMini([]string{"Go:BOOL", "Out:BOOL"}, "", `<IRef ID="0" X="20" Y="20" Operand="Go" HideDesc="false"/>
<ORef ID="1" X="400" Y="20" Operand="Out" HideDesc="false"/>
<ICon ID="2" X="300" Y="20" Name="Link"/>
<OCon ID="3" X="100" Y="20" Name="Link"/>
<Wire FromID="0" ToID="3"/>
<Wire FromID="2" ToID="1"/>`)
	p := mustImport(t, doc)
	if r := p.RoutineResults[0]; !r.Complete {
		t.Fatalf("reasons %q", r.Reasons)
	}
	if src := string(p.Files["Main.fbd"]); !strings.Contains(src, "Link = Go") || !strings.Contains(src, "Out := Link") {
		t.Errorf("connector:\n%s", src)
	}
}

// Latch counting is conservative where it cannot tell: an element at a
// computed index may be the one written, and a tag an AOI's InOut is
// bound to is written by the call.
func TestFBDLatchCountsIndexesAndInOuts(t *testing.T) {
	doc := fbdMini([]string{"Arr:DINT[4]", "Idx:DINT", "Out:DINT"}, "", `<IRef ID="0" X="20" Y="20" Operand="7" HideDesc="false"/>
<IRef ID="1" X="150" Y="100" Operand="Arr[Idx]" HideDesc="false"/>
<ORef ID="2" X="100" Y="20" Operand="Arr[2]" HideDesc="false"/>
<ORef ID="3" X="300" Y="100" Operand="Out" HideDesc="false"/>
<Wire FromID="0" ToID="2"/>
<Wire FromID="1" ToID="3"/>`)
	p := mustImport(t, doc)
	if r := p.RoutineResults[0]; !r.Complete || r.LatchReads != 1 {
		t.Errorf("Arr[Idx] after Arr[2]: %+v", r)
	}

	// The fixture's Scaler gains an InOut bound to Level, which sheet 2
	// reads after the call: one more latched read than the fixture's 5.
	inout := edit(t, string(fbdFixture(t)),
		`<Parameter Name="Value" TagType="Base" DataType="REAL" Usage="Output"`,
		`<Parameter Name="Acc" TagType="Base" DataType="REAL" Usage="InOut" Radix="Float" Required="true" Visible="true" ExternalAccess="Read/Write"/>
<Parameter Name="Value" TagType="Base" DataType="REAL" Usage="Output"`,
		`<Wire FromID="0" ToID="30" ToParam="Raw"/>`,
		`<Wire FromID="0" ToID="30" ToParam="Raw"/>
<Wire FromID="0" ToID="30" ToParam="Acc"/>`)
	p = mustImport(t, inout)
	if r := logicResult(p); !r.Complete || r.LatchReads != 6 {
		t.Errorf("with the InOut: %+v", r)
	}
}

// A connector named for a tag the routine reads further right is refused
// whatever the order: run as written, the tag's read would see the wire.
func TestFBDConnectorNeverShadowsATag(t *testing.T) {
	doc := fbdMini([]string{"Go:BOOL", "Stop:BOOL", "Out:BOOL"}, "", `<IRef ID="0" X="20" Y="20" Operand="Go" HideDesc="false"/>
<IRef ID="3" X="300" Y="20" Operand="Stop" HideDesc="false"/>
<ORef ID="1" X="900" Y="20" Operand="Out" HideDesc="false"/>
<OCon ID="6" X="100" Y="20" Name="Stop"/>
<Wire FromID="0" ToID="6"/>
<Wire FromID="3" ToID="1"/>`)
	p := mustImport(t, doc)
	if r := p.RoutineResults[0]; r.Complete {
		t.Errorf("complete; the connector Stop shadows the tag Stop:\n%s", p.Files["Main.fbd"])
	}
}

// The import keeps Studio's drawing: a relative @layout block puts every
// element at its sheet's coordinates (lang/fbd), the editor shows the
// sheets as Studio draws them, and the writer reads them back. A block
// the netlist draws as no box (BNOT, an inline NOT) and a connector keep
// their positions too, under their wire's id.
func TestFBDImportKeepsStudioLayout(t *testing.T) {
	p := mustImport(t, fbdFixture(t))
	src := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(src, "(* @layout relative\n") {
		t.Fatalf("no relative layout block:\n%s", src)
	}
	for _, want := range []string{
		"f:LevelScale 220,80", "b:w.GT_01 420,100", "c:Alarm 700,100", "f:StartDelay 520,100",
		"b:w.BNOT_01 200,100", "b:w.HighLevel 700,160", "c:Line_Latched 900,400",
	} {
		if !strings.Contains(src, "    "+want+"\n") {
			t.Errorf("missing layout entry %q", want)
		}
	}
	m, err := fbd.Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	if !m.LayoutRelative {
		t.Errorf("the model is not relative")
	}
	// Chips: each read sits where its IRef/ICon is on its own sheet.
	at := map[string][2]int{}
	for _, n := range m.Nodes {
		if n.Kind == "input" && n.X != nil {
			at[fmt.Sprintf("%d %s", n.Net, n.Label)] = [2]int{*n.X, *n.Y}
		}
	}
	for chip, xy := range map[string][2]int{
		"1 LevelHi": {60, 200}, "1 2.5": {60, 360}, "2 HighLevel": {60, 100},
		"2 Permit": {60, 200}, "2 Level": {60, 800}, "1 Level": {60, 100},
	} {
		if at[chip] != xy {
			t.Errorf("chip %q at %v, want %v", chip, at[chip], xy)
		}
	}
	// Two IRefs of one tag on a sheet are two chips, each at its own
	// position.
	p = mustImport(t, edit(t, string(fbdFixture(t)), `<IRef ID="5" X="60" Y="500" Operand="3"`, `<IRef ID="5" X="60" Y="500" Operand="LevelHi"`))
	m, err = fbd.Graph(string(p.Files["Line_Logic.fbd"]))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[[2]int]bool{}
	for _, n := range m.Nodes {
		if n.Kind == "input" && n.Net == 1 && n.Label == "LevelHi" && n.X != nil {
			seen[[2]int{*n.X, *n.Y}] = true
		}
	}
	if !seen[[2]int{60, 200}] || !seen[[2]int{60, 500}] {
		t.Errorf("two LevelHi IRefs should keep two positions, got %v", seen)
	}
	// A refused sheet draws nothing.
	p = mustImport(t, edit(t, string(fbdFixture(t)), `<Block Type="BXOR" ID="78"`, `<Block Type="PIDE" ID="78"`))
	if src := string(p.Files["Line_Logic.fbd"]); strings.Contains(src, "f:StartDelay ") || !strings.Contains(src, "f:LevelScale 220,80") {
		t.Errorf("a refused sheet's elements should have no layout entries, the carried sheet's should:\n%s", src)
	}
}

// routineResult is the Line program's Logic routine's result.
func lineLogic(t *testing.T, p *Project) RoutineResult {
	t.Helper()
	for _, r := range p.RoutineResults {
		if r.File == "Line_Logic.fbd" {
			return r
		}
	}
	t.Fatal("no result for Line_Logic.fbd")
	return RoutineResult{}
}

// chipsAt is every chip of label on network net, by position.
func chipsAt(t *testing.T, src string, net int, label string) map[[2]int]int {
	t.Helper()
	m, err := fbd.Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	at := map[[2]int]int{}
	for _, n := range m.Nodes {
		if n.Kind == "input" && n.Net == net && n.Label == label {
			xy := [2]int{-1, -1}
			if n.X != nil {
				xy = [2]int{*n.X, *n.Y}
			}
			at[xy]++
		}
	}
	return at
}

// One IRef read by two networks is two chips at its one position (the
// writer writes chips of one tag at one place as one IRef), and nothing
// is reported lost.
func TestFBDLayoutFanOutKeepsOnePosition(t *testing.T) {
	p := mustImport(t, fbdFixture(t))
	src := string(p.Files["Line_Logic.fbd"])
	// IRef 40 (Permit) feeds BAND_01, BAND_02 and BXOR_01: three networks.
	at := chipsAt(t, src, 2, "Permit")
	if len(at) != 1 || at[[2]int{60, 200}] < 2 {
		t.Errorf("Permit chips by position %v, want two or more, all at 60,200", at)
	}
	if r := lineLogic(t, p); r.LayoutMerged != 0 {
		t.Errorf("LayoutMerged = %d on a routine whose every element has its chip", r.LayoutMerged)
	}
	if strings.Contains(src, "@logix-merged") {
		t.Errorf("a @logix-merged line on a routine with nothing merged:\n%s", src)
	}
	for _, n := range p.Notes {
		if n.Reason == "layout-merged" {
			t.Errorf("unexpected note %s", n)
		}
	}
}

// Two IRefs of one tag read in one network are one chip (one box per tag
// per network): the first read's position wins, and the other read keeps
// its own box in the file's (* @own-boxes *) block, keyed by the place it
// is read at (BXOR_01's second argument), so nothing is lost and nothing
// refuses.
func TestFBDLayoutKeepsAMergedIRefsOwnBox(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`+"\n"+`<IRef ID="48" X="60" Y="900" Operand="Permit" HideDesc="false"/>`,
		`<Wire FromID="43" ToID="78" ToParam="In1"/>`, `<Wire FromID="48" ToID="78" ToParam="In1"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(src, "BXOR_01 = XOR(Permit, Permit)") {
		t.Fatalf("the fixture edit did not read Permit twice into BXOR:\n%s", src)
	}
	at := chipsAt(t, src, 2, "Permit")
	if at[[2]int{60, 900}] != 1 || at[[2]int{60, 200}] < 2 {
		t.Errorf("Permit chips by position %v: want BXOR's at 60,900 (In1, the first read), the others at 60,200", at)
	}
	mustKeepOwnBoxes(t, p, src, map[string][2]int{"r:w.BXOR_01.1": {60, 200}})
	mustAgreeWithTheDrawing(t, doc, p)
}

// mustKeepOwnBoxes: the routine keeps exactly these own boxes, and loses
// nothing (LayoutMerged 0, no layout-merged note, no @logix-merged line).
func mustKeepOwnBoxes(t *testing.T, p *Project, src string, want map[string][2]int) {
	t.Helper()
	m, err := fbd.Graph(src)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(m.OwnBoxes) != fmt.Sprint(want) {
		t.Errorf("own boxes %v, want %v:\n%s", m.OwnBoxes, want, src)
	}
	if r := lineLogic(t, p); r.LayoutMerged != 0 || strings.Contains(src, "@logix-merged") {
		t.Errorf("LayoutMerged = %d, want 0 and no @logix-merged line:\n%s", r.LayoutMerged, src)
	}
	for _, n := range p.Notes {
		if n.Reason == "layout-merged" {
			t.Errorf("layout-merged note %q", n.String())
		}
	}
}

// Two ORefs of one tag are one coil: the first keeps its position, the
// second is reported, never written over it silently.
func TestFBDLayoutReportsAMergedORef(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)), `<ORef ID="59" X="900" Y="600" Operand="AlarmSeen"`, `<ORef ID="59" X="900" Y="600" Operand="Either"`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if strings.Count(src, "Either := ") != 2 {
		t.Fatalf("the fixture edit did not write Either twice:\n%s", src)
	}
	r := lineLogic(t, p)
	if r.LayoutMerged != 1 {
		t.Errorf("LayoutMerged = %d, want 1", r.LayoutMerged)
	}
	// The program tag is promoted (Line_Either). ORef 59 runs first
	// (data-flow order, then X, then Y), so its position wins.
	if !strings.Contains(src, "    c:Line_Either 900,600\n") || strings.Contains(src, "c:Line_Either 900,620") {
		t.Errorf("c:Line_Either should keep the first ORef's position (900,600) only:\n%s", src)
	}
	// The loss is on disk too, for a write-back that runs against the
	// files later: a writer-owned line the file still parses with, which
	// no layout edit touches.
	markerLine := 0
	for i, l := range strings.Split(src, "\n") {
		if strings.HasPrefix(l, "(* @logix-merged 1: ORef ") && strings.HasSuffix(l, "*)") {
			markerLine = i + 1
		}
	}
	if markerLine == 0 {
		t.Fatalf("no @logix-merged line for the second ORef:\n%s", src)
	}
	x, y := 10, 10
	for _, op := range []fbd.EditOp{
		{Type: "setLayout", Node: "c:Line_Differ", X: &x, Y: &y},
		{Type: "clearLayout", Node: "f:StartDelay"},
		{Type: "clearLayout"},
	} {
		edits, err := fbd.ApplyEdit(src, op)
		if err != nil {
			t.Fatalf("%s: %v", op.Type, err)
		}
		for _, e := range edits {
			if e.Line <= markerLine && markerLine <= e.EndLine {
				t.Errorf("%s %s edits lines %d-%d, over the @logix-merged line %d", op.Type, op.Node, e.Line, e.EndLine, markerLine)
			}
		}
	}
}

// A refused sheet draws nothing, and the sheet after it still finds its
// chips: network numbers count the refused sheet too.
func TestFBDLayoutAfterARefusedSheet(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<Block Type="EQ" ID="22"`, `<Block Type="PIDE" ID="22"`,
		// Sheet 1's connector is not carried, so sheet 2 reads a tag there.
		`<ICon ID="60" X="60" Y="100" Name="HighLevel"/>`, `<IRef ID="60" X="60" Y="100" Operand="Stop" HideDesc="false"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if strings.Contains(src, "f:LevelScale ") {
		t.Errorf("the refused sheet has layout entries:\n%s", src)
	}
	for _, c := range []struct {
		label string
		xy    [2]int
	}{{"Permit", [2]int{60, 200}}, {"Level", [2]int{60, 800}}, {"Stop", [2]int{60, 100}}, {"Cmd", [2]int{60, 500}}} {
		at := chipsAt(t, src, 2, c.label)
		if at[c.xy] == 0 {
			t.Errorf("sheet 2 chip %s at %v, want %v", c.label, at, c.xy)
		}
	}
}

// A conversion inside a conversion sits left of the one it feeds, each a
// step further, whatever order the model lists them in.
func TestFBDLayoutNestedInlineConversion(t *testing.T) {
	el := &l5x.FBDElement{Kind: "Block", X: 400, Y: 100}
	src := "PROGRAM P\nVAR_EXTERNAL\n  C : SINT;\n  Out : REAL;\nEND_VAR\nFBD\n  NETWORK\n  MUL_01 = MUL(DINT_TO_REAL(SINT_TO_DINT(C)), 2.5)\nEND_FBD\nEND_PROGRAM\n"
	fl := &fbdLowering{nets: []fbdNet{{stmts: []fbdStmt{{text: "MUL_01 = MUL(DINT_TO_REAL(SINT_TO_DINT(C)), 2.5)", id: "b:w.MUL_01", el: el, line: 8}}}}, chips: map[int][]*chipUse{}, own: map[string][2]int{}}
	block := fl.layoutBlock(src)
	for _, want := range []string{"b:w.MUL_01 400,100", "b:w.MUL_01.0 270,100", "b:w.MUL_01.0.0 140,100"} {
		if !strings.Contains(block, "    "+want+"\n") {
			t.Errorf("missing %q in\n%s", want, block)
		}
	}
}

// lostBoxes is the ground truth for LayoutMerged, by routine file: the
// Studio IRef/ICon elements of the export's carried sheets that no chip
// of the imported file is drawn at (same network, same position). It
// reads the export and the drawing only, none of layoutBlock's matching,
// so it cannot drift with it. kept counts the lost ones the file's
// (* @own-boxes *) block lists at their position, for the writer to draw
// again (the writer's round trip proves it does).
func lostBoxes(t *testing.T, f *l5x.File, p *Project) (lost, kept map[string]int) {
	t.Helper()
	routines := map[string]*l5x.Routine{}
	for _, pr := range f.Controller.Programs {
		for _, r := range pr.Routines {
			routines[pr.Name+"/"+r.Name] = r
		}
	}
	out, kept := map[string]int{}, map[string]int{}
	for _, r := range p.RoutineResults {
		rt := routines[r.Program+"/"+r.Routine]
		if r.Language != "fbd" || r.File == "" || rt == nil {
			continue
		}
		body, err := l5x.ParseFBD(rt)
		if err != nil {
			continue
		}
		src := string(p.Files[r.File])
		m, err := fbd.Graph(src)
		if err != nil {
			t.Errorf("%s does not draw: %v", r.File, err)
			continue
		}
		at := map[string]bool{}
		for _, n := range m.Nodes {
			if n.Kind == "input" && n.X != nil {
				at[fmt.Sprintf("%d/%d,%d", n.Net, *n.X, *n.Y)] = true
			}
		}
		own := map[[2]int]bool{}
		for _, xy := range m.OwnBoxes {
			own[xy] = true
		}
		// A refused sheet is a comment: its boxes are the refusal's to report.
		refused := map[int]bool{}
		for _, why := range r.Reasons {
			var n int
			if _, err := fmt.Sscanf(why, "sheet %d:", &n); err == nil {
				refused[n] = true
			}
		}
		for si, sh := range body.Sheets {
			if refused[sh.Number] {
				continue
			}
			for _, el := range sh.Elements {
				if (el.Kind == "IRef" || el.Kind == "ICon") && !at[fmt.Sprintf("%d/%d,%d", si+1, el.X, el.Y)] {
					out[r.File]++
					if own[[2]int{el.X, el.Y}] {
						kept[r.File]++
					}
				}
			}
		}
	}
	return out, kept
}

// mustAgreeWithTheDrawing fails when a routine loses a Studio box that
// neither its (* @own-boxes *) block keeps nor LayoutMerged counts. (LayoutMerged is stricter than the boxes:
// it also counts a wire moved onto another box of the same tag while its
// own box still stands elsewhere, which the boxes cannot see.)
func mustAgreeWithTheDrawing(t *testing.T, doc []byte, p *Project) {
	t.Helper()
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	lost, kept := lostBoxes(t, f, p)
	for _, r := range p.RoutineResults {
		if r.Language != "fbd" || r.File == "" {
			continue
		}
		if lost[r.File] > kept[r.File] && r.LayoutMerged == 0 {
			t.Errorf("%s: %d Studio box(es) drawn nowhere, %d kept, LayoutMerged %d", r.File, lost[r.File], kept[r.File], r.LayoutMerged)
		}
	}
}

// Two IRefs of one tag, each read only by one call (XOR(Cmd, Cmd)): the
// second's only wire is drawn on the first, so it takes no chip at all.
// It is kept once, by the place it is read at (BXOR_01's second
// argument), not again as a box with no chip.
func TestFBDLayoutKeepsAMergedIRefOnce(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`+"\n"+`<IRef ID="48" X="60" Y="900" Operand="Cmd" HideDesc="false"/>`,
		`<Wire FromID="43" ToID="76" ToParam="Set"/>`, `<Wire FromID="40" ToID="76" ToParam="Set"/>`,
		`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="48" ToID="78" ToParam="In2"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(src, "BXOR_01 = XOR(Cmd, Cmd)") {
		t.Fatalf("the fixture edit did not read Cmd twice into BXOR:\n%s", src)
	}
	if at := chipsAt(t, src, 2, "Cmd"); len(at) != 1 {
		t.Fatalf("Cmd chips by position %v, want one position (one chip for both reads):\n%s", at, src)
	}
	mustKeepOwnBoxes(t, p, src, map[string][2]int{"r:w.BXOR_01.1": {60, 900}})
	mustAgreeWithTheDrawing(t, doc, p)
}

// A read of a tag the same network writes is drawn on the coil's
// feedback wire (lang/fbd), not as a chip: its IRef keeps its box in the
// (* @own-boxes *) block, by the pin it is read at (SETD_01.S1).
func TestFBDLayoutKeepsAReadDrawnOnItsCoil(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`+"\n"+`<IRef ID="48" X="60" Y="900" Operand="Latched" HideDesc="false"/>`,
		`<Wire FromID="43" ToID="76" ToParam="Set"/>`, `<Wire FromID="48" ToID="76" ToParam="Set"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(src, "SETD_01 : SR(S1 := Line_Latched") {
		t.Fatalf("the fixture edit did not read Latched into SETD's Set:\n%s", src)
	}
	mustKeepOwnBoxes(t, p, src, map[string][2]int{"r:f.SETD_01.S1": {60, 900}})
	mustAgreeWithTheDrawing(t, doc, p)
}

// One IRef of a tag the network writes, read by two calls: BXOR's read
// is its chip, and SETD's is drawn on the coil's wire. The IRef has a chip,
// but SETD's read still keeps the box (the same one, at 60,900).
func TestFBDLayoutKeepsACoilReadOfAFannedOutIRef(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`+"\n"+`<IRef ID="48" X="60" Y="900" Operand="Latched" HideDesc="false"/>`,
		`<Wire FromID="43" ToID="76" ToParam="Set"/>`, `<Wire FromID="48" ToID="76" ToParam="Set"/>`,
		`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="48" ToID="78" ToParam="In2"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(src, "BXOR_01 = XOR(Cmd, Line_Latched)") || !strings.Contains(src, "    v:Line_Latched 60,900\n") {
		t.Fatalf("the fixture edit did not give BXOR's read of Latched a chip at 60,900:\n%s", src)
	}
	mustKeepOwnBoxes(t, p, src, map[string][2]int{"r:f.SETD_01.S1": {60, 900}})
}

// Two literal IRefs of 1 into one call's BOOL pins are both TRUE as
// given (XOR(TRUE, TRUE)): the second keeps its box by its place, found
// by the label as given, not as Studio wrote it.
func TestFBDLayoutKeepsAConvertedLiteralsOwnBox(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`+"\n"+`<IRef ID="48" X="60" Y="900" Operand="1" HideDesc="false"/>`+"\n"+`<IRef ID="49" X="60" Y="940" Operand="1" HideDesc="false"/>`,
		`<Wire FromID="43" ToID="78" ToParam="In1"/>`, `<Wire FromID="48" ToID="78" ToParam="In1"/>`,
		`<Wire FromID="40" ToID="78" ToParam="In2"/>`, `<Wire FromID="49" ToID="78" ToParam="In2"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(src, "BXOR_01 = XOR(TRUE, TRUE)") {
		t.Fatalf("the fixture edit did not read 1 twice into BXOR:\n%s", src)
	}
	mustKeepOwnBoxes(t, p, src, map[string][2]int{"r:w.BXOR_01.1": {60, 940}})
}

// Stop read twice into one call, once through a NOT wire (BNOT_02 =
// NOT(Stop), written on the wire's own line) and once directly: the
// direct read keeps its box, found among the reads on its own line only.
func TestFBDLayoutKeepsABoxBesideAReadThroughAWire(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
		`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`+"\n"+`<IRef ID="48" X="60" Y="900" Operand="Stop" HideDesc="false"/>`,
		`<Wire FromID="44" ToID="81" ToParam="In"/>`, `<Wire FromID="48" ToID="81" ToParam="In"/>`)
	p := mustImport(t, doc)
	src := string(p.Files["Line_Logic.fbd"])
	if !strings.Contains(src, "BNOT_02 = NOT(Stop)") || !strings.Contains(src, "BOR_01 = OR(Stop, BNOT_02)") {
		t.Fatalf("the fixture edit did not read Stop through BNOT_02 and into BOR_01:\n%s", src)
	}
	mustKeepOwnBoxes(t, p, src, map[string][2]int{"r:w.BOR_01.0": {60, 400}})
}

// No fixture case loses a box LayoutMerged does not count, and the
// unedited routine (fan-out included) loses none at all.
func TestFBDLayoutMergedAgreesWithTheDrawing(t *testing.T) {
	doc := fbdFixture(t)
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	p := mustImport(t, doc)
	if lost, _ := lostBoxes(t, f, p); lost["Line_Logic.fbd"] != 0 || lineLogic(t, p).LayoutMerged != 0 {
		t.Errorf("the unedited fixture: %d boxes drawn nowhere, LayoutMerged %d; want 0, 0", lost["Line_Logic.fbd"], lineLogic(t, p).LayoutMerged)
	}
	for name, doc := range map[string][]byte{
		"unedited": fbdFixture(t),
		"merged chip": edit(t, string(fbdFixture(t)),
			`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`,
			`<IRef ID="47" X="60" Y="860" Operand="LevelHi" HideDesc="false"/>`+"\n"+`<IRef ID="48" X="60" Y="900" Operand="Permit" HideDesc="false"/>`,
			`<Wire FromID="43" ToID="78" ToParam="In1"/>`, `<Wire FromID="48" ToID="78" ToParam="In1"/>`),
		"refused sheet": edit(t, string(fbdFixture(t)), `<Block Type="EQ" ID="22"`, `<Block Type="PIDE" ID="22"`,
			`<ICon ID="60" X="60" Y="100" Name="HighLevel"/>`, `<IRef ID="60" X="60" Y="100" Operand="Stop" HideDesc="false"/>`),
	} {
		t.Run(name, func(t *testing.T) { mustAgreeWithTheDrawing(t, doc, mustImport(t, doc)) })
	}
}

// Each statement's recorded line is the line it is written on, also
// after a text with a line break in it (the layout finds a chip's reads
// by those lines).
func TestFBDSourceLinesSurviveALineBreak(t *testing.T) {
	im := &importer{opts: Options{Source: "a test"}}
	p := &pou{kind: "PROGRAM", name: "P"}
	fl := &fbdLowering{nets: []fbdNet{
		{title: "one", stmts: []fbdStmt{{text: "// first\n  // second"}, {text: "A := B"}}},
		{skipped: "a reason\nover two lines"},
		{stmts: []fbdStmt{{text: "C := D"}}},
	}, chips: map[int][]*chipUse{}, own: map[string][2]int{}}
	out := strings.Split(string(im.fbdSource(p, fl)), "\n")
	for _, s := range []fbdStmt{fl.nets[0].stmts[1], fl.nets[2].stmts[0]} {
		if s.line < 1 || s.line > len(out) || strings.TrimSpace(out[s.line-1]) != s.text {
			t.Errorf("%q recorded on line %d:\n%s", s.text, s.line, strings.Join(out, "\n"))
		}
	}
}

// A stored REAL is written as IEC spells a REAL literal (a decimal point,
// E with no plus sign), not as %g's 1e+06, and reads back as the value.
func TestIECRealSpelling(t *testing.T) {
	for x, want := range map[float64]string{
		1e6: "1.0E6", 1e-5: "1.0E-5", 2.5: "2.5", 3: "3.0", -1.5e21: "-1.5E21", 123456.5: "123456.5", 1e100: "1.0E100",
	} {
		got := iecReal(x)
		if got != want {
			t.Errorf("iecReal(%v) = %q, want %q", x, got, want)
		}
		if back, err := strconv.ParseFloat(strings.Replace(got, "E", "e", 1), 64); err != nil || back != x {
			t.Errorf("%q reads back as %v (%v), want %v", got, back, err, x)
		}
		// The ST parser reads it as the same number.
		e, err := st.ParseExpr(got)
		if x < 0 {
			continue // a negation of the literal, not one literal
		}
		if n, ok := e.(*st.NumberLit); err != nil || !ok {
			t.Errorf("%q does not parse as one number: %v %T", got, err, e)
		} else if back, err := strconv.ParseFloat(n.Value, 64); err != nil || back != x {
			t.Errorf("%q parses as %q, want %v", got, n.Value, x)
		}
	}
	if lit, _, ok := initLiteral(1e6, "REAL"); !ok || lit != "1.0E6" {
		t.Errorf("initLiteral(1e6, REAL) = %q, %v", lit, ok)
	}
	m, err := fbd.Graph("PROGRAM P\nVAR\n  X : REAL := 1.0E6;\nEND_VAR\nFBD\nEND_FBD\nEND_PROGRAM\n")
	if err != nil || len(m.Vars) != 1 || m.Vars[0].Init != "1.0E6" {
		t.Errorf("the initializer does not parse back: %v %+v", err, m)
	}
}

// The names no wire may take are the ones the file declares: in a split
// program an Add-On Instruction instance keeps its own, whether the routine
// runs it or reads a member of it, and a plain tag is <Program>_<Tag>.
func TestFBDNamesOfASplitProgram(t *testing.T) {
	tag := func(name, dtype string) *l5x.Tag { return &l5x.Tag{Name: name, DataType: dtype, Scope: "Line"} }
	shared := &l5x.Tag{Name: "Shared", DataType: "Pulse"}
	im := &importer{ctrl: map[string]*l5x.Tag{"shared": shared}, aois: map[string]*l5x.AddOnInstruction{"pulse": {Name: "Pulse"}}}
	sc := &scope{promoted: "Line", ctrl: im.ctrl,
		local:  map[string]*l5x.Tag{"beat": tag("Beat", "Pulse"), "seen": tag("Seen", "Pulse"), "run": tag("Run", "BOOL")},
		params: map[string]*l5x.Parameter{"given": {Name: "Given", DataType: "Pulse", Usage: "InOut"}}}
	fl := &fbdLowering{rt: &routine{im: im, sc: sc}}
	got := fl.namesOf(&l5x.FBDBody{Sheets: []l5x.FBDSheet{{Elements: []l5x.FBDElement{
		{Kind: "AddOnInstruction", Name: "Pulse", Operand: "Beat"},
		{Kind: "AddOnInstruction", Name: "Pulse", Operand: "Shared"},
		{Kind: "AddOnInstruction", Name: "Pulse", Operand: "Given"},
		{Kind: "IRef", Operand: "Seen.Q"},
		{Kind: "ORef", Operand: "Run"},
	}}}})
	if want := map[string]bool{"beat": true, "shared": true, "given": true, "seen": true, "line_run": true}; !reflect.DeepEqual(got, want) {
		t.Errorf("names %v, want %v", got, want)
	}
}

// The fixture's Scaler writes Fault on every run (an OTE). Its stored value
// is the instance's start value all the same: a write-back gives it back.
func TestFBDKeepsAnAOIsStoredOutputs(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<DataValueMember Name="Value" DataType="REAL" Radix="Float" Value="0.0"/>`, `<DataValueMember Name="Value" DataType="REAL" Radix="Float" Value="1.5"/>`,
		`<DataValueMember Name="Fault" DataType="BOOL" Value="0"/>`, `<DataValueMember Name="Fault" DataType="BOOL" Value="1"/>`)
	src := string(mustImport(t, doc).Files["Line_Logic.fbd"])
	if !strings.Contains(src, "LevelScale : Scaler := (Value := 1.5, Fault := TRUE)") {
		t.Errorf("a stored output is not the start value:\n%s", src)
	}
}

// A wired EnableIn on an Add-On Instruction block (a call that may not run)
// has no nautilus form, and is refused by name.
func TestFBDRefusesAWiredEnableInOnAnAOI(t *testing.T) {
	doc := edit(t, string(fbdFixture(t)),
		`<IRef ID="7" X="60" Y="170" Operand="100.0" HideDesc="false"/>`,
		`<IRef ID="7" X="60" Y="170" Operand="100.0" HideDesc="false"/>`+"\n"+`<IRef ID="8" X="60" Y="60" Operand="Permit" HideDesc="false"/>`,
		`<Wire FromID="0" ToID="30" ToParam="Raw"/>`, `<Wire FromID="0" ToID="30" ToParam="Raw"/>`+"\n"+`<Wire FromID="8" ToID="30" ToParam="EnableIn"/>`)
	r := lineLogic(t, mustImport(t, doc))
	if r.Complete || !strings.Contains(strings.Join(r.Reasons, "; "), "Scaler LevelScale: pin EnableIn has no nautilus form") {
		t.Errorf("want the wired EnableIn refused: complete=%v %v", r.Complete, r.Reasons)
	}
}
