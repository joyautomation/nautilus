package pragma

import (
	"reflect"
	"strings"
	"testing"
)

func TestLimitSigIsEightHexAndBlindToSpacingAndCase(t *testing.T) {
	a := LimitSig("pair", "1", "Level", "10")
	if len(a) != 8 || !isHash(a) {
		t.Fatalf("sig %q is not 8 hex digits", a)
	}
	if b := LimitSig("pair", " 1", "level ", "1 0"); a != b {
		t.Errorf("spacing or case changes the sig: %s vs %s", a, b)
	}
	for name, other := range map[string]string{
		"shape": LimitSig("branch", "1", "Level", "10"),
		"low":   LimitSig("pair", "2", "Level", "10"),
		"test":  LimitSig("pair", "1", "Other", "10"),
		"high":  LimitSig("pair", "1", "Level", "11"),
	} {
		if other == a {
			t.Errorf("a different %s has the same sig", name)
		}
	}
}

func TestLimitMarkerListsEveryLimitOnce(t *testing.T) {
	m := LimitMarker([][4]string{{"pair", "1", "n", "10"}, {"pair", "1", "n", "10"}, {"branch", "l", "n", "h"}})
	got := LimitHashes(m)
	want := []string{LimitSig("pair", "1", "n", "10"), LimitSig("pair", "1", "n", "10"), LimitSig("branch", "l", "n", "h")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("hashes %v, want %v", got, want)
	}
	if LimitMarker(nil) != "" {
		t.Error("no LIMIT, no marker")
	}
}

func TestStripLimitKeepsWordsAndOnlyHexIsAHash(t *testing.T) {
	h := LimitSig("pair", "1", "n", "10")
	for in, want := range map[string]string{
		"@logix LIMIT " + h:                    "",
		"@logix LIMIT " + h + " " + h:          "",
		"band check @logix LIMIT " + h:         "band check",
		"@logix LIMIT " + h + " pressure band": "pressure band",
		"@logix LIMIT 1a2b3c4d pressure band":  "pressure band",
		"@logix LIMIT 1A2B3C4D":                "1A2B3C4D", // upper case is no hash
		"@logix LIMIT " + h + " 12345678x":     "12345678x",
		"no marker here":                       "no marker here",
	} {
		if got := StripLimit(in); got != want {
			t.Errorf("StripLimit(%q) = %q, want %q", in, got, want)
		}
	}
	if hs := LimitHashes("@logix LIMIT " + h + " pressure"); len(hs) != 1 {
		t.Errorf("hashes %v, want just the one", hs)
	}
	if hs := LimitHashes("nothing"); len(hs) != 0 || strings.Contains("x", "y") {
		t.Errorf("hashes %v from a comment with no marker", hs)
	}
}
