package deploy

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/diff"
)

// What refuses a recorded project's download beyond the plan's own
// refusals: each by name.
func TestDownloadRefusals(t *testing.T) {
	ladder := strings.Replace(ontoUp, `<Routine Name="Main" Type="ST">
<STContent>
<Line Number="0">
<![CDATA[A := 1;]]>
</Line>
</STContent>
</Routine>`, `<Routine Name="Main" Type="RLL">
<RLLContent>
<Rung Number="0" Type="%s">
<Text>
<![CDATA[NOP();]]>
</Text>
</Rung>
</RLLContent>
</Routine>`, 1)
	for name, c := range map[string]struct {
		doc  string
		plan OntoPlan
		says string
	}{
		"clean":            {doc: strings.Replace(ladder, "%s", "N", 1)},
		"the plan refuses": {doc: ontoUp, plan: OntoPlan{Refusals: []string{"routine P/X cannot be written"}}, says: "routine P/X cannot be written"},
		"a kept difference": {doc: ontoUp, plan: OntoPlan{Differing: []OntoItem{{"tag P.T", []string{"description differs"}}}},
			says: "tag P.T differs from the project as it did at the import (description differs): a download replaces it"},
		"a pending rung":   {doc: strings.Replace(ladder, "%s", "I", 1), says: "routine P/Main has pending or test edits on the controller"},
		"an edit marker":   {doc: strings.Replace(ontoUp, `<STContent>`, `<STContent OnlineEditType="Original">`, 1), says: "routine P/Main has pending or test edits"},
		"forced":           {doc: strings.Replace(ontoUp, "<Tags/>\n<Programs>", "<Tags>\n<Tag Name=\"F\" TagType=\"Base\" DataType=\"BOOL\">\n<ForceData Format=\"L5K\"/>\n</Tag>\n</Tags>\n<Programs>", 1), says: "holds forced values"},
		"safety":           {doc: strings.Replace(ontoUp, `<Program Name="P"`, `<Program Name="P" Class="Safety"`, 1), says: "is a safety controller"},
		"safety signature": {doc: strings.Replace(ontoUp, "<Tags/>\n<Programs>", "<SafetyInfo SafetySignature=\"0123\"/>\n<Tags/>\n<Programs>", 1), says: "is a safety controller"},
	} {
		t.Run(name, func(t *testing.T) {
			f, err := l5x.Parse([]byte(c.doc))
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Join(downloadRefusals(&c.plan, f, []byte(c.doc)), "\n")
			if c.says == "" && got != "" || !strings.Contains(got, c.says) {
				t.Errorf("refusals:\n%s\nwant %q", got, c.says)
			}
		})
	}
}

// Every value goes back to the upload's, so an old upload refuses the plan:
// by the clock the download reads.
func TestPlanFreshRefusesAnOldUpload(t *testing.T) {
	was := downloadClock
	t.Cleanup(func() { downloadClock = was })
	at := time.Date(2026, 12, 17, 3, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		age    time.Duration
		refuse bool
	}{{time.Minute, false}, {planMaxAge, false}, {planMaxAge + time.Second, true}, {time.Hour, true}} {
		downloadClock = func() time.Time { return at.Add(c.age) }
		err := planFresh(at)
		var re *ProjectDownloadRefusedError
		if got := errors.As(err, &re); got != c.refuse {
			t.Errorf("uploaded %s ago: refused %v (%v)", c.age, got, err)
		} else if got && !strings.Contains(err.Error(), "plan again") {
			t.Errorf("the refusal does not say to plan again: %v", err)
		}
	}
}

