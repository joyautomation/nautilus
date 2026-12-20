package importer

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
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
			return nil, []writer.Diag{{Rule: "logix/some-rule", Rung: "r0", Message: "rung r0: no Logix form"}}, nil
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

// A refusal of declarations the writer gives at every write is a note,
// and never stands in for what the checks find: a rung still changed
// after the last check, or a kept rung that comes back changed, marks the
// routine; and the note is the last check's, so one a later lowering
// clears goes with it.
func TestSelfCheckNoteNeverHidesAFinding(t *testing.T) {
	decl := writer.Diag{Rule: "logix/name", Message: "X_: give it another name"}
	declNote := func(p *Project) bool {
		for _, n := range p.Notes {
			if n.Reason == "self-check" && strings.Contains(n.Why, "declarations at every write") {
				return true
			}
		}
		return false
	}
	rungs := []string{"XIC(a)OTE(x);", "XIC(b)OTE(y);", "XIC(a)OTE(z);", "XIC(b)OTE(x);", "XIC(a)OTE(y);"}
	write := func(change func(calls int, kept map[string]bool, rungs []writer.WrittenRung), declared func(calls int) bool) func(string, string, string, map[string]writer.ProgramTag, ...string) ([]writer.WrittenRung, []writer.Diag, error) {
		calls := 0
		return func(src, block, program string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error) {
			calls++
			kept := map[string]bool{}
			for _, m := range verbatimRungRe.FindAllStringSubmatch(src, -1) {
				kept[m[1]] = true
			}
			rungs, diags, err := writer.WrittenRungs(src, block, program, own, libs...)
			change(calls, kept, rungs)
			if declared(calls) {
				diags = append(diags, decl)
			}
			return rungs, diags, err
		}
	}
	always := func(int) bool { return true }
	t.Run("still changed after the last check", func(t *testing.T) {
		withSeam(t, write(func(_ int, kept map[string]bool, rungs []writer.WrittenRung) {
			for i := range rungs {
				if !kept[rungs[i].Source] {
					rungs[i].Text = strings.Replace(rungs[i].Text, "OTE(", "OTL(", 1)
					break
				}
			}
		}, always), nil)
		p := importMini(t, selfTags, rungs...)
		if r := mainResult(t, p); r.Complete {
			t.Fatalf("want not complete: %+v", r)
		}
		if writer.IncompleteImport(string(p.Files["Main.ld"])) == nil {
			t.Errorf("a write of the routine is not refused:\n%s", p.Files["Main.ld"])
		}
	})
	t.Run("a kept rung comes back changed", func(t *testing.T) {
		withSeam(t, write(func(_ int, _ map[string]bool, rungs []writer.WrittenRung) {
			for i := range rungs {
				if rungs[i].Source == "r0" {
					rungs[i].Text = strings.Replace(rungs[i].Text, "OTE(", "OTL(", 1)
				}
			}
		}, always), nil)
		p := importMini(t, selfTags, rungs...)
		if r := mainResult(t, p); r.Complete {
			t.Fatalf("want not complete: %+v", r)
		}
		if writer.IncompleteImport(string(p.Files["Main.ld"])) == nil {
			t.Errorf("a write of the routine is not refused:\n%s", p.Files["Main.ld"])
		}
	})
	t.Run("a note the next lowering clears", func(t *testing.T) {
		withSeam(t, write(func(calls int, _ map[string]bool, rungs []writer.WrittenRung) {
			if calls == 1 && len(rungs) > 0 {
				rungs[0].Text = strings.Replace(rungs[0].Text, "OTE(", "OTL(", 1)
			}
		}, func(calls int) bool { return calls == 1 }), nil)
		p := importMini(t, selfTags, rungs...)
		if r := mainResult(t, p); !r.Complete {
			t.Fatalf("want complete: %+v", r)
		}
		if declNote(p) {
			t.Errorf("a note from the first check stays: %v", p.Notes)
		}
	})
	t.Run("a note every check repeats", func(t *testing.T) {
		withSeam(t, write(func(int, map[string]bool, []writer.WrittenRung) {}, always), nil)
		p := importMini(t, selfTags, rungs...)
		if r := mainResult(t, p); !r.Complete {
			t.Fatalf("want complete: %+v", r)
		}
		if !declNote(p) {
			t.Errorf("no declaration note: %v", p.Notes)
		}
	})
}

// The check runs at most three times. A writer that changes one more rung
// each time leaves the routine not complete after the third: the rungs it
// changed are kept as Logix text (not ladder a write could send changed),
// The check's own code never breaks an import: a written rung no source
// rung is named for, in a routine with none to compare, is a finding; and a
// panic of the check marks that routine alone, its value in the note.
func TestSelfCheckNeverBreaksAnImport(t *testing.T) {
	stray := func(string, string, string, map[string]writer.ProgramTag, ...string) ([]writer.WrittenRung, []writer.Diag, error) {
		return []writer.WrittenRung{{Text: "XIC(a)OTE(x)"}}, nil, nil
	}
	for _, rungs := range [][]string{nil, {"XIC(a)RTO(t,?,?);"}} {
		withSeam(t, stray, nil)
		p := importMini(t, append([]string{"t:TIMER=1000"}, selfTags...), rungs...)
		if r := mainResult(t, p); r.Complete || !strings.Contains(strings.Join(r.Reasons, "\n"), "self-check: the Logix writer writes XIC(a)OTE(x) after the last rung") {
			t.Errorf("%q: want not complete, for the stray rung: %+v", rungs, r)
		}
	}
	withSeam(t, nil, nil)
	j := judge
	t.Cleanup(func() { judge = j })
	judge = func(im *importer, p *pou, w writer.BlockWrite, bad map[rungAt]*refusal, found map[*l5x.Routine]*finding) {
		bad[rungAt{p.src, 0}] = refuse("self-check", "half done")
		panic("index out of range [-1]")
	}
	p := importMini(t, selfTags, "XIC(a)OTE(x);", "XIC(b)OTE(y);")
	r := mainResult(t, p)
	if r.Complete || !strings.Contains(strings.Join(r.Reasons, "\n"), "self-check: the self-check could not check this routine: index out of range [-1]") {
		t.Errorf("want marked with the panic: %+v", r)
	}
	if src := string(p.Files["Main.ld"]); strings.Contains(src, "@logix verbatim") || writer.IncompleteImport(src) == nil {
		t.Errorf("want no rung kept, and the write refused:\n%s", src)
	}
	found := false
	for _, n := range p.Notes {
		found = found || n.Reason == "self-check" && n.Text == "panic: index out of range [-1]"
	}
	if !found {
		t.Errorf("no note with the panic: %v", p.Notes)
	}
}

