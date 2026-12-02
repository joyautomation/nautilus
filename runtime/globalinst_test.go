package runtime_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
	"github.com/joyautomation/nautilus/runtime"
)

// A counting block: N counts IN's rising edges while EN_C is TRUE; Q is N
// reaching LIM. prev is internal.
const cntLib = `FUNCTION_BLOCK Cnt
VAR_INPUT
    IN : BOOL;
    EN_C : BOOL := TRUE;
    LIM : DINT := 3;
END_VAR
VAR_OUTPUT
    N : DINT;
    Q : BOOL;
END_VAR
VAR
    prev : BOOL;
END_VAR
IF EN_C AND IN AND NOT prev THEN N := N + 1; END_IF;
prev := IN;
Q := N >= LIM;
END_FUNCTION_BLOCK
FUNCTION_BLOCK Bump
VAR_IN_OUT x : DINT; END_VAR
x := x + 10;
END_FUNCTION_BLOCK
`

func newGlobalInst(t *testing.T, mainProg string, tasks []runtime.Task, tags ...runtime.TagDef) *runtime.Runtime {
	t.Helper()
	for i := range tasks {
		tasks[i].Libraries = []string{cntLib}
	}
	rt, err := runtime.New(runtime.Options{
		Program:   mainProg,
		Libraries: []string{cntLib},
		Driver:    nio.NewMemory(),
		Tags:      tags,
		Tasks:     tasks,
	})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

func readSlot(t *testing.T, rt *runtime.Runtime, tag, member string) ir.Value {
	t.Helper()
	v, err := rt.Tags().ReadGlobal(tag)
	if err != nil {
		t.Fatal(err)
	}
	if v.Kind != ir.TypeFB || v.FB == nil {
		t.Fatalf("%s = %+v, want a block instance", tag, v)
	}
	i, ok := v.FB.Def.SlotOf(member)
	if !ok {
		t.Fatalf("%s has no %s", tag, member)
	}
	return v.FB.Slots[i]
}

func setBool(t *testing.T, rt *runtime.Runtime, tag string, b bool) {
	t.Helper()
	if err := rt.Tags().WriteGlobal(tag, ir.BoolVal(b)); err != nil {
		t.Fatal(err)
	}
}

// One program calls a manifest tag holding a block; another task reads
// its output and the caller's state carries scan to scan through the
// store.
func TestGlobalInstanceCalledByOneProgramReadByAnother(t *testing.T) {
	rt := newGlobalInst(t,
		`PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`,
		[]runtime.Task{{Name: "reader", Scan: time.Hour, Program: `PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; Seen : DINT; Done : BOOL; END_VAR
Seen := Mix1.N;
Done := Mix1.Q;
END_PROGRAM`}},
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
		runtime.TagDef{Name: "Seen", Role: runtime.RoleState, Type: "DINT"},
		runtime.TagDef{Name: "Done", Role: runtime.RoleState, Type: "BOOL"},
	)
	for i := 0; i < 3; i++ {
		setBool(t, rt, "Pulse", true)
		rt.Scan()
		setBool(t, rt, "Pulse", false)
		rt.Scan()
	}
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s", e)
	}
	if n := readSlot(t, rt, "Mix1", "N"); n.I != 3 {
		t.Fatalf("Mix1.N = %d after 3 pulses, want 3", n.I)
	}
	if err := rt.ScanTask("reader"); err != nil {
		t.Fatal(err)
	}
	if v, _ := rt.Tags().ReadGlobal("Seen"); v.I != 3 {
		t.Errorf("reader saw N = %d, want 3", v.I)
	}
	if v, _ := rt.Tags().ReadGlobal("Done"); !v.B {
		t.Errorf("reader saw Q = FALSE, want TRUE at the limit")
	}
}

// A program that does not call the instance writes an input; the caller's
// next call takes it in (the caller binds only IN).
func TestGlobalInstanceInputWrittenByANonCaller(t *testing.T) {
	rt := newGlobalInst(t,
		`PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`,
		[]runtime.Task{{Name: "panel", Scan: time.Hour, Program: `PROGRAM Panel
VAR_EXTERNAL Mix1 : Cnt; Hold : BOOL; END_VAR
Mix1.EN_C := NOT Hold;
END_PROGRAM`}},
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
		runtime.State("Hold", true),
	)
	// The caller scans first, so the panel's write reaches a working
	// instance that already exists (the snapshot's merge, not its seed).
	rt.Scan()
	if err := rt.ScanTask("panel"); err != nil {
		t.Fatal(err)
	}
	if v := readSlot(t, rt, "Mix1", "EN_C"); v.B {
		t.Fatalf("Mix1.EN_C = TRUE after the panel held it, want FALSE")
	}
	setBool(t, rt, "Pulse", true)
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s", e)
	}
	if n := readSlot(t, rt, "Mix1", "N"); n.I != 0 {
		t.Errorf("Mix1.N = %d with counting held off by the panel, want 0", n.I)
	}
	if v := readSlot(t, rt, "Mix1", "EN_C"); v.B {
		t.Errorf("the caller's commit put EN_C back to TRUE; the panel's input must stand")
	}
}

