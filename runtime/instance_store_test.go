package runtime

import (
	"context"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
)

// The store keeps a global block instance live and copies writes into it
// in place (instance_store.go). These tests hold it to its rules: only
// one file touches the live instance, every reader gets a copy, and a
// busy instance costs its caller and its readers no allocation.

// Only instance_store.go names the live instance. Every other file goes
// through its accessors, which copy, so the rule that no reader keeps the
// live instance past the lock is checked in one file, not audited in all
// of them. Every non-test file is parsed, whatever its build tags.
func TestOnlyTheStoreFileTouchesTheLiveInstance(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") || f == "instance_store.go" {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		file, err := parser.ParseFile(fset, f, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if n.Sel.Name == "liveFB" {
					t.Errorf("%s: touches the live instance (.liveFB); go through instance_store.go", fset.Position(n.Pos()))
				}
			case *ast.KeyValueExpr:
				if id, ok := n.Key.(*ast.Ident); ok && id.Name == "liveFB" {
					t.Errorf("%s: sets the live instance (liveFB:); go through instance_store.go", fset.Position(n.Pos()))
				}
			}
			return true
		})
	}
	if checked < 50 {
		t.Fatalf("scanned %d files: not the runtime package", checked)
	}
}

// liveOf is the store's live instance of tag, for the tests' checks.
func liveOf(t *testing.T, rt *Runtime, tag string) *ir.FBInstance {
	t.Helper()
	rt.tags.mu.RLock()
	defer rt.tags.mu.RUnlock()
	tv, _, ok := rt.tags.lookupLocked(tag)
	if !ok || tv.liveFB == nil {
		t.Fatalf("%s holds no live instance", tag)
	}
	return tv.liveFB
}

// sharesLive reports whether v holds the live instance live, or any
// instance, array or structure of it.
func sharesLive(v ir.Value, live *ir.FBInstance) bool {
	var parts func(v *ir.Value) map[any]bool
	parts = func(v *ir.Value) map[any]bool {
		out := map[any]bool{}
		var walk func(v *ir.Value)
		walk = func(v *ir.Value) {
			switch v.Kind {
			case ir.TypeFB:
				if v.FB != nil {
					out[v.FB] = true
					for i := range v.FB.Slots {
						walk(&v.FB.Slots[i])
					}
				}
			case ir.TypeArray:
				if len(v.Arr) > 0 {
					out[&v.Arr[0]] = true
				}
				for i := range v.Arr {
					walk(&v.Arr[i])
				}
			case ir.TypeStruct:
				if len(v.Fld) > 0 {
					out[&v.Fld[0]] = true
				}
				for i := range v.Fld {
					walk(&v.Fld[i])
				}
			}
		}
		walk(v)
		return out
	}
	lv := ir.Value{Kind: ir.TypeFB, FB: live}
	mine := parts(&lv)
	for p := range parts(&v) {
		if mine[p] {
			return true
		}
	}
	return false
}

// Every way a value leaves the store hands out a copy of a global
// instance, never the live one or a part of it (its nested TON included),
// and never a nil instance: ReadGlobal, ReadPath, Snapshot, SnapshotInto, ChangedSince, All,
// readMany, a member write's base, retain's and a force's actual value.
func TestEveryStoreReaderGetsACopyOfAnInstance(t *testing.T) {
	rt, _ := viewRuntime(t)
	for range 3 {
		if err := rt.prog.Run(rt.tags); err != nil {
			t.Fatal(err)
		}
	}
	live := liveOf(t, rt, "Mix1")
	check := func(name string, v ir.Value) {
		t.Helper()
		if v.Kind != ir.TypeFB || v.FB == nil {
			t.Errorf("%s: %+v, want an instance", name, v)
			return
		}
		if sharesLive(v, live) {
			t.Errorf("%s hands out the live instance or a part of it", name)
		}
	}
	v, err := rt.tags.ReadGlobal("Mix1")
	if err != nil {
		t.Fatal(err)
	}
	check("ReadGlobal", v)
	if n := v.FB.Slots[2].I; n == 0 {
		t.Errorf("ReadGlobal's copy has N 0, want the count")
	}
	if got, ok := rt.tags.ReadPath("Mix1"); !ok {
		t.Errorf("ReadPath(Mix1) = %v, %v", got, ok)
	} else if pv, isV := got.(ir.Value); !isV {
		t.Errorf("ReadPath(Mix1) = %T", got)
	} else {
		check("ReadPath", pv)
	}
	check("Snapshot", rt.tags.Snapshot()["Mix1"])
	dst := rt.tags.SnapshotInto(nil)
	check("SnapshotInto", dst["Mix1"].Value)
	first := dst["Mix1"].Value.FB
	dst = rt.tags.SnapshotInto(dst)
	if dst["Mix1"].Value.FB != first {
		t.Error("SnapshotInto copied an instance whose generation had not moved")
	}
	if err := rt.prog.Run(rt.tags); err != nil {
		t.Fatal(err)
	}
	dst = rt.tags.SnapshotInto(dst)
	check("SnapshotInto after a commit", dst["Mix1"].Value)
	if dst["Mix1"].Value.FB == first || first.Slots[2].I == dst["Mix1"].Value.FB.Slots[2].I {
		t.Error("SnapshotInto kept the old copy after the instance moved")
	}
	ch, _ := rt.tags.ChangedSince(0, nil)
	for _, c := range ch {
		if c.Name == "Mix1" {
			check("ChangedSince", c.Value)
		}
	}
	if m, ok := rt.tags.All()["Mix1"].(map[string]any); !ok || m["N"] == nil {
		t.Errorf("All()[Mix1] = %v, want its members", rt.tags.All()["Mix1"])
	}
	many := map[string]any{}
	rt.tags.readMany([]string{"Mix1"}, many)
	if _, ok := many["Mix1"].(map[string]any); !ok {
		t.Errorf("readMany Mix1 = %T, want its members", many["Mix1"])
	}
	act, err := rt.tags.readActual("Mix1")
	if err != nil {
		t.Fatal(err)
	}
	check("readActual", act)
	rt.tags.mu.RLock()
	tv, key, _ := rt.tags.lookupLocked("Mix1")
	check("writeBase", rt.tags.writeBase(key, tv))
	rt.tags.mu.RUnlock()
}

