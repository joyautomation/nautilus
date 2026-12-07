package main

import (
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/internal/docs"
	"github.com/joyautomation/nautilus/internal/project"
)

// rawStep and rawTest read a suite file a second time as plain data, to word
// each step for the FAT procedure: the loaded acceptance.Test has parsed
// matchers that cannot be printed back. Unknown keys are ignored here, since
// acceptance.LoadSuite has already held the file to its strict shape.
type rawStep struct {
	Given    map[string]any `yaml:"given"`
	Scans    any            `yaml:"scans"`
	Advance  any            `yaml:"advance"`
	Until    any            `yaml:"until"`
	Hold     any            `yaml:"hold"`
	Expect   any            `yaml:"expect"`
	Always   any            `yaml:"always"`
	Alarms   any            `yaml:"alarms"`
	Ack      any            `yaml:"ack"`
	Shelve   any            `yaml:"shelve"`
	Unshelve any            `yaml:"unshelve"`
	Force    map[string]any `yaml:"force"`
	Unforce  any            `yaml:"unforce"`

	Substitute     any            `yaml:"substitute"`
	Restore        any            `yaml:"restore"`
	AckSubstitutes any            `yaml:"ack-substitutes"`
	Plant          map[string]any `yaml:"plant"`

	// A step that is a group of steps, repeated as a whole; on a test,
	// its steps.
	Repeat *int      `yaml:"repeat"`
	Steps  []rawStep `yaml:"steps"`
}

type rawTest struct {
	Name    string `yaml:"name"`
	rawStep `yaml:",inline"`
}

type rawSuite struct {
	Tests []rawTest `yaml:"tests"`
}

// docsTests loads every suite of the project as FAT procedures. A suite that
// does not load is an error: a procedure missing its tests would read as
// requirements nothing checks.
func docsTests(fsys fs.FS, today time.Time) ([]docs.Test, error) {
	paths, err := acceptance.DiscoverSuites(fsys)
	if err != nil {
		return nil, err
	}
	var out []docs.Test
	for _, path := range paths {
		s, err := acceptance.LoadSuite(fsys, path)
		if err != nil {
			return nil, fmt.Errorf("%s does not load (naut check says why): %w", path, err)
		}
		raw, err := fs.ReadFile(fsys, path)
		if err != nil {
			return nil, err
		}
		var rs rawSuite
		if err := yaml.Unmarshal(raw, &rs); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		for i, t := range s.Tests {
			dt := docs.Test{Name: t.Name, File: path, Skipped: s.Skipped(t, today)}
			// A step sheet under the wrong test would tell a witness the
			// wrong thing, so the two reads must agree test by test.
			if err := linesUp(path, i, t.Name, len(s.Tests), rs.Tests); err != nil {
				return nil, err
			}
			dt.Steps = wordSteps(rs.Tests[i].rawStep)
			out = append(out, dt)
		}
	}
	return out, nil
}

// linesUp holds the loaded test i to the raw read of the same file: the same
// count, the same name at the same place.
func linesUp(path string, i int, name string, n int, raw []rawTest) error {
	if len(raw) != n || raw[i].Name != name {
		return fmt.Errorf("%s: test %d (%q) does not line up with the file read as data: the FAT steps would land under the wrong test", path, i+1, name)
	}
	return nil
}

// wordSteps turns a test (or a group) into steps. Its own given:/time/
// expect: (the one-step shorthand) comes first, then its steps in order. A
// repeated group is announced, then its steps follow once.
func wordSteps(t rawStep) []docs.Step {
	var out []docs.Step
	if s, ok := wordStep(t); ok {
		out = append(out, s)
	}
	for _, c := range t.Steps {
		if len(c.Steps) == 0 {
			w, _ := wordStep(c)
			if c.Repeat != nil {
				w.Do = append(w.Do, fmt.Sprintf("repeat this step %d times", *c.Repeat))
			}
			out = append(out, w)
			continue
		}
		kids := wordSteps(c)
		if c.Repeat != nil {
			out = append(out, docs.Step{Do: []string{fmt.Sprintf("repeat the next %d steps %d times", len(kids), *c.Repeat)}})
		}
		out = append(out, kids...)
	}
	return out
}

