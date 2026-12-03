//go:build !js

package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	gort "runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// Group swaps (swapgroup.go, #1661): an online edit of several programs
// at once, all or nothing, checked as the programs will run together.

// sgLib's Cnt has an output ID no body assigns: 7 in every layout, at
// another slot in each, so a program that read the stored instance by a
// layout it is not stored in would see another value there.
const sgLib = `FUNCTION_BLOCK Cnt
VAR_INPUT IN : BOOL; LIM : DINT := 3; END_VAR
VAR_OUTPUT N : DINT; Q : BOOL; ID : DINT := 7; END_VAR
VAR prev : BOOL; END_VAR
IF IN AND NOT prev THEN N := N + 1; END_IF;
prev := IN;
Q := N >= LIM;
END_FUNCTION_BLOCK
`

// sgLib2 is sgLib with an output added ahead of N: every slot after it
// moves.
var sgLib2 = strings.Replace(sgLib, "VAR_OUTPUT N : DINT;", "VAR_OUTPUT X : DINT := 99; N : DINT;", 1)

const (
	sgACalls = `PROGRAM A
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
END_PROGRAM`
	sgAReads = `PROGRAM A
VAR_EXTERNAL Mix1 : Cnt; SeenA : DINT; END_VAR
SeenA := Mix1.N;
END_PROGRAM`
	sgBReads = `PROGRAM B
VAR_EXTERNAL Mix1 : Cnt; Seen : DINT; Bad : BOOL; END_VAR
Seen := Mix1.N;
IF Mix1.ID <> 7 THEN Bad := TRUE; END_IF;
END_PROGRAM`
	sgBCalls = `PROGRAM B
VAR_EXTERNAL Mix1 : Cnt; Pulse : BOOL; Seen : DINT; Bad : BOOL; END_VAR
Mix1(IN := Pulse);
Seen := Mix1.N;
IF Mix1.ID <> 7 THEN Bad := TRUE; END_IF;
END_PROGRAM`
)

func sgTags(retained bool) []TagDef {
	return []TagDef{
		{Name: "Mix1", Role: RoleState, Type: "Cnt", Init: map[string]any{"LIM": 5}, Retain: retained},
		State("Pulse", false),
		{Name: "Seen", Role: RoleState, Type: "DINT"},
		{Name: "SeenA", Role: RoleState, Type: "DINT"},
		{Name: "Bad", Role: RoleState, Type: "BOOL"},
	}
}

// sgRuntime runs a (main) and b, both compiled with lib.
func sgRuntime(t *testing.T, lib, a, b string, mods ...func(*Options)) *Runtime {
	t.Helper()
	o := Options{
		Program:   a,
		Libraries: []string{lib},
		Scan:      time.Hour,
		Tasks:     []Task{{Name: "b", Scan: time.Hour, Program: b, Libraries: []string{lib}}},
		Tags:      sgTags(false),
	}
	for _, m := range mods {
		m(&o)
	}
	rt, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

// sgPulse gives Mix1's caller (task) one rising edge, and scans b.
func sgPulse(t *testing.T, rt *Runtime, task string) {
	t.Helper()
	for _, v := range []bool{true, false} {
		if err := rt.Tags().WriteGlobal("Pulse", ir.BoolVal(v)); err != nil {
			t.Fatal(err)
		}
		sgScan(t, rt, task)
	}
	if err := rt.ScanTask("b"); err != nil {
		t.Fatal(err)
	}
}

func sgScan(t *testing.T, rt *Runtime, task string) {
	t.Helper()
	if task == MainTaskName {
		rt.Scan()
		return
	}
	if err := rt.ScanTask(task); err != nil {
		t.Fatal(err)
	}
}

func sgNoFault(t *testing.T, rt *Runtime) {
	t.Helper()
	for _, np := range rt.namedPrograms() {
		np.prog.mu.Lock()
		e := np.prog.lastErr
		np.prog.mu.Unlock()
		if e != "" {
			t.Fatalf("task %s faulted: %s", np.name, e)
		}
	}
	if v, _ := rt.Tags().ReadGlobal("Bad"); v.B {
		t.Fatal("a reader saw Mix1.ID other than 7: it read the instance by a layout it was not stored in")
	}
}

// One activation moves the call from A to B: the instance keeps its
// count, and B's calls go on counting it. Edit by edit the move is
// refused in one order (B may not call while A does).
func TestGroupMovesAGlobalInstanceCall(t *testing.T) {
	rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
	sgPulse(t, rt, MainTaskName)
	sgPulse(t, rt, MainTaskName)
	if _, err := rt.TaskProgram("b").SwapWarm(sgLib + sgBCalls); err == nil ||
		!strings.Contains(err.Error(), "global block instance Mix1 is called by program A (task main)") {
		t.Fatalf("B calling while A does, alone: err = %v", err)
	}
	rep, err := rt.SwapWarmGroup(map[string]string{MainTaskName: sgLib + sgAReads, "b": sgLib + sgBCalls})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.InstanceResets) != 0 || len(rep.Tasks) != 2 {
		t.Fatalf("report %+v, want both tasks and no instance reset", rep)
	}
	if rt.TaskProgram("b").Hash() != rep.Tasks["b"].Hash || rt.Program().Hash() != rep.Tasks[MainTaskName].Hash {
		t.Fatal("the report's hashes are not the programs' that run")
	}
	sgPulse(t, rt, "b")
	sgNoFault(t, rt)
	if n := instSlot(t, rt, "Mix1", "N").I; n != 3 {
		t.Fatalf("Mix1.N %d after two pulses by A, the move and one by B, want 3", n)
	}
	sgScan(t, rt, MainTaskName)
	if v, _ := rt.Tags().ReadGlobal("SeenA"); v.I != 3 {
		t.Errorf("A, now a reader, saw N %d, want 3", v.I)
	}
}