// A rung the writer adds after the last, or a rung it does not write, is
// found, and keeping the rung does not make it go away: the routine is
// marked.
func TestSelfCheckFindsARungAddedOrLeftOut(t *testing.T) {
	for _, c := range []struct {
		name, says string
		change     func([]writer.WrittenRung) []writer.WrittenRung
	}{
		{"one added", "the Logix writer writes XIC(b)OTE(z) after the last rung", func(w []writer.WrittenRung) []writer.WrittenRung {
			return append(w, writer.WrittenRung{Text: "XIC(b)OTE(z)"})
		}},
		{"the last left out", "rung 1 does not come back from the Logix writer", func(w []writer.WrittenRung) []writer.WrittenRung {
			return w[:len(w)-1]
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			withSeam(t, func(src, block, program string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error) {
				rungs, diags, err := writer.WrittenRungs(src, block, program, own, libs...)
				return c.change(rungs), diags, err
			}, nil)
			p := importMini(t, selfTags, "XIC(a)OTE(x);", "XIC(b)OTE(y);")
			if r := mainResult(t, p); r.Complete || !strings.Contains(strings.Join(r.Reasons, "\n"), c.says) {
				t.Errorf("want marked, saying %q: %+v", c.says, r)
			}
		})
	}
}

// The copy respelling (3c) is for an array of one dimension only.
func TestSelfCheckCopySpellingOneDimension(t *testing.T) {
	f, err := l5x.Parse(miniL5X([]string{"a:BOOL", "A:DINT[6]", "M:DINT[2,3]", "n:DINT"}, "XIC(a)OTE(a);"))
	if err != nil {
		t.Fatal(err)
	}
	im, err := lowerExport(f, Options{}, map[rungAt]*refusal{}, map[*l5x.Routine]*finding{})
	if err != nil || len(im.ladders) != 1 {
		t.Fatalf("%v, %d ladders", err, len(im.ladders))
	}
	p := im.ladders[0].p
	sp := (&routine{im: im, sc: p.sc, src: p.src}).newSpeller(p.src)
	for tag, want := range map[string]bool{"A": true, "M": false, "n": false, "A[2]": false} {
		if got := sp.oneDim(tag); got != want {
			t.Errorf("oneDim(%s) = %v, want %v", tag, got, want)
		}
	}
}

