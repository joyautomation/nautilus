package pragma

import (
	"reflect"
	"testing"
)

func TestOneShotMarker(t *testing.T) {
	shots := []OneShot{{"OSR", "st"}, {"OSF", "flags.3"}}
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

func TestEdgeHelper(t *testing.T) {
	for _, c := range []struct {
		osf   bool
		st, q string
		want  bool
	}{
		{false, "rt_r3_Start", "rt_r3_Start_Q", true},
		{false, "rt_r3_Start_2", "rt_r3_Start_2_Q", true},
		{true, "ft_r3_Start", "ft_r3_Start_Q", true},
		{true, "rt_r3_Start", "rt_r3_Start_Q", false}, // OSF on a rising name
		{false, "ft_r3_Start", "ft_r3_Start_Q", false},
		{false, "rt_r3_Start", "Pulse", false},
		{false, "Store", "Store_Q", false},
		{false, "rt_r3_Start.0", "rt_r3_Start.0_Q", false},
	} {
		if got := EdgeHelper(c.osf, c.st, c.q); got != c.want {
			t.Errorf("EdgeHelper(%v, %s, %s) = %v", c.osf, c.st, c.q, got)
		}
	}
}
