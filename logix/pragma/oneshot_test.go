package pragma

import (
	"reflect"
	"testing"
)

func TestOneShotMarker(t *testing.T) {
	shots := []OneShot{{"OSR", "st", ""}, {"OSF", "flags.3", ""}}
	m := OneShotMarker(shots)
	if m != "@logix OSR st @logix OSF flags.3" {
		t.Fatalf("marker %q", m)
	}
	if got := OneShots("start " + m + " pump"); !reflect.DeepEqual(got, shots) {
		t.Errorf("read back %v", got)
	}
	if OneShotMarker(nil) != "" || OneShots("plain words") != nil {
		t.Error("no one-shot, no marker")
	}
	for in, want := range map[string]string{
		m:                            "",
		"start " + m + " pump":       "start pump",
		"@logix LIMIT 1a2b3c4d " + m: "@logix LIMIT 1a2b3c4d",
		"pump start":                 "pump start",
		"@logix osr st (lower case)": "(lower case)",
	} {
		if got := StripOneShots(in); got != want {
			t.Errorf("StripOneShots(%q) = %q, want %q", in, got, want)
		}
	}
	// a LIMIT marker beside it: each strips its own, words stay
	if got := StripOneShots(StripLimit("band @logix LIMIT 1a2b3c4d @logix OSR st pulse")); got != "band pulse" {
		t.Errorf("both stripped: %q", got)
	}
}

// An ONS marker names the edge it belongs to and its storage bit, and
// reads back in order beside OSR's; one that does not read so is named.
func TestONSMarker(t *testing.T) {
	shots := []OneShot{{"ONS", "Os1", "Run"}, {"OSR", "st", ""}, {"ONS", "flags.0", "Line_Out1"}}
	m := OneShotMarker(shots)
	if m != "@logix ONS Run=Os1 @logix OSR st @logix ONS Line_Out1=flags.0" {
		t.Fatalf("marker %q", m)
	}
	if got := OneShots("pump " + m + " start"); !reflect.DeepEqual(got, shots) {
		t.Errorf("read back %v", got)
	}
	if got := StripOneShots("pump " + m + " start"); got != "pump start" {
		t.Errorf("stripped %q", got)
	}
	if got := OneShots("@logix ons arr[2].x=Ons.3"); !reflect.DeepEqual(got, []OneShot{{"ONS", "Ons.3", "arr[2].x"}}) {
		t.Errorf("lower case, a member and a bit: %v", got)
	}
	for in, want := range map[string][]string{
		m:                               nil,
		"@logix ONS Run":                {"@logix ONS Run"},
		"@logix ONS Run =Os1":           {"@logix ONS Run"},
		"@logix ONS":                    {"@logix ONS"},
		"@logix ONS Run=Os1 @logix ONS": {"@logix ONS"},
		"@logix ONSET x":                nil,
	} {
		if got := BadONSMarkers(in); !reflect.DeepEqual(got, want) {
			t.Errorf("BadONSMarkers(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEdgeHelper(t *testing.T) {
	for _, c := range []struct {
		osf      bool
		st, q, x string
		want     bool
	}{
		{false, "rt_r3_Start", "rt_r3_Start_Q", "Start", true},
		{false, "rt_r3_Start_2", "rt_r3_Start_2_Q", "Start", true},
		{true, "ft_r3_Start", "ft_r3_Start_Q", "Start", true},
		{false, "rt_lockout_Line_Run", "rt_lockout_Line_Run_Q", "Line.Run", true},
		{true, "rt_r3_Start", "rt_r3_Start_Q", "Start", false}, // OSF on a rising name
		{false, "ft_r3_Start", "ft_r3_Start_Q", "Start", false},
		{false, "rt_r3_Start", "Pulse", "Start", false},
		{false, "Store", "Store_Q", "Start", false},
		{false, "rt_r3_Start.0", "rt_r3_Start.0_Q", "Start", false},
		{false, "rt_r3_Start", "rt_r3_Start_Q", "Stop", false},    // another contact's name
		{false, "RT_Latch", "RT_Latch_Q", "x", false},             // a user's name
		{false, "rt_Start", "rt_Start_Q", "Start", false},         // no rung part
		{false, "rt_r3_xStart", "rt_r3_xStart_Q", "Start", false}, // ref not a whole part
	} {
		if got := EdgeHelper(c.osf, c.st, c.q, c.x); got != c.want {
			t.Errorf("EdgeHelper(%v, %s, %s, %s) = %v", c.osf, c.st, c.q, c.x, got)
		}
	}
}

// EdgeStorage is the writer's own name for an edge's storage bit: kind,
// rung, ref, a repeat counter. A user's tag that only starts rt_/ft_ is not.
func TestEdgeStorage(t *testing.T) {
	for _, c := range []struct {
		instr, st, ref string
		want           bool
	}{
		{"OSR", "rt_r0_X", "X", true},
		{"OSR", "rt_r0_X_3", "X", true},
		{"OSF", "ft_r0_X", "X", true},
		{"OSR", "rt_r0_1x", "1x", false}, // the writer spells a leading digit _1x
		{"OSR", "rt_r0__1x", "1x", true},
		{"OSF", "rt_r0_X", "X", false},
		{"OSR", "RT_Latch", "pulse", false},
		{"OSR", "rt_r0_pulse", "pulse", true},
		{"OSR", "rt_pulse", "pulse", false},
		{"OSR", "rt_r0_X.0", "X", false},
	} {
		if got := EdgeStorage(c.instr, c.st, c.ref); got != c.want {
			t.Errorf("EdgeStorage(%s, %s, %s) = %v", c.instr, c.st, c.ref, got)
		}
	}
}
