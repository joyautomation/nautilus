package reqs

import (
	"reflect"
	"strings"
	"testing"
)

// base is a small file every rule test starts from: two parents, leaves
// under them, a FAT requirement and a dropped one.
const base = `requirements:
  - { id: R1, title: Modes, kind: mode, text: "Each pump's selector decides its mode." }
  - { id: R1.1, title: Off, text: "In Off the pump is stopped.", tags: [RunCmd] }
  - { id: R1.2, title: Hand, text: "In Hand the pump runs." }
  - { id: R2, title: Trips, kind: interlock, area: Station, text: "Low suction stops the pumps." }
  - { id: R2.1, title: Low suction, text: "Low suction for 5 s trips.", alarms: [LowSuction] }
  - { id: R3, title: Beacon, text: "The beacon shows a trip.", verify: fat, how: "Trip it and watch the lamp." }
  - { id: R4, dropped: "Rev C: remote start removed" }
`

func env() Env {
	return Env{
		Plant:     true,
		Equipment: []string{"P101"},
		Areas:     []string{"Station"},
		Tag: func(n string) string {
			if strings.EqualFold(n, "RunCmd") {
				return ""
			}
			return "is not declared"
		},
		Alarms: []string{"LowSuction"},
		Tests: []TestRef{
			{File: "a_test.yaml", Line: 3, Name: "R1.1 off stops the pump"},
			{File: "a_test.yaml", Line: 7, Name: "R1.2 R2.1 hand runs, a trip stops"},
		},
	}
}

func run(t *testing.T, src string, e Env) []Problem {
	t.Helper()
	f, shape := Decode("requirements.yaml", []byte(src))
	if f == nil {
		return shape
	}
	return Check(f, shape, e)
}

func ids(ps []Problem) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.ID)
	}
	return out
}

func count(ps []Problem, id string) int {
	n := 0
	for _, p := range ps {
		if p.ID == id {
			n++
		}
	}
	return n
}

func want(t *testing.T, ps []Problem, id, contains string) {
	t.Helper()
	for _, p := range ps {
		if p.ID == id && strings.Contains(p.Msg, contains) {
			return
		}
	}
	t.Errorf("no %s containing %q in:\n%s", id, contains, dump(ps))
}

func dump(ps []Problem) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.Error() + "\n")
	}
	return b.String()
}

func TestBaseIsClean(t *testing.T) {
	if ps := run(t, base, env()); len(ps) > 0 {
		t.Fatalf("want no problems, got:\n%s", dump(ps))
	}
}

func TestIDGrammar(t *testing.T) {
	for id, ok := range map[string]bool{
		"R1": true, "R12": true, "R3.2": true, "R10.11": true,
		"R0": false, "R01": false, "R1.0": false, "R1.02": false, "R1.2.3": false, "r1": false, "R": false, "R1.": false,
	} {
		if Valid(id) != ok {
			t.Errorf("Valid(%q) = %v, want %v", id, !ok, ok)
		}
	}
	for name, cites := range map[string][]string{
		"R5.2 R9 Auto pumps stay stopped": {"R5.2", "R9"},
		"R3 then R4 later in the name":    {"R3"},
		"untagged":                        nil,
		"R4.1 R4.2, foo":                  {"R4.1"},
		"R4.1: low suction":               nil,
		"R4.1 R4.1 twice":                 {"R4.1"},
	} {
		if got := Cited(name); !reflect.DeepEqual(got, cites) {
			t.Errorf("Cited(%q) = %v, want %v", name, got, cites)
		}
	}
	for name, near := range map[string][]string{
		"R4.1: low suction":    {"R4.1:"},
		"R4.1 R4.2, foo":       {"R4.2,"},
		"r4.1 lower case":      {"r4.1"},
		"R01 leading zero":     {"R01"},
		"R1.2.3 three levels":  {"R1.2.3"},
		"R2-D2 looks like one": {"R2-D2"},
		"R4.1+ symbol":         {"R4.1+"},
		"R4.1 R4.2 clean":      nil,
		"Relay R1 picks up":    nil,
	} {
		if got := NearMisses(name); !reflect.DeepEqual(got, near) {
			t.Errorf("NearMisses(%q) = %v, want %v", name, got, near)
		}
	}
}