// One activation that changes the block Mix1 holds, in every program that
// binds it, restarts Mix1 at its declaration (the block's initial values,
// then the tag's init:) and names it; every program reads it by the new
// layout from its first scan; a takeover's reset is to the new layout.
func TestGroupChangesTheLayoutOfAGlobalInstance(t *testing.T) {
	rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
	sgPulse(t, rt, MainTaskName)
	sgPulse(t, rt, MainTaskName)
	gen0, _ := rt.Tags().TagGeneration("Mix1")
	rep, err := rt.SwapWarmGroup(map[string]string{MainTaskName: sgLib2 + sgACalls, "b": sgLib2 + sgBReads})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.InstanceResets, []string{"Mix1"}) {
		t.Fatalf("InstanceResets %v, want [Mix1]", rep.InstanceResets)
	}
	if gen, _ := rt.Tags().TagGeneration("Mix1"); gen == gen0 {
		t.Fatal("Mix1's generation did not move: its readers would keep their copies")
	}
	if x, n, lim := instSlot(t, rt, "Mix1", "X").I, instSlot(t, rt, "Mix1", "N").I, instSlot(t, rt, "Mix1", "LIM").I; x != 99 || n != 0 || lim != 5 {
		t.Fatalf("after the edit X %d N %d LIM %d, want the declaration's 99, 0 and the init:'s 5", x, n, lim)
	}
	if err := rt.ScanTask("b"); err != nil {
		t.Fatal(err)
	}
	sgNoFault(t, rt)
	sgPulse(t, rt, MainTaskName)
	sgNoFault(t, rt)
	if n := instSlot(t, rt, "Mix1", "N").I; n != 1 {
		t.Fatalf("Mix1.N %d after one pulse on the new layout, want 1", n)
	}
	if v, _ := rt.Tags().ReadGlobal("Seen"); v.I != 1 {
		t.Errorf("B saw N %d, want 1", v.I)
	}
	// The store's type for the tag is the new block (member paths go by
	// it).
	rt.tags.mu.RLock()
	ty := rt.tags.types[ir.NameKey("Mix1")]
	rt.tags.mu.RUnlock()
	if ty != nil && ty.FB != nil {
		if _, has := ty.FB.SlotOf("X"); !has {
			t.Error("the store still types Mix1 as the old block")
		}
	}
	// A cold takeover resets it to the new declaration.
	rt.resetInstances()
	if x, n := instSlot(t, rt, "Mix1", "X").I, instSlot(t, rt, "Mix1", "N").I; x != 99 || n != 0 {
		t.Fatalf("after a cold reset X %d N %d, want the new declaration's 99 and 0", x, n)
	}
	sgPulse(t, rt, MainTaskName)
	sgNoFault(t, rt)
}

