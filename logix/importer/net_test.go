package importer

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/dialect"
	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/lang/st"
)

// checks fails the test unless every ladder file of the import compiles with
// the project's other files, its rungs kept as Logix text as naut check
// reads them.
func checks(t *testing.T, p *Project) {
	t.Helper()
	set := (&importer{proj: p}).librarySet()
	for name, src := range p.Files {
		if strings.HasSuffix(name, ".ld") {
			if err := set.compiles(string(src), set.all); err != nil {
				t.Errorf("%s does not compile: %v\n%s", name, err, src)
			}
		}
	}
}

// A rung whose ladder nautilus does not compile keeps its Logix text, with
// the compiler's reason; the rungs beside it are ladder as ever.
func TestImportKeepsARungThatDoesNotCompile(t *testing.T) {
	tags := []string{"a:BOOL", "c:BOOL", "n:DINT", "m:DINT", "r:REAL", "lr:LREAL", "t:TIMER=1000"}
	for _, c := range []struct{ rung, why string }{
		{"XIC(a)MOVE(c,n);", "SEL inputs must share a type"},
		{"XIC(a)EQ(c,n)MOVE(3,m);", "comparison requires numeric operands"},
		{"XIC(a)MOVE(lr,r);", "cannot assign LREAL to REAL"},
		{"XIC(a)NEG(-1,n);", "negate with SUB(0, a)"},
	} {
		rungs := []string{"XIC(a)MOVE(-1,m);", c.rung, "XIC(c)MOVE(m,n);"}
		pl := pulsePlace{"program", func(rungs ...string) []byte { return miniL5X(tags, rungs...) }, "Main.ld"}
		p := mustImport(t, pl.doc(rungs...))
		src := string(p.Files["Main.ld"])
		for _, want := range []string{"RUNG r0\n    a { m := DINT#-1 }\n", "RUNG r1 (* @logix verbatim text: '" + c.rung + "'", "reason: 'compile: nautilus does not run the rung as ladder yet (", c.why, "RUNG r2\n    c { n := m }\n"} {
			if !strings.Contains(src, want) {
				t.Errorf("%s: want %q:\n%s", c.rung, want, src)
			}
		}
		if p.Verbatim != 1 || p.Imported != 3 {
			t.Errorf("%s: %d of %d rungs carried, %d as text", c.rung, p.Imported, p.Rungs, p.Verbatim)
		}
		checks(t, p)
		if _, back, _ := pl.back(t, p); !slices.Equal(back, rungs) {
			t.Errorf("%s: written back %v", c.rung, back)
		}
	}
	// A timer has no Logix text to fall back to: a comment that says why.
	for _, rung := range []string{"XIC(a)MOVE(r,t.ACC);", "XIC(a)MOVE(r,t.PRE);"} {
		p := mustImport(t, miniL5X(tags, "XIC(a)MOVE(-1,m);", rung))
		if src := string(p.Files["Main.ld"]); !strings.Contains(src, "// not imported (compile: nautilus does not run the rung as ladder yet (cannot assign REAL to TIME); not kept as Logix text: t is a TIMER instance): "+rung) || !strings.Contains(src, "NOT deployable") {
			t.Errorf("%s:\n%s", rung, src)
		}
		checks(t, p)
	}
}

