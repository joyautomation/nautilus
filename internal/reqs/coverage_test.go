package reqs

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func decodeBase(t *testing.T, more string) *File {
	t.Helper()
	f, ps := Decode("requirements.yaml", []byte(base+more))
	if f == nil || len(ps) > 0 {
		t.Fatalf("base does not load: %v", ps)
	}
	return f
}

func statuses(cv Coverage) map[string]string {
	out := map[string]string{}
	for _, l := range cv.Leaves {
		s := l.Status
		if l.Allowed {
			s += "+allowed"
		}
		out[l.Req.ID] = s
	}
	return out
}

// §5: a leaf passed when every test citing it passed, failed when any
// failed; a FAT leaf no test ran is FAT; one with only skipped tests is
// uncovered; a parent or dropped one is never a leaf.
func TestCover(t *testing.T) {
	f := decodeBase(t, "  - { id: R5, text: x, allow: { REQ005: covered by R1 } }\n  - { id: R6, text: y }\n")
	all := []TestRef{
		{Name: "R1.1 off"}, {Name: "R1.1 off again"}, {Name: "R1.2 R2.1 hand"}, {Name: "R6 skipped today", Skipped: true}, {Name: "R1 a parent"},
	}
	ran := []Outcome{{Name: "R1.1 off"}, {Name: "R1.1 off again", Failed: true}, {Name: "R1.2 R2.1 hand"}, {Name: "R1 a parent"}}
	cv := Cover(f, all, ran, false)
	want := map[string]string{"R1.1": Failed, "R1.2": Passed, "R2.1": Passed, "R3": AtFAT, "R5": Uncovered + "+allowed", "R6": Uncovered}
	if got := statuses(cv); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if cv.Live != 8 {
		t.Errorf("live requirements: got %d, want 8", cv.Live)
	}
	l := cv.Leaves[0]
	if l.Req.ID != "R1.1" || l.Tests != 2 || l.Ran != 2 || l.Failed != 1 {
		t.Errorf("R1.1: %+v", l)
	}

	// A FAT leaf a test cites is counted by its test.
	if got := statuses(Cover(f, []TestRef{{Name: "R3 beacon"}}, []Outcome{{Name: "R3 beacon"}}, false))["R3"]; got != Passed {
		t.Errorf("a FAT leaf a test covers: got %s", got)
	}

	var b bytes.Buffer
	cv.Write(&b)
	for _, s := range []string{
		"\nrequirements: 8, 6 leaves: 2 passed, 1 failed, 1 not covered, 1 FAT, 1 allowed uncovered\n",
		"  FAIL   R1.1  Off (1 of 2 tests failed)\n",
		"  none   R6    y (only skipped tests cite it)\n",
	} {
		if !strings.Contains(b.String(), s) {
			t.Errorf("want %q in:\n%s", s, b.String())
		}
	}
	if strings.Contains(b.String(), "  ok ") {
		t.Errorf("a full run lists no passed leaf:\n%s", b.String())
	}
	if strings.Contains(b.String(), "R5") || strings.Contains(b.String(), "R3 ") {
		t.Errorf("an allowed leaf and a FAT one are counted, not listed:\n%s", b.String())
	}
}

// With -run or -req, only the leaves the tests that ran cite, each with
// how many of its tests ran.
func TestCoverSelected(t *testing.T) {
	f := decodeBase(t, "")
	all := []TestRef{{Name: "R1.1 off"}, {Name: "R1.1 off again"}, {Name: "R1.2 hand"}}
	cv := Cover(f, all, []Outcome{{Name: "R1.1 off"}}, true)
	if got := statuses(cv); !reflect.DeepEqual(got, map[string]string{"R1.1": Passed}) {
		t.Fatalf("got %v", got)
	}
	var b bytes.Buffer
	cv.Write(&b)
	want := "\nrequirements cited by these tests: 1 leaf: 1 passed\n  ok     R1.1  Off (1 of 2 tests run)\n"
	if b.String() != want {
		t.Errorf("got %q, want %q", b.String(), want)
	}
	// A leaf a chosen test cites is shown even when that test was skipped:
	// not covered, in a selection too.
	cv2 := Cover(f, all, []Outcome{{Name: "R1.2 hand", Skipped: true}}, true)
	if got := statuses(cv2); !reflect.DeepEqual(got, map[string]string{"R1.2": Uncovered}) {
		t.Errorf("a skipped chosen test: got %v", got)
	}
	b.Reset()
	cv2.Write(&b)
	if !strings.Contains(b.String(), "  none   R1.2  Hand (only skipped tests cite it)\n") {
		t.Errorf("got:\n%s", b.String())
	}
	// One test run of two, one skipped: passed, 1 of 2 run.
	l := Cover(f, all, []Outcome{{Name: "R1.1 off"}, {Name: "R1.1 off again", Skipped: true}}, false).Leaves[0]
	if l.Status != Passed || l.Ran != 1 || l.Tests != 2 {
		t.Errorf("a skipped test beside a passing one: %+v", l)
	}
	ev := cv.Events()
	if len(ev) != 1 || ev[0] != (Event{Type: "requirement", Requirement: "R1.1", Status: Passed, Tests: 2, Ran: 1}) {
		t.Errorf("events: %+v", ev)
	}
}

func TestSelect(t *testing.T) {
	f := decodeBase(t, "")
	got, err := Select(f, []string{"R1", "R2.1"})
	if err != nil || !reflect.DeepEqual(got, map[string]bool{"R1.1": true, "R1.2": true, "R2.1": true}) {
		t.Errorf("a parent selects its leaves: got %v, %v", got, err)
	}
	for id, msg := range map[string]string{"R9": "has no requirement R9", "R4": "R4 was dropped"} {
		if _, err := Select(f, []string{id}); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("Select(%s): want %q, got %v", id, msg, err)
		}
	}
	if !Cites("R1.2 R2.1 hand", map[string]bool{"R2.1": true}) || Cites("R1 parent", map[string]bool{"R1.1": true}) {
		t.Error("Cites matches a cited leaf only")
	}
}