// REQ001: the file's own shape.
func TestREQ001(t *testing.T) {
	for _, c := range []struct{ name, src, msg string }{
		{"unknown key", "requirements:\n  - { id: R1, text: x, txet: y }\n", `unknown key "txet" (did you mean text?)`},
		{"bad ID", "requirements:\n  - { id: R01, text: x }\n", "did you mean R1?"},
		{"three levels", "requirements:\n  - { id: R1, text: x }\n  - { id: R1.1, text: x }\n  - { id: R1.1.1, text: x }\n", "an ID is R<n> or R<n>.<m>"},
		{"duplicate", "requirements:\n  - { id: R1, text: x }\n  - { id: R1, text: y }\n", "is given twice"},
		{"no parent", "requirements:\n  - { id: R3.1, text: x }\n", "needs its parent R3"},
		{"dropped, no parent", "requirements:\n  - { id: R3.1, dropped: gone }\n", "needs its parent R3"},
		{"no text", "requirements:\n  - { id: R1 }\n", "needs text:"},
		{"fat without how", "requirements:\n  - { id: R1, text: x, verify: fat }\n", "needs how:"},
		{"how without fat", "requirements:\n  - { id: R1, text: x, how: look }\n", "give verify: fat"},
		{"verify on a parent", "requirements:\n  - { id: R1, text: x, verify: test }\n  - { id: R1.1, text: y }\n", "takes no verify:"},
		{"bad verify", "requirements:\n  - { id: R1, text: x, verify: manual }\n", "verify is test or fat"},
		{"bad kind", "requirements:\n  - { id: R1, text: x, kind: modes }\n", "did you mean mode?"},
		{"dropped with keys", "requirements:\n  - { id: R1, dropped: gone, text: x }\n", "has only id: and dropped:"},
		{"child of dropped", "requirements:\n  - { id: R1, dropped: gone }\n  - { id: R1.1, text: x }\n", "which is dropped"},
		{"allow an error", "requirements:\n  - { id: R1, text: x, allow: { REQ003: because } }\n", "not a warning"},
		{"allow no reason", "requirements:\n  - { id: R1, text: x, allow: { REQ005: } }\n", "needs the reason"},
		{"not YAML", "requirements: [\n", "REQ"},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := env()
			e.Tests = nil
			ps := run(t, c.src, e)
			if c.name == "not YAML" {
				if len(ps) != 1 || ps[0].ID != "REQ001" {
					t.Fatalf("want one REQ001, got:\n%s", dump(ps))
				}
				return
			}
			want(t, ps, "REQ001", c.msg)
		})
	}
	// A key with no value is one problem, not two.
	for src, msg := range map[string]string{
		"requirements:\n  - id: R1\n    text:\n":                             "needs text:",
		"requirements:\n  - { id: R1, text: x }\n  - id: R2\n    dropped:\n": "gives the reason",
	} {
		e := env()
		e.Tests = nil
		ps := run(t, src, e)
		want(t, ps, "REQ001", msg)
		for _, p := range ps {
			if strings.Contains(p.Msg, "is a single value") {
				t.Errorf("%q: a key with no value is reported once, also got %s", src, p.Error())
			}
		}
	}
}

// REQ002: equipment: and area: name the plant.
func TestREQ002(t *testing.T) {
	src := "requirements:\n  - { id: R1, text: x, equipment: [P101, P102], area: Statoin }\n"
	e := env()
	e.Tests = []TestRef{{File: "a_test.yaml", Line: 1, Name: "R1 x"}}
	ps := run(t, src, e)
	want(t, ps, "REQ002", "equipment P102 is not a plant.yaml equipment id")
	want(t, ps, "REQ002", "(did you mean Station?)")
	if got := ids(ps); len(got) != 2 {
		t.Errorf("want exactly the two REQ002, got:\n%s", dump(ps))
	}
	e.Plant = false
	want(t, run(t, src, e), "REQ002", "names no plant:")
	// No plant and no scope: nothing to say.
	if ps := run(t, "requirements:\n  - { id: R1, text: x }\n", Env{Tests: e.Tests}); len(ps) > 0 {
		t.Errorf("a requirement with no plant scope needs no plant, got:\n%s", dump(ps))
	}
}

// REQ003: tags: and alarms: name what the project declares.
func TestREQ003(t *testing.T) {
	src := strings.Replace(base, "tags: [RunCmd]", "tags: [RunCmd, SpeedRef]", 1)
	src = strings.Replace(src, "alarms: [LowSuction]", "alarms: [LowSuctoin]", 1)
	ps := run(t, src, env())
	want(t, ps, "REQ003", "tag SpeedRef is not declared")
	want(t, ps, "REQ003", "alarm LowSuctoin is not an alarm the project defines")
	want(t, ps, "REQ003", "(did you mean LowSuction?)")
}