func wordStep(s rawStep) (docs.Step, bool) {
	var w docs.Step
	for _, k := range docKeys(s.Given) {
		w.Do = append(w.Do, fmt.Sprintf("set %s to %s", k, valueText(s.Given[k])))
	}
	for _, k := range docKeys(s.Force) {
		w.Do = append(w.Do, fmt.Sprintf("force %s to %s", k, valueText(s.Force[k])))
	}
	if s.Unforce != nil {
		w.Do = append(w.Do, "release forced: "+valueText(s.Unforce))
	}
	for _, op := range []struct {
		verb string
		v    any
	}{{"acknowledge", s.Ack}, {"shelve", s.Shelve}, {"unshelve", s.Unshelve}} {
		if op.v != nil {
			w.Do = append(w.Do, op.verb+" "+valueText(op.v))
		}
	}
	for _, k := range docKeys(s.Plant) {
		w.Do = append(w.Do, fmt.Sprintf("set plant value %s to %s", k, valueText(s.Plant[k])))
	}
	if s.Substitute != nil {
		w.Do = append(w.Do, "substitute "+valueText(s.Substitute))
	}
	if s.Restore != nil {
		w.Do = append(w.Do, "restore substituted: "+valueText(s.Restore))
	}
	if s.AckSubstitutes != nil {
		w.Do = append(w.Do, "acknowledge substitutes: "+valueText(s.AckSubstitutes))
	}
	switch {
	case s.Advance != nil:
		w.Do = append(w.Do, "wait "+valueText(s.Advance))
	case s.Until != nil:
		d := "wait up to " + valueText(s.Until) + " for the expected result"
		if s.Hold != nil {
			d += ", which must then hold for " + valueText(s.Hold)
		}
		w.Do = append(w.Do, d)
	case s.Scans != nil:
		w.Do = append(w.Do, "run "+valueText(s.Scans)+" scans")
	}
	w.Expect = append(w.Expect, expectText("", s.Expect)...)
	w.Expect = append(w.Expect, expectText("throughout: ", s.Always)...)
	if s.Alarms != nil {
		w.Expect = append(w.Expect, "alarms "+valueText(s.Alarms))
	}
	if s.Repeat != nil && len(s.Steps) == 0 && len(w.Do)+len(w.Expect) == 0 {
		w.Do = append(w.Do, fmt.Sprintf("repeat %d times", *s.Repeat))
	}
	return w, len(w.Do)+len(w.Expect) > 0
}

// expectText words an expect: a mapping is one tag matcher per key, a string
// is an ST expression that must be true.
func expectText(prefix string, v any) []string {
	switch e := v.(type) {
	case nil:
		return nil
	case map[string]any:
		var out []string
		for _, k := range docKeys(e) {
			out = append(out, fmt.Sprintf("%s%s is %s", prefix, k, valueText(e[k])))
		}
		return out
	default:
		return []string{fmt.Sprintf("%s%s holds", prefix, valueText(v))}
	}
}

// valueText prints a YAML value on one line: a mapping as {k: v, ...} with
// its keys sorted, so a matcher like {near: 72, tol: 0.5} reads as written.
func valueText(v any) string {
	switch x := v.(type) {
	case map[string]any:
		var parts []string
		for _, k := range docKeys(x) {
			parts = append(parts, k+": "+valueText(x[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		var parts []string
		for _, e := range x {
			parts = append(parts, valueText(e))
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		return fmt.Sprint(v)
	}
}

func docKeys(m map[string]any) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

// docsCheckout is the project's I/O checkout sheet as FAT points.
func docsCheckout(m *project.Manifest) (title string, pts []docs.Point) {
	sh := m.CheckoutSheet()
	if sh == nil {
		return "", nil
	}
	for _, p := range sh.Points {
		pts = append(pts, docs.Point{ID: p.ID, Tag: p.Tag, Device: p.Device, Address: p.Address, Kind: p.Kind, Expect: p.Expect, Method: p.Method, Desc: p.Desc})
	}
	return sh.Title, pts
}