// An edit that changes the layout of a block a global instance holds
// needs every program that binds the instance: alone it is refused, and
// nothing changes. A program that binds it alone may change it.
func TestLayoutEditNeedsEveryProgramThatBindsTheInstance(t *testing.T) {
	rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
	sgPulse(t, rt, MainTaskName)
	h := rt.Program().Hash()
	_, err := rt.Program().SwapWarm(sgLib2 + sgACalls)
	if err == nil || !strings.Contains(err.Error(), "program B (task b) binds it as the block it runs now") ||
		!strings.Contains(err.Error(), "edit every program that binds Mix1 in one step") {
		t.Fatalf("a layout edit of one of two binders: err = %v", err)
	}
	if rt.Program().Hash() != h || instSlot(t, rt, "Mix1", "N").I != 1 {
		t.Fatal("the refused edit changed the program or the instance")
	}
	if _, err := rt.Program().PreviewWarm(sgLib2 + sgACalls); err == nil {
		t.Fatal("the preview of the refused edit was not refused")
	}

	solo := sgRuntime(t, sgLib, sgACalls, "PROGRAM B\nEND_PROGRAM")
	sgPulse(t, solo, MainTaskName)
	prev, err := solo.Program().PreviewWarm(sgLib2 + sgACalls)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(prev.InstanceResets, []string{"Mix1"}) || instSlot(t, solo, "Mix1", "N").I != 1 {
		t.Fatalf("preview %+v (N %d), want [Mix1] and nothing changed", prev, instSlot(t, solo, "Mix1", "N").I)
	}
	rep, err := solo.Program().SwapWarm(sgLib2 + sgACalls)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.InstanceResets, []string{"Mix1"}) || rep.Hash != prev.Hash {
		t.Fatalf("report %+v, want [Mix1] as the preview said", rep)
	}
	if x := instSlot(t, solo, "Mix1", "X").I; x != 99 {
		t.Fatalf("Mix1.X %d, want 99", x)
	}
	// Rolling back would bring the old layout back under the instance.
	if _, err := solo.Program().Rollback(); err == nil || !strings.Contains(err.Error(), "download the previous source") {
		t.Errorf("rollback over a migrated instance: err = %v", err)
	}
}

// A preview reports what the swap would do and changes nothing.
func TestGroupPreviewChangesNothing(t *testing.T) {
	rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
	sgPulse(t, rt, MainTaskName)
	ha, hb := rt.Program().Hash(), rt.TaskProgram("b").Hash()
	gen0, _ := rt.Tags().TagGeneration("Mix1")
	edit := map[string]string{MainTaskName: sgLib2 + sgACalls + "\n", "b": sgLib2 + strings.Replace(sgBReads, "END_VAR", "END_VAR\nVAR fresh : INT; END_VAR", 1)}
	rep, err := rt.PreviewWarmGroup(edit)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rep.InstanceResets, []string{"Mix1"}) || !slices.Equal(rep.Tasks["b"].Resets, []string{"fresh"}) {
		t.Fatalf("preview %+v, want Mix1 restarted and b's new local reset", rep)
	}
	gen, _ := rt.Tags().TagGeneration("Mix1")
	if rt.Program().Hash() != ha || rt.TaskProgram("b").Hash() != hb || gen != gen0 || instSlot(t, rt, "Mix1", "N").I != 1 {
		t.Fatal("the preview changed a program or the instance")
	}
	got, err := rt.SwapWarmGroup(edit)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(rep)
	b, _ := json.Marshal(got)
	if string(a) != string(b) {
		t.Errorf("the swap reported %s, its preview %s", b, a)
	}
}

