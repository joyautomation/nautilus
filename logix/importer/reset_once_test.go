package importer

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// A RES rung or a MOVE onto a preset folds into a block's call only in the
// shape the writer gives back: the one RES of an instance one block rung
// runs (a counter's after its CTU, a timer's right ahead of its TON), and
// a MOVE that is the one write of a preset one block rung takes. Anything
// else carried as ladder would come back with a rung lost, merged,
// doubled or moved: those RES rungs stay comments, with the reason, and
// the routine is not complete; the MOVEs stay rungs that set the preset
// variable. In a program and in an Add-On Instruction alike.
func TestEachResetAndPresetIsCarriedOnceOrNotAtAll(t *testing.T) {
	for _, c := range []struct {
		name  string
		rungs []string
		// carried: written back, the same rungs; else not complete with
		// carried of len(rungs) carried, each RES rung a comment with why.
		complete bool
		carried  int
		ladder   string // a line of the import
		why      string
	}{
		{"two RES on a counter",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(c)RES(k);"},
			false, 1, "a k:CTU(PV := 5)", "2 RES on k in this routine"},
		{"three RES on a counter",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(c)RES(k);", "XIC(x)RES(k);"},
			false, 1, "a k:CTU(PV := 5)", "3 RES on k in this routine"},
		{"a RES before and one after the count",
			[]string{"XIC(b)RES(k);", "XIC(a)CTU(k,?,?);", "XIC(c)RES(k);"},
			false, 1, "a k:CTU(PV := 5)", "RES on k in this routine"},
		{"two RES around the done bit",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(k.DN)OTE(x);", "XIC(b)RES(k);", "XIC(c)RES(k);"},
			false, 2, "a k:CTU(PV := 5) ( x )", "2 RES on k in this routine"},
		{"two CTU and one RES",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(c)CTU(k,?,?);", "XIC(b)RES(k);"},
			false, 2, "c k:CTU(PV := 5)", "a reset of k, which 2 block instructions in this routine run"},
		{"a CTU, a CTD and one RES",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(c)CTD(k,?,?);", "XIC(b)RES(k);"},
			false, 1, "a k:CTU(PV := 5)", "a reset of k, which 2 block instructions in this routine run"},
		{"a RES after another rung that sets the counter",
			[]string{"XIC(a)CTU(k,?,?);", "MOVE(7,k.PRE);", "XIC(b)RES(k);"},
			false, 2, "a k:CTU(PV := k_PRE)", "the reset of counter k is not on the rung right after its CTU on rung 0"},
		{"a RES ahead of a rung that continues the count, where the writer puts it",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)XIC(c)OTE(x);"},
			true, 3, "a k:CTU(PV := 5, R := b) c ( x )", ""},
		{"a TON, then the RES of another bit (its own done bit folds: timer_self_reset_test.go)",
			[]string{"XIC(a)TON(t,?,?);", "XIC(b)RES(t);"},
			false, 1, "a t:TON(PT := T#1S)", "the reset of timer t comes after its TON on rung 0, and nautilus would write it ahead of that rung"},
		{"a RES two rungs ahead of its TON",
			[]string{"XIC(b)RES(t);", "XIC(c)OTE(x);", "XIC(a)TON(t,?,?);"},
			false, 2, "a t:TON(PT := T#1S)", "the reset of timer t is not on the rung right ahead of its TON on rung 2"},
		{"two RES ahead of a TON",
			[]string{"XIC(b)RES(t);", "XIC(c)RES(t);", "XIC(a)TON(t,?,?);"},
			false, 1, "a t:TON(PT := T#1S)", "2 RES on t in this routine"},
		{"a TON and two RES after it",
			[]string{"XIC(a)TON(t,?,?);", "XIC(b)RES(t);", "XIC(c)RES(t);"},
			false, 1, "a t:TON(PT := T#1S)", "2 RES on t in this routine"},
		{"a RES between a counter and the TON its done bit runs",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(t);", "XIC(k.DN)XIC(c)TON(t,?,?);"},
			false, 2, "a k:CTU(PV := 5)", "the reset of timer t is not on the rung right ahead of its TON on rung 2"},
		{"a RES ahead of a counter whose continuation, running the TON, stays a rung of its own",
			[]string{"XIC(b)RES(t);", "XIC(a)OTE(x)CTU(k,?,?);", "XIC(k.DN)TON(t,?,?)OTE(y);"},
			false, 2, "a ( x ) k:CTU(PV := 5)", "its block rung, rung 2, continues rung 1 but stays a rung of its own, so nautilus would write it after rung 1"},
		{"a counter's RES after a continuation that stays a rung of its own",
			[]string{"XIC(a)OTE(x)CTU(k,?,?);", "XIC(k.DN)TON(t,?,?)OTE(y);", "XIC(b)RES(k);"},
			false, 2, "a ( x ) k:CTU(PV := 5)", "the reset of counter k is not on the rung right after its CTU on rung 0"},
		{"one RES ahead of two TONs",
			[]string{"XIC(b)RES(t);", "XIC(a)TON(t,?,?);", "XIC(c)TON(t,?,?);"},
			false, 2, "c t:TON(PT := T#1S)", "a reset of t, which 2 block instructions in this routine run"},
		{"a RES after a counter rung with an output after the CTU",
			[]string{"XIC(a)CTU(k,?,?)OTE(y);", "XIC(b)RES(k);"},
			false, 1, "a ( y )", "the CTU of counter k on rung 0 is not the last instruction of its rung"},
		{"two counts and then two RES",
			[]string{"XIC(a)CTU(k,?,?);", "XIC(c)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(x)RES(k);"},
			false, 2, "c k:CTU(PV := 5)", "2 RES on k in this routine"},
		// The import folds one level: a counter on a rung that continues a
		// TOF folds into the TOF's call, and a rung continuing the counter
		// stays a rung of its own, which the writer puts after the reset.
		{"a RES after the done bit of a counter that continues a TOF",
			[]string{"XIC(a)TOF(t2,?,?);", "XIC(t2.DN)CTU(k,?,?);", "XIC(k.DN)OTE(x);", "XIC(b)RES(k);"},
			false, 3, "a t2:TOF(PT := T#500MS) k:CTU(PV := 5)", "the reset of counter k is not on the rung right after its CTU on rung 1"},
		{"a RES after the TON a counter that continues a TOF runs",
			[]string{"XIC(a)TOF(t2,?,?);", "XIC(t2.DN)CTU(k,?,?);", "XIC(k.DN)TON(t,?,?);", "XIC(b)RES(k);"},
			false, 3, "k.Q t:TON(PT := T#1S)", "the reset of counter k is not on the rung right after its CTU on rung 1"},
		{"a timer's RES ahead of a counter that continues a TOF",
			[]string{"XIC(a)TOF(t2,?,?);", "XIC(b)RES(t);", "XIC(t2.DN)CTU(k,?,?);", "XIC(k.DN)TON(t,?,?);"},
			false, 3, "a t2:TOF(PT := T#500MS)", "the reset of timer t is not on the rung right ahead of its TON on rung 3"},
		{"a MOVE, a TOF, a counter that continues it, its TON and its RES",
			[]string{"MOVE(n,t.PRE);", "XIC(a)TOF(t2,?,?);", "XIC(t2.DN)CTU(k,?,?);", "XIC(k.DN)TON(t,?,?);", "XIC(b)RES(k);"},
			false, 4, "{ t_PRE := n }", "the reset of counter k is not on the rung right after its CTU on rung 2"},
		// A rung that stays between a TOF and the rung reading its done bit
		// makes that rung a head of its own, which its continuation folds
		// into, the RES right after it, where the writer puts it.
		{"a counter's RES ahead of its continuation, a MOVE kept between it and a TOF",
			[]string{"XIC(a)TOF(t2,?,?);", "MOVE(n,k.PRE);", "XIC(t2.DN)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)TON(t,?,?);"},
			true, 5, "{ k_PRE := n }", ""},

		{"a counter and its RES", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);"}, true, 2, "a k:CTU(PV := 5, R := b)", ""},
		{"a counter, its done bit and its RES", []string{"XIC(a)CTU(k,?,?);", "XIC(k.DN)OTE(x);", "XIC(b)RES(k);"}, false, 2, "a k:CTU(PV := 5) ( x )", "the reset of counter k is not on the rung right after its CTU on rung 0"},
		{"a counter, its RES and a copy of its done bit", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)OTE(x);"}, true, 3, "a k:CTU(PV := 5, R := b, Q => x)", ""},
		{"a RES right ahead of its TON", []string{"XIC(b)RES(t);", "XIC(a)TON(t,?,?);"}, true, 2, "a t:TONR(PT := T#1S, Reset := b)", ""},
		{"a RES right ahead of the counter whose done bit runs its TON", []string{"XIC(b)RES(t);", "XIC(a)CTU(k,?,?);", "XIC(k.DN)TON(t,?,?);"}, true, 3, "a k:CTU(PV := 5) t:TONR(PT := T#1S, Reset := b)", ""},
		{"two MOVEs onto a timer's preset", []string{"MOVE(500,t.PRE);", "MOVE(700,t.PRE);", "XIC(a)TON(t,?,?);"}, true, 3, "a t:TON(PT := TO_TIME(t_PRE))", ""},
		{"a literal and a variable onto a preset", []string{"MOVE(500,t.PRE);", "MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);"}, true, 3, "{ t_PRE := n }", ""},
		{"two MOVEs onto a counter's preset", []string{"MOVE(5,k.PRE);", "MOVE(7,k.PRE);", "XIC(a)CTU(k,?,?);"}, true, 3, "a k:CTU(PV := k_PRE)", ""},
		{"one MOVE ahead of two TONs", []string{"MOVE(500,t.PRE);", "XIC(a)TON(t,?,?);", "XIC(b)TON(t,?,?);"}, true, 3, "b t:TON(PT := TO_TIME(t_PRE))", ""},
		{"a variable ahead of two TONs", []string{"MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);", "XIC(b)TON(t,?,?);"}, true, 3, "b t:TON(PT := TO_TIME(t_PRE))", ""},
		{"one MOVE onto a plain timer", []string{"MOVE(500,t.PRE);", "XIC(a)TON(t,?,?);"}, true, 2, "a t:TON(PT := TO_TIME(t_PRE))", ""},
		{"an empty rung between a MOVE and its TON", []string{"MOVE(n,t.PRE);", "NOP();", "XIC(a)TON(t,?,?);"}, true, 3, "a t:TON(PT := TO_TIME(t_PRE))", ""},
		{"an empty rung between a counter and its continuation", []string{"XIC(a)CTU(k,?,?);", "NOP();", "XIC(k.DN)OTE(x);"}, true, 3, "k.Q ( x )", ""},
		{"two counts, each with its RES", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(a)CTU(k,?,?);", "XIC(b)RES(k);"}, true, 4, "a k:CTU(PV := 5, R := b)", ""},
		{"two counts, each with a RES of its own", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(c)CTU(k,?,?);", "XIC(x)RES(k);"}, true, 4, "c k:CTU(PV := 5, R := x)", ""},
		{"two counts, each with its RES, then a copy of the done bit", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(c)CTU(k,?,?);", "XIC(y)RES(k);", "XIC(k.DN)OTE(x);"}, true, 5, "c k:CTU(PV := 5, R := y, Q => x)", ""},
		{"a counter that continues a TOF, its RES, and a TON on its done bit", []string{"XIC(a)TOF(t2,?,?);", "XIC(t2.DN)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(k.DN)TON(t,?,?);"}, true, 4, "a t2:TOF(PT := T#500MS) k:CTU(PV := 5, R := b)", ""},
		{"a timer's RES between a counter that continues a TOF and the TON", []string{"XIC(a)TOF(t2,?,?);", "XIC(t2.DN)CTU(k,?,?);", "XIC(b)RES(t);", "XIC(k.DN)TON(t,?,?);"}, true, 4, "k.Q t:TONR(PT := T#1S, Reset := b)", ""},
		// The writer puts a folded MOVE right ahead of the rung its block
		// continues: one more rung between, which may change what the MOVE
		// reads, keeps it a rung.
		{"a MOVE two rungs ahead of the counter whose done bit runs the TON", []string{"MOVE(n,t.PRE);", "XIC(a)MOVE(5,n)CTU(k,?,?);", "XIC(a)CTU(k,?,?);", "XIC(k.DN)TON(t,?,?);"}, true, 4, "{ t_PRE := n }", ""},
		{"a MOVE ahead of a TON on another block's done bit", []string{"MOVE(n,t.PRE);", "XIC(a)TOF(t2,?,?);", "XIC(k.DN)TON(t,?,?);"}, true, 3, "{ t_PRE := n }", ""},
		// A variable becomes a TIME only where the MOVEs that fold into
		// timer calls are all it feeds: one also kept a rung onto a
		// counter's preset leaves it a DINT, and the timer runs on
		// TO_TIME of it.
		{"one variable onto a counter's and a timer's preset", []string{"MOVE(n,k.PRE);", "MOVE(n,t.PRE);", "XIC(k.DN)TON(t,?,?);", "XIC(a)CTU(k,?,?);"}, true, 4, "k.Q t:TON(PT := TO_TIME(t_PRE))", ""},
		{"one variable onto a counter's and a timer's preset, both folded", []string{"MOVE(n,k.PRE);", "XIC(a)CTU(k,?,?);", "MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);"}, true, 4, "a t:TON(PT := TO_TIME(t_PRE))", ""},
		{"one variable onto two timers' presets, one kept a rung", []string{"MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);", "MOVE(n,t2.PRE);", "XIC(b)OTE(x);", "XIC(c)OTE(y);", "XIC(c)TON(t2,?,?);"}, true, 6, "a t:TON(PT := TO_TIME(t_PRE))", ""},
		{"a MOVE and a CLR onto one preset", []string{"MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);", "CLR(t.PRE);"}, true, 3, "{ t_PRE := n }", ""},
	} {
		for _, pl := range pulsePlaces {
			t.Run(c.name+"/"+pl.name, func(t *testing.T) {
				p := mustImport(t, pl.doc(c.rungs...))
				src := string(p.Files[pl.file])
				if !strings.Contains(src, "    "+c.ladder+"\n") {
					t.Errorf("want the line %s:\n%s", c.ladder, src)
				}
				// The place's own count (an Add-On Instruction's program
				// has a rung of its own).
				if count := fmt.Sprintf(": %d of %d rungs carried.", c.carried, len(c.rungs)); c.complete == strings.Contains(src, "NOT deployable") || !c.complete && !strings.Contains(src, count) {
					t.Errorf("want complete %v, %s\n%s", c.complete, count, src)
				}
				if c.complete {
					if _, back, _ := pl.back(t, p); !slices.Equal(back, c.rungs) {
						t.Errorf("written back\n  %s\nwant\n  %s\n%s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "), src)
					}
					return
				}
				for _, r := range c.rungs {
					if !strings.Contains(r, "RES(") {
						continue
					}
					found := false
					for _, n := range p.Notes {
						found = found || n.Text == r && n.Reason == "RES" && !n.Kept
					}
					if !found || !strings.Contains(src, "// not imported (RES: ") || !strings.Contains(src, c.why) {
						t.Errorf("rung %s: want a comment with %q\n%s", r, c.why, src)
					}
				}
			})
		}
	}
}

// An array holds one block type for all its elements: a plain TON on one
// element and a TONR (a TON with a RES of its own) on another cannot both
// be carried, whichever comes first, and the second call says why. An
// element read through a member before its TONR is no such call.
func TestATONAndATONROnElementsOfOneArray(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "x:BOOL", "i:DINT", "j:DINT", "ts:TIMER[4]"}
	for _, c := range []struct {
		name     string
		rungs    []string
		complete bool
		refused  string // the rung refused with the block-type reason
	}{
		{"the TON first", []string{"XIC(a)TON(ts[2],?,?);", "XIC(b)RES(ts[1]);", "XIC(c)TON(ts[1],?,?);"}, false, "XIC(c)TON(ts[1],?,?);"},
		{"the TONR first", []string{"XIC(b)RES(ts[1]);", "XIC(c)TON(ts[1],?,?);", "XIC(a)TON(ts[2],?,?);"}, false, "XIC(a)TON(ts[2],?,?);"},
		{"at computed indexes", []string{"MOVE(500,ts[j].PRE);", "XIC(a)TON(ts[j],?,?);", "MOVE(700,ts[i].PRE);", "XIC(b)RES(ts[i]);", "XIC(a)TON(ts[i],?,?);"}, false, "XIC(a)TON(ts[i],?,?);"},
		{"a computed TON, then a literal TONR", []string{"MOVE(300,ts[1].PRE);", "XIC(a)TON(ts[i],?,?);", "MOVE(300,ts[1].PRE);", "XIC(b)RES(ts[1]);", "XIC(c)TON(ts[1],?,?);"}, false, "XIC(c)TON(ts[1],?,?);"},
		{"a member read, the TON, then the TONR", []string{"XIC(ts[2].DN)OTE(x);", "XIC(a)TON(ts[2],?,?);", "XIC(b)RES(ts[1]);", "XIC(c)TON(ts[1],?,?);"}, false, "XIC(c)TON(ts[1],?,?);"},
		{"a member read, then the TONR", []string{"XIC(ts[1].DN)OTE(x);", "XIC(b)RES(ts[1]);", "XIC(c)TON(ts[1],?,?);"}, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rungs...))
			src := string(p.Files["Main.ld"])
			if c.complete {
				pl := pulsePlace{"program", func(rungs ...string) []byte { return miniL5X(tags, rungs...) }, "Main.ld"}
				if _, back, _ := pl.back(t, p); !slices.Equal(back, c.rungs) {
					t.Errorf("written back\n  %s\nwant\n  %s\n%s", strings.Join(back, "\n  "), strings.Join(c.rungs, "\n  "), src)
				}
				return
			}
			if p.Complete == p.Routines {
				t.Fatalf("want not complete\n%s", src)
			}
			if !strings.Contains(src, "// not imported (block-type: ts is driven by two different instructions; ") || !strings.Contains(src, "): "+c.refused+"\n") {
				t.Errorf("want %s refused: ts is driven by two different instructions\n%s", c.refused, src)
			}
		})
	}
}