// A value read from the store stays what it was when read: a later commit
// copies into the live instance, never into a reader's copy. And a write
// never keeps the writer's instance: the writer may go on changing it.
func TestAnInstanceReadStaysAsRead(t *testing.T) {
	rt, def := viewRuntime(t)
	if err := rt.prog.Run(rt.tags); err != nil {
		t.Fatal(err)
	}
	i, _ := def.SlotOf("N")
	held, err := rt.tags.ReadGlobal("Mix1")
	if err != nil {
		t.Fatal(err)
	}
	was := held.FB.Slots[i].I
	reader := newScanView(rt.tags)
	reader.snapshot([]string{"Mix1"})
	seen := reader.vals["Mix1"]
	for range 3 {
		if err := rt.prog.Run(rt.tags); err != nil {
			t.Fatal(err)
		}
	}
	if now := slot(t, rt, def, "N").I; now != was+3 {
		t.Fatalf("N %d after three scans, want %d", now, was+3)
	}
	if held.FB.Slots[i].I != was {
		t.Errorf("a value ReadGlobal returned changed under its holder: N %d, read as %d", held.FB.Slots[i].I, was)
	}
	if seen.FB.Slots[i].I != was {
		t.Errorf("a scan view's copy changed between its snapshots: N %d, taken as %d", seen.FB.Slots[i].I, was)
	}
	reader.snapshot([]string{"Mix1"})
	if n := reader.vals["Mix1"].FB.Slots[i].I; n != was+3 {
		t.Errorf("the view's next snapshot has N %d, want %d", n, was+3)
	}

	mine := ir.CloneValue(held)
	mine.FB.Slots[i] = ir.IntVal(500)
	if err := rt.tags.WriteGlobal("Mix1", mine); err != nil {
		t.Fatal(err)
	}
	mine.FB.Slots[i] = ir.IntVal(900)
	if n := slot(t, rt, def, "N").I; n != 500 {
		t.Errorf("N %d after the writer changed its own instance, want the 500 it wrote", n)
	}
}

// The caller tells another writer's change of its instance by the tag's
// generation: an input a non-caller writes between two of its scans is
// taken in at the next snapshot, though the live instance is the same
// pointer throughout.
func TestCallerTakesANonCallersInputByGeneration(t *testing.T) {
	rt, def := viewRuntime(t)
	caller := callerView(rt, def)
	caller.commit()
	runOn(t, caller, "PROGRAM C\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1(IN := TRUE);\nEND_PROGRAM")
	caller.commit()
	other := newScanView(rt.tags)
	other.snapshot([]string{"Mix1"})
	writerCommit(t, other, "HOLD", true)
	caller.snapshot([]string{"Mix1"})
	h, _ := def.SlotOf("HOLD")
	if !caller.vals["Mix1"].FB.Slots[h].B {
		t.Fatal("the caller's snapshot missed the HOLD another program wrote")
	}
	n := slot(t, rt, def, "N").I
	runOn(t, caller, "PROGRAM C\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1(IN := TRUE);\nEND_PROGRAM")
	caller.commit()
	if got := slot(t, rt, def, "N").I; got != n {
		t.Errorf("N %d after a held scan, want %d: the caller stepped without the HOLD", got, n)
	}
}

