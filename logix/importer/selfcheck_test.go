package importer

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// withSeam runs f with the self-check's writer seam replaced.
func withSeam(t *testing.T, routine func(src, block, program string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error), blocks func([]string, ...string) map[string]writer.BlockWrite) {
	t.Helper()
	r, b := writeRoutine, writeBlocks
	t.Cleanup(func() { writeRoutine, writeBlocks = r, b })
	if routine != nil {
		writeRoutine = routine
	}
	if blocks != nil {
		writeBlocks = blocks
	}
}

func importMini(t *testing.T, tags []string, rungs ...string) *Project {
	t.Helper()
	f, err := l5x.Parse(miniL5X(tags, rungs...))
	if err != nil {
		t.Fatal(err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatalf("the import failed: %v", err)
	}
	return p
}

func mainResult(t *testing.T, p *Project) RoutineResult {
	t.Helper()
	for _, r := range p.RoutineResults {
		if r.Program == "Main" && r.Routine == "MainRoutine" {
			return r
		}
	}
	t.Fatalf("no result for Main/MainRoutine: %+v", p.RoutineResults)
	return RoutineResult{}
}

var selfTags = []string{"a:BOOL", "b:BOOL", "x:BOOL", "y:BOOL", "z:BOOL"}

// The writer panics, fails or refuses: the import goes on, and a routine
// that was complete is not, its reason the writer's; a panic's value is
// in the note, so a user can report it.
func TestSelfCheckWriterFailures(t *testing.T) {
	for _, c := range []struct {
		name     string
		seam     func(string, string, string, map[string]writer.ProgramTag, ...string) ([]writer.WrittenRung, []writer.Diag, error)
		reason   string
		noteText string
	}{
		{"panic", func(string, string, string, map[string]writer.ProgramTag, ...string) ([]writer.WrittenRung, []writer.Diag, error) {
			panic("index out of range [3]")
		}, "self-check: the writer could not write this routine: the writer panicked: index out of range [3]", "panic: index out of range [3]"},
		{"error", func(string, string, string, map[string]writer.ProgramTag, ...string) ([]writer.WrittenRung, []writer.Diag, error) {
			return nil, nil, errors.New("line 4: unexpected token")
		}, "self-check: the writer could not write this routine: line 4: unexpected token", ""},
		{"refusal", func(string, string, string, map[string]writer.ProgramTag, ...string) ([]writer.WrittenRung, []writer.Diag, error) {
			return nil, []writer.Diag{{Rule: "logix/some-rule", Message: "rung r0: no Logix form"}}, nil
		}, "self-check: the writer refuses this routine: rung r0: no Logix form [logix/some-rule]", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			withSeam(t, c.seam, nil)
			p := importMini(t, selfTags, "XIC(a)OTE(x);", "XIC(b)OTE(y);")
			r := mainResult(t, p)
			if r.Complete || p.Complete != 0 {
				t.Fatalf("want the routine not complete, got %+v", r)
			}
			if !strings.Contains(strings.Join(r.Reasons, "\n"), c.reason) {
				t.Errorf("reasons %q lack %q", r.Reasons, c.reason)
			}
			found := false
			for _, n := range p.Notes {
				if n.Reason == "self-check" && n.Text == c.noteText && strings.Contains(c.reason, n.Why) {
					found = true
				}
			}
			if !found {
				t.Errorf("no self-check note with text %q: %v", c.noteText, p.Notes)
			}
			src := string(p.Files["Main.ld"])
			if writer.IncompleteImport(src) == nil {
				t.Errorf("a write of the routine is not refused:\n%s", src)
			}
		})
	}
}

// A routine the writer writes as the export has it stays complete, and
// says nothing of the check.
func TestSelfCheckSameStaysQuiet(t *testing.T) {
	p := importMini(t, selfTags, "XIC(a)OTE(x);", "XIC(b)[OTE(y),OTE(z)];")
	if r := mainResult(t, p); !r.Complete {
		t.Fatalf("want complete: %+v", r)
	}
	for _, n := range p.Notes {
		if n.Reason == "self-check" {
			t.Errorf("note: %v", n)
		}
	}
}