// A MOVE onto an element's preset that does not fold has no form of its
// own: one a MOVE ahead of its block also sets (the writer's fold, beside a
// computed index), or one at a computed index with a rung between it and
// the rung its block continues.
func TestAPresetWriteOnAnElementThatDoesNotFoldIsRefused(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "i:DINT", "k:COUNTER=5", "ts:TIMER[4]"}
	for _, c := range []struct {
		name  string
		rungs []string
		why   string
	}{
		{"beside a folded MOVE", []string{"MOVE(300,ts[1].PRE);", "XIC(c)TON(ts[1],?,?);", "XIC(b)MOVE(900,ts[1].PRE);", "MOVE(500,ts[i].PRE);", "XIC(a)TON(ts[i],?,?);"},
			"// not imported (preset: the logic writes the preset of ts[1], which a MOVE ahead of its block also sets; "},
		{"a MOVE kept a rung, on a literal element", []string{"MOVE(300,ts[1].PRE);", "XIC(a)TON(ts[i],?,?);", "XIC(c)TON(ts[1],?,?);"},
			"// not imported (preset: the logic writes the preset of ts[1], an element of an array the routine also runs at a computed index, "},
		{"a rung between that changes the index", []string{"MOVE(500,ts[i].PRE);", "XIC(a)ADD(i,1,i)CTU(k,?,?);", "XIC(c)CTU(k,?,?);", "XIC(k.DN)TON(ts[i],?,?);"},
			"// not imported (preset: the logic writes the preset of ts[i], an element at a computed index or a member; "},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rungs...))
			src := string(p.Files["Main.ld"])
			if p.Complete == p.Routines || !strings.Contains(src, c.why) {
				t.Errorf("want the preset write refused: %s\n%s", c.why, src)
			}
		})
	}
}

