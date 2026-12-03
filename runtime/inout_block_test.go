package runtime

import (
	"sync"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
)

// A block instance passed to a VAR_IN_OUT is the caller's for the call
// only (ir.FBRef). What reads a program's frame, during a scan or between
// scans, never sees the caller's instance through the callee's pin.

const inoutBlockLib = `FUNCTION_BLOCK Analog
VAR_INPUT Raw : REAL; END_VAR
VAR_OUTPUT Value : REAL; END_VAR
VAR calls : DINT; END_VAR
Value := Raw * 2.0;
calls := calls + 1;
END_FUNCTION_BLOCK
FUNCTION_BLOCK Monitor
VAR_IN_OUT AI : Analog; END_VAR
VAR_OUTPUT Seen : REAL; END_VAR
AI(Raw := 5.0);
Seen := AI.Value;
END_FUNCTION_BLOCK
`

const inoutBlockMain = `PROGRAM Main
VAR a : Analog; END_VAR
VAR RETAIN m : Monitor; END_VAR
m(AI := a);
END_PROGRAM`

// Locals (what the API, the editor's inline values and a watch read) during
// scans running on another goroutine: the callee's in-out pin is never
// reported, so its placeholder is never shown as its state and the
// caller's instance is never reached through it; the caller's own instance
// is reported as its own. -race checks the reads against the scans.
func TestInOutBlockPinIsNeverReported(t *testing.T) {
	rt, err := New(Options{Program: inoutBlockMain, Libraries: []string{inoutBlockLib}, Scan: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	p := rt.TaskProgram(MainTaskName)
	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			m, _ := p.Locals()["m"].(map[string]any)
			if _, has := m["AI"]; has {
				t.Error("Locals reports m.AI: an in-out block pin is the caller's instance, never m's state")
				return
			}
		}
	}()
	for range 200 {
		rt.Scan()
	}
	close(stop)
	wg.Wait()
	a, _ := p.Locals()["a"].(map[string]any)
	if a["calls"] != int64(200) {
		t.Errorf("a.calls %v after 200 scans, want 200 (reported as a's own)", a["calls"])
	}
	if r, _ := p.RetainedLocals()["m"].(map[string]any); r == nil || r["AI"] != nil {
		t.Errorf("retained m = %v: want it kept, without the in-out pin", r)
	}
}

// Between scans the pin holds its placeholder: the frame an image copies,
// and the frame an online edit migrates, carry nothing of the caller's.
func TestInOutBlockPlaceholderBetweenScans(t *testing.T) {
	rt, err := New(Options{Program: inoutBlockMain, Libraries: []string{inoutBlockLib}, Scan: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		rt.Scan()
	}
	p := rt.TaskProgram(MainTaskName)
	placeholder := func(f *ir.Frame, prog *ir.Program) int64 {
		t.Helper()
		for i, s := range prog.Slots {
			if s.Name == "m" {
				ai, _ := f.Slots[i].FB.Def.SlotOf("AI")
				calls, _ := f.Slots[i].FB.Slots[ai].FB.Def.SlotOf("calls")
				return f.Slots[i].FB.Slots[ai].FB.Slots[calls].I
			}
		}
		t.Fatal("no m")
		return 0
	}
	p.mu.Lock()
	leaves := ir.FlattenInto(nil, p.frame)
	prog := p.prog
	p.mu.Unlock()
	img := ir.NewFrame(prog)
	if err := ir.ApplyLeaves(img, leaves); err != nil {
		t.Fatal(err)
	}
	if n := placeholder(img, prog); n != 0 {
		t.Errorf("the image's m.AI holds calls %d: the caller's instance reached the image", n)
	}
	if _, err := p.SwapWarm(inoutBlockLib + inoutBlockMain + "\n"); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	n := placeholder(p.frame, p.prog)
	p.mu.Unlock()
	if n != 0 {
		t.Errorf("after an online edit m.AI holds calls %d: the migration carried the caller's instance", n)
	}
}

// A global instance passed to a VAR_IN_OUT by the program that calls it:
// the program steps its own working instance through the pin, and the
// scan publishes it, as its direct call would.
func TestInOutBlockGlobalInstanceFromItsCaller(t *testing.T) {
	rt, err := New(Options{
		Program: `PROGRAM Main
VAR_EXTERNAL G : Analog; END_VAR
VAR m : Monitor; END_VAR
m(AI := G);
END_PROGRAM`,
		Libraries: []string{inoutBlockLib},
		Scan:      time.Hour,
		Tags:      []TagDef{{Name: "G", Role: RoleState, Type: "Analog"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		rt.Scan()
	}
	v, err := rt.Tags().ReadGlobal("G")
	if err != nil {
		t.Fatal(err)
	}
	i, _ := v.FB.Def.SlotOf("calls")
	if n := v.FB.Slots[i].I; n != 3 {
		t.Errorf("the store's G.calls %d after 3 scans, want 3: stepped through the pin and published", n)
	}
}