// Two programs calling one global instance is refused at load, naming both.
func TestGlobalInstanceTwoCallersRefused(t *testing.T) {
	_, err := runtime.New(runtime.Options{
		Program: `PROGRAM A
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1(IN := TRUE);
END_PROGRAM`,
		Libraries: []string{cntLib},
		Driver:    nio.NewMemory(),
		Tags:      []runtime.TagDef{{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"}},
		Tasks: []runtime.Task{{Name: "b", Scan: time.Hour, Libraries: []string{cntLib}, Program: `PROGRAM B
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1(IN := FALSE);
END_PROGRAM`}},
	})
	if err == nil || !strings.Contains(err.Error(), "called by program A (task main) and program B (task b)") {
		t.Fatalf("err = %v, want the two-callers refusal naming A and B", err)
	}
}

// The caller in one task and a reader in another run concurrently without
// a data race (go test -race), which the shared *FBInstance of a GVL block
// global was before (#1660).
func TestGlobalInstanceAcrossTasksRaceFree(t *testing.T) {
	rt := newGlobalInst(t,
		`PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Pulse := NOT Pulse;
Mix1(IN := Pulse);
END_PROGRAM`,
		[]runtime.Task{{Name: "reader", Scan: time.Millisecond, Program: `PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; Seen : DINT; END_VAR
Seen := Mix1.N;
Mix1.LIM := Seen + 1;
END_PROGRAM`}},
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
		runtime.TagDef{Name: "Seen", Role: runtime.RoleState, Type: "DINT"},
	)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	rt.Run(ctx)
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s", e)
	}
	if n := readSlot(t, rt, "Mix1", "N"); n.I == 0 {
		t.Errorf("Mix1.N = 0 after running, want it counting")
	}
}

// An online edit of the calling program keeps the instance: it is a tag,
// not the caller's frame. An edit that would add a second caller, or bind
// the instance as a block laid out differently, is refused and the running
// program stays.
func TestGlobalInstanceOnlineEdit(t *testing.T) {
	const caller = `PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`
	rt := newGlobalInst(t, caller,
		[]runtime.Task{{Name: "reader", Scan: time.Hour, Program: `PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; Seen : DINT; END_VAR
Seen := Mix1.N;
END_PROGRAM`}},
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
		runtime.TagDef{Name: "Seen", Role: runtime.RoleState, Type: "DINT"},
	)
	pulse := func() {
		setBool(t, rt, "Pulse", true)
		rt.Scan()
		setBool(t, rt, "Pulse", false)
		rt.Scan()
	}
	pulse()
	pulse()
	// The edit: the same call, plus a line.
	if _, err := rt.Program().SwapWarm(cntLib + strings.Replace(caller, "Mix1(IN := Pulse);", "Mix1(IN := Pulse);\nPulse := Pulse;", 1)); err != nil {
		t.Fatal(err)
	}
	pulse()
	if n := readSlot(t, rt, "Mix1", "N"); n.I != 3 {
		t.Fatalf("Mix1.N = %d after 2 pulses, an edit and a pulse, want 3 (the instance kept)", n.I)
	}

	// The reader task may not become a second caller...
	err := rt.TaskProgram("reader").Check(cntLib + `PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1(IN := TRUE);
END_PROGRAM`)
	if err == nil || !strings.Contains(err.Error(), "global block instance Mix1 is called by program Caller (task main)") {
		t.Errorf("second caller by edit: err = %v", err)
	}
	// ...and the caller may not change the block's layout under it.
	edited := strings.Replace(cntLib, "    prev : BOOL;\n", "    prev : BOOL;\n    extra : INT;\n", 1)
	if edited == cntLib {
		t.Fatal("the test's edit changed nothing")
	}
	if _, err := rt.Program().SwapWarm(edited + caller); err == nil ||
		!strings.Contains(err.Error(), "the edit changes block Cnt, which the global instance Mix1 holds") {
		t.Errorf("layout change by edit: err = %v", err)
	}
	pulse()
	if n := readSlot(t, rt, "Mix1", "N"); n.I != 4 {
		t.Errorf("Mix1.N = %d after the refused edit and a pulse, want 4 (the running program kept)", n.I)
	}
}

// A global instance's init: is the structured form: inputs and outputs by
// name; the rest start at their declared initial values. An internal is
// not the init's to set.
func TestGlobalInstanceInit(t *testing.T) {
	rt := newGlobalInst(t, `PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`, nil,
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt", Init: map[string]any{"LIM": 2, "N": 1}},
		runtime.State("Pulse", false),
	)
	if v := readSlot(t, rt, "Mix1", "EN_C"); !v.B {
		t.Errorf("EN_C = FALSE, want its declared TRUE (init: names only LIM and N)")
	}
	setBool(t, rt, "Pulse", true)
	rt.Scan()
	if n, q := readSlot(t, rt, "Mix1", "N"), readSlot(t, rt, "Mix1", "Q"); n.I != 2 || !q.B {
		t.Errorf("after one pulse from init N 1, LIM 2: N = %d, Q = %v; want 2, TRUE", n.I, q.B)
	}

	_, err := runtime.New(runtime.Options{
		Program:   "PROGRAM P\nEND_PROGRAM",
		Libraries: []string{cntLib},
		Driver:    nio.NewMemory(),
		Tags:      []runtime.TagDef{{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt", Init: map[string]any{"prev": true}}},
	})
	if err == nil || !strings.Contains(err.Error(), "prev is internal to Cnt; an init: sets its inputs and outputs") {
		t.Errorf("init of an internal: err = %v", err)
	}
}

// The caller assigns members of its own instance directly, as of a local
// one: an input before its call, an output after.
func TestGlobalInstanceCallerWritesItsMembers(t *testing.T) {
	rt := newGlobalInst(t, `PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1.LIM := 1;
Mix1(IN := Pulse);
IF Mix1.Q THEN Mix1.N := 100; END_IF;
END_PROGRAM`, nil,
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
	)
	rt.Scan()
	setBool(t, rt, "Pulse", true)
	rt.Scan()
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s", e)
	}
	if v := readSlot(t, rt, "Mix1", "LIM"); v.I != 1 {
		t.Errorf("LIM = %d, want the caller's 1", v.I)
	}
	if v := readSlot(t, rt, "Mix1", "N"); v.I != 100 {
		t.Errorf("N = %d, want 100: Q at LIM 1 after one pulse, then the caller's write", v.I)
	}
}

// A non-caller binding an input to an in-out pin writes it back, and the
// caller takes it in: the copy-back goes to a copy, never the stored
// instance, so the write is neither lost nor a race.
func TestGlobalInstanceInOutInputFromNonCaller(t *testing.T) {
	rt := newGlobalInst(t, `PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`,
		[]runtime.Task{{Name: "panel", Scan: time.Hour, Program: `PROGRAM Panel
VAR_EXTERNAL Mix1 : Cnt; END_VAR
VAR b : Bump; END_VAR
b(x := Mix1.LIM);
END_PROGRAM`}},
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
	)
	rt.Scan()
	if err := rt.ScanTask("panel"); err != nil {
		t.Fatal(err)
	}
	// Pulses, so the caller publishes: a write it never took in would be
	// put back to 3 by its next publish.
	for i := 0; i < 2; i++ {
		setBool(t, rt, "Pulse", true)
		rt.Scan()
		setBool(t, rt, "Pulse", false)
		rt.Scan()
	}
	if v := readSlot(t, rt, "Mix1", "LIM"); v.I != 13 {
		t.Errorf("LIM = %d after the panel's +10 and the caller's publishes, want 13", v.I)
	}
}

// The caller may spell the tag in another case; its working instance is
// still the tag's.
func TestGlobalInstanceCallerSpellsTheTagInAnotherCase(t *testing.T) {
	rt := newGlobalInst(t, `PROGRAM Caller
VAR_EXTERNAL mix1 : Cnt; Pulse : BOOL; END_VAR
mix1(IN := Pulse);
END_PROGRAM`, nil,
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
	)
	gen0, _ := rt.Tags().TagGeneration("Mix1")
	held, _ := rt.Tags().ReadGlobal("Mix1") // a reader's copy
	for i := 0; i < 2; i++ {
		setBool(t, rt, "Pulse", true)
		rt.Scan()
		setBool(t, rt, "Pulse", false)
		rt.Scan()
	}
	if e := rt.Stats().LastError; e != "" {
		t.Fatalf("scan faulted: %s", e)
	}
	if n := readSlot(t, rt, "Mix1", "N"); n.I != 2 {
		t.Errorf("Mix1.N = %d after 2 pulses through mix1, want 2", n.I)
	}
	// Published as new copies, never stepped in place in the store.
	if gen, _ := rt.Tags().TagGeneration("Mix1"); gen == gen0 {
		t.Errorf("Mix1's generation did not move: the caller stepped the stored instance in place")
	}
	if i, _ := held.FB.Def.SlotOf("N"); held.FB.Slots[i].I != 0 {
		t.Errorf("a copy read before the pulses changed under its reader (N = %d)", held.FB.Slots[i].I)
	}
}

// An edit of the block's body that keeps its layout runs the new body on
// the kept instance at once.
func TestGlobalInstanceBodyEditRunsTheNewBody(t *testing.T) {
	const caller = `PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`
	rt := newGlobalInst(t, caller, nil,
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
	)
	pulse := func() {
		setBool(t, rt, "Pulse", true)
		rt.Scan()
		setBool(t, rt, "Pulse", false)
		rt.Scan()
	}
	pulse()
	edited := strings.Replace(cntLib, "N := N + 1;", "N := N + 100;", 1)
	if edited == cntLib {
		t.Fatal("the test's edit changed nothing")
	}
	if _, err := rt.Program().SwapWarm(edited + caller); err != nil {
		t.Fatal(err)
	}
	pulse()
	if n := readSlot(t, rt, "Mix1", "N"); n.I != 101 {
		t.Errorf("Mix1.N = %d after a pulse, the body edit and a pulse, want 101", n.I)
	}
}

// retain does not keep a global instance yet (#1661): refused at load,
// in the runtime itself, not only by the CLI.
func TestGlobalInstanceRetainRefused(t *testing.T) {
	_, err := runtime.New(runtime.Options{
		Program:    "PROGRAM P\nEND_PROGRAM",
		Libraries:  []string{cntLib},
		Driver:     nio.NewMemory(),
		Tags:       []runtime.TagDef{{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"}},
		Retain:     retain.New("", filepath.Join(t.TempDir(), "retain.json")),
		RetainTags: []string{"Mix1"},
	})
	if err == nil || !strings.Contains(err.Error(), "tag Mix1 holds a block instance (a global instance): retain does not keep one yet (#1661)") {
		t.Errorf("err = %v", err)
	}
}

// Two tasks compiling the held block differently are refused at load:
// each reads members by its own layout.
func TestGlobalInstanceTwoLayoutsRefused(t *testing.T) {
	other := strings.Replace(cntLib, "    prev : BOOL;\n", "    prev : BOOL;\n    extra : INT;\n", 1)
	if other == cntLib {
		t.Fatal("the test's edit changed nothing")
	}
	_, err := runtime.New(runtime.Options{
		Program:   "PROGRAM A\nVAR_EXTERNAL Mix1 : Cnt; END_VAR\nMix1(IN := TRUE);\nEND_PROGRAM",
		Libraries: []string{cntLib},
		Driver:    nio.NewMemory(),
		Tags:      []runtime.TagDef{{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"}, {Name: "Seen", Role: runtime.RoleState, Type: "DINT"}},
		Tasks: []runtime.Task{{Name: "b", Scan: time.Hour, Libraries: []string{other},
			Program: "PROGRAM B\nVAR_EXTERNAL Mix1 : Cnt; Seen : DINT; END_VAR\nSeen := Mix1.N;\nEND_PROGRAM"}},
	})
	if err == nil || !strings.Contains(err.Error(), "tag Mix1 holds block Cnt, which task main and task b compile differently") {
		t.Errorf("err = %v", err)
	}
}

// A rollback is an edit too: it may not bring back a call another program
// has taken over since.
func TestGlobalInstanceRollbackKeepsOneCaller(t *testing.T) {
	const caller = `PROGRAM Caller
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`
	rt := newGlobalInst(t, caller,
		[]runtime.Task{{Name: "reader", Scan: time.Hour, Program: `PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; Seen : DINT; END_VAR
Seen := Mix1.N;
END_PROGRAM`}},
		runtime.TagDef{Name: "Mix1", Role: runtime.RoleState, Type: "Cnt"},
		runtime.State("Pulse", false),
		runtime.TagDef{Name: "Seen", Role: runtime.RoleState, Type: "DINT"},
	)
	if _, err := rt.Program().SwapWarm(cntLib + "PROGRAM Caller\nEND_PROGRAM"); err != nil {
		t.Fatal(err)
	}
	if err := rt.TaskProgram("reader").Swap(cntLib + `PROGRAM Reader
VAR_EXTERNAL Mix1 : Cnt; END_VAR
Mix1(IN := TRUE);
END_PROGRAM`); err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Program().Rollback(); err == nil || !strings.Contains(err.Error(), "global block instance Mix1 is called by program Reader (task reader)") {
		t.Errorf("rollback to the old caller: err = %v", err)
	}
}