// What the carried shapes run: two MOVEs onto one preset leave the second's
// value, as on the controller, and the call runs on it; a counter's one RES
// clears it after the count, before a later rung reads it.
func TestCarriedResetsAndPresetsRun(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "n:DINT", "m:DINT", "k:COUNTER=5"}
	p := mustImport(t, miniL5X(tags, "MOVE(5,k.PRE);", "MOVE(7,k.PRE);", "XIC(a)CTU(k,?,?);", "XIC(b)RES(k);", "MOVE(k.PRE,m);", "MOVE(k.ACC,n);"))
	if src := string(p.Files["Main.ld"]); !strings.Contains(src, "a k:CTU(PV := k_PRE, R := b)") {
		t.Fatalf("want the RES on the CTU's R and the preset from k_PRE:\n%s", src)
	}
	rt := runsClean(t, p)
	read := func(name string) int64 {
		t.Helper()
		v, err := rt.Tags().ReadGlobal(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return v.I
	}
	if got := read("m"); got != 7 {
		t.Errorf("k.PRE = %d, want 7", got)
	}
	for _, step := range []struct {
		a, b bool
		cv   int64
	}{{true, false, 1}, {false, false, 1}, {true, false, 2}, {false, true, 0}, {true, false, 1}, {false, false, 1}, {true, true, 0}} {
		if err := rt.Tags().Force("a", step.a); err != nil {
			t.Fatal(err)
		}
		if err := rt.Tags().Force("b", step.b); err != nil {
			t.Fatal(err)
		}
		rt.Scan()
		if e := rt.Stats().LastError; e != "" {
			t.Fatal(e)
		}
		if got := read("n"); got != step.cv {
			t.Errorf("a=%v b=%v: k.ACC = %d, want %d", step.a, step.b, got, step.cv)
		}
	}
}

