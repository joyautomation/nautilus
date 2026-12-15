package importer

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// A rung split at a mid-rung output starts each rung it becomes with the
// condition ahead of the split again. A coil mid-rung no longer splits a
// rung (midrung_import_test.go); here a timer whose rung-in passes on, or
// a timer in a branch leg, makes the split, and a coil ahead of it falls
// back to the split it had before. Logix evaluated it once, so the
// split is made only when evaluating it again is the same (#1881): the
// prefix only reads, and nothing ahead of the next rung writes what it
// reads. Otherwise the rung is refused, never run twice: kept as its
// Logix text where it can be (#1868), else a comment.
func TestSplitPrefixEvaluatedAgainRefused(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "f:BOOL", "x:BOOL", "y:BOOL", "z:BOOL", "q:BOOL", "s1:BOOL", "n:DINT", "m:DINT", "w:DINT", "t:TIMER=1500", "c:COUNTER=5"}
	for rung, want := range map[string]string{
		// a later coil of a run in series writes what the prefix reads
		// (x=0: Logix runs the MOVE, the rung after OTL(x) would not)
		"XIO(x)OTE(y)OTL(x)TON(t,?,?)MOVE(1,m);":                                    "a OTL ahead of the rest of the rung writes x",
		"XIC(x)OTE(y)OTU(x)TON(t,?,?)MOVE(1,m);":                                    "a OTU ahead of the rest of the rung writes x",
		"XIC(a)[XIC(b)OTE(x) ,XIC(q)OTE(y) ]XIC(x)OTE(z)OTU(x)TON(t,?,?)MOVE(1,m);": "writes x",
		// a box ahead of the split would run once per rung: n += 2
		"ADD(n,1,n)TON(t,?,?)MOVE(66,m);": "ADD(n,1,n), which writes or keeps state",
		// a one-shot's edge would be taken once per rung
		"XIC(a)ONS(s1)TON(t,?,?)MOVE(1,m);": "writes or keeps state",
		// a timer would be timed once per rung
		"XIC(a)TON(t,?,?)XIC(t.DN)OTE(x)CTU(c,?,?)MOVE(1,m);": "writes or keeps state",
		// the prefix only reads, but the split's coil writes what it reads
		"XIO(f)OTE(f)TON(t,?,?)MOVE(1,m);": "a OTE ahead of the rest of the rung writes f",
		// a member, bit or element counts as its base tag
		"XIC(w.3)OTE(w.4)TON(t,?,?)MOVE(1,m);": "writes w,",
		// a seal-in coil read through XIO is not the seal-in: the prefix
		// is not monotone in it
		"[XIC(a) ,XIO(x) ]OTE(x)TON(t,?,?)MOVE(1,m);": "a OTE ahead of the rest of the rung writes x",
		// nor when the condition reads it through a compare too
		"[XIC(a) ,XIC(x) ]EQU(x,1)OTE(x)TON(t,?,?)MOVE(1,m);": "a OTE ahead of the rest of the rung writes x",
		// an instruction placed again by its own text in a new element: a
		// branch's condition legs come back folded into one, and the box
		// in a leg would run once per rung (n += 2)
		"XIC(a)[ADD(n,1,n)OTE(b) ,TON(t,?,?) ]OTE(f);":              "ADD(n,1,n), which writes or keeps state",
		"XIC(a)[MOVE(n,m)OTE(b) ,TON(t,?,?) ]OTE(f);":               "MOVE(n,m), which writes or keeps state",
		"XIC(a)[XIC(x)OTE(b) ,XIC(b)OTE(x) ,TON(t,?,?) ]MOVE(1,m);": "a OTE ahead of the rest of the rung writes x",
		// a condition leg read after a leg that came later wrote it:
		// Logix read x before OTE(x) (a=1, b=0, x=1: f is 0 in Logix)
		"XIC(a)[XIO(x) ,XIC(b)OTE(x) ,TON(t,?,?) ]OTE(f);": "XIO(x) reads x, which a OTE after it in the rung writes",
		// the timer's rung runs ahead of the leg that read its DN first
		"XIC(a)[XIC(t.DN) ,XIC(b)TON(t,?,?) ]OTE(x);": "XIC(t.DN) reads t, which a TON after it in the rung writes",
		// a condition the timer's own rung updates, read again after it
		"XIC(t.DN)[TON(t,?,?) ,OTE(x) ];": "a TON ahead of the rest of the rung writes t",
		// a one-shot's output bit, read again after it is written
		"XIO(x)OSR(s1,x)OTE(b);": "a OSR ahead of the rest of the rung writes x",
		// the leg that is a rung of its own runs first: its compare reads
		// n before the MOVE ahead of it in Logix writes it
		"XIC(a)[MOVE(1,n) ,EQU(n,1)OTE(b) ,TON(t,?,?) ]OTE(f);": "MOVE(1,n) writes n, which EQU(n,1) after it in the rung reads",
		"XIC(a)[MOVE(1,n) ,EQU(n,1)TON(t,?,?) ]OTE(x);":         "MOVE(1,n) writes n, which EQU(n,1) after it in the rung reads",
	} {
		p := mustImport(t, miniL5X(tags, rung))
		src := string(p.Files["Main.ld"])
		if !refusedSplit(src, "split-prefix", "split-order") || !strings.Contains(src, want) || strings.Contains(src, "RUNG r0b") {
			t.Errorf("%s: want it refused naming %q:\n%s", rung, want, src)
		}
	}
}