// Every lowering the import keeps is checked, the one after the last pass
// too: what a check finds from the last pass on is kept as Logix text and
// marks its routine, and the reason names every rung that differs. Here
// the writer changes a rung of program Main at each of the passes (a
// cascade), and a rung of program Other only in the lowering after them,
// as keeping a rung can change how another routine lowers.
func TestSelfCheckChecksTheLoweringAfterTheLastPass(t *testing.T) {
	doc := string(miniL5X(selfTags, "XIC(a)OTE(x);", "XIC(b)OTE(y);", "XIC(a)OTE(z);", "XIC(b)OTE(x);"))
	prog := regexp.MustCompile(`(?s)<Program Name="Main".*?</Program>`).FindString(doc)
	other := strings.Replace(prog, `<Program Name="Main"`, `<Program Name="Other"`, 1)
	doc = strings.Replace(doc, prog, prog+"\n"+other, 1)
	doc = strings.Replace(doc, `<ScheduledProgram Name="Main"/>`, `<ScheduledProgram Name="Main"/>`+"\n"+`<ScheduledProgram Name="Other"/>`, 1)
	f, err := l5x.Parse([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	calls := map[string]int{}
	withSeam(t, func(src, block, program string, own map[string]writer.ProgramTag, libs ...string) ([]writer.WrittenRung, []writer.Diag, error) {
		name := "Main"
		if strings.Contains(src, "PROGRAM Other") {
			name = "Other"
		}
		calls[name]++
		kept := map[string]bool{}
		for _, m := range verbatimRungRe.FindAllStringSubmatch(src, -1) {
			kept[m[1]] = true
		}
		rungs, diags, err := writer.WrittenRungs(src, block, program, own, libs...)
		change := map[string]int{"Main": 1, "Other": 0}[name] // rungs to change
		if name == "Main" && calls[name] == selfCheckPasses {
			change = 2 // the last pass finds two
		}
		if name == "Other" && calls[name] > selfCheckPasses {
			change = 1 // only after the passes
		}
		for i := range rungs {
			if change > 0 && !kept[rungs[i].Source] {
				rungs[i].Text = strings.Replace(rungs[i].Text, "OTE(", "OTL(", 1)
				change--
			}
		}
		return rungs, diags, err
	}, nil)
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]RoutineResult{}
	for _, r := range p.RoutineResults {
		results[r.Program] = r
	}
	main, oth := results["Main"], results["Other"]
	if main.Complete || !strings.Contains(strings.Join(main.Reasons, "\n"), "still after 3 checks: rung 2 comes back as XIC(a)OTL(z); rung 3 comes back as XIC(b)OTL(x)") {
		t.Errorf("Main: %+v", main)
	}
	if oth.Complete || !strings.Contains(strings.Join(oth.Reasons, "\n"), "still after 3 checks: rung 0 comes back as XIC(a)OTL(x)") {
		t.Errorf("Other: %+v (writer calls %v)", oth, calls)
	}
	for file, kept := range map[string][]string{"Main.ld": {"r0", "r1", "r2", "r3"}, "Other.ld": {"r0"}} {
		src := string(p.Files[file])
		for _, n := range kept {
			if !strings.Contains(src, "RUNG "+n+" (* @logix verbatim") {
				t.Errorf("%s rung %s is not kept as Logix text:\n%s", file, n, src)
			}
		}
		if writer.IncompleteImport(src) == nil {
			t.Errorf("a write of %s is not refused:\n%s", file, src)
		}
	}
}

// One check finds every rung of a routine that comes back changed, so a
// routine with many is complete, each kept as its Logix text, and the
// write gives each back as the export has it: three and four of a kind
// (a rising edge coil nautilus wrote, imported back; XPY; an OSR beside a
// coil), and all of them in one routine.
func TestSelfCheckFindsEveryChangedRung(t *testing.T) {
	edges := func(n int) []string {
		var b strings.Builder
		b.WriteString("PROGRAM Main\nVAR_EXTERNAL\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "    A%d : BOOL;\n    X%d : BOOL;\n", i, i)
		}
		b.WriteString("END_VAR\nLD\n")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "  RUNG r%d\n    A%d ( P X%d )\n", i, i, i)
		}
		b.WriteString("END_LD\nEND_PROGRAM\n")
		doc, diags, err := writer.Write(b.String(), writer.Options{Controller: "Mini"})
		if err != nil || len(diags) > 0 {
			t.Fatal(err, diags)
		}
		return regexp.MustCompile(`<!\[CDATA\[([^\]]*)\]\]>`).FindAllString(string(doc), -1)
	}
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "d:BOOL", "f:REAL", "g:REAL", "s0:BOOL", "s1:BOOL", "s2:BOOL", "s3:BOOL", "o0:BOOL", "o1:BOOL", "o2:BOOL", "o3:BOOL", "x:BOOL", "y:BOOL"}
	var rising []string
	for i := 0; i < 4; i++ {
		tags = append(tags, fmt.Sprintf("A%d:BOOL", i), fmt.Sprintf("X%d:BOOL", i), fmt.Sprintf("rt_r%d_X%d:BOOL", i, i))
	}
	for _, c := range edges(4) {
		if r := strings.TrimSuffix(strings.TrimPrefix(c, "<![CDATA["), "]]>"); strings.Contains(r, "ONS(") || strings.Contains(r, "OSR(") {
			rising = append(rising, r)
		}
	}
	if len(rising) != 4 {
		t.Fatalf("the writer's rising edge coils: %q", rising)
	}
	xpy := []string{"XIC(a)XPY(f,2,g)OTE(x);", "XIC(b)XPY(f,3,g)OTE(x);", "XIC(c)XPY(g,2,f)OTE(y);", "XIC(d)XPY(g,3,f)OTE(y);"}
	osr := []string{"XIC(a)OSR(s0,o0)OTE(y);", "XIC(b)OSR(s1,o1)OTE(y);", "XIC(c)OSR(s2,o2)OTE(y);", "XIC(d)OSR(s3,o3)OTE(y);"}
	for _, c := range []struct {
		name  string
		rungs []string
	}{
		{"three rising edge coils", rising[:3]},
		{"four rising edge coils", rising},
		{"three XPY", xpy[:3]},
		{"four XPY", xpy},
		{"three OSR beside a coil", osr[:3]},
		{"four OSR beside a coil", osr},
		{"all of them", append(append(append([]string{}, rising...), xpy...), osr...)},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := importMini(t, tags, c.rungs...)
			if r := mainResult(t, p); !r.Complete {
				t.Fatalf("want complete: %+v", r)
			}
			src := string(p.Files["Main.ld"])
			for i, rg := range c.rungs {
				if !strings.Contains(src, fmt.Sprintf("RUNG r%d (* @logix verbatim text: '%s'", i, rg)) {
					t.Errorf("rung %d is not kept as Logix text:\n%s", i, src)
				}
			}
			if writer.IncompleteImport(src) != nil {
				t.Errorf("a write of the routine is refused:\n%s", src)
			}
			back, diags, err := writer.Write(src, writer.Options{Libs: libsOf(p)})
			if err != nil || len(diags) > 0 {
				t.Fatalf("write refused: %v %v", err, diags)
			}
			for _, rg := range c.rungs {
				if !strings.Contains(string(back), "<![CDATA["+rg+"]]>") {
					t.Errorf("%s is not written back as the export has it:\n%s", rg, back)
				}
			}
		})
	}
}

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