// REQ004: a test cites a requirement that is not a live leaf.
func TestREQ004(t *testing.T) {
	e := env()
	e.Tests = append(e.Tests,
		TestRef{File: "b_test.yaml", Line: 2, Name: "R7.4 nothing"},
		TestRef{File: "b_test.yaml", Line: 4, Name: "R4 remote start"},
		TestRef{File: "b_test.yaml", Line: 6, Name: "R1 a parent"},
	)
	ps := run(t, base, e)
	want(t, ps, "REQ004", "cites R7.4, which requirements.yaml does not have")
	want(t, ps, "REQ004", "cites R4, which was dropped (Rev C: remote start removed)")
	want(t, ps, "REQ004", "cites R1, which has children: cite R1.1 or R1.2")
	e = env()
	e.Tests = append(e.Tests, TestRef{File: "b_test.yaml", Line: 2, Name: "R7.4 R7.4 twice"})
	if n := count(run(t, base, e), "REQ004"); n != 1 {
		t.Errorf("an ID given twice in one name is one REQ004, got %d", n)
	}
	e = env()
	for _, p := range ps {
		if p.ID == "REQ004" && (p.File != "b_test.yaml" || p.Line == 0) {
			t.Errorf("REQ004 is reported at the test's line, got %s", p.Error())
		}
	}
	// Adding a child to a cited leaf turns its citations into errors.
	src := base + "  - { id: R3.1, text: lamp }\n"
	src = strings.Replace(src, `verify: fat, how: "Trip it and watch the lamp." `, "", 1)
	e = env()
	e.Tests = append(e.Tests, TestRef{File: "b_test.yaml", Line: 8, Name: "R3 beacon"})
	want(t, run(t, src, e), "REQ004", "cites R3, which has children: cite R3.1")
}

// REQ005: a leaf to be verified by test that no test covers. A FAT
// requirement never is; allow: silences it; a skipped test does not cover.
func TestREQ005(t *testing.T) {
	e := env()
	e.Tests = e.Tests[:1] // R1.2 and R2.1 lose their test
	ps := run(t, base, e)
	want(t, ps, "REQ005", "requirement R1.2 (Hand) is not covered: no test's name starts with R1.2")
	want(t, ps, "REQ005", "requirement R2.1")
	for _, p := range ps {
		if p.ID == "REQ005" && (strings.Contains(p.Msg, "R3") || strings.Contains(p.Msg, "R1 ") || strings.Contains(p.Msg, "R2 ")) {
			t.Errorf("only an uncovered leaf to be verified by test is REQ005, got %s", p.Error())
		}
	}

	// R3 as verify: test is REQ005 once nothing cites it.
	asTest := strings.Replace(base, `, verify: fat, how: "Trip it and watch the lamp."`, "", 1)
	want(t, run(t, asTest, env()), "REQ005", "requirement R3 (Beacon) is not covered")

	// allow: silences it, on its row.
	allowed := strings.Replace(base, `{ id: R1.2, title: Hand, text: "In Hand the pump runs." }`,
		`{ id: R1.2, title: Hand, text: "In Hand the pump runs.", allow: { REQ005: "checked through R2" } }`, 1)
	for _, p := range run(t, allowed, e) {
		if p.ID == "REQ005" && strings.Contains(p.Msg, "R1.2") {
			t.Errorf("allow: REQ005 silences it: %s", p.Error())
		}
	}

	// A skipped test does not cover, and the warning says so.
	e = env()
	e.Tests[1].Skipped = true
	want(t, run(t, base, e), "REQ005", "only skipped tests cite it (a_test.yaml:7)")

	// check.disable cannot switch REQ005 off.
	e = env()
	e.Tests = nil
	e.Disabled = map[string]bool{"REQ005": true}
	want(t, run(t, base, e), "REQ005", "R1.1")
}

// REQ006: an unverified requirement, silenced on its row or project-wide.
func TestREQ006(t *testing.T) {
	src := strings.Replace(base, `{ id: R1.2, title: Hand, text: "In Hand the pump runs." }`,
		`{ id: R1.2, title: Hand, text: "In Hand the pump runs.", unverified: true }`, 1)
	want(t, run(t, src, env()), "REQ006", "requirement R1.2 is marked unverified")
	e := env()
	e.Disabled = map[string]bool{"REQ006": true}
	if got := ids(run(t, src, e)); len(got) > 0 {
		t.Errorf("check.disable REQ006 switches it off, got %v", got)
	}
	allowed := strings.Replace(src, "unverified: true", `unverified: true, allow: { REQ006: "read from rev B, rev C pending" }`, 1)
	if got := ids(run(t, allowed, env())); len(got) > 0 {
		t.Errorf("allow: REQ006 silences it, got %v", got)
	}
}

