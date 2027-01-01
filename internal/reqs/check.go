package reqs

import (
	"fmt"
	"strings"
)

// Env is what Check holds a file to, resolved by the caller.
type Env struct {
	// Plant: the manifest names a plant. Equipment and Areas are its ids.
	Plant     bool
	Equipment []string
	Areas     []string
	// Tag is why a tags: entry is not a tag the project declares, or "".
	Tag func(name string) string
	// Alarms are the alarm ids the project defines.
	Alarms []string
	// Tests are every test of every suite that loaded.
	Tests []TestRef
	// Broken are the suites that did not load (REQ008): coverage cannot be
	// worked out, so REQ005 is held back.
	Broken []BrokenSuite
	// Disabled are the warnings check.disable switches off.
	Disabled map[string]bool
	// Silenced, when set, is given each warning allow: or check.disable
	// kept from Check's findings, with the reason as written.
	Silenced func(p Problem, reason string)
}

// TestRef is one acceptance test, as coverage sees it.
type TestRef struct {
	File    string
	Line    int
	Name    string
	Skipped bool // switched off today
}

// BrokenSuite is a test file that did not load, and why.
type BrokenSuite struct {
	File string
	Err  string
}

// Check holds f to its own rules (REQ001) and to env: the plant (REQ002),
// the tags and alarms (REQ003), the tests' citations (REQ004, REQ007), what
// no test covers (REQ005), unverified requirements (REQ006) and the suites
// that did not load (REQ008). shape are Decode's problems; they come first.
func Check(f *File, shape []Problem, env Env) []Problem {
	c := &checker{f: f, env: env, probs: append([]Problem(nil), shape...)}
	c.own()
	c.refs()
	cites := c.citations()
	c.coverage(cites)
	return c.probs
}

type checker struct {
	f     *File
	env   Env
	probs []Problem
}

func (c *checker) add(file string, line int, id, format string, a ...any) {
	c.probs = append(c.probs, Problem{File: file, Line: line, ID: id, Msg: fmt.Sprintf(format, a...)})
}

// warn is add for a warning a row's allow: (reason) or check.disable can
// switch off.
func (c *checker) warn(reason string, disabled bool, file string, line int, id, format string, a ...any) {
	if reason == "" && !disabled {
		c.add(file, line, id, format, a...)
	} else if c.env.Silenced != nil {
		c.env.Silenced(Problem{File: file, Line: line, ID: id, Msg: fmt.Sprintf(format, a...)}, reason)
	}
}

// own is the file's own rules beyond its shape: IDs, parents, text,
// verify:/how:, kind and dropped requirements (REQ001).
func (c *checker) own() {
	f := c.f
	seen := map[string]int{}
	for _, r := range f.Reqs {
		at := func(k string) int {
			if l := r.given[k]; l > 0 {
				return l
			}
			return r.Line
		}
		switch {
		case r.ID == "":
			c.add(f.Name, r.Line, "REQ001", "a requirement needs an id:")
			continue
		case !Valid(r.ID):
			hint := ""
			if m := meant(r.ID); m != "" {
				hint = fmt.Sprintf(" (did you mean %s?)", m)
			}
			c.add(f.Name, at("id"), "REQ001", "requirement %s: an ID is R<n> or R<n>.<m>, numbered from 1 with no leading zero%s", r.ID, hint)
			continue
		}
		if first, dup := seen[r.ID]; dup {
			c.add(f.Name, at("id"), "REQ001", "requirement %s is given twice (first at line %d): an ID is never reused, so give this one a new number", r.ID, first)
			continue
		}
		seen[r.ID] = r.Line
		if !r.Live() {
			var extra []string
			for _, k := range reqKeys {
				if _, ok := r.given[k]; ok && k != "id" && k != "dropped" {
					extra = append(extra, k)
				}
			}
			if len(extra) > 0 {
				c.add(f.Name, r.Line, "REQ001", "requirement %s is dropped, so it has only id: and dropped: (remove %s)", r.ID, strings.Join(extra, ", "))
			}
			if p := Parent(r.ID); p != "" && f.Find(p) == nil {
				c.add(f.Name, at("id"), "REQ001", "requirement %s needs its parent %s in the file (the parent is its heading)", r.ID, p)
			}
			continue
		}
		if p := Parent(r.ID); p != "" {
			switch pr := f.Find(p); {
			case pr == nil:
				c.add(f.Name, at("id"), "REQ001", "requirement %s needs its parent %s in the file (the parent is its heading)", r.ID, p)
			case !pr.Live():
				c.add(f.Name, at("id"), "REQ001", "requirement %s is under %s, which is dropped: drop %s too, or give it a number of its own", r.ID, p, r.ID)
			}
		}
		if r.Text == "" {
			c.add(f.Name, r.Line, "REQ001", "requirement %s needs text: (what is required, as the narrative says it)", r.ID)
		}
		if r.Kind != "" && !contains(Kinds, r.Kind) {
			c.add(f.Name, at("kind"), "REQ001", "requirement %s: kind %q is not one of %s%s", r.ID, r.Kind, strings.Join(Kinds, ", "), nearest(r.Kind, Kinds))
		}
		_, gaveVerify := r.given["verify"]
		switch {
		case gaveVerify && r.Verify != Test && r.Verify != FAT:
			c.add(f.Name, at("verify"), "REQ001", "requirement %s: verify is test or fat, not %q", r.ID, r.Verify)
		case gaveVerify && !f.Leaf(r):
			c.add(f.Name, at("verify"), "REQ001", "requirement %s has children, so it takes no verify: (each child is verified on its own)", r.ID)
		case r.Verify == FAT && r.How == "":
			c.add(f.Name, at("verify"), "REQ001", "requirement %s is verify: fat, so it needs how: (the FAT step that checks it)", r.ID)
		case r.How != "" && r.Verify != FAT:
			c.add(f.Name, at("how"), "REQ001", "requirement %s: how: is the FAT step of a verify: fat requirement; give verify: fat or remove how:", r.ID)
		}
	}
}