// busyLib is a block whose every kind of slot changes every scan without
// an allocation of the VM's: a counter (copied to the output C), a STRING
// output toggling between two literals, an ARRAY output, and a nested
// instance (which a reader sees through Q: a non-caller reads only inputs
// and outputs). P is a STRUCT input a non-caller writes. In every copy of
// a Busy that is not torn, A[C MOD 4] = C, S and Q follow C's parity, and
// P.X = P.Y.
const busyLib = `TYPE Pt : STRUCT X : DINT; Y : DINT; END_STRUCT; END_TYPE
FUNCTION_BLOCK Inner
VAR_INPUT IN : BOOL; END_VAR
VAR_OUTPUT Q : BOOL; END_VAR
Q := IN;
END_FUNCTION_BLOCK
FUNCTION_BLOCK Busy
VAR_INPUT I0 : REAL; P : Pt; END_VAR
VAR_OUTPUT O0 : REAL; S : STRING; Q : BOOL; C : DINT; A : ARRAY[0..3] OF DINT; END_VAR
VAR L0 : DINT; inner : Inner; END_VAR
L0 := L0 + 1;
O0 := I0 * 2.0 + DINT_TO_REAL(L0);
IF (L0 MOD 2) = 0 THEN S := 'even'; ELSE S := 'odd'; END_IF;
inner(IN := (L0 MOD 2) = 0);
Q := inner.Q;
A[L0 MOD 4] := L0;
C := L0;
END_FUNCTION_BLOCK
`

// busyTorn says how v, a copy of a Busy, is torn, or "" when it is whole.
func busyTorn(v ir.Value) string {
	if v.FB == nil {
		return "no instance"
	}
	at := func(n string) ir.Value { i, _ := v.FB.Def.SlotOf(n); return v.FB.Slots[i] }
	c := at("C").I
	if c == 0 {
		return ""
	}
	even := c%2 == 0
	switch {
	case at("A").Arr[c%4].I != c:
		return fmt.Sprintf("A[%d] = %d, C %d", c%4, at("A").Arr[c%4].I, c)
	case at("S").S != map[bool]string{true: "even", false: "odd"}[even]:
		return fmt.Sprintf("S %q, C %d", at("S").S, c)
	case at("Q").B != even:
		return fmt.Sprintf("Q %v, C %d", at("Q").B, c)
	case at("P").Fld[0].I != at("P").Fld[1].I:
		return fmt.Sprintf("P %d/%d", at("P").Fld[0].I, at("P").Fld[1].I)
	}
	return ""
}

// busyRuntime is n busy global instances, called by Main, and a task
// "reader" that reads an output, the STRING and Q of each into tags,
// counts in Torn the copies it sees torn, and, with writeInput, writes
// B0's and B3's inputs (a REAL and both members of the STRUCT).
func busyRuntime(tb testing.TB, n int, readerScan time.Duration, writeInput bool) *Runtime {
	tb.Helper()
	var decl, calls, reads strings.Builder
	tags := []TagDef{
		{Name: "SeenS", Role: RoleState, Type: "STRING"},
		{Name: "SeenQ", Role: RoleState, Type: "BOOL"},
		{Name: "SeenO", Role: RoleState, Type: "REAL"},
		{Name: "Torn", Role: RoleState, Type: "DINT"},
	}
	for i := range n {
		fmt.Fprintf(&decl, "B%d : Busy; ", i)
		fmt.Fprintf(&calls, "B%d(I0 := 1.5);\n", i)
		fmt.Fprintf(&reads, "SeenS := B%d.S; SeenQ := B%d.Q; SeenO := B%d.O0;\n", i, i, i)
		fmt.Fprintf(&reads, "IF B%d.C > 0 AND B%d.A[B%d.C MOD 4] <> B%d.C THEN Torn := Torn + 1; END_IF;\n", i, i, i, i)
		tags = append(tags, TagDef{Name: fmt.Sprintf("B%d", i), Role: RoleState, Type: "Busy"})
	}
	if writeInput {
		reads.WriteString("B0.I0 := SeenO;\nB3.P.X := B3.P.X + 1; B3.P.Y := B3.P.X;\n")
	}
	rt, err := New(Options{
		Program:   "PROGRAM Main\nVAR_EXTERNAL " + decl.String() + "END_VAR\n" + calls.String() + "END_PROGRAM",
		Libraries: []string{busyLib},
		Driver:    nio.NewMemory(),
		Tags:      tags,
		Tasks: []Task{{Name: "reader", Scan: readerScan, Libraries: []string{busyLib},
			Program: "PROGRAM Reader\nVAR_EXTERNAL " + decl.String() + "SeenS : STRING; SeenQ : BOOL; SeenO : REAL; Torn : DINT; END_VAR\n" + reads.String() + "END_PROGRAM"}},
	})
	if err != nil {
		tb.Fatal(err)
	}
	return rt
}