// The splits that evaluate the same prefix again to the same value stay:
// a pure prefix nothing ahead writes, a write that comes after the rung
// that reads it again, and a one-shot whose pulse tag carries the edge.
func TestSplitPrefixPureStillSplits(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "x:BOOL", "y:BOOL", "m:DINT", "Start:BOOL", "Run:BOOL", "Stop:BOOL", "t:TIMER=1500", "DN:BOOL", "c:COUNTER=5"}
	for rung, want := range map[string][]string{
		// a run of coils in series, the later one writing a tag nothing
		// after it reads
		"XIC(a)OTE(y)OTL(b)TON(t,?,?)MOVE(1,m);":        {"RUNG r0\n    a ( y ) ( S b )", "RUNG r0c\n    a { m := 1 }"},
		"XIC(a)OTE(x)TON(t,?,?)MOVE(1,m);":              {"RUNG r0\n    a ( x )", "RUNG r0c\n    a { m := 1 }"},
		"XIC(a)OTE(x)TON(t,?,?)XIC(b)OTE(a);":           {"RUNG r0\n    a ( x )", "RUNG r0c\n    a b ( a )"},
		"XIC(a)XIC(b)ONS(s1)OTE(x)TON(t,?,?)MOVE(1,m);": {"RUNG r0b\n", "RUNG r0d\n"},
		// a member name is not the tag of that name
		"XIC(t.DN)OTE(DN)CTU(c,?,?)MOVE(1,m);": {"RUNG r0\n    t.Q ( DN )", "RUNG r0c\n    t.Q { m := 1 }"},
		// the seal-in: OTE(Run) sets Run to the prefix's own value, and a
		// prefix that reads Run only through XIC reads that value again
		"[XIC(Start) ,XIC(Run) ]XIO(Stop)[OTE(Run) ,TON(t,?,?) ];":     {"RUNG r0\n    [ Start | Run ] /Stop ( Run )", "RUNG r0b\n    [ Start | Run ] /Stop t:TON("},
		"[XIC(Start) ,XIC(Run) ]XIO(Stop)OTE(Run)CTU(c,?,?)MOVE(1,m);": {"RUNG r0\n    [ Start | Run ] /Stop ( Run )", "RUNG r0c\n    [ Start | Run ] /Stop { m := 1 }"},
		// a LIMIT test only reads
		"LIMIT(1,m,10)OTE(x)TON(t,?,?)MOVE(1,m);": {"RUNG r0 (* @logix LIMIT", "RUNG r0c (* @logix LIMIT"},
		// an output leg is a rung of its own; the condition leg folds into
		// the rung after it, the output leg's coil not run again
		"XIC(a)[XIC(b)OTE(x) ,XIO(b) ]TON(t,?,?)MOVE(1,m);": {"RUNG r0\n    a b ( x )", "RUNG r0c\n"},
		// a timer in a leg is a rung of its own, ahead; the leg's
		// condition is read again, and the leg after it reads Run
		"XIC(a)[XIC(b)TON(t,?,?) ,XIC(Run) ]OTE(x);": {"t:TON(", "RUNG r0b\n"},
		// so is a one-shot in a leg: its pulse tag carries the edge
		"XIC(a)[XIC(b)ONS(s1) ,XIC(Run) ]OTE(x);": {"( P os_r0_1 )", "RUNG r0b\n"},
		// a timer after the one-shot in that leg reads the pulse tag; a
		// timer after a branch in a leg, that branch
		"XIC(a)[XIC(b)ONS(s1)TON(t,?,?) ,XIC(Run) ]OTE(x);":        {"os_r0_1 t:TON(", "RUNG r0c\n"},
		"XIC(a)[[XIC(b) ,XIC(Stop) ]TON(t,?,?) ,XIC(Run) ]OTE(x);": {"[ b | Stop ] t:TON(", "RUNG r0b\n"},
		// a compare read again after a box ahead of it in Logix wrote
		// its tag: Logix read it after that write as well
		"XIC(a)[MOVE(5,m) ,GRT(m,3)TON(t,?,?) ];": {"RUNG r0\n    a [ { m := 5 } | GT(m, 3) ]", "RUNG r0b\n    a GT(m, 3) t:TON("},
	} {
		p := mustImport(t, miniL5X(tags, rung))
		src := string(p.Files["Main.ld"])
		if strings.Contains(src, "// not imported") {
			t.Errorf("%s: refused:\n%s", rung, src)
			continue
		}
		for _, w := range want {
			if !strings.Contains(src, w) {
				t.Errorf("%s: want %q:\n%s", rung, w, src)
			}
		}
	}
}