// The writer refuses a block. One a program uses was complete and is not,
// with the writer's reason. One nothing uses goes back as the controller
// has it (definitions.L5X): noted, and as complete as it was; one the
// import left incomplete has no note, its header saying more. A refusal
// of declarations alone, which every write repeats, is noted, and the
// rungs the writer made are checked as ever; where it made none, the note
// says they are not checked.
func TestSelfCheckWriterRefusesABlock(t *testing.T) {
	src, libs, _ := conformance(t, "aoi")
	doc, diags, err := writer.Write(src, writer.Options{Controller: "C", Libs: libs})
	if err != nil || len(diags) > 0 {
		t.Fatalf("writer: %v %v", err, diags)
	}
	// a copy of the block that nothing uses
	def := regexp.MustCompile(`(?s)<AddOnInstructionDefinition Name="MotorStarter".*?</AddOnInstructionDefinition>`).FindString(string(doc))
	if def == "" {
		t.Fatal("fixture changed: no MotorStarter definition")
	}
	// and one the import leaves incomplete: a rung of an instruction it has no form for
	broken := strings.Replace(def, `Name="MotorStarter"`, `Name="Broken"`, 1)
	end := strings.LastIndex(broken, "</RLLContent>")
	broken = broken[:end] + `<Rung Number="9" Type="N"><Text><![CDATA[NOFORM(NoSuchTag);]]></Text></Rung>` + broken[end:]
	doc = []byte(strings.Replace(string(doc), def, def+"\n"+strings.Replace(def, `Name="MotorStarter"`, `Name="Spare"`, 1)+"\n"+broken, 1))
	base := mustImport(t, doc)
	if base.Complete != base.Routines-1 || base.Files["lib/Spare.ld"] == nil || writer.IncompleteImport(string(base.Files["lib/Broken.ld"])) == nil {
		t.Fatalf("fixture changed: %d of %d complete, files %v", base.Complete, base.Routines, slices.Collect(maps.Keys(base.Files)))
	}
	refusing := func(d writer.Diag) func([]string, ...string) map[string]writer.BlockWrite {
		return func(blocks []string, libs ...string) map[string]writer.BlockWrite {
			out := writer.BlockRungs(blocks, libs...)
			for b, w := range out {
				if d.Rung != "" {
					w.Rungs = nil
				}
				w.Diags = append(w.Diags, d)
				out[b] = w
			}
			return out
		}
	}
	notes := func(p *Project) map[string]string {
		out := map[string]string{}
		for _, n := range p.Notes {
			if n.Reason == "self-check" {
				out[n.Owner] = n.Why
			}
		}
		return out
	}
	withSeam(t, nil, refusing(writer.Diag{Rule: "logix/some-rule", Rung: "r1", Message: "rung r1: no Logix form"}))
	p := mustImport(t, doc)
	if lib := string(p.Files["lib/MotorStarter.ld"]); writer.IncompleteImport(lib) == nil {
		t.Errorf("the block a program uses is not marked:\n%s", lib)
	}
	if lib := string(p.Files["lib/Spare.ld"]); writer.IncompleteImport(lib) != nil {
		t.Errorf("the block nothing uses is marked:\n%s", lib)
	}
	n := notes(p)
	if _, ok := n["AOI:Broken"]; ok { // its header says more
		t.Errorf("a note for a block the import left incomplete: %q", n["AOI:Broken"])
	}
	if !strings.Contains(n["AOI:MotorStarter"], "the writer refuses this routine: rung r1: no Logix form [logix/some-rule]") ||
		!strings.Contains(n["AOI:Spare"], "nothing uses the block, so a write sends it as the controller has it, and its rungs are not checked") {
		t.Errorf("self-check notes: %q", n)
	}
	withSeam(t, nil, refusing(writer.Diag{Rule: "logix/init", Message: "Buf: a string starts empty on this target"}))
	p = mustImport(t, doc)
	if p.Complete != base.Complete {
		t.Errorf("a refusal of declarations marks: %d complete, %d before", p.Complete, base.Complete)
	}
	if n := notes(p); !strings.Contains(n["AOI:MotorStarter"], "the writer refuses this routine's declarations at every write: Buf: a string starts empty on this target [logix/init]; its rungs are checked") {
		t.Errorf("self-check notes: %q", n)
	}
	// and where the writer makes no rung of the block until then
	withSeam(t, nil, func(blocks []string, libs ...string) map[string]writer.BlockWrite {
		out := map[string]writer.BlockWrite{}
		for _, b := range blocks {
			out[b] = writer.BlockWrite{Diags: []writer.Diag{{Rule: "logix/type", Message: "type T member m: LINT is not a Logix UDT member type"}}}
		}
		return out
	})
	p = mustImport(t, doc)
	if p.Complete != base.Complete {
		t.Errorf("a refusal of declarations marks: %d complete, %d before", p.Complete, base.Complete)
	}
	if n := notes(p); !strings.Contains(n["AOI:MotorStarter"], "it makes no rungs of it until then, so its rungs are not checked") {
		t.Errorf("self-check notes: %q", n)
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

// The writer's split of a rung: runs of instructions that pass the
// condition on taken out ahead of it one by one (peelBack), both ways.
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
		{"a series split at a coil and a block", "XIC(a)OTE(x)TON(t,?,?)MOVE(1,m)",
			[]string{"XIC(a)OTE(x)", "XIC(a)TON(t,?,?)", "XIC(a)MOVE(1,m)"}, 3},
		{"coils in series written as a branch", "XIC(a)OTE(y)OTL(b)TON(t,?,?)",
			[]string{"XIC(a)[OTE(y),OTL(b)]", "XIC(a)TON(t,?,?)"}, 2},
		{"a block hoisted out of a condition branch", "XIC(a)[XIC(b)TON(t,?,?),XIC(Run)]OTE(x)",
			[]string{"XIC(a)XIC(b)TON(t,?,?)", "XIC(a)[XIC(b),XIC(Run)]OTE(x)"}, 2},
		{"a block leg's other leg", "XIC(r)[TON(t,?,?),XIC(b)]OTE(y)",
			[]string{"XIC(r)TON(t,?,?)", "XIC(r)[ ,XIC(b)]OTE(y)"}, 2},
		{"a seal-in in series", "[XIC(Start),XIC(Run)]XIO(Stop)OTE(Run)CTU(c,?,?)",
			[]string{"[XIC(Start),XIC(Run)]XIO(Stop)OTE(Run)", "[XIC(Start),XIC(Run)]XIO(Stop)CTU(c,?,?)"}, 2},
		{"the legs in another order: they touch nothing of each other's", "XIC(a)[OTE(x),OTE(y)]",
			[]string{"XIC(a)OTE(y)", "XIC(a)OTE(x)"}, 2},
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
		{"a leg taken ahead of one that writes what it reads", "XIC(a)[MOVE(5,n),XIC(b)ADD(n,1,m)]",
			[]string{"XIC(a)XIC(b)ADD(n,1,m)", "XIC(a)MOVE(5,n)"}, 0},
		{"a leg taken ahead of one that reads what it writes", "XIC(a)[XIC(m)OTE(y),ADD(n,1,m)]",
			[]string{"XIC(a)ADD(n,1,m)", "XIC(a)XIC(m)OTE(y)"}, 0},
		{"legs taken together", "XIC(a)[OTE(x),OTE(y),TON(t,?,?)]",
			[]string{"XIC(a)[OTE(x),OTE(y)]", "XIC(a)TON(t,?,?)"}, 0},
		{"past a one-shot", "XIC(a)OSR(s,x)OTE(y)",
			[]string{"XIC(a)OSR(s,x)", "XIC(a)OTE(y)"}, 0},
		{"past an Add-On Instruction's call", "XIC(a)Motor(m,go)OTE(y)",
			[]string{"XIC(a)Motor(m,go)", "XIC(a)OTE(y)"}, 0},
		{"past a compare", "XIC(a)OTE(x)GT(n,5)OTE(y)",
			[]string{"XIC(a)OTE(x)", "XIC(a)GT(n,5)OTE(y)"}, 2},
		{"a compare taken out", "XIC(a)GT(n,5)OTE(y)",
			[]string{"XIC(a)OTE(y)", "XIC(a)GT(n,5)"}, 0},
		{"another condition", "XIC(a)[OTE(x),OTE(y)]",
			[]string{"XIC(a)OTE(x)", "XIC(b)OTE(y)"}, 0},
		{"legs of a branch after conditions", "XIC(a)XIC(q)[XIC(b)OTE(x),XIC(f)OTE(y)]",
			[]string{"XIC(a)XIC(q)XIC(b)OTE(x)", "XIC(a)XIC(q)XIC(f)OTE(y)"}, 2},
		{"a leg left out", "XIC(a)[OTE(x),OTE(y),OTE(z)]",
			[]string{"XIC(a)OTE(x)", "XIC(a)OTE(y)"}, 0},
		// past what may end the scan or that the rule does not know, in an earlier leg
		{"past a TND in an earlier leg", "XIC(a)[XIC(c)TND(),XIC(b)TON(t,?,?)]",
			[]string{"XIC(a)XIC(b)TON(t,?,?)", "XIC(a)XIC(c)TND()"}, 0},
		{"past a JSR in an earlier leg", "XIC(a)[JSR(Sub,0),XIC(b)TON(t,?,?)]",
			[]string{"XIC(a)XIC(b)TON(t,?,?)", "XIC(a)JSR(Sub,0)"}, 0},
		{"past a JMP in an earlier leg", "XIC(a)[XIC(c)JMP(l),XIC(b)OTE(x)]",
			[]string{"XIC(a)XIC(b)OTE(x)", "XIC(a)XIC(c)JMP(l)"}, 0},
		{"past an SSV in an earlier leg", "XIC(a)[SSV(Program,P,Mode,m),XIC(b)OTE(x)]",
			[]string{"XIC(a)XIC(b)OTE(x)", "XIC(a)SSV(Program,P,Mode,m)"}, 0},
		{"a path that reads a status flag an earlier leg sets", "XIC(a)[ADD(n,1,n),XIO(S:V)OTE(x)]",
			[]string{"XIC(a)XIO(S:V)OTE(x)", "XIC(a)ADD(n,1,n)"}, 0},
		{"a path that reads S:Z an earlier leg sets", "XIC(a)[ADD(n,1,n),XIC(S:Z)OTE(x)]",
			[]string{"XIC(a)XIC(S:Z)OTE(x)", "XIC(a)ADD(n,1,n)"}, 0},
		{"a path that reads s:n an earlier leg sets", "XIC(a)[ADD(n,1,n),XIC(s:n)OTE(x)]",
			[]string{"XIC(a)XIC(s:n)OTE(x)", "XIC(a)ADD(n,1,n)"}, 0},
		{"a path that reads S:c an earlier leg sets", "XIC(a)[ADD(n,1,n),XIO(S:c)OTE(x)]",
			[]string{"XIC(a)XIO(S:c)OTE(x)", "XIC(a)ADD(n,1,n)"}, 0},
		{"a path that reads S:Minor an earlier leg sets", "XIC(a)[ADD(n,1,n),XIC(S:Minor)OTE(x)]",
			[]string{"XIC(a)XIC(S:Minor)OTE(x)", "XIC(a)ADD(n,1,n)"}, 0},
		{"a status flag on the path, the run's leg later", "XIC(S:V)[OTE(x),XIC(b)TON(t,?,?)]",
			[]string{"XIC(S:V)OTE(x)", "XIC(S:V)XIC(b)TON(t,?,?)"}, 0},
		{"the first-scan flag on the path", "XIC(S:FS)[OTE(x),XIC(b)TON(t,?,?)]",
			[]string{"XIC(S:FS)OTE(x)", "XIC(S:FS)XIC(b)TON(t,?,?)"}, 2},
		{"the first-scan flag in any spelling", "XIO(s:fs)[OTE(x),XIC(b)TON(t,?,?)]",
			[]string{"XIO(s:fs)OTE(x)", "XIO(s:fs)XIC(b)TON(t,?,?)"}, 2},
		{"the coil after a TND in its own leg still goes", "XIC(a)[XIC(b)OTE(x),XIC(c)TND()]",
			[]string{"XIC(a)XIC(b)OTE(x)", "XIC(a)XIC(c)TND()"}, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			var written []checkRung
			for _, w := range c.written {
				written = append(written, checkRungOf(t, 4, w))
			}
			rt := &routine{}
			if got := rt.peelBack(checkRungOf(t, 4, c.src).terms, written); got != c.want {
				t.Errorf("peelBack = %d, want %d", got, c.want)
			}
		})
	}
	// Rungs written for two source rungs are no split of one.
	rt := &routine{}
	if got := rt.peelBack(checkRungOf(t, 4, "XIC(a)[OTE(x),OTE(y)]").terms, []checkRung{checkRungOf(t, 4, "XIC(a)OTE(x)"), checkRungOf(t, 5, "XIC(a)OTE(y)")}); got != 0 {
		t.Errorf("rungs of two source rungs taken as a split: %d", got)
	}
}