// A rung that comes back changed is kept as Logix text, with the
// self-check's reason: the writer sends it back unchanged, so the routine
// stays complete, as with any rung kept so.
func TestSelfCheckChangedRungIsKept(t *testing.T) {
	withSeam(t, func(src, block, program string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error) {
		kept := map[string]bool{}
		for _, m := range verbatimRungRe.FindAllStringSubmatch(src, -1) {
			kept[m[1]] = true
		}
		rungs, diags, err := writer.WrittenRungs(src, block, program, own, libs...)
		for i := range rungs {
			if rungs[i].Source == "r1" && !kept["r1"] {
				rungs[i].Text = strings.Replace(rungs[i].Text, "OTE(y)", "OTL(y)", 1)
			}
		}
		return rungs, diags, err
	}, nil)
	p := importMini(t, selfTags, "XIC(a)OTE(x);", "XIC(b)OTE(y);", "XIC(a)OTE(z);")
	r := mainResult(t, p)
	if !r.Complete {
		t.Fatalf("want complete: %+v", r)
	}
	src := string(p.Files["Main.ld"])
	want := `RUNG r1 (* @logix verbatim text: 'XIC(b)OTE(y);', operands: 'b, y', reason: 'self-check: rung 1 comes back as XIC(b)OTL(y)' *)`
	if !strings.Contains(src, want) {
		t.Errorf("want %s in\n%s", want, src)
	}
	if !strings.Contains(src, "RUNG r0\n    a ( x )") || !strings.Contains(src, "RUNG r2\n    a ( z )") {
		t.Errorf("the other rungs are not ladder:\n%s", src)
	}
	if writer.IncompleteImport(src) != nil {
		t.Errorf("a write of the routine is refused:\n%s", src)
	}
}

var verbatimRungRe = regexp.MustCompile(`RUNG (\S+) \(\* @logix verbatim`)

// The check runs at most three times. A writer that changes one more rung
// each time leaves the routine not complete after the third: the rungs it
// changed are kept as Logix text (not ladder a write could send changed),
// and the NOT deployable header refuses any write of it.
func TestSelfCheckGivesUpAfterThreePasses(t *testing.T) {
	calls := 0
	withSeam(t, func(src, block, program string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error) {
		calls++
		kept := map[string]bool{}
		for _, m := range verbatimRungRe.FindAllStringSubmatch(src, -1) {
			kept[m[1]] = true
		}
		rungs, diags, err := writer.WrittenRungs(src, block, program, own, libs...)
		for i := range rungs {
			if !kept[rungs[i].Source] {
				rungs[i].Text = strings.Replace(rungs[i].Text, "OTE(", "OTL(", 1)
				break
			}
		}
		return rungs, diags, err
	}, nil)
	p := importMini(t, selfTags, "XIC(a)OTE(x);", "XIC(b)OTE(y);", "XIC(a)OTE(z);", "XIC(b)OTE(x);", "XIC(a)OTE(y);")
	if calls != selfCheckPasses {
		t.Errorf("the writer was asked %d times, want %d", calls, selfCheckPasses)
	}
	r := mainResult(t, p)
	if r.Complete {
		t.Fatalf("want not complete: %+v", r)
	}
	src := string(p.Files["Main.ld"])
	for _, n := range []string{"r0", "r1", "r2"} {
		if !strings.Contains(src, "RUNG "+n+" (* @logix verbatim") {
			t.Errorf("rung %s is not kept as Logix text:\n%s", n, src)
		}
	}
	for _, want := range []string{"RUNG r3\n    b ( x )", "RUNG r4\n    a ( y )"} {
		if !strings.Contains(src, want) {
			t.Errorf("want %q (never changed) in\n%s", want, src)
		}
	}
	if writer.IncompleteImport(src) == nil {
		t.Errorf("a write of the routine is not refused:\n%s", src)
	}
}

// Every block is written in one pass; when that pass panics, each block is
// written alone, so only the one the writer cannot write is marked.
func TestSelfCheckBlockPanicMarksItsOwn(t *testing.T) {
	src, libs, program := conformance(t, "aoi")
	// Two blocks: the second pump runs a copy of the first's.
	src = strings.Replace(src, "m102 : MotorStarter;", "m102 : MotorStarter2;", 1)
	src = strings.Replace(src, "m102:MotorStarter(", "m102:MotorStarter2(", 1)
	libs = append(libs, strings.ReplaceAll(libs[0], "MotorStarter", "MotorStarter2"))
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	base := mustImport(t, doc)
	var blocks []string
	for path := range base.Files {
		if strings.HasPrefix(path, "lib/") && strings.HasSuffix(path, ".ld") {
			blocks = append(blocks, strings.TrimSuffix(strings.TrimPrefix(path, "lib/"), ".ld"))
		}
	}
	if len(blocks) != 2 || base.Complete != base.Routines {
		t.Fatalf("fixture changed: blocks %v, %d of %d complete", blocks, base.Complete, base.Routines)
	}
	bad := blocks[0]
	withSeam(t, func(src, block, prog string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error) {
		if block == bad {
			panic("boom")
		}
		return writer.WrittenRungs(src, block, prog, own, libs...)
	}, func([]string, ...string) map[string]writer.BlockWrite { panic("boom") })
	p := mustImport(t, doc)
	if p.Complete != base.Complete-1 {
		t.Errorf("want only block %s marked: %d of %d complete (was %d)", bad, p.Complete, p.Routines, base.Complete)
	}
	if lib := string(p.Files["lib/"+bad+".ld"]); writer.IncompleteImport(lib) == nil {
		t.Errorf("block %s is not marked:\n%s", bad, lib)
	}
	if prog := string(p.Files[program+".ld"]); writer.IncompleteImport(prog) != nil {
		t.Errorf("the program is marked too:\n%s", prog)
	}
}

// The writer refuses an Add-On Instruction whose header has a date not in
// Logix's shape (a real export's): the block was complete and is not, with
// the writer's reason.
func TestSelfCheckWriterRefusesABlock(t *testing.T) {
	src, libs, _ := conformance(t, "aoi")
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	changed := regexp.MustCompile(`CreatedDate="[^"]*"`).ReplaceAllString(string(doc), `CreatedDate="Sat Aug 22 00:00:00 2026"`)
	p := mustImport(t, []byte(changed))
	var marked []string
	for _, n := range p.Notes {
		if n.Reason == "self-check" {
			marked = append(marked, n.Owner+": "+n.Why)
		}
	}
	want := `the writer refuses this routine: @logix: created-date "Sat Aug 22 00:00:00 2026": use the shape Logix writes`
	if !strings.Contains(strings.Join(marked, "\n"), want) {
		t.Errorf("want a self-check note %q, got %q", want, marked)
	}
}

func checkRungOf(t *testing.T, at int, text string) checkRung {
	t.Helper()
	terms, err := l5x.ParseRung(text + ";")
	if err != nil {
		t.Fatalf("%s: %v", text, err)
	}
	return newCheckRung(at, (&speller{}).respell(terms))
}