// An alias tag is the tag it aliases: a write of either is a write of what
// a condition reading the other reads, both ways round.
func TestSplitPrefixThroughAnAlias(t *testing.T) {
	tags := []string{"a:BOOL", "x:BOOL", "m:DINT", "t:TIMER=1500"}
	for _, rung := range []string{"XIO(al)OTE(x)TON(t,?,?)MOVE(1,m);", "XIO(x)OTE(al)TON(t,?,?)MOVE(1,m);"} {
		doc := strings.Replace(string(miniL5X(tags, rung)), "<Tags>\n", "<Tags>\n<Tag Name=\"al\" TagType=\"Alias\" AliasFor=\"x\" Radix=\"Decimal\" ExternalAccess=\"Read/Write\"/>\n", 1)
		p := mustImport(t, []byte(doc))
		src := string(p.Files["Main.ld"])
		if !refusedSplit(src, "split-prefix") || !strings.Contains(src, "writes x,") {
			t.Errorf("%s: want it refused, al being x:\n%s", rung, src)
		}
	}
}

// A continuation rung (XIC(t.DN) after a TOF's rung) folds onto the
// timer's rung, and is guarded as one: splitting it would run the timer
// twice.
func TestSplitPrefixContinuationRung(t *testing.T) {
	p := mustImport(t, miniL5X([]string{"a:BOOL", "y:BOOL", "m:DINT", "t:TIMER=1500", "c:COUNTER=5"}, "XIC(a)TOF(t,?,?);", "XIC(t.DN)OTE(y)CTU(c,?,?)MOVE(1,m);"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "// not imported (split-prefix") || !strings.Contains(src, "TOF(t,?,?), which writes or keeps state") || !strings.Contains(src, "RUNG r0\n    a t:TOF(") {
		t.Errorf("want the continuation rung refused, the timer's rung kept:\n%s", src)
	}
}

// A refused split leaves nothing of itself behind: no one-shot tag
// declared for it, and no output role on a tag only it writes.
func TestSplitPrefixRefusedLeavesNothing(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "x:BOOL", "y:BOOL", "z:BOOL", "n:DINT", "m:DINT", "t:TIMER=1500", "c:COUNTER=5"}
	for _, c := range []struct {
		name  string
		rungs []string
		out   []string // tags only the refused rung writes
		pulse string   // the next one-shot's tag, numbered as if the refused rung were not there
	}{
		{"a split", []string{"XIC(a)XIC(b)ONS(s1)ADD(n,1,n)OTE(x)TON(t,?,?)MOVE(1,m);", "XIC(a)XIC(b)ONS(s2)OTE(y)MOVE(2,m);"}, []string{"x", "n"}, "os_r1_1"},
		// a continuation rung folded onto its TOF's rung, refused
		{"a continuation", []string{"XIC(a)TOF(t,?,?);", "XIC(t.DN)OTE(y)CTU(c,?,?)XIC(b)ONS(s1)OTE(x)MOVE(1,m);", "XIC(a)XIC(b)ONS(s2)OTE(z)MOVE(2,m);"}, []string{"y", "x"}, "os_r2_1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rungs...))
			src := string(p.Files["Main.ld"])
			if !strings.Contains(src, "// not imported (split-prefix") {
				t.Fatalf("want it refused:\n%s", src)
			}
			if !strings.Contains(src, c.pulse+" : BOOL") || strings.Count(src, "one-shot of a rung condition") != 1 {
				t.Errorf("want one one-shot tag, %s, the refused rung's not declared:\n%s", c.pulse, src)
			}
			tf := string(p.Files["tags/logix.yaml"])
			for _, tag := range c.out {
				if strings.Contains(tf, "name: "+tag+", role: output") {
					t.Errorf("%s has an output role, written only by the refused rung:\n%s", tag, tf)
				}
			}
		})
	}
}