// Each of the import's own respellings the self-check takes (speller),
// both ways: the source rung and the rung the writer gives back compare
// the same only where the class's rule holds.
func TestSelfCheckSpellings(t *testing.T) {
	types := map[string]string{"n": "DINT", "m": "DINT", "i": "INT", "d": "DINT", "r": "REAL", "q": "REAL"}
	sp := &speller{
		tt:      map[string]bool{"t": true},
		typeOf:  func(a string) string { return types[nameRe.FindString(a)] }, // n + 1 is a DINT too
		oneDim:  func(a string) bool { return a == "A" || a == "B" },
		ioAlias: map[string]string{"Local:1:I.Data.4": "Local_1_I_Data_4"},
		en:      map[string]bool{"en_r_g": true},
		uses:    func(a string) int { return map[string]int{"en_r_g": 2, "en_x_y": 3}[strings.ToLower(a)] },
	}
	for _, c := range []struct {
		class, src, written string
		same                bool
	}{
		{"legacy name", "XIC(a)MOV(1,n)", "XIC(a)MOVE(1,n)", true},
		{"legacy name", "XIC(a)MOV(1,n)", "XIC(a)MOVE(2,n)", false},
		{"TT", "XIC(t.TT)OTE(y)", "XIC(t.EN)XIO(t.DN)OTE(y)", true},
		{"TT", "XIO(t.TT)OTE(y)", "[XIO(t.EN),XIC(t.DN)]OTE(y)", true},
		{"TT", "XIC(u.TT)OTE(y)", "XIC(u.EN)XIO(u.DN)OTE(y)", false}, // a TOF's, or bits written
		{"3b CMP", "CMP(n >= 10)OTE(y)", "GE(n,10)OTE(y)", true},
		{"3b CMP", "CMP((n >= m))OTE(y)", "GE(n,m)OTE(y)", true},
		{"3b CMP", "CMP(r > 1)OTE(y)", "GT(r,1)OTE(y)", true},
		{"3b CMP", "CMP(r > q)OTE(y)", "GT(r,q)OTE(y)", true},
		{"3b CMP", "CMP(n > 1.5)OTE(y)", "GT(n,1.5)OTE(y)", false},
		{"3b CMP", "CMP(n > i)OTE(y)", "GT(n,i)OTE(y)", false},
		{"3b CMP", "CMP(d > r)OTE(y)", "GT(d,r)OTE(y)", false},
		{"3b CMP", "CMP(n + 1 > m)OTE(y)", "GT(n + 1,m)OTE(y)", false},
		{"3b CMP", "CMP(n+1 > m)OTE(y)", "GT(n+1,m)OTE(y)", false},
		{"3b CMP", "CMP(n > z)OTE(y)", "GT(n,z)OTE(y)", false}, // a type not known
		{"3c COP", "XIC(a)COP(A,B,1)", "XIC(a)COP(A[0],B[0],1)", true},
		{"3c COP", "XIC(a)COP(G,B,1)", "XIC(a)COP(G[0],B[0],1)", false},
		{"3f rack point", "XIC(Local:1:I.Data.4)OTE(y)", "XIC(Local_1_I_Data_4)OTE(y)", true},
		{"3f rack point", "XIC(Local:1:I.Data.5)OTE(y)", "XIC(Local_1_I_Data_5)OTE(y)", false},
		{"2a en_ helper", "XIC(a)OTE(en_r_g)", "XIC(a)OTE(en_r2_g)", true},
		{"2a en_ helper", "XIC(a)OTE(en_x_y)", "XIC(a)OTE(en_r2_y)", false},
		{"2a en_ helper", "XIC(a)OTE(en_r_g)", "XIC(a)OTE(en_x_y)", false}, // a name of the export's
		{"4c dead tail", "XIC(a)OTE(x)XIC(b)", "XIC(a)OTE(x)", true},
		{"4c dead tail", "XIC(a)OTE(x)GT(n,m)AFI()NOP()", "XIC(a)OTE(x)", true},
		{"4c dead tail", "XIC(a)OTE(x)ONS(s)", "XIC(a)OTE(x)", false},
		{"4c dead tail", "XIC(a)OTE(x)GT(n + 1,m)", "XIC(a)OTE(x)", false},
		{"4c dead tail", "XIC(a)[XIC(b)OTE(y),AFI()]", "XIC(a)XIC(b)OTE(y)", true},
		{"4c dead tail", "XIC(a)[XIC(b)OTE(y), ]", "XIC(a)XIC(b)OTE(y)", true},
		{"4c dead tail", "XIC(a)[XIC(b)OTE(y),XIC(b)ONS(s)]", "XIC(a)XIC(b)OTE(y)", false},
		{"4c dead tail", "XIC(a)[XIC(b)OTE(y),XIC(c)OTE(z),XIO(b)]", "XIC(a)[XIC(b)OTE(y),XIC(c)OTE(z)]", true},
	} {
		parse := func(s string) []l5x.Term {
			terms, err := l5x.ParseRung(s + ";")
			if err != nil {
				t.Fatalf("%s: %v", s, err)
			}
			return terms
		}
		a, b := termsText(sp.respell(parse(c.src))), termsText(sp.respell(parse(c.written)))
		if got := sameRung(a, b); got != c.same {
			t.Errorf("%s: %s and %s the same: %v, want %v (%s, %s)", c.class, c.src, c.written, got, c.same, a, b)
		}
	}
}

