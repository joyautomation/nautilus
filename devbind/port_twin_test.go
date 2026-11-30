package devbind

import (
	"log/slog"
	"os"
	"strings"
	"testing"
	"testing/fstest"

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

// A write that stands from the first push (the program assigns it every
// scan, or a takeover carries it) is flagged at once: the base is the type's
// zero, never the first value pushed. Each new value counts once.
func TestPortTwinStandingWriteIsFlagged(t *testing.T) {
	s := pfMaster(t, nil)
	ps := portsOf(t, s)
	ps.twins = s.devices[0].twinStates()
	drv := &fakeDriver{}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	push := func(twin int64) {
		_ = ps.write(drv, nio.Values{"LEVEL1_Teach": false, "LEVEL1_Mode": int64(0), "LEVEL1_Lock": false, "LEVEL1__Rearm": false, "M_Port1_PdoU32": twin})
	}
	push(7) // the first push already carries the program's 7
	if q := ps.quality(map[string]nio.Quality{}, nil)["M_Port1_PdoU32"]; q != nio.Bad {
		t.Errorf("a standing write: quality %v, want Bad", q)
	}
	st := ps.twins["M_Port1_PdoU32"]
	push(7)
	push(7)
	push(8)
	if !st.logged || st.dropped != 2 {
		t.Errorf("logged %v dropped %d, want true / 2 (7, then 8: one per value)", st.logged, st.dropped)
	}
}

// An input-only device's port has no gate: its points stay the master's
// commands, as v0.23.0 had them; only a port with process data out owns them.
func TestPortTwinsOnlyWhereThereIsAGate(t *testing.T) {
	fsys := portFS(t, "pepperl-fuchs-ice3")
	raw, err := os.ReadFile("../iolink/iodd/testdata/acme-press200-20261118-IODD1.0.1.xml")
	if err != nil {
		t.Fatal(err)
	}
	fsys["iodd/acme-press200-20261118-IODD1.0.1.xml"] = &fstest.MapFile{Data: raw}
	s, err := Resolve(fsys, []Device{{Name: "M", Profile: "pepperl-fuchs-ice3", Endpoint: "h",
		Ports: map[int]Port{1: {Name: "LEVEL1", IODD: levelFile}, 2: {Name: "PRESS", IODD: "acme-press200-20261118-IODD1.0.1.xml"}}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, tw := range s.TwinTags() {
		if tw.Num != 1 {
			t.Errorf("an input-only device's port has twin %s", tw.Tag)
		}
	}
	got := map[string]bool{}
	for _, tg := range s.Tags() {
		got[tg.Name] = true
	}
	if !got["M_Port2_PdoU32"] {
		t.Error("an input-only device's port lost its PdoU32 command tag")
	}
}

// A program that pulses a twin logs the count of ignored writes once, not
// at every pulse; a nil value (no runtime sends one) is no write and no
// panic.
func TestPortTwinPulseLogsOnce(t *testing.T) {
	var lines []string
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		lines = append(lines, string(p))
		return len(p), nil
	}), nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	s := pfMaster(t, nil)
	ps := portsOf(t, s)
	ps.twins = s.devices[0].twinStates()
	drv := &fakeDriver{}
	ps.take(masterVals(levelVendor, levelDevice, levelImage, true))
	for i := 0; i < 10; i++ {
		_ = ps.write(drv, nio.Values{"M_Port1_PdoU32": int64(i % 2)})
	}
	_ = ps.write(drv, nio.Values{"M_Port1_PdoU32": nil})
	if q, said := ps.quality(map[string]nio.Quality{}, nil)["M_Port1_PdoU32"]; said {
		t.Errorf("a nil value: quality %v, want Good (no write)", q)
	}
	n := 0
	for _, l := range lines {
		if strings.Contains(l, "M_Port1_PdoU32") {
			n++
		}
	}
	if n != 2 {
		t.Errorf("%d log lines for a pulsing twin, want 2 (the fix once, the count once):\n%s", n, strings.Join(lines, ""))
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }
