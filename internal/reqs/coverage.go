package reqs

import (
	"fmt"
	"io"
	"strings"
)

// Coverage statuses (§5): a leaf passed when every test that cites it
// passed and failed when any of them failed; one no test covers is
// uncovered, or FAT when it is verified at FAT.
const (
	Passed    = "passed"
	Failed    = "failed"
	Uncovered = "uncovered"
	AtFAT     = "fat"
)

// Outcome is one test naut test chose, as it hands it in: run, or
// skipped (a skipped test does not cover).
type Outcome struct {
	Name    string
	Failed  bool
	Skipped bool
}

// Leaf is one leaf's coverage.
type Leaf struct {
	Req    *Req
	Status string
	// Tests is how many tests cite it, in every suite; Ran how many of
	// them ran; Failed how many of those failed.
	Tests, Ran, Failed int
	// Allowed: uncovered, and its allow: silences REQ005.
	Allowed bool
}

// Coverage is naut test's requirements block.
type Coverage struct {
	Live int // requirements not dropped
	// Selected: -run or -req chose the tests, so Leaves holds only the
	// leaves the tests that ran cite.
	Selected bool
	Leaves   []Leaf
}

// Cover works out each leaf's coverage from every test of every suite
// (all) and the tests naut test chose (chosen; a skipped one did not run).
// With selected, a leaf is shown when a chosen test cites it, ran or not. A test
// that cites a parent, a dropped or an unknown ID covers nothing: that is
// check's REQ004.
func Cover(f *File, all []TestRef, chosen []Outcome, selected bool) Coverage {
	cv := Coverage{Selected: selected}
	cites := func(name, id string) bool {
		for _, c := range Cited(name) {
			if c == id {
				return true
			}
		}
		return false
	}
	for _, r := range f.Reqs {
		if r.Live() {
			cv.Live++
		}
		if r.ID == "" || !Valid(r.ID) || f.Find(r.ID) != r || !f.Leaf(r) {
			continue
		}
		l := Leaf{Req: r}
		for _, t := range all {
			if cites(t.Name, r.ID) {
				l.Tests++
			}
		}
		picked := false
		for _, o := range chosen {
			if !cites(o.Name, r.ID) {
				continue
			}
			picked = true
			if o.Skipped {
				continue
			}
			l.Ran++
			if o.Failed {
				l.Failed++
			}
		}
		switch {
		case l.Failed > 0:
			l.Status = Failed
		case l.Ran > 0:
			l.Status = Passed
		case selected && !picked:
			continue // no chosen test cites it
		case r.Method() == FAT:
			l.Status = AtFAT
		default:
			l.Status = Uncovered
			l.Allowed = r.Allow["REQ005"] != ""
		}
		cv.Leaves = append(cv.Leaves, l)
	}
	return cv
}

// Write prints the block that follows naut test's summary line.
//
//	requirements: 26, 19 leaves: 17 passed, 1 failed, 1 not covered
//	  FAIL   R4.2  Recovery after low suction (1 of 2 tests failed)
//	  none   R1.3  Auto
//
// With Selected, it lists every leaf the tests that ran cite, with how
// many of its tests ran, and no "not covered" line.
func (cv Coverage) Write(w io.Writer) {
	n := map[string]int{}
	allowed := 0
	for _, l := range cv.Leaves {
		if l.Allowed {
			allowed++
			continue
		}
		n[l.Status]++
	}
	counts := []string{fmt.Sprintf("%d passed", n[Passed])}
	for _, c := range []struct {
		k, word string
	}{{Failed, "failed"}, {Uncovered, "not covered"}, {AtFAT, "FAT"}} {
		if n[c.k] > 0 {
			counts = append(counts, fmt.Sprintf("%d %s", n[c.k], c.word))
		}
	}
	if allowed > 0 {
		counts = append(counts, fmt.Sprintf("%d allowed uncovered", allowed))
	}
	if cv.Selected {
		fmt.Fprintf(w, "\nrequirements cited by these tests: %s: %s\n", plural(len(cv.Leaves), "leaf", "leaves"), strings.Join(counts, ", "))
	} else {
		fmt.Fprintf(w, "\nrequirements: %d, %s: %s\n", cv.Live, plural(len(cv.Leaves), "leaf", "leaves"), strings.Join(counts, ", "))
	}
	for _, l := range cv.Leaves {
		var mark, note string
		switch {
		case l.Status == Failed && cv.Selected:
			mark, note = "FAIL", fmt.Sprintf("%d of %s run, %d failed", l.Ran, plural(l.Tests, "test", "tests"), l.Failed)
		case l.Status == Failed:
			mark, note = "FAIL", fmt.Sprintf("%d of %s failed", l.Failed, plural(l.Ran, "test", "tests"))
		case l.Status == Passed && cv.Selected:
			mark, note = "ok", fmt.Sprintf("%d of %s run", l.Ran, plural(l.Tests, "test", "tests"))
		case l.Status == Uncovered && !l.Allowed:
			mark = "none"
			if l.Tests > 0 {
				note = "only skipped tests cite it"
			}
		default:
			continue
		}
		label := l.Req.Title
		if label == "" {
			label = short(l.Req.Text, 50)
		}
		line := fmt.Sprintf("  %-6s %-5s %s", mark, l.Req.ID, label)
		if note != "" {
			line += " (" + note + ")"
		}
		fmt.Fprintln(w, strings.TrimRight(line, " "))
	}
}

// Event is a leaf's --json event: a type key, so no reader takes it for a
// test, and no name key, which both readers look tests up by.
type Event struct {
	Type        string `json:"type"`
	Requirement string `json:"requirement"`
	Status      string `json:"status"`
	Tests       int    `json:"tests"`
	Ran         int    `json:"ran"`
	Failed      int    `json:"failed"`
	Allowed     bool   `json:"allowed,omitempty"`
}

// Events are the block as --json events, one per leaf.
func (cv Coverage) Events() []Event {
	out := make([]Event, 0, len(cv.Leaves))
	for _, l := range cv.Leaves {
		out = append(out, Event{Type: "requirement", Requirement: l.Req.ID, Status: l.Status, Tests: l.Tests, Ran: l.Ran, Failed: l.Failed, Allowed: l.Allowed})
	}
	return out
}

// Select is the -req filter: the leaves the given IDs name (a parent names
// its leaves), or a problem with an ID the file does not have as a live
// requirement.
func Select(f *File, ids []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, id := range ids {
		r := f.Find(id)
		switch {
		case r == nil:
			return nil, fmt.Errorf("%s has no requirement %s", f.Name, id)
		case !r.Live():
			return nil, fmt.Errorf("requirement %s was dropped (%s)", id, r.Dropped)
		case f.Leaf(r):
			out[id] = true
		default:
			for _, k := range f.Children(id) {
				if f.Leaf(k) {
					out[k.ID] = true
				}
			}
		}
	}
	return out, nil
}

// Cites reports whether a test name cites one of the selected leaves.
func Cites(name string, leaves map[string]bool) bool {
	for _, id := range Cited(name) {
		if leaves[id] {
			return true
		}
	}
	return false
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}