// An element of an array run at a computed index has its preset set right
// ahead of each call, as the writer writes it: each MOVE folds into the
// call after it, with its own value, and they go back as they were. A
// MOVE with another write of the array between it and the call stays.
func TestPresetOfAComputedElementFoldsIntoTheCallAfterIt(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "i:DINT", "ts:TIMER[4]"}
	rungs := []string{"MOVE(500,ts[i].PRE);", "XIC(a)TON(ts[i],?,?);", "MOVE(700,ts[i].PRE);", "XIC(b)TON(ts[i],?,?);"}
	pl := pulsePlace{"program", func(rungs ...string) []byte { return miniL5X(tags, rungs...) }, "Main.ld"}
	p := mustImport(t, pl.doc(rungs...))
	src := string(p.Files[pl.file])
	for _, want := range []string{"a ts[i]:TON(PT := T#500MS)", "b ts[i]:TON(PT := T#700MS)"} {
		if !strings.Contains(src, want) {
			t.Errorf("missing %q in\n%s", want, src)
		}
	}
	if _, back, _ := pl.back(t, p); !slices.Equal(back, rungs) {
		t.Errorf("written back %v", back)
	}

	// The writer's preset of a call on a continuation rung goes ahead of
	// the rung it continues.
	tags = append(tags, "k:COUNTER=3")
	rungs = []string{"MOVE(500,ts[i].PRE);", "XIC(a)CTU(k,?,?);", "XIC(k.DN)TON(ts[i],?,?);"}
	pl = pulsePlace{"program", func(rungs ...string) []byte { return miniL5X(tags, rungs...) }, "Main.ld"}
	p = mustImport(t, pl.doc(rungs...))
	if src := string(p.Files[pl.file]); !strings.Contains(src, "a k:CTU(PV := 3) ts[i]:TON(PT := T#500MS)") {
		t.Errorf("want the preset on the continuation's call:\n%s", src)
	}
	if _, back, _ := pl.back(t, p); !slices.Equal(back, rungs) {
		t.Errorf("written back %v", back)
	}

	// The writer's TONR on such an element: its preset, its reset, then
	// the timer.
	rungs = []string{"MOVE(500,ts[i].PRE);", "XIC(b)RES(ts[i]);", "XIC(a)TON(ts[i],?,?);"}
	p = mustImport(t, pl.doc(rungs...))
	if src := string(p.Files[pl.file]); !strings.Contains(src, "a ts[i]:TONR(PT := T#500MS, Reset := b)") {
		t.Errorf("want the preset and the reset on the call:\n%s", src)
	}
	if _, back, _ := pl.back(t, p); !slices.Equal(back, rungs) {
		t.Errorf("written back %v", back)
	}
	// Its continuation stays a rung of its own: the MOVE folded into it
	// from ahead of the counter is refused, in a second lowering, and so is
	// the call, which no MOVE then sets.
	p = mustImport(t, miniL5X(append(tags, "x:BOOL", "y:BOOL"), "MOVE(500,ts[i].PRE);", "XIC(a)OTE(x)CTU(k,?,?);", "XIC(k.DN)TON(ts[i],?,?)OTE(y);"))
	src = string(p.Files["Main.ld"])
	if p.Imported != 1 || !strings.Contains(src, "// not imported (preset-move: its block rung, rung 2, continues rung 1 but stays a rung of its own") ||
		!strings.Contains(src, "// not imported (preset: TON(ts[i]) on rung 2 runs on the preset its element holds") {
		t.Errorf("%d carried\n%s", p.Imported, src)
	}

	// An element at a literal index of an array nothing runs at a
	// computed index keeps its preset as a plain timer does.
	rungs = []string{"MOVE(500,ts[1].PRE);", "XIC(a)TON(ts[1],?,?);"}
	p = mustImport(t, pl.doc(rungs...))
	if src := string(p.Files[pl.file]); !strings.Contains(src, "    { ts_1_PRE := 500 }\n") || !strings.Contains(src, "a ts[1]:TON(PT := TO_TIME(ts_1_PRE))") {
		t.Errorf("want the MOVE a rung that sets ts_1_PRE:\n%s", src)
	}
	if _, back, _ := pl.back(t, p); !slices.Equal(back, rungs) {
		t.Errorf("written back %v", back)
	}

	p = mustImport(t, miniL5X(tags, "MOVE(500,ts[i].PRE);", "MOVE(700,ts[i].PRE);", "XIC(a)TON(ts[i],?,?);"))
	src = string(p.Files["Main.ld"])
	if p.Imported != 2 || !strings.Contains(src, "a ts[i]:TON(PT := T#700MS)") || !strings.Contains(src, "// not imported (preset: the logic writes the preset of ts[i]") {
		t.Errorf("%d carried\n%s", p.Imported, src)
	}
	// Between a counter and the continuation that runs the timer: the
	// writer would put it ahead of the counter's rung.
	p = mustImport(t, miniL5X(tags, "XIC(a)CTU(k,?,?);", "MOVE(500,ts[i].PRE);", "XIC(k.DN)TON(ts[i],?,?);"))
	src = string(p.Files["Main.ld"])
	if p.Imported != 1 || !strings.Contains(src, "// not imported (preset: the logic writes the preset of ts[i]") ||
		!strings.Contains(src, "// not imported (preset: TON(ts[i]) on rung 2 runs on the preset its element holds") {
		t.Errorf("%d carried\n%s", p.Imported, src)
	}
}

