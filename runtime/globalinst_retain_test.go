//go:build !js

package runtime

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

const giRetainMain = `PROGRAM Main
VAR_EXTERNAL Mix1 : Cnt; GT : TON; Pulse : BOOL; END_VAR
Mix1(IN := Pulse);
GT(IN := TRUE, PT := T#1h);
END_PROGRAM`

// giRestart starts a runtime of lib over the retain file, Pulse set, the
// global instances Mix1 (a Cnt, init) and GT (a TON) both retained.
func giRestart(t *testing.T, file, lib string, clk Clock, init map[string]any) *Runtime {
	t.Helper()
	rt, err := New(Options{
		Program:   giRetainMain,
		Libraries: []string{lib},
		Clock:     clk,
		Scan:      time.Hour,
		Retain:    retain.New("", file),
		Tags: []TagDef{
			{Name: "Mix1", Role: RoleState, Type: "Cnt", Retain: true, Init: init},
			{Name: "GT", Role: RoleState, Type: "TON", Retain: true},
			State("Pulse", false),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return rt
}

// giPulses runs rt through a pulse and a half: N 2, prev TRUE (Pulse held
// TRUE), and saves.
func giPulses(t *testing.T, rt *Runtime, clk *imgClock) {
	t.Helper()
	for _, b := range []bool{true, false, true} {
		if err := rt.Tags().WriteGlobal("Pulse", ir.BoolVal(b)); err != nil {
			t.Fatal(err)
		}
		clk.step(100 * time.Millisecond)
		rt.Scan()
	}
	if n, p := instSlot(t, rt, "Mix1", "N").I, instSlot(t, rt, "Mix1", "prev").B; n != 2 || !p {
		t.Fatalf("before the restart: N %d prev %v, want 2 and TRUE", n, p)
	}
	if et := instSlot(t, rt, "GT", "ET").I; et == 0 {
		t.Fatal("GT never ran before the restart")
	}
	if _, err := rt.saveRetainedErr(nil); err != nil {
		t.Fatal(err)
	}
}

// A retained global instance keeps every variable across a restart, as a
// VAR RETAIN local instance does: the count, an input as it was (over a changed init:), and the
// edge memory, so an input held TRUE through the restart does not count
// again. A retained TON is not kept: it starts over (#1661).
func TestGlobalInstanceRetainedAcrossARestart(t *testing.T) {
	file := filepath.Join(t.TempDir(), "retain.json")
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	giPulses(t, giRestart(t, file, giLib, clk, map[string]any{"LIM": 5}), clk)

	clk.step(time.Hour)
	rt := giRestart(t, file, giLib, clk, map[string]any{"LIM": 7}) // the init: changed since
	rt.LoadRetained()
	if n := instSlot(t, rt, "Mix1", "N").I; n != 2 {
		t.Errorf("Mix1.N %d before the first scan, want the retained 2: LoadRetained restores before the API answers", n)
	}
	if err := rt.Tags().WriteGlobal("Pulse", ir.BoolVal(true)); err != nil { // still held
		t.Fatal(err)
	}
	rt.Scan()
	if n := instSlot(t, rt, "Mix1", "N").I; n != 2 {
		t.Errorf("Mix1.N %d after the restart, want the kept 2: prev was TRUE, so a held IN is no edge", n)
	}
	if lim := instSlot(t, rt, "Mix1", "LIM").I; lim != 5 {
		t.Errorf("Mix1.LIM %d, want the retained 5 over the changed init's 7", lim)
	}
	if et := instSlot(t, rt, "GT", "ET").I; et != 0 {
		t.Errorf("GT.ET %d on the first scan after the restart, want 0: a timer keeps time against the clock and starts over", et)
	}
}

// A variable the retained instance's block no longer has is listed as gone,
// once, though both the preload and the takeover restore instances (#2190).
func TestGlobalInstanceGoneMemberListedOnce(t *testing.T) {
	file := filepath.Join(t.TempDir(), "retain.json")
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	giPulses(t, giRestart(t, file, giLib, clk, nil), clk)

	renamed := strings.NewReplacer(
		"VAR prev : BOOL; END_VAR", "VAR last : BOOL; END_VAR",
		"NOT prev", "NOT last", "prev := IN", "last := IN",
	).Replace(giLib)
	if strings.Contains(renamed, "prev") {
		t.Fatal("the test's edit left the old name")
	}
	rt := giRestart(t, file, renamed, clk, nil)
	rt.LoadRetained()
	rt.Scan()
	want := "gone tag=Mix1.prev task= var= member= type= saved=true keeps=\n" +
		"count=1 unread=false\n"
	if got := refusedRows(rt); got != want {
		t.Errorf("rows:\n%s\nwant:\n%s", got, want)
	}
}

// A retained global instance whose block changed between the save and the
// restart keeps what still fits (naut-lead's (5a)): a variable of the same
// name and a type its value fits keeps the retained value, over the tag's
// init: too; a new variable takes its declaration, or the init: when it
// names it; a retyped one whose value no longer fits takes its
// declaration or init: and is reported.
func TestGlobalInstanceRetainedAcrossAChangedBlock(t *testing.T) {
	file := filepath.Join(t.TempDir(), "retain.json")
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	giPulses(t, giRestart(t, file, giLib, clk, map[string]any{"LIM": 5}), clk)

	changed := strings.NewReplacer(
		"VAR_INPUT IN : BOOL; LIM : DINT := 3; END_VAR", "VAR_INPUT IN : BOOL; LIM : STRING := 'three'; G : DINT := 1; END_VAR",
		"VAR prev : BOOL; END_VAR", "VAR prev : BOOL; extra : DINT := 6; END_VAR",
		"Q := N >= LIM;", "Q := N >= G;",
	).Replace(giLib)
	if changed == giLib {
		t.Fatal("the test's edit changed nothing")
	}
	rt := giRestart(t, file, changed, clk, map[string]any{"LIM": "five", "G": 4, "N": 50})
	rt.LoadRetained()
	if err := rt.Tags().WriteGlobal("Pulse", ir.BoolVal(true)); err != nil {
		t.Fatal(err)
	}
	rt.Scan()
	if n := instSlot(t, rt, "Mix1", "N").I; n != 2 {
		t.Errorf("Mix1.N %d, want the retained 2 over the init's 50 (and prev kept: no edge)", n)
	}
	if lim := instSlot(t, rt, "Mix1", "LIM").S; lim != "five" {
		t.Errorf("Mix1.LIM %q, want the init's \"five\": the retained 5 does not fit a STRING", lim)
	}
	if g := instSlot(t, rt, "Mix1", "G").I; g != 4 {
		t.Errorf("Mix1.G %d, want the init's 4 (a new variable)", g)
	}
	if x := instSlot(t, rt, "Mix1", "extra").I; x != 6 {
		t.Errorf("Mix1.extra %d, want its declaration's 6 (a new variable)", x)
	}
	if errs := rt.Stats().RetainErrors; errs == 0 {
		t.Error("the retyped LIM was not reported")
	}
}
