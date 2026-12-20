package pragma

import (
	"reflect"
	"strings"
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

// The rung part of a writer-named storage bit, as the bit spells it, and
// the header marker that names it, which never reaches the controller.
func TestEdgeRung(t *testing.T) {
	for _, c := range []struct {
		instr, st, ref, want string
		ok                   bool
	}{
		{"ONS", "rt_nested_Start", "Start", "nested", true},
		{"OSR", "rt_Edges_Local_2", "Local", "Edges", true},
		{"OSF", "ft_r0_Main_y", "Main_y", "r0", true},
		{"OSF", "ft_r0_Main_y", "y", "r0_Main", true},
		{"OSR", "rt_r3_x_2", "x_2", "r3", true},
		{"OSR", "rt_x", "x", "", false},
		{"OSF", "rt_r0_x", "x", "", false},
	} {
		got, ok := EdgeRungOf(c.instr, c.st, c.ref)
		if got != c.want || ok != c.ok {
			t.Errorf("EdgeRungOf(%s, %s, %s) = %q, %v; want %q, %v", c.instr, c.st, c.ref, got, ok, c.want, c.ok)
		}
	}
	comment := "edges away from the head " + EdgeRungMarker("edges") + " @logix ONS Start=s1"
	if got := EdgeRung(comment); got != "edges" {
		t.Errorf("EdgeRung = %q", got)
	}
	if got := StripOneShots(comment); got != "edges away from the head" {
		t.Errorf("StripOneShots = %q", got)
	}
	if got := EdgeRung("RUNG edges, no marker"); got != "" {
		t.Errorf("EdgeRung without a marker = %q", got)
	}
}

// The rung part of the writer's enable helper for a call on an instance,
// as the helper spells it, and the header marker that names it, which
// never reaches the controller, beside an edge-rung marker naming another
// rung. A name of any other shape is no helper of the writer's.
func TestEnRung(t *testing.T) {
	for _, c := range []struct {
		h, inst, want string
		ok            bool
	}{
		{"en_start_g", "g", "start", true},
		{"en_r0_g0", "g0", "r0", true},
		{"EN_Start_G", "g", "Start", true},
		{"en_a_b_c", "b_c", "a", true},
		{"en_r0_Main_g", "Main_g", "r0", true},
		{"en_pump", "g0", "", false},
		{"en__g", "g", "", false},
		{"en_r0_g0", "g1", "", false},
		{"xen_r0_g0", "g0", "", false},
		{"en_r0.g0", "g0", "", false},
	} {
		got, ok := EnRungOf(c.h, c.inst)
		if got != c.want || ok != c.ok {
			t.Errorf("EnRungOf(%s, %s) = %q, %v; want %q, %v", c.h, c.inst, got, ok, c.want, c.ok)
		}
	}
	comment := "fill " + EdgeRungMarker("e1") + " " + EnRungMarker("s1") + " when ready"
	if EnRung(comment) != "s1" || EdgeRung(comment) != "e1" {
		t.Errorf("EnRung = %q, EdgeRung = %q", EnRung(comment), EdgeRung(comment))
	}
	if got := StripOneShots(comment); got != "fill when ready" {
		t.Errorf("StripOneShots = %q", got)
	}
	if got := StripOneShots("@logix en-rung s1"); got != "" {
		t.Errorf("StripOneShots of the marker alone = %q", got)
	}
	if got := EnRung("RUNG start, no marker"); got != "" {
		t.Errorf("EnRung without a marker = %q", got)
	}
	// a marker the writer cannot read as written
	for comment, want := range map[string]string{
		"fill " + EnRungMarker("s1") + " " + EdgeRungMarker("e1"): "",
		"see @logix en-rungs":                     "",
		"@logix en-rung":                          "en-rung marker names no rung",
		"@logix edge-rung 7up":                    "edge-rung marker names no rung",
		"@logix en-rung a @LOGIX EN-RUNG b":       "two @logix en-rung markers",
		"@logix edge-rung a x @logix edge-rung a": "two @logix edge-rung markers",
	} {
		if got := RungMarkerFault(comment); want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("RungMarkerFault(%q) = %q, want %q", comment, got, want)
		}
	}
	// it is one of the importer's markers, not an attribute pragma
	if _, errs := Scan("PROGRAM p\nLD\n  RUNG r1 (* @logix en-rung start *)\n    a ( b )\nEND_LD\nEND_PROGRAM\n"); len(errs) > 0 {
		t.Errorf("Scan: %v", errs)
	}
}