// A RES folded into a call whose rung is then not carried comes back as a
// comment ahead of that rung, not counted carried, and so does a MOVE
// folded into a continuation rung that is not carried.
func TestFoldedHelperOfARungNotCarriedIsGivenBack(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "y:BOOL", "i:DINT", "k:COUNTER=5", "k2:COUNTER=2", "t:TIMER=1000", "ts:TIMER[4]"}
	for _, c := range []struct {
		name   string
		rungs  []string
		helper string // the comment given back, ahead of block
		block  string
	}{
		{"a counter's RES", []string{"XIC(a)FOO(y)CTU(k,?,?);", "XIC(b)RES(k);"},
			"// not imported (RES: the block rung it was folded into, rung 0, is kept as Logix text or skipped", "// not imported (FOO:"},
		{"a timer's RES", []string{"XIC(b)RES(t);", "XIC(a)TON(t,?,?)FOO(y);"},
			"// not imported (RES: the block rung it was folded into, rung 1, is kept as Logix text or skipped", "// not imported (FOO:"},
		{"a counter's RES, its CTU rung kept from the start", []string{"XIC(a)ONS(y)CTU(k,?,?);", "XIC(b)RES(k);", "XIC(y)OTE(b);"},
			"// not imported (ONS:", "// not imported (RES: a reset away from its counter's rung"},
		{"a timer's RES, its TON on a continuation", []string{"XIC(b)RES(t);", "XIC(a)CTU(k,?,?);", "XIC(k.DN)FOO(y)TON(t,?,?);"},
			"// not imported (RES: the block rung it was folded into, rung 2, is not carried", "// not imported (FOO:"},
		{"a MOVE into a continuation", []string{"MOVE(500,ts[i].PRE);", "XIC(a)CTU(k,?,?);", "XIC(k.DN)FOO(y)TON(ts[i],?,?);"},
			"// not imported (preset-move: the block rung it was folded into, rung 2, is not carried", "// not imported (FOO:"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, miniL5X(tags, c.rungs...))
			src := string(p.Files["Main.ld"])
			h, b := strings.Index(src, c.helper), strings.Index(src, c.block)
			if h < 0 || b < h || p.Imported != len(c.rungs)-2 {
				t.Errorf("%d of %d carried; want the helper given back ahead of its rung:\n%s", p.Imported, len(c.rungs), src)
			}
		})
	}
}