// splitSafe on rungs it is handed directly: an element it has no source
// for refuses the rung, and an element placed from two instructions came
// from both (here a box first, then a contact of the same text: the box
// still runs again).
func TestSplitSafeTracesEveryElement(t *testing.T) {
	xic := &l5x.Instr{Mnemonic: "XIC", Args: []string{"a"}}
	add := &l5x.Instr{Mnemonic: "ADD", Args: []string{"n", "1", "n"}}
	ote := &l5x.Instr{Mnemonic: "OTE", Args: []string{"y"}}
	mov := &l5x.Instr{Mnemonic: "MOVE", Args: []string{"1", "m"}}
	newRT := func() *routine {
		rt := &routine{elems: map[string]elemSrc{}, instrIdx: map[*l5x.Instr]int{}}
		for k, in := range []*l5x.Instr{xic, add, ote, mov} {
			rt.instrIdx[in] = k
		}
		rt.noteElems([]string{"( y )"}, []*l5x.Instr{ote})
		rt.noteElems([]string{"{ m := 1 }"}, []*l5x.Instr{mov})
		return rt
	}
	bodies := [][]string{{"a", "( y )"}, {"a", "{ m := 1 }"}}

	rt := newRT()
	rt.noteElems([]string{"a"}, []*l5x.Instr{xic})
	if err := rt.splitSafe(bodies); err != nil {
		t.Fatalf("a pure prefix: %v", err)
	}
	rt = newRT()
	if err := rt.splitSafe(bodies); err == nil || !strings.Contains(err.text, "cannot tell which Logix instructions a in them came from") {
		t.Errorf("an element with no source: %v, want it refused", err)
	}
	rt = newRT()
	rt.noteElems([]string{"a"}, []*l5x.Instr{add})
	rt.noteElems([]string{"a"}, []*l5x.Instr{xic})
	if err := rt.splitSafe(bodies); err == nil || !strings.Contains(err.text, "ADD(n,1,n), which writes or keeps state") {
		t.Errorf("an element from a box and a contact: %v, want the box refused", err)
	}
}

