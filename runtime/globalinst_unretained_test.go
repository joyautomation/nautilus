//go:build !js

package runtime

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/retain"
)

// A global instance whose tag is not retained is saved by nothing, even with a
// store and even where its block declares VAR RETAIN: what `naut check`'s
// retain/global-instance-unkept says (cmd/naut/retaininstance.go).
func TestGlobalInstanceNotRetainedLosesItsBlocksVarRetain(t *testing.T) {
	const lib = `FUNCTION_BLOCK Hours
VAR_INPUT IN : BOOL; END_VAR
VAR RETAIN total : DINT; END_VAR
IF IN THEN total := total + 1; END_IF;
END_FUNCTION_BLOCK
`
	const main = `PROGRAM Main
VAR_EXTERNAL H1 : Hours; END_VAR
H1(IN := TRUE);
END_PROGRAM`
	file := filepath.Join(t.TempDir(), "retain.json")
	clk := &imgClock{t: time.Unix(1_700_000_000, 0)}
	start := func(retained bool) *Runtime {
		rt, err := New(Options{
			Program: main, Libraries: []string{lib}, Clock: clk, Scan: time.Hour,
			Retain: retain.New("", file),
			Tags:   []TagDef{{Name: "H1", Role: RoleState, Type: "Hours", Retain: retained}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return rt
	}
	for retained, want := range map[bool]int64{false: 0, true: 3} {
		file = filepath.Join(t.TempDir(), "retain.json")
		rt := start(retained)
		for range 3 {
			clk.step(100 * time.Millisecond)
			rt.Scan()
		}
		if n := instSlot(t, rt, "H1", "total").I; n != 3 {
			t.Fatalf("before the restart: total %d, want 3", n)
		}
		if _, err := rt.saveRetainedErr(nil); err != nil {
			t.Fatal(err)
		}
		rt = start(retained)
		rt.LoadRetained()
		if n := instSlot(t, rt, "H1", "total"); n.I != want || n.Kind != ir.TypeInt {
			t.Errorf("tag retained=%v: total %d after a restart, want %d", retained, n.I, want)
		}
	}
}
