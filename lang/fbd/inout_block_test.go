package fbd

import (
	"testing"

	"github.com/joyautomation/nautilus/lang/ir"
)

const inoutBlockLib = `FUNCTION_BLOCK Analog
VAR_INPUT Raw : REAL; END_VAR
VAR_OUTPUT Value : REAL; END_VAR
VAR calls : DINT; END_VAR
Value := Raw * 2.0;
calls := calls + 1;
END_FUNCTION_BLOCK
`

// FBD blocks pass a block instance to a VAR_IN_OUT (a Logix FBD AOI whose
// InOut is wired to another AOI's tag): the program's instance is wired to
// the FBD block's pin, and that block, itself FBD, calls it through the
// pin (an instance its header declares as VAR_IN_OUT is called, not
// declared again).
func TestFBDInOutBlockInstancePin(t *testing.T) {
	src := `FUNCTION_BLOCK Watch
VAR_IN_OUT AI : Analog; END_VAR
VAR_OUTPUT Seen : REAL; END_VAR
FBD
  AI : Analog(Raw := 21.0)
  Seen := AI.Value
END_FBD
END_FUNCTION_BLOCK
PROGRAM Main
VAR_EXTERNAL Out : REAL; END_VAR
VAR a : Analog; END_VAR
FBD
  w : Watch(AI := a)
  Out := w.Seen
END_FBD
END_PROGRAM`
	p, err := compileWithLibs(src, inoutBlockLib)
	if err != nil {
		t.Fatal(err)
	}
	f := ir.NewFrame(p)
	h := &inoutHost{g: map[string]ir.Value{}}
	for range 2 {
		if err := ir.Run(p, f, h); err != nil {
			t.Fatal(err)
		}
	}
	if o := h.g["Out"].F; o != 42 {
		t.Errorf("Out %v, want 42: the FBD block read Value through its pin", o)
	}
	for i, s := range p.Slots {
		if s.Name == "a" {
			j, _ := f.Slots[i].FB.Def.SlotOf("calls")
			if n := f.Slots[i].FB.Slots[j].I; n != 2 {
				t.Errorf("a.calls %d after 2 scans, want 2: the FBD block's call stepped the program's instance", n)
			}
		}
	}
}

type inoutHost struct{ g map[string]ir.Value }

func (h *inoutHost) ReadGlobal(n string) (ir.Value, error)  { return h.g[n], nil }
func (h *inoutHost) WriteGlobal(n string, v ir.Value) error { h.g[n] = v; return nil }
func (h *inoutHost) NowMs() int64                           { return 1 }
