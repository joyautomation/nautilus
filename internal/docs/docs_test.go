package docs

import (
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/reqs"
)

// A cell holding a pipe or a newline must not break the table row.
func TestCellsAreEscaped(t *testing.T) {
	f := &iolist.File{Signals: []iolist.Signal{{Signal: "A.B", Tag: "T", At: "M.0", Desc: "a | b\nc", Module: -1, Channel: -1}}}
	got := IOList(Project{Name: "p", IOList: f})
	if !strings.Contains(got, `a \| b c`) {
		t.Errorf("pipe/newline not escaped:\n%s", got)
	}
}

// Spares are listed and counted, and a row with no tag of its own takes the
// tag the resolved list gives it.
func TestSparesAndDerivedTags(t *testing.T) {
	f := &iolist.File{Signals: []iolist.Signal{
		{Signal: "P.Run", At: "M.0", Kind: "DI", Module: -1, Channel: -1},
		{At: "M.1", Spare: true, Kind: "DI", Module: -1, Channel: -1},
	}}
	got := IOList(Project{Name: "p", IOList: f, SignalTags: []string{"P_Run", ""}})
	for _, want := range []string{"| P.Run | P_Run |", "| (spare) |", "2 signals, 1 of them spare."} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
}

// A dropped requirement is not in the spec; a child inherits its parent's
// kind and equipment; its tags and alarms are read from their own sources.
func TestSpecRequirements(t *testing.T) {
	rf, probs := reqs.Decode("r.yaml", []byte(`requirements:
  - { id: R1, title: Pumps, kind: sequence, equipment: [P1], text: Parent. }
  - { id: R1.1, title: Start, text: Starts at the level., tags: [Lvl], alarms: [HiAlm] }
  - { id: R2, title: Gone, text: Dropped one., dropped: "not wanted" }
`))
	if len(probs) > 0 {
		t.Fatal(probs)
	}
	got := Spec(Project{Name: "p", Reqs: rf,
		Tags:   []Tag{{Name: "Lvl", Role: "setpoint", Init: 60, Unit: "%"}},
		Alarms: []Alarm{{ID: "HiAlm", Name: "High level", Priority: "High", OnDelay: "5s"}}})
	for _, want := range []string{"### R1 Pumps", "#### R1.1 Start", "Kind: sequence. Equipment: P1.",
		"| Lvl | setpoint | 60 | % |", "| HiAlm | High level | High | 5s |"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "R2") || strings.Contains(got, "Dropped one") {
		t.Errorf("a dropped requirement is rendered:\n%s", got)
	}
}

// Alarms a rule generates are not silently dropped: the spec says how many
// rules there are, with or without listed alarms.
func TestSpecSaysRulesGenerateMoreAlarms(t *testing.T) {
	one := Spec(Project{Name: "p", AlarmRules: 1, Alarms: []Alarm{{ID: "A"}}})
	if !strings.Contains(one, "1 alarm rule generates further alarms that are not listed here.") {
		t.Errorf("no note for one rule:\n%s", one)
	}
	two := Spec(Project{Name: "p", AlarmRules: 2})
	if !strings.Contains(two, "2 alarm rules generate further alarms") {
		t.Errorf("no note for two rules, no listed alarms:\n%s", two)
	}
	if strings.Contains(Spec(Project{Name: "p"}), "not listed here") {
		t.Error("a note with no rules")
	}
}

func fatReqs(t *testing.T) *reqs.File {
	t.Helper()
	rf, probs := reqs.Decode("r.yaml", []byte(`requirements:
  - { id: R1, title: Pumps, text: Parent. }
  - { id: R1.1, title: Start, text: Starts at the level. }
  - { id: R1.2, title: Hand check, text: Looks right., verify: fat, how: "Look at the panel.\nRead the lamp." }
  - { id: R1.3, title: Pointer, text: See R1.1., allow: { REQ005: "through R1.1" } }
  - { id: R2, title: Untested, text: Nobody checks this. }
  - { id: R3, title: Skipped only, text: Only a skipped test. }
`))
	if len(probs) > 0 {
		t.Fatal(probs)
	}
	return rf
}

