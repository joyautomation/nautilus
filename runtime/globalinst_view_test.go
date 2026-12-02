package runtime

import (
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/lang/st"
)

// The commit-time rules of a global block instance, driven view by view so
// a write can land between one scan's snapshot and its commit.
// The block holds a TON: published copies share nested instances they did
// not change, which must still count as equal (sameValueAs, stored).
const viewLib = `FUNCTION_BLOCK Cnt
VAR_INPUT IN : BOOL; HOLD : BOOL; END_VAR
VAR_OUTPUT N : DINT; END_VAR
VAR t : TON; END_VAR
IF IN AND NOT HOLD THEN N := N + 1; END_IF;
t(IN := FALSE, PT := T#1s);
END_FUNCTION_BLOCK
`

func viewRuntime(t *testing.T) (*Runtime, *ir.FBDef) {
	t.Helper()
	rt, err := New(Options{
		Program:   "PROGRAM Caller\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1(IN := TRUE);\nEND_PROGRAM",
		Libraries: []string{viewLib},
		Driver:    nio.NewMemory(),
		Tags:      []TagDef{{Name: "Mix1", Role: RoleState, Type: "Cnt"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rt, rt.prog.prog.Globals["Mix1"].FB
}

// callerView is the caller's view after its snapshot.
func callerView(rt *Runtime, def *ir.FBDef) *scanView {
	v := newScanView(rt.tags)
	v.setCalls([]string{"Mix1"}, map[string]*ir.FBDef{"Mix1": def})
	v.snapshot([]string{"Mix1"})
	return v
}

// writerCommit runs, in v, a program that does not call the instance and
// writes one of its inputs, then commits v.
func writerCommit(t *testing.T, v *scanView, pin string, b bool) {
	t.Helper()
	src := viewLib + "PROGRAM W\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1." + pin + " := " + map[bool]string{true: "TRUE", false: "FALSE"}[b] + ";\nEND_PROGRAM"
	prog, err := lowerSource(src, st.LowerOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ir.Run(prog, ir.NewFrame(prog), v); err != nil {
		t.Fatal(err)
	}
	v.commit()
}

func slot(t *testing.T, rt *Runtime, def *ir.FBDef, pin string) ir.Value {
	t.Helper()
	v, err := rt.tags.ReadGlobal("Mix1")
	if err != nil {
		t.Fatal(err)
	}
	i, _ := def.SlotOf(pin)
	return v.FB.Slots[i]
}

// An input another program writes while the caller's scan runs survives
// the caller's commit; an output the caller changed lands.
func TestGlobalInstanceMidScanInputWriteSurvives(t *testing.T) {
	rt, def := viewRuntime(t)
	caller := callerView(rt, def)

	other := newScanView(rt.tags)
	other.snapshot([]string{"Mix1"})
	writerCommit(t, other, "HOLD", true)

	n, _ := def.SlotOf("N")
	caller.owned["Mix1"].work.Slots[n] = ir.IntVal(7) // the caller's step
	caller.commit()

	if v := slot(t, rt, def, "HOLD"); !v.B {
		t.Errorf("HOLD = FALSE after the caller's commit; the other program's mid-scan input write must stand")
	}
	if v := slot(t, rt, def, "N"); v.I != 7 {
		t.Errorf("N = %d, want the caller's 7", v.I)
	}

	// The caller's next snapshot takes the input in.
	caller.snapshot([]string{"Mix1"})
	h, _ := def.SlotOf("HOLD")
	if !caller.owned["Mix1"].work.Slots[h].B {
		t.Errorf("the caller's working instance did not take HOLD in at its next snapshot")
	}
}

// A non-caller whose snapshot predates the caller's publish lands only the
// input it wrote: its stale copy of the outputs does not overwrite the
// caller's.
func TestGlobalInstanceStaleReaderLandsOnlyItsInput(t *testing.T) {
	rt, def := viewRuntime(t)
	other := newScanView(rt.tags)
	other.snapshot([]string{"Mix1"})

	caller := callerView(rt, def)
	n, _ := def.SlotOf("N")
	caller.owned["Mix1"].work.Slots[n] = ir.IntVal(5)
	caller.commit()

	writerCommit(t, other, "HOLD", true)
	if v := slot(t, rt, def, "N"); v.I != 5 {
		t.Errorf("N = %d after a stale reader's input write, want the caller's 5", v.I)
	}
	if v := slot(t, rt, def, "HOLD"); !v.B {
		t.Errorf("HOLD = FALSE, want the reader's TRUE")
	}
}

// A scan that changes nothing publishes nothing: the stored value, and the
// tag's generation, stay as they were.
func TestGlobalInstanceQuietScanPublishesNothing(t *testing.T) {
	rt, def := viewRuntime(t)
	caller := callerView(rt, def)
	caller.commit()
	before, _, _ := rt.tags.lookupLocked("Mix1")
	gen, fb := before.gen, before.v.FB
	caller.snapshot([]string{"Mix1"})
	caller.commit()
	after, _, _ := rt.tags.lookupLocked("Mix1")
	if after.gen != gen || after.v.FB != fb {
		t.Errorf("a quiet scan republished the instance (gen %d -> %d)", gen, after.gen)
	}
}

// runOn runs a program (viewLib ahead of it) against v, without committing.
func runOn(t *testing.T, v *scanView, body string) {
	t.Helper()
	prog, err := lowerSource(viewLib+body, st.LowerOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ir.Run(prog, ir.NewFrame(prog), v); err != nil {
		t.Fatal(err)
	}
}

// A non-caller's input write is its own until it commits: the stored
// instance, which every other view shares, is never written in place.
func TestGlobalInstanceWriteIsInvisibleUntilCommit(t *testing.T) {
	rt, def := viewRuntime(t)
	other := newScanView(rt.tags)
	other.snapshot([]string{"Mix1"})
	runOn(t, other, "PROGRAM W\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1.HOLD := TRUE;\nEND_PROGRAM")
	if v := slot(t, rt, def, "HOLD"); v.B {
		t.Fatalf("HOLD is TRUE in the store before the writer committed: the write went into the shared instance")
	}
	other.commit()
	if v := slot(t, rt, def, "HOLD"); !v.B {
		t.Errorf("HOLD = FALSE after the writer committed")
	}
}

// The caller's own member writes and its call act on one working instance,
// and all of it is published even when another program wrote an input
// mid-scan (the commit then merges, and must not land only the members
// the caller assigned by name).
func TestGlobalInstanceCallerWritesAndStepsOneInstance(t *testing.T) {
	rt, def := viewRuntime(t)
	caller := callerView(rt, def)
	runOn(t, caller, "PROGRAM Caller\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1.HOLD := FALSE;\nMix1(IN := TRUE);\nEND_PROGRAM")

	other := newScanView(rt.tags)
	other.snapshot([]string{"Mix1"})
	writerCommit(t, other, "HOLD", true) // mid-scan: the store changes under the caller

	caller.commit()
	if v := slot(t, rt, def, "N"); v.I != 1 {
		t.Errorf("N = %d after the caller's call, want 1", v.I)
	}
}

// A stale writer's input lands as a merge onto the caller's newer copy,
// sharing the nested TON it did not change; the caller's next commit still
// sees "only an input differs" and keeps it.
func TestGlobalInstanceMergedInputSurvivesTheNextCommit(t *testing.T) {
	rt, def := viewRuntime(t)
	n, _ := def.SlotOf("N")
	other := newScanView(rt.tags)
	other.snapshot([]string{"Mix1"}) // stale from here on

	caller := callerView(rt, def)
	caller.owned["Mix1"].work.Slots[n] = ir.IntVal(1)
	caller.commit() // the copy the writer merges onto
	caller.snapshot([]string{"Mix1"})

	writerCommit(t, other, "HOLD", true) // a merge: the store changed since its snapshot

	caller.owned["Mix1"].work.Slots[n] = ir.IntVal(2)
	caller.commit()
	if v := slot(t, rt, def, "HOLD"); !v.B {
		t.Errorf("HOLD = FALSE: the caller's commit dropped the merged input write")
	}
	if v := slot(t, rt, def, "N"); v.I != 2 {
		t.Errorf("N = %d, want the caller's 2", v.I)
	}
}

// A GVL may declare an array of blocks as data (never called): a member
// write goes into a copy, so the stored array, shared with every view, is
// unchanged until the writer commits (#1660 for arrays).
func TestGVLBlockArrayWriteIsInvisibleUntilCommit(t *testing.T) {
	rt, err := New(Options{
		Program:   "PROGRAM P\nVAR_EXTERNAL Ts : ARRAY[0..1] OF Cnt; END_VAR\nEND_PROGRAM",
		Libraries: []string{viewLib},
		Driver:    nio.NewMemory(),
		Tags:      []TagDef{{Name: "Ts", Role: RoleState, GVL: true}},
	})
	if err != nil {
		t.Fatal(err)
	}
	v := newScanView(rt.tags)
	v.snapshot([]string{"Ts"})
	runOn(t, v, "PROGRAM W\nVAR_EXTERNAL Ts : ARRAY[0..1] OF Cnt; END_VAR\nTs[0].HOLD := TRUE;\nEND_PROGRAM")
	stored, _ := rt.tags.ReadGlobal("Ts")
	h, _ := stored.Arr[0].FB.Def.SlotOf("HOLD")
	if stored.Arr[0].FB.Slots[h].B {
		t.Fatalf("Ts[0].HOLD is TRUE in the store before the writer committed")
	}
	v.commit()
	stored, _ = rt.tags.ReadGlobal("Ts")
	if !stored.Arr[0].FB.Slots[h].B {
		t.Errorf("Ts[0].HOLD = FALSE after the writer committed")
	}
}

// A stale writer storing an input's same value merges onto the caller's
// copy, sharing the nested TON; that is no change, so the tag's generation
// stays (no spurious publish to Sparkplug, OPC UA or the pair).
func TestGlobalInstanceNoChangeMergeKeepsTheGeneration(t *testing.T) {
	rt, def := viewRuntime(t)
	n, _ := def.SlotOf("N")
	other := newScanView(rt.tags)
	other.snapshot([]string{"Mix1"})
	caller := callerView(rt, def)
	caller.owned["Mix1"].work.Slots[n] = ir.IntVal(1)
	caller.commit()
	before, _, _ := rt.tags.lookupLocked("Mix1")
	gen := before.gen
	writerCommit(t, other, "HOLD", false) // the value it already has
	after, _, _ := rt.tags.lookupLocked("Mix1")
	if after.gen != gen {
		t.Errorf("a merge that changed nothing moved the generation %d -> %d", gen, after.gen)
	}
}