// A refused group changes no program and no instance: a source that does
// not compile (named), two programs that compile the block differently,
// an init: the edited block cannot take, and a switchover under way.
func TestGroupRefusalInstallsNothing(t *testing.T) {
	cases := []struct {
		name string
		edit map[string]string
		pre  func(*Runtime)
		want string
	}{
		{"b does not compile", map[string]string{MainTaskName: sgLib2 + sgACalls, "b": sgLib2 + "PROGRAM B\nNope := 1;\nEND_PROGRAM"}, nil, "task b: "},
		{"two layouts", map[string]string{MainTaskName: sgLib2 + sgACalls, "b": strings.Replace(sgLib2, "X : DINT := 99;", "Y : DINT;", 1) + sgBReads}, nil,
			"tag Mix1 holds block Cnt, which task main and task b compile differently in this edit"},
		{"init does not fit", map[string]string{
			MainTaskName: strings.ReplaceAll(sgLib2, "LIM", "LIMIT") + sgACalls,
			"b":          strings.ReplaceAll(sgLib2, "LIM", "LIMIT") + sgBReads,
		}, nil, "tag Mix1's init: does not fit it"},
		{"two callers", map[string]string{MainTaskName: sgLib + sgACalls + "\n", "b": sgLib + sgBCalls}, nil,
			"global block instance Mix1 is called by program A (task main) and program B (task b)"},
		{"switching", map[string]string{MainTaskName: sgLib2 + sgACalls, "b": sgLib2 + sgBReads},
			func(rt *Runtime) { rt.tags.switching.Store(true) }, ErrSwitching.Error()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
			sgPulse(t, rt, MainTaskName)
			if c.pre != nil {
				c.pre(rt)
			}
			ha, hb := rt.Program().Hash(), rt.TaskProgram("b").Hash()
			_, err := rt.SwapWarmGroup(c.edit)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
			if rt.Program().Hash() != ha || rt.TaskProgram("b").Hash() != hb {
				t.Fatal("a refused group changed a program")
			}
			v, _ := rt.Tags().ReadGlobal("Mix1")
			if _, has := v.FB.Def.SlotOf("X"); has || instSlot(t, rt, "Mix1", "N").I != 1 {
				t.Fatal("a refused group changed the instance")
			}
			if _, has := rt.instSeeds["Mix1"].FB.Def.SlotOf("X"); has {
				t.Fatal("a refused group changed the instance's seed")
			}
			rt.tags.switching.Store(false)
			sgPulse(t, rt, MainTaskName)
			sgNoFault(t, rt)
		})
	}
}

