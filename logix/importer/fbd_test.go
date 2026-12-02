package importer

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/l5x"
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
		"LevelScale(Raw := Level)",
		"GT_01 = GT(LevelScale.Value, LevelHi)",
		"Alarm := GT_01",
		// FBD_MATH and FBD_COMPARE compute in REAL: integers converted
		// explicitly, and back where an integer tag takes the result.
		"MUL_01 = MUL(DINT_TO_REAL(Count), 2.5)",
		"Scaled := REAL_TO_DINT(MUL_01)",
		"EQ_01 = EQ(DINT_TO_REAL(Mode), 3.0)",
		// An OCon: a wire, read by a later network.
		"HighLevel = GT_01",
		"BNOT_01 = NOT(HighLevel)",
		// The feedback wire: the one-shot's output read ahead of its call.
		"BAND_01 = AND(BNOT_01, Permit, OSRI_01.Q)",
		// TONR, Reset not wired: IEC's TON, PRE in ms as the PT literal.
		"StartDelay(IN := BAND_01, PT := T#5S)",
		"OSRI_01(CLK := StartDelay.Q)",
		"Run := OSRI_01.Q",
		// SETD set-dominant SR; OutNot is the negated Q1.
		"SETD_01(S1 := Cmd, R := BOR_01)",
		"Line_Latched := SETD_01.Q1",
		"Line_NotLatched := NOT SETD_01.Q1",
		// RESD reset-dominant RS; the unwired Set is left out (the
		// instance keeps it, as the backing tag does).
		"RESD_01(R1 := Stop)",
		// An unwired In1 stored FALSE is kept (it disables the AND); the
		// other unwired inputs hold TRUE and change nothing.
		"BAND_02 = AND(FALSE, Permit)",
		"BXOR_01 = XOR(Cmd, Permit)",
		// TONR with Reset wired: the dialect's TONR; a DINT preset tag.
		"HoldTmr(IN := Permit, PT := TO_TIME(Count), Reset := Stop)",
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
		{"LevelScale(Raw := Level)", "GT_01 = GT("},
		{"StartDelay(IN := ", "OSRI_01(CLK := "},
		{"OSRI_01(CLK := ", "Run := OSRI_01.Q"},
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
	if strings.Contains(m, "Line_Unused") {
		t.Errorf("a routine the dispatcher never calls is in a task:\n%s", m)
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
	for k, n := range kinds {
		t.Logf("  refused %4d: %s", n, k)
	}
}