// The writer's split of a rung whose last element is a branch, C [L1, …]:
// rungs C L1, C L2, … in order. Logix read C once; the rungs read it again
// each, so no rung before the last may write what C reads.
func TestSelfCheckSplitRule(t *testing.T) {
	for _, c := range []struct {
		name    string
		src     string
		written []string
		want    int
	}{
		// the same
		{"a leg each", "XIO(ack)XIO(yl)[XIC(t.DN)OTE(ya),TON(t,?,?)]",
			[]string{"XIO(ack)XIO(yl)XIC(t.DN)OTE(ya)", "XIO(ack)XIO(yl)TON(t,?,?)"}, 2},
		{"a leg in an empty leg's branch", "XIC(r)LE(f,l)[TON(t,?,?),MUL(t.ACC,0.001,m)]",
			[]string{"XIC(r)LE(f,l)TON(t,?,?)", "XIC(r)LE(f,l)[ ,MUL(t.ACC,0.001,m)]"}, 2},
		{"legs taken together", "XIC(a)[OTE(x),OTE(y),TON(t,?,?)]",
			[]string{"XIC(a)[OTE(x),OTE(y)]", "XIC(a)TON(t,?,?)"}, 2},
		{"a coil the condition reads, in the last rung", "XIC(a)[OTE(x),OTE(a)]",
			[]string{"XIC(a)OTE(x)", "XIC(a)OTE(a)"}, 2},
		{"a seal-in", "[XIC(Start),XIC(Run)]XIO(Stop)[OTE(Run),TON(t,?,?)]",
			[]string{"[XIC(Start),XIC(Run)]XIO(Stop)OTE(Run)", "[XIC(Start),XIC(Run)]XIO(Stop)TON(t,?,?)"}, 2},
		// changed
		{"an ONS in the condition", "XIC(a)ONS(s)[OTE(x),OTE(y)]",
			[]string{"XIC(a)ONS(s)OTE(x)", "XIC(a)ONS(s)OTE(y)"}, 0},
		{"an OSR in the condition", "XIC(a)OSR(s,q)XIC(q)[OTE(x),OTE(y)]",
			[]string{"XIC(a)OSR(s,q)XIC(q)OTE(x)", "XIC(a)OSR(s,q)XIC(q)OTE(y)"}, 0},
		{"a coil the condition reads", "XIC(a)XIO(b)[OTE(b),OTE(y)]",
			[]string{"XIC(a)XIO(b)OTE(b)", "XIC(a)XIO(b)OTE(y)"}, 0},
		{"a coil on a member the condition reads", "XIC(a)XIC(s.Run)[OTE(s.Run),OTE(y)]",
			[]string{"XIC(a)XIC(s.Run)OTE(s.Run)", "XIC(a)XIC(s.Run)OTE(y)"}, 0},
		{"an Add-On Instruction's output the condition reads", "XIC(m.Out)[Motor(m,go),OTE(y)]",
			[]string{"XIC(m.Out)Motor(m,go)", "XIC(m.Out)OTE(y)"}, 0},
		{"a box's destination the condition reads", "GT(n,5)[MOVE(0,n),OTE(y)]",
			[]string{"GT(n,5)MOVE(0,n)", "GT(n,5)OTE(y)"}, 0},
		{"a JSR", "XIC(a)[JSR(Sub,0),OTE(y)]",
			[]string{"XIC(a)JSR(Sub,0)", "XIC(a)OTE(y)"}, 0},
		{"the legs in another order", "XIC(a)[OTE(x),OTE(y)]",
			[]string{"XIC(a)OTE(y)", "XIC(a)OTE(x)"}, 0},
		{"another condition", "XIC(a)[OTE(x),OTE(y)]",
			[]string{"XIC(a)OTE(x)", "XIC(b)OTE(y)"}, 0},
		{"a leg left out", "XIC(a)[OTE(x),OTE(y),OTE(z)]",
			[]string{"XIC(a)OTE(x)", "XIC(a)OTE(y)"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			var written []checkRung
			for _, w := range c.written {
				written = append(written, checkRungOf(t, 4, w))
			}
			rt := &routine{}
			if got := rt.splitBack(checkRungOf(t, 4, c.src), written); got != c.want {
				t.Errorf("splitBack = %d, want %d", got, c.want)
			}
		})
	}
	// Rungs written for two source rungs are no split of one.
	rt := &routine{}
	if got := rt.splitBack(checkRungOf(t, 4, "XIC(a)[OTE(x),OTE(y)]"), []checkRung{checkRungOf(t, 4, "XIC(a)OTE(x)"), checkRungOf(t, 5, "XIC(a)OTE(y)")}); got != 0 {
		t.Errorf("rungs of two source rungs taken as a split: %d", got)
	}
}