// A verified download settles what it sent, and nothing else.
func TestSettleDownload(t *testing.T) {
	after := []byte(ontoSub("A := 2;"))
	sums, err := diff.Fingerprints(after)
	if err != nil {
		t.Fatal(err)
	}
	b := NewBase()
	b.Routines["P/Main"] = BaseRoutine{Controller: "c0", Project: "p0", Sent: &SentRoutine{Controller: "x", Project: "y"}}
	b.Routines["P/Sub"] = BaseRoutine{Controller: "c1", Project: "p1"}
	b.Settings["P.T.PRE"] = "5000"
	b.SentSettings["P.T.PRE"] = "6000"
	b.SentTags = []string{"P.N"}
	b.Had = &BaseNames{}
	p := &OntoPlan{Replace: []OntoItem{{Name: "P/Main"}}, Tags: []OntoItem{{Name: "P.N"}}, ours: map[string]string{"p/main": "p9"}, sent: [][2]string{{"P.T.PRE", "7000"}}}
	p.theirs.routines = map[string]diff.RoutineSum{}
	if err := p.SettleDownload(b, after); err != nil {
		t.Fatal(err)
	}
	if got := b.Routines["P/Main"]; got.Controller != sums["p/main"].Sum || got.Project != "p9" || got.Sent != nil {
		t.Errorf("P/Main = %+v", got)
	}
	if got := b.Routines["P/Sub"]; got.Controller != "c1" || got.Project != "p1" {
		t.Errorf("P/Sub, not sent, changed: %+v", got)
	}
	if b.Settings["P.T.PRE"] != "7000" || len(b.SentSettings) != 0 {
		t.Errorf("settings %v, sent %v", b.Settings, b.SentSettings)
	}
	if len(b.SentTags) != 0 || len(b.Had.Tags) != 1 {
		t.Errorf("sent tags %v, had %v", b.SentTags, b.Had.Tags)
	}
	missing := &OntoPlan{Add: []OntoItem{{Name: "P/Gone"}}}
	if err := missing.SettleDownload(NewBase(), after); err == nil {
		t.Error("a routine the upload lacks was settled")
	}
}

// projectDownloadOf is a recorded project's download of ontoUp with routine
// P/Main changed in the project.
func projectDownloadOf(t *testing.T) (*fakeAgent, Options, ProjectDownload) {
	t.Helper()
	f, c := newFakeAgent(t, []byte(ontoUp))
	f.fbdOverwrite = true
	project := strings.Replace(ontoUp, "A := 1;", "A := 2;", 1)
	base := ontoBase(t, ontoUp, ontoUp)
	o := f.checked(Options{Client: c, Target: Target{Controller: "C", Revision: "38.11"}, Mode: Download, ProgramMode: true, Confirm: "C", ByFlags: ByFlagsAllowed})
	e := ProjectDownload{Plan: func(up []byte, _ *l5x.File) (*OntoPlan, error) {
		in := ontoIn(project, base)
		in.Upload, in.Online = up, true
		return PlanOnto(in)
	}}
	// The plan first, as the command line runs it: its token confirms it.
	po := o
	po.Mode = BuildOnly
	rep, err := RunProjectDownload(context.Background(), po, e)
	if err != nil || rep.Plan == nil || rep.Plan.Token == "" {
		t.Fatalf("the plan: %v", err)
	}
	o.Plan = rep.Plan.Token
	return f, o, e
}

// The age is checked when the plan is confirmed and again right before the
// download, by the clock the download reads.
func TestProjectDownloadRefusesAnOldPlan(t *testing.T) {
	was := downloadClock
	t.Cleanup(func() { downloadClock = was })
	start := time.Now()
	for _, late := range []string{"", "/mode", "/build"} {
		t.Run("late after "+late, func(t *testing.T) {
			f, o, e := projectDownloadOf(t)
			old := late == ""
			downloadClock = func() time.Time {
				if old {
					return start.Add(planMaxAge + time.Minute)
				}
				return start
			}
			if late != "" {
				f.hook = func(r *http.Request) {
					if strings.HasSuffix(r.URL.Path, late) {
						old = true
					}
				}
			} else {
				downloadClock = func() time.Time { return start }
			}
			rep, err := RunProjectDownload(context.Background(), o, e)
			if late == "" {
				if err != nil || !rep.Verified {
					t.Fatalf("a fresh plan: %v", err)
				}
				return
			}
			var re *ProjectDownloadRefusedError
			if !errors.As(err, &re) || !strings.Contains(err.Error(), "plan again") || called(f, "/download") != 0 {
				t.Errorf("err %v, %d download(s)", err, called(f, "/download"))
			}
		})
	}
}