// What was folded into a rung is refused alone when it alone is the trouble.
func TestImportRefusesOnlyTheFoldThatDoesNotCompile(t *testing.T) {
	tags := []string{"a:BOOL", "c:BOOL", "n:DINT", "t:TIMER=1000"}
	p := mustImport(t, miniL5X(tags, "XIC(a)TOF(t,?,?);", "XIC(t.DN)MOVE(c,n);"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "a t:TOF(PT := T#1S)\n") || !strings.Contains(src, "): XIC(t.DN)MOVE(c,n);") {
		t.Errorf("want the timer's rung carried without the rung after it:\n%s", src)
	}
	checks(t, p)
	// an output of a block copied to a bit: the call is ladder, the copy text
	rungs := []string{"XIC(A)Tally(Inst,2)OTE(Y);", "XIC(Inst.EnableIn)MOVE(Inst.N,Arr[0].1);"}
	p, src, back := heldTrip(t, rungs...)
	if !strings.Contains(src, "A Inst:Tally(Limit := 2) ( Y )\n") || !strings.Contains(src, "@logix verbatim text: '"+rungs[1]+"'") {
		t.Errorf("want the call carried without the copy after it:\n%s", src)
	}
	if !slices.Equal(back, rungs) {
		t.Errorf("written back %v", back)
	}
	checks(t, p)
}

// A timer with a reset is the logix dialect's TONR, which no file of the
// project declares: its routine compiles, and a rung beside it is judged.
func TestImportKnowsTheDialectsTimer(t *testing.T) {
	tags := []string{"a:BOOL", "c:BOOL", "n:DINT", "t:TIMER=1000"}
	rungs := []string{"XIC(c)RES(t);", "XIC(a)TON(t,?,?);"}
	p := mustImport(t, miniL5X(tags, rungs...))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "t:TONR(") || p.Complete != 1 || !p.RoutineResults[0].Complete {
		t.Errorf("%v %+v\n%s", p.Notes, p.RoutineResults, src)
	}
	p = mustImport(t, miniL5X(tags, append(rungs, "XIC(a)MOVE(c,n);")...))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "t:TONR(") || !strings.Contains(src, "@logix verbatim text: 'XIC(a)MOVE(c,n);'") || !p.RoutineResults[0].Complete {
		t.Errorf("%v %+v\n%s", p.Notes, p.RoutineResults, src)
	}
	checks(t, p)
	// the declaration is the dialect's
	libs, err := dialect.Sources("logix")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range libs {
		real, err := st.Parse(l.ST)
		if err != nil {
			t.Fatal(err)
		}
		ours, err := st.Parse(tonrLib.src)
		if err != nil {
			t.Fatal(err)
		}
		pins := func(p *st.Program) string {
			s := ""
			for _, b := range p.FBDecls[0].VarBlocks {
				for _, d := range b.Variables {
					if b.Kind != "VAR" {
						s += fmt.Sprintf("%s %s %s;", b.Kind, d.Name, d.Datatype)
					}
				}
			}
			return p.FBDecls[0].Name + s
		}
		if len(real.FBDecls) != 1 || pins(real) != pins(ours) {
			t.Errorf("the dialect has %s, the import thinks %s", pins(real), pins(ours))
		}
	}
}

// A rung that does not compile in an Add-On Instruction is refused there, and
// no rung that calls the block is.
func TestImportKeepsTheCallsOfABlockThatDoesNotCompile(t *testing.T) {
	p := mustImport(t, pulseAOI("XIC(a)MOVE(b,n);", "XIC(b)OTE(y);"))
	if src := string(p.Files["lib/Pulser.ld"]); !strings.Contains(src, "@logix verbatim text: 'XIC(a)MOVE(b,n);'") || !strings.Contains(src, "b ( y )") {
		t.Errorf("want only the block's first rung as text:\n%s", src)
	}
	if src := string(p.Files["Main.ld"]); strings.Contains(src, "verbatim") || !strings.Contains(src, "p1:Pulser(") {
		t.Errorf("want the call as ladder:\n%s", src)
	}
	checks(t, p)
	// A block in ST that nautilus does not compile is the block's own trouble.
	doc := string(pulseAOI("XIC(b)OTE(y);"))
	from, to := strings.Index(doc, `<Routine Name="Logic"`), strings.Index(doc, "</Routine>")
	for _, body := range []string{"n := a;", "IF a THEN n := ; END_IF;"} { // the second does not even parse
		p = mustImport(t, []byte(doc[:from]+`<Routine Name="Logic" Type="ST"><STContent><Line Number="0"><![CDATA[`+body+`]]></Line></STContent>`+doc[to:]))
		if !strings.Contains(string(p.Files["lib/Pulser.st"]), body) || slices.ContainsFunc(p.Notes, func(n Note) bool { return n.Reason == "compile" }) || !p.RoutineResults[0].Complete {
			t.Errorf("the caller is blamed for its block, %s: %v %+v", body, p.Notes, p.RoutineResults)
		}
	}
}