// While both tasks scan as fast as they can, activations change the block
// back and forth: no scan of either reads the instance by a layout it is
// not stored in (B's ID check), none faults, and the count goes on from
// each restart; a reader of the tag's type meanwhile races nothing. Run
// under -race too.
func TestNoScanSeesAMixedGroup(t *testing.T) {
	const aTog = `PROGRAM A
VAR_EXTERNAL Mix1 : Cnt; END_VAR
VAR tog : BOOL; END_VAR
tog := NOT tog;
Mix1(IN := tog);
END_PROGRAM`
	rt := sgRuntime(t, sgLib, aTog, sgBReads, func(o *Options) {
		o.Scan = time.Millisecond
		o.Tasks[0].Scan = time.Millisecond
	})
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); rt.Run(ctx) }()
	// The API, OPC UA and Sparkplug read a tag's type while edits change it.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for ctx.Err() == nil {
			if ty := rt.Tags().TypeOf("Mix1"); ty == nil || ty.FB == nil {
				panic("Mix1 lost its type")
			}
			if ty := rt.TagTypes()["Mix1"]; ty == nil || ty.FB == nil {
				panic("TagTypes lost Mix1")
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()
	libs := []string{sgLib2, sgLib}
	for i := range 40 {
		lib := libs[i%2]
		rep, err := rt.SwapWarmGroup(map[string]string{MainTaskName: lib + aTog, "b": lib + sgBReads})
		if err != nil {
			cancel()
			wg.Wait()
			t.Fatalf("activation %d: %v", i, err)
		}
		if len(rep.InstanceResets) != 1 {
			t.Fatalf("activation %d reset %v, want Mix1", i, rep.InstanceResets)
		}
		time.Sleep(3 * time.Millisecond)
		if _, err := rt.Tags().ReadGlobal("Mix1"); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(20 * time.Millisecond)
	cancel()
	wg.Wait()
	sgNoFault(t, rt)
	if n := instSlot(t, rt, "Mix1", "N").I; n == 0 {
		t.Error("Mix1.N 0 after running on the last layout: the caller never counted")
	}
}

// A restart replays the kept online edits as one group: a call moved from
// A to B, with the block's layout changed in the same activation. The
// retained instance comes back over the new declaration, by name.
func TestRestartReplaysAGroupOfEdits(t *testing.T) {
	file := filepath.Join(t.TempDir(), "retain.json")
	boot := func() *Runtime {
		return sgRuntime(t, sgLib, sgACalls, sgBReads, func(o *Options) {
			o.Retain = retain.New("", file)
			o.Tags = sgTags(true)
		})
	}
	rt := boot()
	rt.LoadRetained()
	sgPulse(t, rt, MainTaskName)
	if _, err := rt.SwapWarmGroup(map[string]string{MainTaskName: sgLib2 + sgAReads, "b": sgLib2 + sgBCalls}); err != nil {
		t.Fatal(err)
	}
	sgPulse(t, rt, "b")
	sgPulse(t, rt, "b")
	if _, err := rt.saveRetainedErr(nil); err != nil {
		t.Fatal(err)
	}

	rt2 := boot()
	rt2.LoadRetained()
	if e := rt2.Stats().LastRetainError; e != "" {
		t.Fatalf("the restart's retain load: %s", e)
	}
	if rt2.TaskProgram("b").Source() != sgLib2+sgBCalls || rt2.Program().Source() != sgLib2+sgAReads {
		t.Fatal("the restart does not run the activated sources")
	}
	if x, n := instSlot(t, rt2, "Mix1", "X").I, instSlot(t, rt2, "Mix1", "N").I; x != 99 || n != 2 {
		t.Fatalf("after the restart X %d N %d, want 99 and the retained 2", x, n)
	}
	rt2.Scan() // the takeover: reset to the new seed, the retained values restored
	sgPulse(t, rt2, "b")
	sgNoFault(t, rt2)
	if n := instSlot(t, rt2, "Mix1", "N").I; n != 3 {
		t.Fatalf("Mix1.N %d after the restart and a pulse by B, want 3", n)
	}
}

// On a redundant pair a group that changes a carried instance's layout is
// refused, preview and swap alike (the carried tags' layout is the pair's,
// fixed at boot); a call move goes through.
func TestPairRefusesALayoutChangeOfAGlobalInstance(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, false))
	giLib2 := strings.Replace(giLib, "VAR_OUTPUT N : DINT;", "VAR_OUTPUT X : DINT; N : DINT;", 1)
	edit := map[string]string{MainTaskName: giLib2 + giMain, "aux": giLib2 + giAux}
	// The rig's standby is the pair member (it has the coordinator).
	for _, f := range []func(map[string]string) (GroupReport, error){r.stby.PreviewWarmGroup, r.stby.SwapWarmGroup} {
		if _, err := f(edit); err == nil || !strings.Contains(err.Error(), "on a redundant pair, a block layout change needs a deploy") {
			t.Fatalf("err = %v", err)
		}
	}
	if _, err := r.stby.SwapWarmGroup(map[string]string{MainTaskName: giLib + strings.Replace(giMain, "GC(IN := tog);", "", 1),
		"aux": giLib + strings.Replace(giAux, "GC.LIM := 1000;", "GC(IN := (k MOD 2) = 0, LIM := 1000);", 1)}); err != nil {
		t.Fatalf("a call move on the pair: %v", err)
	}
	if v, _ := r.stby.Tags().ReadGlobal("GC"); v.FB == nil {
		t.Fatal("GC is no instance")
	} else if _, has := v.FB.Def.SlotOf("X"); has {
		t.Fatal("the refused edit changed GC")
	}
}