func TestFATProcedure(t *testing.T) {
	got := FAT(Project{Name: "p", Reqs: fatReqs(t),
		Tests: []Test{
			{Name: "R1.1 starts", Steps: []Step{{Do: []string{"set L to 65"}, Expect: []string{"Run is true"}}}},
			{Name: "R3 later", Skipped: true},
		},
		Checkout:      []Point{{ID: "DI1", Tag: "Lsh", Address: "RIO.DI0", Kind: "DI", Method: "observe", Expect: "closes"}},
		CheckoutTitle: "Site checkout"})
	for _, want := range []string{
		"| R1.1 | Start | test | 1 |",
		"| R1.2 | Hand check | FAT, by hand | 0 |",
		"| R1.3 | Pointer | covered through other requirements | 0 |",
		"| R2 | Untested | NOT COVERED | 0 |",
		"| R3 | Skipped only | NOT COVERED | 0 |",
		"- Look at the panel.\n- Read the lamp.",
		"**NOT COVERED.**",
		`Test "R3 later" is skipped and does not cover this requirement.`,
		"| 1 | set L to 65 | Run is true |  |  |  |",
		"| DI1 | Lsh |  | RIO.DI0 | DI | observe | closes |  |  |  |",
		"| Tested by |  |  |  |", "| Accepted by |  |  |  |",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Parent.") && !strings.Contains(got, "### R1 Pumps") {
		t.Error("a parent is a heading only")
	}
	if strings.Contains(got, "Parent.\n") {
		t.Errorf("a parent's text is printed in the procedure:\n%s", got)
	}
}

func TestFATWithNothing(t *testing.T) {
	got := FAT(Project{Name: "p"})
	if n := strings.Count(got, "None in this project."); n != 2 {
		t.Errorf("want 2 empty sections, got %d:\n%s", n, got)
	}
	if !strings.Contains(got, "## Sign-off") {
		t.Error("no sign-off page")
	}
}

// Every value in a page is project-file text: markup in it prints as text.
func TestHTMLEscapesEveryValue(t *testing.T) {
	const evil = `<script>alert("x")</script>`
	p := Project{Name: evil, Reqs: fatReqs(t),
		IOList:        &iolist.File{Signals: []iolist.Signal{{Signal: "A.B", Tag: evil, At: evil, Desc: evil, Module: -1, Channel: -1}}},
		Tags:          []Tag{{Name: "L", Desc: evil}},
		Tests:         []Test{{Name: "R1.1 " + evil, Steps: []Step{{Do: []string{evil}, Expect: []string{evil}}}}},
		Checkout:      []Point{{ID: evil, Tag: evil}},
		CheckoutTitle: evil}
	for name, f := range map[string]func(Project) (string, error){"io": IOListHTML, "spec": SpecHTML, "fat": FATHTML} {
		got, err := f(p)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got, "<script") {
			t.Errorf("%s: unescaped markup:\n%s", name, got)
		}
		if !strings.Contains(got, "&lt;script&gt;") {
			t.Errorf("%s: the value is not shown as text", name)
		}
	}
}

// The page is for paper: rows keep together, the write-in columns are wide
// and blank, the sign-off starts a page, the running head names document and
// project, and nothing is fetched or run.
func TestHTMLIsPrintReady(t *testing.T) {
	p := Project{Name: "Plant A", Reqs: fatReqs(t),
		Tests:    []Test{{Name: "R1.1 starts", Steps: []Step{{Do: []string{"set L to 65"}, Expect: []string{"Run is true"}}}}},
		Checkout: []Point{{ID: "DI1", Tag: "Lsh"}}}
	got, err := FATHTML(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"tr{break-inside:avoid", "@page{", "@media print{", "h2.page{break-before:page",
		"td.w{height:11mm}", `<div class="runhead"><span>FAT procedure</span><span>Plant A</span></div>`,
		`<td>set L to 65</td><td>Run is true</td><td class="w"></td><td class="w"></td><td class="w"></td>`,
		`<h2 class="page">Sign-off</h2>`, "<td>Tested by</td>", "NOT COVERED",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"<script", "http://", "https://", "@import", "url(", "<link", "<img"} {
		if strings.Contains(got, bad) {
			t.Errorf("page loads or runs something: %q", bad)
		}
	}
	if again, _ := FATHTML(p); again != got {
		t.Error("two renders differ")
	}
}