// An Add-On Instruction call with a rung condition comes as the writer's
// en_ helper rung and the call rung. The helper's conditions are the call
// rung's prefix, from instructions of the rung before it: a split of the
// call rung is refused for the call it would run again, not as an element
// of unknown source.
func TestSplitPrefixAfterAnEnableHelper(t *testing.T) {
	ldLib := "FUNCTION_BLOCK Gate\nVAR_INPUT  Open : BOOL; Level : REAL; END_VAR\nVAR_OUTPUT Pass : BOOL; END_VAR\nLD\n  RUNG p Open GT(Level, 1.0) ( Pass )\nEND_LD\nEND_FUNCTION_BLOCK\n"
	src := "PROGRAM P\nVAR_EXTERNAL\n  A : BOOL; B : BOOL; L : REAL; Y : BOOL; m : DINT;\nEND_VAR\nVAR g : Gate; END_VAR\nLD\n  RUNG r A B g:Gate(Level := L) ( Y )\nEND_LD\nEND_PROGRAM\n"
	doc, diags, err := writer.Write(src, writer.Options{Libs: []string{ldLib}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	const call = "Gate(g,en_r_g,L)XIC(g.Pass)OTE(Y);"
	if !strings.Contains(string(doc), call) {
		t.Fatalf("the writer's call rung is not %s:\n%s", call, doc)
	}
	p := mustImport(t, []byte(strings.Replace(string(doc), call, "Gate(g,en_r_g,L)OTE(Y)MOVE(1,m);", 1)))
	got := string(p.Files["P.ld"])
	if !strings.Contains(got, "reason: 'split-prefix: the condition ahead of a mid-rung output holds Gate(g,en_r_g,L), which writes or keeps state") {
		t.Errorf("want the split refused for the call:\n%s", got)
	}
	// The helper rung goes with the call it enables: the call kept as its
	// Logix text, the helper is too, ahead of it, its en_ tag declared.
	if !strings.Contains(got, "RUNG r0 (* @logix verbatim text: 'XIC(A)XIC(B)OTE(en_r_g);', operands: 'A, B, en_r_g', reason: 'enable-helper: the Add-On Instruction call it enables, rung 1, is kept as Logix text' *)") ||
		!strings.Contains(got, "RUNG r1 (* @logix verbatim text: 'Gate(g,en_r_g,L)OTE(Y)MOVE(1,m);'") ||
		!strings.Contains(got, "en_r_g : BOOL;") {
		t.Errorf("want the en_ helper kept as Logix text with its call:\n%s", got)
	}
	if !strings.Contains(got, "2 of its rungs are kept as Logix text") {
		t.Errorf("want both rungs counted kept:\n%s", got)
	}
	// A call that cannot be kept as Logix text (it runs a timer): both
	// are comments, as before, and neither is counted carried.
	withTimer := strings.Replace(string(doc), call, "Gate(g,en_r_g,L)OTE(Y)TON(tm,?,?);", 1)
	withTimer = strings.Replace(withTimer, `<Tag Name="en_r_g" `, `<Tag Name="tm" TagType="Base" DataType="TIMER" Constant="false" ExternalAccess="Read/Write">
<Data Format="Decorated"><Structure DataType="TIMER"><DataValueMember Name="PRE" DataType="DINT" Radix="Decimal" Value="1000"/><DataValueMember Name="ACC" DataType="DINT" Radix="Decimal" Value="0"/><DataValueMember Name="EN" DataType="BOOL" Value="0"/><DataValueMember Name="TT" DataType="BOOL" Value="0"/><DataValueMember Name="DN" DataType="BOOL" Value="0"/></Structure></Data>
</Tag>
<Tag Name="en_r_g" `, 1)
	got = string(mustImport(t, []byte(withTimer)).Files["P.ld"])
	if !strings.Contains(got, "// not imported (enable-helper: the Add-On Instruction call it enables, rung 1, is not carried)") ||
		!strings.Contains(got, "XIC(A)XIC(B)OTE(en_r_g)") || !strings.Contains(got, ": 0 of 2 rungs carried.") || strings.Contains(got, "@logix verbatim") {
		t.Errorf("want the helper and its call both comments:\n%s", got)
	}
	// Asked before either is declared (#1899): a helper that could be
	// kept declares no en_ tag for a call that cannot. (In a program of
	// one routine every program tag is declared anyway, #1877; so a
	// second routine.)
	second := strings.Replace(withTimer, "</Routine>\n</Routines>\n</Program>",
		"</Routine>\n<Routine Name=\"Other\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Text>\n<![CDATA[XIC(A)OTE(Y);]]>\n</Text>\n</Rung>\n</RLLContent>\n</Routine>\n</Routines>\n</Program>", 1)
	if second == withTimer {
		t.Fatal("no second routine added")
	}
	files := mustImport(t, []byte(second)).Files
	got = string(files["P_MainRoutine.ld"])
	if !strings.Contains(got, "// not imported (enable-helper:") || strings.Contains(got, "@logix verbatim") {
		t.Errorf("two routines: want the helper and its call both comments:\n%s", got)
	}
	for name, f := range files {
		if strings.Contains(string(f), "en_r_g : BOOL") {
			t.Errorf("%s declares en_r_g, which no carried rung names:\n%s", name, f)
		}
	}
}

// refusedSplit says src refuses a rung for one of kinds: kept as its
// Logix text with that reason, or a comment.
func refusedSplit(src string, kinds ...string) bool {
	for _, k := range kinds {
		if strings.Contains(src, "// not imported ("+k) || strings.Contains(src, "reason: '"+k+":") {
			return true
		}
	}
	return false
}

// A seal-in is the earlier rung being this rung's first elements and the
// coil: the shape of XIC(x)[XIC(a)OTE(x) ,XIC(b) ]OTE(f), whose earlier
// rung x a ( x ) holds only instructions this rung reads again, is not
// one (x=1, a=0, b=1 is f=1 in Logix, x read before OTE(x), and f=0 read
// again after). (The import refuses that rung as branch-order first; the
// guard does not lean on it.)
func TestSplitSafeSealInIsAPrefix(t *testing.T) {
	x := &l5x.Instr{Mnemonic: "XIC", Args: []string{"x"}}
	a := &l5x.Instr{Mnemonic: "XIC", Args: []string{"a"}}
	ote := &l5x.Instr{Mnemonic: "OTE", Args: []string{"x"}}
	b := &l5x.Instr{Mnemonic: "XIC", Args: []string{"b"}}
	f := &l5x.Instr{Mnemonic: "OTE", Args: []string{"f"}}
	rt := &routine{elems: map[string]elemSrc{}, instrIdx: map[*l5x.Instr]int{}}
	for k, in := range []*l5x.Instr{x, a, ote, b, f} {
		rt.instrIdx[in] = k
	}
	rt.noteElems([]string{"x"}, []*l5x.Instr{x})
	rt.noteElems([]string{"a"}, []*l5x.Instr{a})
	rt.noteElems([]string{"( x )"}, []*l5x.Instr{ote})
	rt.noteElems([]string{"[ a | b ]"}, []*l5x.Instr{a, b})
	rt.noteElems([]string{"( f )"}, []*l5x.Instr{f})
	err := rt.splitSafe([][]string{{"x", "a", "( x )"}, {"x", "[ a | b ]", "( f )"}})
	if err == nil || !strings.Contains(err.text, "a OTE ahead of the rest of the rung writes x") {
		t.Errorf("got %v, want it refused", err)
	}
	// The seal-in itself: the earlier rung is this rung's start and the coil.
	if err := rt.splitSafe([][]string{{"x", "a", "( x )"}, {"x", "a", "( f )"}}); err != nil {
		t.Errorf("the seal-in: %v", err)
	}
	// Only an OTE of x is the seal-in's coil.
	rt.elems["( x )"] = elemSrc{{Mnemonic: "OTL", Args: []string{"x"}}: true}
	if err := rt.splitSafe([][]string{{"x", "a", "( x )"}, {"x", "a", "( f )"}}); err == nil {
		t.Errorf("a coil from an OTL taken for the seal-in")
	}
}