// Each rung compiles and the file does not: a tag has the name nautilus gives
// another rung's edge. No rung is refused, and the report says what is wrong
// rather than call the routine carried.
func TestImportReportsAFileThatDoesNotCompile(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"a:BOOL", "b:BOOL", "st:BOOL", "y:BOOL", "z:BOOL", "rt_r0_y:BOOL"},
		"XIC(a)XIC(b)ONS(st)OTE(y);", "XIC(rt_r0_y)OTE(z);"))
	if p.Verbatim != 0 || p.Imported != 2 || p.Complete != 0 {
		t.Errorf("%d rungs carried, %d as text, %d routines complete", p.Imported, p.Verbatim, p.Complete)
	}
	const why = `"rt_r0_y" is not a function-block instance`
	if r := p.RoutineResults[0]; r.Complete || len(r.Reasons) != 1 || !strings.Contains(r.Reasons[0], why) {
		t.Errorf("the routine's result: %+v", r)
	}
	if !slices.ContainsFunc(p.Notes, func(n Note) bool {
		return n.Owner == "Main/MainRoutine" && n.Reason == "compile" && strings.HasPrefix(n.Text, "Main.ld does not compile, though each of its rungs does alone: ") && strings.Contains(n.Text, why)
	}) {
		t.Errorf("no note says so: %v", p.Notes)
	}
}

// The export is lowered a second time when a rung does not compile: the first
// time leaves it as it was, and nothing behind in the project.
func TestImportLeavesTheExportAsItWas(t *testing.T) {
	for name, doc := range map[string][]byte{
		"program": miniL5X(pulseTags, "XIC(a)XIC(b)ONS(st)MOVE(-1,n);", "XIC(a)TON(t,?,?);", "XIC(b)MOVE(c,n);", "XIC(Local:1:I.Data.3)OTE(y);", "XIC(x)OSR(s2,z);"),
		"block":   pulseAOI("XIC(a)XIC(b)ONS(st)MOVE(-1,n);", "XIC(b)MOVE(c,n);"),
	} {
		f, err := l5x.Parse(doc)
		if err != nil {
			t.Fatal(err)
		}
		fresh, _ := l5x.Parse(doc)
		first, err := Import(f, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(f, fresh) {
			t.Errorf("%s: the import changed the export", name)
		}
		second, err := Import(f, Options{})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(first.Notes, second.Notes) || len(first.Files) != len(second.Files) {
			t.Errorf("%s: another report: %v, %v", name, first.Notes, second.Notes)
		}
		for file, src := range first.Files {
			if !bytes.Equal(src, second.Files[file]) {
				t.Errorf("%s: %s differs:\n%s\n%s", name, file, src, second.Files[file])
			}
		}
		if n := strings.Count(string(first.Files["Main.ld"])+string(first.Files["lib/Pulser.ld"]), "'compile: "); n != 1 {
			t.Errorf("%s: %d rungs refused, want 1", name, n)
		}
	}
}

// In an Add-On Instruction the compiler names the block, then a line of a
// source the check made up: the reason keeps the block and drops the line.
func TestCompileReasonInABlockHasNoMadeUpLine(t *testing.T) {
	p := mustImport(t, pulseAOI("XIC(a)MOVE(c,n);"))
	src := string(p.Files["lib/Pulser.ld"])
	if !strings.Contains(src, "reason: 'compile: nautilus does not run the rung as ladder yet (FUNCTION_BLOCK Pulser: SEL inputs must share a type)'") {
		t.Errorf("want the reason without a line number:\n%s", src)
	}
	for _, n := range p.Notes {
		if strings.Contains(n.Why, "line ") {
			t.Errorf("note: %s", n)
		}
	}
}