// A call moved in one activation on the leader replays on the standby at
// its takeover as one group, and the takeover is hot: the new caller goes
// on counting from the leader's count.
func TestPairCallMoveReplaysHot(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, false))
	mainNoCall := strings.Replace(giMain, "GC(IN := tog);", "", 1)
	auxCalls := strings.Replace(giAux, "GC.LIM := 1000;", "GC(IN := (k MOD 2) = 0, LIM := 1000);", 1)
	r.stream(t, 2)
	if _, err := r.lead.SwapWarmGroup(map[string]string{MainTaskName: giLib + mainNoCall, "aux": giLib + auxCalls}); err != nil {
		t.Fatal(err)
	}
	r.stream(t, 4)
	var lead retain.State
	if err := json.Unmarshal(r.img.Retain, &lead); err != nil {
		t.Fatal(err)
	}
	if lead.Programs["aux"] != giLib+auxCalls || lead.Programs[MainTaskName] != giLib+mainNoCall {
		t.Fatalf("the image's retain does not carry both edits: %v", lead.Programs)
	}
	if err := r.store.memStore.Save(retain.Carry(retain.State{}, lead)); err != nil {
		t.Fatal(err)
	}
	nLead := instSlot(t, r.lead, "GC", "N").I
	rep := r.takeOver(t)
	if !rep.Hot {
		t.Fatalf("takeover after the move: %+v, want hot", rep)
	}
	if r.stby.TaskProgram("aux").Source() != giLib+auxCalls || r.stby.Program().Source() != giLib+mainNoCall {
		t.Fatal("the standby does not run the moved call")
	}
	if n := instSlot(t, r.stby, "GC", "N").I; n < nLead || n > nLead+1 {
		t.Errorf("GC.N %d after the takeover, want it to go on from the leader's %d", n, nLead)
	}
}

// A standby whose image carries edits that do not go in together (two
// callers of one instance: no leader makes that, a damaged store might)
// takes over cold, saying why, rather than hot over programs it then
// could not swap in.
func TestHotPrecheckChecksTheEditsTogether(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, false))
	auxCalls := strings.Replace(giAux, "GC.LIM := 1000;", "GC(IN := (k MOD 2) = 0, LIM := 1000);", 1)
	r.stream(t, 2)
	var lead retain.State
	if err := json.Unmarshal(r.img.Retain, &lead); err != nil {
		t.Fatal(err)
	}
	lead.Programs = map[string]string{"aux": giLib + auxCalls}
	lead.ProgramBases = map[string]string{"aux": r.stby.TaskProgram("aux").BootHash()}
	h := r.sh.Take()
	if h == nil {
		t.Fatal("no image to take")
	}
	at := h.tasks["aux"]
	at.source = sourceHash(giLib + auxCalls)
	h.tasks["aux"] = at
	if why := r.stby.hotPrecheck(h, lead); !strings.Contains(why, "do not go in here together") {
		t.Fatalf("hotPrecheck: %q", why)
	}
}

// A group of one names no task in its error, previewed or not: the editor
// shows the same words for a refused preview as for the refused edit.
func TestGroupOfOneErrorsNameNoTask(t *testing.T) {
	rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
	bad := sgLib + strings.Replace(sgACalls, "Mix1(", "Mix1(;", 1)
	_, swapErr := rt.Program().SwapWarm(bad)
	_, prevErr := rt.Program().PreviewWarm(bad)
	if swapErr == nil || prevErr == nil || swapErr.Error() != prevErr.Error() || strings.HasPrefix(prevErr.Error(), "task ") {
		t.Fatalf("SwapWarm: %v\nPreviewWarm: %v\nwant the same error, naming no task", swapErr, prevErr)
	}
}

// Main's empty task name is main's in a group, as TaskProgram("") is: the
// edit goes in, never a success that changed nothing.
func TestGroupTakesMainByItsEmptyName(t *testing.T) {
	rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
	src := sgLib + sgACalls + "\n"
	rep, err := rt.SwapWarmGroup(map[string]string{"": src})
	if err != nil {
		t.Fatal(err)
	}
	if rt.Program().Hash() != sourceHash(src) || rep.Tasks[MainTaskName].Hash != sourceHash(src) {
		t.Fatalf("main runs %s, report %+v; want the edit %s", rt.Program().Hash(), rep, sourceHash(src))
	}
	if _, err := rt.SwapWarmGroup(map[string]string{"": src, MainTaskName: src}); err == nil {
		t.Fatal("main given twice went in")
	}
}

