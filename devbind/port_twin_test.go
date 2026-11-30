package devbind

import (
	"strings"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
)

// #1550: tags mode keeps a twin's command tag (the ice3's PdoU32 on a port
// that has a device) declared, so a project that writes it still loads, but
// the master is never sent it; a write that differs from the program's
// initial value makes the tag Bad. A tag a project declared itself under the
// gate's own pd-out names is dropped too: only the gate writes those.
func TestPortTwinWritesAreDropped(t *testing.T) {
	s := pfMaster(t, nil)
	var names []string
	for _, tw := range s.TwinTags() {
		if tw.Port != "LEVEL1" || tw.Num != 1 {
			t.Errorf("twin %+v is not LEVEL1's", tw)
		}
		names = append(names, tw.Tag)
	}
	// PdoU32, and the gate's own names (no device tag has them; a project
	// may have declared one itself). Port 2 has no device: its points stay
	// the master's commands.
	if strings.Join(names, " ") != "M_Port1_PdoBytes M_Port1_PdoU32 M_Port1_PdoValid" {
		t.Fatalf("twins %v", names)
	}
	ps := portsOf(t, s)
	ps.twins = s.devices[0].twinStates()
	drv := &fakeDriver{}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	push := func(twin any, raw any) nio.Values {
		t.Helper()
		v := nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(0), "LEVEL1_Lock": false, "LEVEL1__Rearm": false, "M_Port1_PdoU32": twin, "M_Port2_PdoU32": int64(9)}
		// A tag the project declared itself, in every push as any output
		// tag ("" its initial value).
		v["M_Port1_PdoBytes"] = ""
		if raw != nil {
			v["M_Port1_PdoBytes"] = raw
		}
		_ = ps.write(drv, v)
		return drv.got[len(drv.got)-1]
	}
	got := push(int64(0), nil) // the baseline: the program's initial value
	if _, sent := got["M_Port1_PdoU32"]; sent {
		t.Error("the twin's initial value was sent")
	}
	if got["M_Port2_PdoU32"] != int64(9) {
		t.Errorf("a port without a device: its PdoU32 is still the master's command, got %v", got["M_Port2_PdoU32"])
	}
	if q, said := ps.quality(map[string]nio.Quality{}, nil)["M_Port1_PdoU32"]; said {
		t.Errorf("the initial value: quality %v, want Good", q)
	}
	got = push(int64(5), "ff")
	if v, sent := got["M_Port1_PdoU32"]; sent {
		t.Errorf("a write to the twin reached the master: %v", v)
	}
	if got["M_Port1_PdoBytes"] == "ff" {
		t.Error("a project's own tag under the gate's pd-out name reached the master")
	}
	if q := ps.quality(map[string]nio.Quality{}, nil)["M_Port1_PdoU32"]; q != nio.Bad {
		t.Errorf("a dropped write: quality %v, want Bad", q)
	}
	if st := ps.twins["M_Port1_PdoU32"]; st.dropped != 1 || !st.logged {
		t.Errorf("dropped %d logged %v, want 1 / true", st.dropped, st.logged)
	}
	if st := ps.twins["M_Port1_PdoBytes"]; !st.pending || st.dropped == 0 {
		t.Errorf("a project's own tag under the gate's pd-out name: pending %v dropped %d", st.pending, st.dropped)
	}
	// A wrong device: the gate has no image to send, and a project's own tag
	// under its pd-out name still never reaches the master.
	ps.take(masterVals(levelVendor, levelDevice+100, levelImage, true))
	if got = push(int64(0), "ff"); got["M_Port1_PdoBytes"] != nil {
		t.Errorf("a wrong device: the master was sent %v under the gate's pd-out name", got["M_Port1_PdoBytes"])
	}
	push(int64(0), nil) // back to the initial value: nothing pending
	if q, said := ps.quality(map[string]nio.Quality{}, nil)["M_Port1_PdoU32"]; said {
		t.Errorf("back to the initial value: quality %v, want Good", q)
	}
}