// refs holds equipment:, area:, tags: and alarms: to the project
// (REQ002, REQ003).
func (c *checker) refs() {
	f, env := c.f, c.env
	for _, r := range f.Reqs {
		if !r.Live() || r.ID == "" {
			continue
		}
		at := func(k string) int {
			if l := r.given[k]; l > 0 {
				return l
			}
			return r.Line
		}
		for _, s := range []struct {
			key   string
			names []string
			known []string
			what  string
		}{{"equipment", r.Equipment, env.Equipment, "equipment"}, {"area", r.Area, env.Areas, "area"}} {
			if len(s.names) == 0 {
				continue
			}
			if !env.Plant {
				c.add(f.Name, at(s.key), "REQ002", "requirement %s: %s: names the plant, and the manifest names no plant: (name plant.yaml, or leave %s: out)", r.ID, s.key, s.key)
				continue
			}
			for _, n := range s.names {
				if !foldContains(s.known, n) {
					c.add(f.Name, at(s.key), "REQ002", "requirement %s: %s %s is not a plant.yaml %s id%s", r.ID, s.key, n, s.what, nearest(n, s.known))
				}
			}
		}
		for _, t := range r.Tags {
			if env.Tag == nil {
				break
			}
			if why := env.Tag(t); why != "" {
				c.add(f.Name, at("tags"), "REQ003", "requirement %s: tag %s %s", r.ID, t, why)
			}
		}
		for _, a := range r.Alarms {
			if !foldContains(env.Alarms, a) {
				c.add(f.Name, at("alarms"), "REQ003", "requirement %s: alarm %s is not an alarm the project defines (alarms: defs, alarm files and rules)%s", r.ID, a, nearest(a, env.Alarms))
			}
		}
		if r.Unverified {
			c.warn(r.Allow["REQ006"], env.Disabled["REQ006"], f.Name, at("unverified"), "REQ006", "requirement %s is marked unverified: check it against its source, then remove unverified:", r.ID)
		}
	}
}

// citations holds each test's leading IDs to the file (REQ004, REQ007) and
// returns, for each requirement, the tests that cite it.
func (c *checker) citations() map[string][]TestRef {
	f := c.f
	cites := map[string][]TestRef{}
	for _, t := range c.env.Tests {
		for _, w := range NearMisses(t.Name) {
			if m := meant(w); m != "" {
				c.add(t.File, t.Line, "REQ007", "test %q: %q is not cited as a requirement: write it as %s, followed by a space", t.Name, w, m)
			} else {
				c.add(t.File, t.Line, "REQ007", "test %q: %q is not cited as a requirement: an ID is R<n> or R<n>.<m>, numbered from 1 with no leading zero", t.Name, w)
			}
		}
		for _, id := range Cited(t.Name) {
			r := f.Find(id)
			switch {
			case r == nil:
				c.add(t.File, t.Line, "REQ004", "test %q cites %s, which %s does not have (if the name only starts like an ID, rename the test)", t.Name, id, f.Name)
			case !r.Live():
				c.add(t.File, t.Line, "REQ004", "test %q cites %s, which was dropped (%s)", t.Name, id, r.Dropped)
			case !f.Leaf(r):
				var kids []string
				for _, k := range f.Children(id) {
					kids = append(kids, k.ID)
				}
				c.add(t.File, t.Line, "REQ004", "test %q cites %s, which has children: cite %s", t.Name, id, orList(kids))
			default:
				cites[id] = append(cites[id], t)
			}
		}
	}
	return cites
}

// coverage reports the suites that did not load (REQ008) and, when every
// suite loaded, each leaf to be verified by test that no test covers
// (REQ005). A skipped test does not cover.
func (c *checker) coverage(cites map[string][]TestRef) {
	for _, b := range c.env.Broken {
		c.add(b.File, 0, "REQ008", "this test file does not load, so which requirements its tests cover is not known and no requirement is reported uncovered: %s", b.Err)
	}
	if len(c.env.Broken) > 0 {
		return
	}
	f := c.f
	for _, r := range f.Reqs {
		if r.ID == "" || !Valid(r.ID) || f.Find(r.ID) != r || !f.Leaf(r) || r.Method() != Test {
			continue
		}
		covered := false
		var skipped []string
		for _, t := range cites[r.ID] {
			if !t.Skipped {
				covered = true
				break
			}
			skipped = append(skipped, fmt.Sprintf("%s:%d", t.File, t.Line))
		}
		switch {
		case covered:
		case len(skipped) > 0:
			c.warn(r.Allow["REQ005"], false, f.Name, r.Line, "REQ005", "requirement %s%s is not covered: only skipped tests cite it (%s)", r.ID, titled(r), strings.Join(skipped, ", "))
		default:
			c.warn(r.Allow["REQ005"], false, f.Name, r.Line, "REQ005", "requirement %s%s is not covered: no test's name starts with %s", r.ID, titled(r), r.ID)
		}
	}
}

func titled(r *Req) string {
	if r.Title == "" {
		return ""
	}
	return " (" + r.Title + ")"
}

func orList(s []string) string {
	switch len(s) {
	case 0:
		return ""
	case 1:
		return s[0]
	}
	return strings.Join(s[:len(s)-1], ", ") + " or " + s[len(s)-1]
}

func foldContains(s []string, v string) bool {
	for _, x := range s {
		if strings.EqualFold(x, v) {
			return true
		}
	}
	return false
}