// A retain save records all of a group of edits or none of it: a call
// moved between two programs, recorded half, would replay after a crash
// as an instance with no caller, or two.
func TestRetainRecordsAWholeGroup(t *testing.T) {
	rt := sgRuntime(t, sgLib, sgACalls, sgBReads)
	groups := []map[string]string{
		{MainTaskName: sgLib + sgAReads, "b": sgLib + sgBCalls},
		{MainTaskName: sgLib + sgACalls, "b": sgLib + sgBReads},
	}
	stop := make(chan struct{})
	done := make(chan error)
	go func() {
		for i := 0; ; i++ {
			select {
			case <-stop:
				done <- nil
				return
			default:
			}
			if _, err := rt.SwapWarmGroup(groups[i%2]); err != nil {
				done <- err
				return
			}
		}
	}()
	half, records := 0, 0
	for end := time.Now().Add(300 * time.Millisecond); time.Now().Before(end); records++ {
		if n := len(rt.retainState().Programs); n == 1 {
			half++
		}
		gort.Gosched()
	}
	close(stop)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if half > 0 {
		t.Fatalf("%d of %d retain records held one program of a group of two", half, records)
	}
}

// A switchover of an earlier leadership still marked when a hand-back's
// check runs (before the takeover ends it) is no reason to call the
// image's edits unfit: the replay runs after it ends.
func TestHotPrecheckIgnoresAnEarlierSwitchover(t *testing.T) {
	r := newHotRig(t, giMain, giMain, giMods(nil, false))
	edited := giLib + giAux + "\n"
	r.stream(t, 2)
	var lead retain.State
	if err := json.Unmarshal(r.img.Retain, &lead); err != nil {
		t.Fatal(err)
	}
	lead.Programs = map[string]string{"aux": edited}
	lead.ProgramBases = map[string]string{"aux": r.stby.TaskProgram("aux").BootHash()}
	h := r.sh.Take()
	if h == nil {
		t.Fatal("no image to take")
	}
	at := h.tasks["aux"]
	at.source = sourceHash(edited)
	h.tasks["aux"] = at
	r.stby.tags.switching.Store(true)
	if why := r.stby.hotPrecheck(h, lead); why != "" {
		t.Fatalf("hotPrecheck with an earlier switchover marked: %q", why)
	}
}

// An expr: member is compiled with its program's blocks, so it binds a
// global instance it reads as that program's block, though the program
// itself does not: an edit that changes the block elsewhere needs that
// program in the group too.
func TestGroupCountsTheExprMembersThatReadAnInstance(t *testing.T) {
	def := gaugeDef()
	def.Members["Ok"] = MemberDef{Kind: MemberExpr, Expr: "Mix1.N > 0"}
	rt, err := New(Options{
		Program:   "PROGRAM Main\nEND_PROGRAM",
		Libraries: []string{gaugeLib, sgLib},
		Driver:    &countDriver{},
		Scan:      time.Hour,
		Tags:      append(sgTags(false), InstanceTag("G1", "Gauge", def)),
		Tasks:     []Task{{Name: "b", Scan: time.Hour, Program: sgBCalls, Libraries: []string{sgLib}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = rt.TaskProgram("b").SwapWarm(sgLib2 + sgBCalls)
	if err == nil || !strings.Contains(err.Error(), "the expr: members of program Main (task main) binds it") {
		t.Fatalf("b changing Mix1's block alone, Main's expr: reading it: err = %v", err)
	}
	main := strings.Replace(rt.Program().Source(), sgLib, sgLib2, 1)
	rep, err := rt.SwapWarmGroup(map[string]string{MainTaskName: main, "b": sgLib2 + sgBCalls})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(rep.InstanceResets) != "[Mix1]" {
		t.Fatalf("instanceResets %v, want [Mix1]", rep.InstanceResets)
	}
	sgPulse(t, rt, "b")
	rt.Scan()
	wantPath(t, rt, "G1.Ok", true)
	// Main's rollback would bring back expr: members compiled with the old
	// block, though its program binds no instance.
	if _, err := rt.Program().Rollback(); err == nil || !strings.Contains(err.Error(), "download the previous source") {
		t.Fatalf("Main's rollback over a migrated instance its expr: reads: err = %v", err)
	}
}