// REQ007: a test name that nearly cites.
func TestREQ007(t *testing.T) {
	e := env()
	e.Tests = append(e.Tests,
		TestRef{File: "c_test.yaml", Line: 2, Name: "R1.1: colon"},
		TestRef{File: "c_test.yaml", Line: 4, Name: "R1.1 R1.2, comma"},
		TestRef{File: "c_test.yaml", Line: 6, Name: "R1.2.3 deep"},
		TestRef{File: "c_test.yaml", Line: 8, Name: "R1.1+ symbol"},
		TestRef{File: "c_test.yaml", Line: 10, Name: "R2-D2 droid"},
	)
	ps := run(t, base, e)
	want(t, ps, "REQ007", `"R1.1:" is not cited as a requirement: write it as R1.1`)
	want(t, ps, "REQ007", `"R1.2," is not cited`)
	want(t, ps, "REQ007", `"R1.2.3" is not cited as a requirement: an ID is R<n> or R<n>.<m>`)
	want(t, ps, "REQ007", `"R1.1+" is not cited as a requirement: write it as R1.1`)
	want(t, ps, "REQ007", `"R2-D2" is not cited as a requirement: an ID is R<n> or R<n>.<m>`)
}

// REQ008: a suite that does not load holds REQ005 back.
func TestREQ008HoldsBackREQ005(t *testing.T) {
	e := env()
	e.Tests = nil // everything is uncovered...
	e.Broken = []BrokenSuite{{File: "broken_test.yaml", Err: "line 3: bad indent"}}
	ps := run(t, base, e)
	want(t, ps, "REQ008", "line 3: bad indent")
	for _, p := range ps {
		if p.ID == "REQ005" {
			t.Errorf("a suite that does not load holds REQ005 back, got %s", p.Error())
		}
	}
}

// Every rule has a fix; the warnings and the disableable set come from
// the one table.
func TestRules(t *testing.T) {
	for _, r := range Rules {
		if r.Fix == "" || r.Rule == "" {
			t.Errorf("%s needs a rule and a fix", r.ID)
		}
	}
	if !reflect.DeepEqual(Warnings, []string{"REQ005", "REQ006"}) {
		t.Errorf("Warnings = %v", Warnings)
	}
	if !reflect.DeepEqual(Disableable, []string{"REQ006"}) {
		t.Errorf("Disableable = %v", Disableable)
	}
}

// Children inherit kind, equipment, area and doc; verify and allow are
// their own. A parent whose children are all dropped is a leaf.
func TestInheritance(t *testing.T) {
	src := `requirements:
  - { id: R1, text: x, kind: interlock, area: Station, doc: "rev B §4", verify: fat, how: look }
  - { id: R1.1, dropped: gone }
  - { id: R2, text: y, kind: mode, area: Station, doc: "rev B §2" }
  - { id: R2.1, text: z, allow: { REQ005: "pointer" } }
  - { id: R2.2, text: w, kind: control }
`
	f, shape := Decode("requirements.yaml", []byte(src))
	if len(shape) > 0 {
		t.Fatal(dump(shape))
	}
	if !f.Leaf(f.Find("R1")) {
		t.Error("R1's only child is dropped, so R1 is a leaf")
	}
	e := f.Effective(f.Find("R2.1"))
	if e.Kind != "mode" || !reflect.DeepEqual(e.Area, []string{"Station"}) || e.Doc != "rev B §2" {
		t.Errorf("R2.1 inherits kind, area and doc, got %+v", e)
	}
	if k := f.Effective(f.Find("R2.2")).Kind; k != "control" {
		t.Errorf("a child's own kind wins, got %s", k)
	}
	if f.Find("R2.2").Allow != nil || f.Find("R2.2").Method() != Test {
		t.Error("allow and verify are not inherited")
	}
	// R1 is a FAT leaf, R2.1 allowed, R2.2 uncovered.
	ps := Check(f, nil, Env{Plant: true, Areas: []string{"Station"}})
	if got := ids(ps); !reflect.DeepEqual(got, []string{"REQ005"}) || !strings.Contains(ps[0].Msg, "R2.2") {
		t.Errorf("want one REQ005 on R2.2, got:\n%s", dump(ps))
	}
}