// The token covers what goes, each part on its own: a routine's bytes, the
// tags its partial carries, a new tag's element and the plan's lists. A
// change of any of them between the plan and its confirmation is another
// plan.
func TestDownloadTokenCoversWhatGoes(t *testing.T) {
	part := func(body, tag string) projectPartial {
		return projectPartial{name: "P/Main", program: "P", body: []byte(body),
			doc: []byte(`<RSLogix5000Content><Controller Name="C"><Tags><Tag Name="` + tag + `" TagType="Base" DataType="DINT"/></Tags></Controller></RSLogix5000Content>`)}
	}
	plan := func() *OntoPlan {
		return &OntoPlan{Replace: []OntoItem{{"P/Main", []string{"A := 1 vs A := 2"}}}, tags: map[string][]byte{"p/n": []byte(`<Tag Name="N"/>`)}}
	}
	was := plan().downloadToken([]projectPartial{part("A := 2;", "A")})
	if again := plan().downloadToken([]projectPartial{part("A := 2;", "A")}); again != was {
		t.Fatalf("the same plan has two tokens: %s, %s", was, again)
	}
	other := map[string]string{
		"a routine's bytes": plan().downloadToken([]projectPartial{part("A := 2; ", "A")}),
		"a carried tag":     plan().downloadToken([]projectPartial{part("A := 2;", "B")}),
		"a new tag": func() string {
			p := plan()
			p.tags["p/n"] = []byte(`<Tag Name="N" Radix="Hex"/>`)
			return p.downloadToken([]projectPartial{part("A := 2;", "A")})
		}(),
		"a list": func() string {
			p := plan()
			p.Kept = []OntoItem{{"aoi X", nil}}
			return p.downloadToken([]projectPartial{part("A := 2;", "A")})
		}(),
	}
	for what, tok := range other {
		if tok == was {
			t.Errorf("%s changed and the token did not", what)
		}
	}
}

// What the comparison cannot read and finds no bytes of is NOT CHECKED: the
// plan says so before the typed name, and the verify says so again.
func TestProjectDownloadSaysWhatItCannotCheck(t *testing.T) {
	was := unreadOf
	t.Cleanup(func() { unreadOf = was })
	unreadOf = func([]byte) ([]string, error) { return []string{"routine P/Locked"}, nil }
	f, o, e := projectDownloadOf(t)
	var lines []string
	o.Log = func(format string, a ...any) { lines = append(lines, fmt.Sprintf(format, a...)) }
	rep, err := RunProjectDownload(context.Background(), o, e)
	if err != nil || !rep.Verified || called(f, "/download") != 1 {
		t.Fatalf("err %v", err)
	}
	all := strings.Join(lines, "\n")
	shown, sent := strings.Index(all, "NOT CHECKED: routine P/Locked"), strings.Index(all, "DOWNLOAD CONFIRMED")
	if shown < 0 || sent >= 0 && shown > sent {
		t.Errorf("the plan does not say it before the confirmation:\n%s", all)
	}
	if !strings.Contains(strings.Join(rep.Warnings, "\n"), "verified, but NOT CHECKED: routine P/Locked") {
		t.Errorf("the verify does not say it: %v", rep.Warnings)
	}
}

// Refused at the confirmation, before the copy is made: a plan too old
// there, and a controller in Run without --program-mode, import nothing.
func TestProjectDownloadRefusesBeforeTheCopy(t *testing.T) {
	was := downloadClock
	t.Cleanup(func() { downloadClock = was })
	t.Run("an old plan", func(t *testing.T) {
		f, o, e := projectDownloadOf(t)
		imports := called(f, "/partial-import")
		start, reads := time.Now(), 0
		downloadClock = func() time.Time { // the upload's time, then later
			if reads++; reads == 1 {
				return start
			}
			return start.Add(planMaxAge + time.Minute)
		}
		_, err := RunProjectDownload(context.Background(), o, e)
		var re *ProjectDownloadRefusedError
		if !errors.As(err, &re) || !strings.Contains(err.Error(), "plan again") {
			t.Fatalf("err %v", err)
		}
		if n := called(f, "/partial-import") - imports; n != 0 {
			t.Errorf("%d import(s) after the confirmation refused", n)
		}
	})
	t.Run("Run without --program-mode", func(t *testing.T) {
		downloadClock = time.Now
		f, o, e := projectDownloadOf(t)
		imports := called(f, "/partial-import")
		o.ProgramMode = false
		_, err := RunProjectDownload(context.Background(), o, e)
		var se *StartStateError
		if !errors.As(err, &se) {
			t.Fatalf("err %v", err)
		}
		if n := called(f, "/partial-import") - imports; n != 0 {
			t.Errorf("%d import(s) for a controller in Run", n)
		}
	})
}