// The caller's scan and a reader task's scan of 60 busy global instances
// allocate nothing, the STRING and the nested instance changing every
// scan included (#1661's release gate). Before the store kept instances
// live, each commit allocated a copy of each instance.
func TestBusyGlobalInstancesAllocateNothing(t *testing.T) {
	if raceOn {
		t.Skip("the race detector allocates (the VM's array element write)")
	}
	rt := busyRuntime(t, 60, time.Hour, false)
	main, reader, store := rt.prog, rt.TaskProgram("reader"), rt.tags
	scan := func() {
		if err := main.Run(store); err != nil {
			t.Fatal(err)
		}
		if err := reader.Run(store); err != nil {
			t.Fatal(err)
		}
	}
	for range 3 {
		scan()
	}
	if n := testing.AllocsPerRun(100, scan); n != 0 {
		t.Errorf("a caller's and a reader's scan of 60 busy instances allocate %v, want 0", n)
	}
	// It is not that nothing moved: the reader saw the last scan.
	b, _ := store.ReadGlobal("B59")
	c, _ := store.ReadPath("B59")
	i, _ := b.FB.Def.SlotOf("C")
	n := b.FB.Slots[i].I
	want := map[bool]string{true: "even", false: "odd"}[n%2 == 0]
	if s, _ := store.ReadPath("SeenS"); s != want {
		t.Errorf("SeenS %v, want %q (C %d)", s, want, n)
	}
	if q, _ := store.ReadPath("SeenQ"); q != (n%2 == 0) {
		t.Errorf("SeenQ %v, want the nested instance's Q for C %d", q, n)
	}
	if why := busyTorn(c.(ir.Value)); why != "" || n < 100 {
		t.Errorf("B59 after the scans: C %d, %s", n, why)
	}
}

// Under -race: the caller and a reader task (which also writes inputs,
// a REAL and a STRUCT's members) scan while every other reader of the
// store runs (ReadGlobal, ReadPath, Snapshot, SnapshotInto, ChangedSince,
// All, the image's copy, retain's state). No copy any of them gets is
// torn (busyTorn), the reader task's view buffer included. No reader may see the live instance
// mid-copy.
func TestBusyGlobalInstancesRaceFree(t *testing.T) {
	rt := busyRuntime(t, 8, time.Millisecond, true)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	var wg sync.WaitGroup
	var tornMu sync.Mutex
	var torn []string
	whole := func(by string, v ir.Value) {
		if why := busyTorn(v); why != "" {
			tornMu.Lock()
			torn = append(torn, by+": "+why)
			tornMu.Unlock()
		}
	}
	readers := []func(){
		func() { v, _ := rt.tags.ReadGlobal("B3"); whole("ReadGlobal", v) },
		func() { v, _ := rt.tags.ReadPath("B3"); whole("ReadPath", v.(ir.Value)) },
		func() { whole("Snapshot", rt.tags.Snapshot()["B3"]) },
		func() {
			ch, _ := rt.tags.ChangedSince(0, nil)
			for _, c := range ch {
				if c.Name == "B3" {
					whole("ChangedSince", c.Value)
				}
			}
		},
		func() { _ = rt.tags.All() },
		func() { _, _ = rt.ImageNow() },
		func() { _ = rt.retainState() },
	}
	for _, read := range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				read()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		var dst map[string]Sample
		for ctx.Err() == nil {
			dst = rt.tags.SnapshotInto(dst)
			// A copy handed out is the consumer's: reading it races
			// with nothing.
			whole("SnapshotInto", dst["B3"].Value)
		}
	}()
	rt.Run(ctx)
	wg.Wait()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s", e)
	}
	for _, why := range torn[:min(len(torn), 5)] {
		t.Errorf("torn copy, %s", why)
	}
	if n, _ := rt.tags.ReadPath("Torn"); n != int64(0) {
		t.Errorf("the reader task saw %v torn copies in its view", n)
	}
	b, _ := rt.tags.ReadGlobal("B3")
	c, _ := b.FB.Def.SlotOf("C")
	p, _ := b.FB.Def.SlotOf("P")
	if b.FB.Slots[c].I == 0 || b.FB.Slots[p].Fld[0].I == 0 {
		t.Errorf("B3 never stepped or never had P written: %+v", b.FB.Slots)
	}
}