// A RES in another routine than its block's is not folded there: the
// routine it is in is not complete, and says why; the block's own routine
// carries its own RES as before.
func TestResetInAnotherRoutineIsNotCarried(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "c:BOOL", "k:COUNTER=5", "t:TIMER=1000"}
	for _, c := range []struct {
		main, sub []string
		mainLine  string
		why       string
	}{
		{[]string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);"}, []string{"XIC(c)RES(k);"}, "a k:CTU(PV := 5, R := b)", "a reset away from its counter's rung"},
		{[]string{"XIC(b)RES(t);", "XIC(a)TON(t,?,?);"}, []string{"XIC(c)RES(t);"}, "a t:TONR(PT := T#1S, Reset := b)", "a timer reset that is not on its own rung right ahead of its TON in the same routine"},
	} {
		doc := string(miniL5X(tags, append(c.main, "JSR(Sub,0);")...))
		var sub strings.Builder
		sub.WriteString("<Routine Name=\"Sub\" Type=\"RLL\">\n<RLLContent>\n")
		for i, r := range c.sub {
			fmt.Fprintf(&sub, "<Rung Number=\"%d\" Type=\"N\">\n<Text>\n<![CDATA[%s]]>\n</Text>\n</Rung>\n", i, r)
		}
		sub.WriteString("</RLLContent>\n</Routine>\n</Routines>")
		p := mustImport(t, []byte(strings.Replace(doc, "</Routines>", sub.String(), 1)))
		main, subSrc := string(p.Files["Main_MainRoutine.ld"]), string(p.Files["Main_Sub.ld"])
		if !strings.Contains(main, "    "+c.mainLine+"\n") || strings.Contains(main, "NOT deployable") {
			t.Errorf("main routine:\n%s", main)
		}
		if !strings.Contains(subSrc, "NOT deployable") || !strings.Contains(subSrc, "// not imported (RES: "+c.why) || p.Complete != 1 || p.Routines != 2 {
			t.Errorf("%d of %d routines complete; the other routine:\n%s", p.Complete, p.Routines, subSrc)
		}
	}
}