// The import's guards for TT and the en_ helper, both ways: a timer whose
// bits something else writes, or that a TOF runs, keeps its XIC(t.TT); an

// The TT guard sees a timer's status bits written through an alias (of a
// bit, of the whole timer, an alias of an alias), and a timer a structured
// text routine names: then the TT rung is kept as its Logix text. A read
// of another member there, or an alias of another timer's bit, leaves it.
func TestSelfCheckTTGuardThroughAliasesAndText(t *testing.T) {
	alias := func(name, of string) string {
		return `<Tag Name="` + name + `" TagType="Alias" Radix="Decimal" AliasFor="` + of + `" ExternalAccess="Read/Write"/>` + "\n"
	}
	st := func(text string) string {
		return `<Routine Name="Sub" Type="ST"><STContent><Line Number="0"><![CDATA[` + text + `]]></Line></STContent></Routine>` + "\n"
	}
	tags := []string{"a:BOOL", "y:BOOL", "y2:DINT", "z:BOOL", "t:TIMER=1000", "u:TIMER=1000"}
	for _, c := range []struct {
		name, tags, routine, write string
		kept                       bool
	}{
		{"an alias of its DN", alias("tDone", "t.DN"), "", "XIC(z)OTE(tDone);", true},
		{"an alias of an alias of its TT", alias("tRun", "t.TT") + alias("tRun2", "tRun"), "", "XIC(z)OTE(tRun2);", true},
		{"an alias of the whole timer", alias("tAll", "t"), "", "XIC(z)OTE(tAll.EN);", true},
		{"an alias of another timer's DN", alias("uDone", "u.DN"), "", "XIC(z)OTE(uDone);", false},
		{"structured text writes its DN", "", st("t.DN := 1;"), "XIC(z)OTE(y);", true},
		{"structured text names the whole timer", "", st("TONR(t);"), "XIC(z)OTE(y);", true},
		{"structured text reads its ACC", "", st("y2 := t.ACC;"), "XIC(z)OTE(y);", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			doc := string(miniL5X(tags, "XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", c.write))
			doc = strings.Replace(doc, "</Tags>\n<Programs>", c.tags+"</Tags>\n<Programs>", 1)
			doc = strings.Replace(doc, "</Routine>\n</Routines>", "</Routine>\n"+c.routine+"</Routines>", 1)
			f, err := l5x.Parse([]byte(doc))
			if err != nil {
				t.Fatal(err)
			}
			p, err := Import(f, Options{})
			if err != nil {
				t.Fatal(err)
			}
			src := string(p.Files["Main.ld"])
			if src == "" {
				src = string(p.Files["Main_MainRoutine.ld"])
			}
			if got := strings.Contains(src, "self-check: rung 1 comes back as XIC(t.EN)XIO(t.DN)OTE(y)"); got != c.kept {
				t.Errorf("kept by the self-check: %v, want %v\n%s", got, c.kept, src)
			}
		})
	}
}

// en_ helper anything else names keeps its name.
func TestSelfCheckGuards(t *testing.T) {
	tags := []string{"a:BOOL", "y:BOOL", "z:BOOL", "t:TIMER=1000", "u:TIMER=1000"}
	for _, c := range []struct {
		name  string
		rungs []string
		kept  bool
	}{
		{"TT of a TON", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);"}, false},
		{"TT of a TON a TOF also runs", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", "XIC(z)TOF(t,?,?);"}, true},
		{"TT of a TON whose DN a coil writes", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", "XIC(z)OTE(t.DN);"}, true},
		{"TT of a TON a MOVE writes over", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", "XIC(z)CLR(t);"}, true},
		{"TT of a TON whose ACC a MOVE writes", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", "XIC(z)MOVE(0,t.ACC);"}, false},
		{"TT of another TON's DN written", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", "XIC(z)OTE(u.DN);"}, false},
		{"TT of a TON whose EN a coil writes", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", "XIC(z)OTE(t.EN);"}, true},
		{"TT of a TON whose TT a coil writes", []string{"XIC(a)TON(t,?,?);", "XIC(t.TT)OTE(y);", "XIC(z)OTL(t.TT);"}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := importMini(t, tags, c.rungs...)
			src := string(p.Files["Main.ld"])
			// a rung naming a timer is no Logix text the write keeps: a comment
			if got := strings.Contains(src, "self-check: rung 1 comes back as XIC(t.EN)XIO(t.DN)OTE(y)"); got != c.kept {
				t.Errorf("kept by the self-check: %v, want %v\n%s", got, c.kept, src)
			}
		})
	}
	ldLib := "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	prog := "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; L : REAL; Y : BOOL; Z : BOOL;\nEND_VAR\nVAR g : Gate; END_VAR\nLD\n  RUNG r A B g:Gate(Level := L) ( Y )\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := writer.Write(prog, writer.Options{Libs: []string{ldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	const helper = "XIC(A)XIC(B)OTE(en_r_g);"
	if !strings.Contains(string(doc), helper) {
		t.Fatalf("the writer's helper rung is not %s:\n%s", helper, doc)
	}
	end := strings.LastIndex(string(doc), "</RLLContent>")
	const fbdReads = `<Routine Name="Sheet" Type="FBD"><FBDContent SheetSize="Letter - 8.5 x 11 in" SheetOrientation="Landscape"><Sheet Number="1"><IRef ID="1" X="60" Y="100" Operand="en_r_g" HideDesc="false"/><OCon ID="2" X="200" Y="100" Name="c"/><Wire FromID="1" ToID="2"/></Sheet></FBDContent></Routine>`
	for _, c := range []struct {
		name, more string
		kept       bool
	}{
		{"an en_ helper only its call reads", "", false},
		{"an en_ helper another rung reads", `<Rung Number="2" Type="N"><Text><![CDATA[XIC(en_r_g)OTE(Z);]]></Text></Rung>`, true},
		{"an en_ helper in a routine that jumps", `<Rung Number="2" Type="N"><Text><![CDATA[XIC(Z)JMP(skip);]]></Text></Rung><Rung Number="3" Type="N"><Text><![CDATA[LBL(skip)NOP();]]></Text></Rung>`, true},
		{"an en_ helper a function block diagram reads", fbdReads, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			text := string(doc[:end]) + c.more + string(doc[end:])
			if c.more == fbdReads { // a routine of its own
				text = string(doc)
				prog := strings.Index(text, `<Program Name="P"`)
				at := prog + strings.Index(text[prog:], "</Routines>")
				text = text[:at] + c.more + text[at:]
			}
			f, err := l5x.Parse([]byte(text))
			if err != nil {
				t.Fatal(err)
			}
			p, err := Import(f, Options{})
			if err != nil {
				t.Fatal(err)
			}
			src := string(p.Files["P.ld"])
			for name, f := range p.Files { // a program of two routines: one file each, its tags promoted (P_en_r_g)
				if strings.HasPrefix(name, "P_") && strings.HasSuffix(name, ".ld") {
					src = string(f)
				}
			}
			if got := regexp.MustCompile(`RUNG r0 \(\* @logix verbatim text: 'XIC\(A\)XIC\(B\)OTE\((P_)?en_r_g\);', operands: 'A, B, (P_)?en_r_g', reason: 'self-check: rung 0 [^']*en_r1_g\)'`).MatchString(src); got != c.kept {
				t.Errorf("kept by the self-check: %v, want %v\n%s", got, c.kept, src)
			}
		})
	}
	// the same program twice, each with its own program-scoped helper: a
	// helper counts in its own program only, so both fold
	two := string(doc)
	def := regexp.MustCompile(`(?s)<Program Name="P".*?</Program>`).FindString(two)
	two = strings.Replace(two, def, def+"\n"+strings.Replace(def, `<Program Name="P"`, `<Program Name="P2"`, 1), 1)
	two = strings.Replace(two, `<ScheduledProgram Name="P"/>`, `<ScheduledProgram Name="P"/>`+"\n"+`<ScheduledProgram Name="P2"/>`, 1)
	f, err := l5x.Parse([]byte(two))
	if err != nil || len(f.Controller.Programs) != 2 {
		t.Fatalf("two programs: %v", err)
	}
	p, err := Import(f, Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"P.ld", "P2.ld"} {
		if src := string(p.Files[file]); src == "" || strings.Contains(src, "self-check") {
			t.Errorf("%s: want the helper folded, no rung kept:\n%s", file, src)
		}
	}
}

// The first-scan flag is no arithmetic flag: no instruction sets it, so a
// rung the writer splits on a path that reads it comes back as its two
// rungs, and the routine is complete. An arithmetic flag there is not so.
func TestSelfCheckFirstScanFlagSplits(t *testing.T) {
	tags := []string{"b:BOOL", "x:BOOL", "t:TIMER=1000"}
	for _, c := range []struct {
		rung     string
		complete bool
	}{
		{"XIC(S:FS)[OTE(x),XIC(b)TON(t,?,?)];", true},
		{"XIO(s:fs)[OTE(x),XIC(b)TON(t,?,?)];", true},
		{"XIC(S:V)[OTE(x),XIC(b)TON(t,?,?)];", false},
	} {
		p := importMini(t, tags, c.rung)
		if r := mainResult(t, p); r.Complete != c.complete {
			t.Errorf("%s: complete %v, want %v: %q\n%s", c.rung, r.Complete, c.complete, r.Reasons, p.Files["Main.ld"])
		}
	}
}
