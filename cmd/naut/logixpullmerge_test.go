package main

import (
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
	"github.com/joyautomation/nautilus/logix/importer"
)

// A program as somebody writes one: names, notes, a layout of its own.
const handLadder = `PROGRAM Fill
VAR
    Step : DINT;     // where the fill is
    d    : TON;
    Done : BOOL;
END_VAR
LD
  // ==== Speed ====

  // Set once, at the start.
  RUNG speed
    Start   { Speed := 5 }

  RUNG count (* Count each start *) +Start { Count := Count + 1 }

  RUNG wait (* Wait for the fill *)
    Start
      d:TON(PT := T#2S)
      ( Done )

  RUNG step (* Next step *)
    Done { Step := 1 }
END_LD
END_PROGRAM
`

const (
	speedRung = "XIC(Start)MOVE(5,Speed)"
	countRung = "XIC(Start)ONS(rt_count_Start)ADD(Count,1,Count)"
	stepRung  = "XIC(Done)MOVE(1,Step)"
)

// l5xRung is a rung as Studio 5000 exports one.
func l5xRung(comment, text string) string {
	if comment != "" {
		comment = "<Comment>\n<![CDATA[" + comment + "]]>\n</Comment>\n"
	}
	return `<Rung Number="0" Type="N">` + "\n" + comment + "<Text>\n<![CDATA[" + text + ";]]>\n</Text>\n</Rung>\n"
}

// renumbered gives the rungs their numbers, as Studio does.
func renumbered(doc string) string {
	n := -1
	return regexp.MustCompile(`<Rung Number="\d+"`).ReplaceAllStringFunc(doc, func(string) string {
		n++
		return fmt.Sprintf(`<Rung Number="%d"`, n)
	})
}

// rungOf is the whole element of the rung holding text.
func rungOf(t *testing.T, doc, text string) string {
	t.Helper()
	at := strings.Index(doc, text)
	if at < 0 || strings.Count(doc, text) != 1 {
		t.Fatalf("%q is in the build %d times:\n%s", text, strings.Count(doc, text), doc[max(0, strings.Index(doc, "<RLLContent>")):])
	}
	from, to := strings.LastIndex(doc[:at], "<Rung "), at+strings.Index(doc[at:], "</Rung>")+len("</Rung>\n")
	return doc[from:to]
}

// What Studio changed goes into the hand-written file rung by rung: every
// other byte stays, the next pull has nothing to do, and a deploy sends
// nothing.
func TestLogixPullMergesIntoAHandWrittenFile(t *testing.T) {
	for _, c := range []struct {
		name   string
		studio func(t *testing.T, doc string) string
		old    string // of handLadder, and what it becomes
		new    string
		more   [2]string
		says   string
		// left: a tag nothing uses any more stays on the controller, and an
		// online edit wants a download for it.
		left bool
	}{
		{name: "a rung's logic", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, stepRung, "XIC(Done)MOVE(2,Step)", 1)
		},
			old: "    Done { Step := 1 }\n", new: "    Done { Step := 2 }\n", says: "rung step takes"},
		{name: "a rung under a note", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, speedRung, "XIO(Start)MOVE(5,Speed)", 1)
		},
			old: "    Start   { Speed := 5 }\n", new: "    /Start { Speed := 5 }\n", says: "rung speed takes"},
		{name: "a rung with an edge", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, countRung, strings.Replace(countRung, "Count,1,", "Count,2,", 1), 1)
		},
			old: "RUNG count (* Count each start *) +Start { Count := Count + 1 }\n", new: "RUNG count (* Count each start *)\n    +Start { Count := Count + 2 }\n"},
		{name: "a preset", studio: tuned, old: "    Start\n      d:TON(PT := T#2S)\n      ( Done )\n", new: "    Start d:TON(PT := T#7S) ( Done )\n", says: "rung wait takes"},
		{name: "a comment", studio: func(t *testing.T, doc string) string { return strings.Replace(doc, "Next step", "Said in Studio", 1) },
			old: "RUNG step (* Next step *)", new: "RUNG step (* Said in Studio *)"},
		{name: "a comment that is a note here", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, "Set once, at the start.", "Said in Studio", 1)
		},
			old: "  // Set once, at the start.\n  RUNG speed\n    Start   {", new: "  RUNG speed (* Said in Studio *)\n    Start {"},
		{name: "a comment with an edge", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, "Count each start", "Starts today", 1)
		},
			old: "RUNG count (* Count each start *) +Start {", new: "RUNG count (* Starts today *)\n    +Start {"},
		{name: "a rung between", studio: func(t *testing.T, doc string) string {
			r := rungOf(t, doc, stepRung)
			return strings.Replace(doc, r, l5xRung("Added", "XIO(Start)MOVE(0,Step)")+r, 1)
		},
			old: "  RUNG step (*", new: "  RUNG r3 (* Added *)\n    /Start { Step := 0 }\n\n  RUNG step (*", says: "rung r3 is new"},
		{name: "a rung first", studio: func(t *testing.T, doc string) string {
			r := rungOf(t, doc, speedRung)
			return strings.Replace(doc, r, l5xRung("", "XIO(Start)MOVE(0,Step)")+r, 1)
		},
			old: "  // Set once", new: "  RUNG r0\n    /Start { Step := 0 }\n\n  // Set once"},
		{name: "a rung last", studio: func(t *testing.T, doc string) string {
			r := rungOf(t, doc, stepRung)
			return strings.Replace(doc, r, r+l5xRung("", "XIO(Start)MOVE(0,Step)"), 1)
		},
			old: "    Done { Step := 1 }\n", new: "    Done { Step := 1 }\n\n  RUNG r4\n    /Start { Step := 0 }\n"},
		{name: "a rung gone", studio: func(t *testing.T, doc string) string { return strings.Replace(doc, rungOf(t, doc, speedRung), "", 1) },
			old: "  // Set once, at the start.\n  RUNG speed\n    Start   { Speed := 5 }\n\n", new: "", says: "rung speed is gone", left: true},
		{name: "the last rung gone, another in its place and one more", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, rungOf(t, doc, stepRung), l5xRung("One", "XIO(Start)MOVE(0,Step)")+l5xRung("Two", "XIC(Start)MOVE(3,Step)"), 1)
		},
			old: "\n  RUNG step (* Next step *)\n    Done { Step := 1 }\n", new: "\n\n  RUNG r3 (* One *)\n    /Start { Step := 0 }\n\n  RUNG r4 (* Two *)\n    Start { Step := 3 }\n"},
		{name: "two rungs changed and one new", studio: func(t *testing.T, doc string) string {
			r := rungOf(t, doc, stepRung)
			doc = strings.Replace(doc, r, l5xRung("Added", "XIO(Start)MOVE(0,Step)")+strings.Replace(r, "MOVE(1,", "MOVE(9,", 1), 1)
			return strings.Replace(doc, "MOVE(5,Speed)", "MOVE(6,Speed)", 1)
		},
			old: "  RUNG step (* Next step *)\n    Done { Step := 1 }\n", new: "  RUNG r3 (* Added *)\n    /Start { Step := 0 }\n\n  RUNG step (* Next step *)\n    Done { Step := 9 }\n",
			more: [2]string{"    Start   { Speed := 5 }\n", "    Start { Speed := 6 }\n"}},
		{name: "the rung of a storage bit gone", studio: func(t *testing.T, doc string) string { return strings.Replace(doc, rungOf(t, doc, countRung), "", 1) },
			old: "  RUNG count (* Count each start *) +Start { Count := Count + 1 }\n\n", new: "", says: "has a tag rt_count_Start that this file does not declare", left: true},
		{name: "a rung the import keeps as Logix text", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, countRung, "XIO(Start)ONS(rt_count_Start)ADD(Count,1,Count)", 1)
		},
			old: "RUNG count (* Count each start *) +Start { Count := Count + 1 }\n", new: "RUNG count (* @logix verbatim text: 'XIO(Start)ONS(rt_count_Start)ADD(Count,1,Count);', operands: 'Start, rt_count_Start, Count', comment: 'Count each start', reason: 'self-check: rung 1 comes back as XIC(Start)OSF(ft_count_Start,ft_count_Start_Q)' *)\n",
			more: [2]string{handLadder[strings.Index(handLadder, "    Step :"):strings.Index(handLadder, "LD\n")], "    rt_count_Start : BOOL := TRUE;\n" + handLadder[strings.Index(handLadder, "    Step :"):strings.Index(handLadder, "LD\n")] + "VAR_EXTERNAL\n    Count : DINT;\n    Start : BOOL;\nEND_VAR\n"}, says: "kept as Logix text"},
		{name: "a rung gone and another at the end", studio: func(t *testing.T, doc string) string {
			return strings.Replace(doc, rungOf(t, doc, stepRung), l5xRung("Added", "XIO(Start)MOVE(0,Speed)"), 1)
		},
			old: "\n  RUNG step (* Next step *)\n    Done { Step := 1 }\n", new: "\n\n  RUNG r3 (* Added *)\n    /Start { Speed := 0 }\n", says: "rung step is gone"},
		{name: "a tag of its program", studio: func(t *testing.T, doc string) string {
			i := strings.Index(doc, `<Tag Name="Done"`)
			doc = doc[:i] + strings.Replace(studioTag, "AddedInStudio", "Extra", 1) + doc[i:]
			return strings.Replace(doc, stepRung, "XIC(Done)MOVE(Extra,Step)", 1)
		},
			old: "    Done { Step := 1 }\n", new: "    Done { Step := Extra }\n",
			more: [2]string{"    Step : DINT;     //", "    Extra : DINT := 41;\n    Step : DINT;     //"}, says: "declares Extra"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHandProject(t)
			h.download(handLadder)
			doc := c.studio(t, h.built)
			if doc == h.built {
				t.Fatalf("nothing changed in Studio:\n%s", doc[strings.Index(doc, "<RLLContent>"):])
			}
			h.f.controllerL5X = laterScan(t, renumbered(doc))
			want := handLadder
			for _, r := range [][2]string{{c.old, c.new}, c.more} {
				if r[0] == "" {
					continue
				}
				if strings.Count(want, r[0]) != 1 {
					t.Fatalf("%q is in the program %d times", r[0], strings.Count(want, r[0]))
				}
				want = strings.Replace(want, r[0], r[1], 1)
			}
			p, code := h.pull()
			if code != 0 || p.verdict("Fill.ld") != "TAKEN" || !strings.Contains(p.details("Fill.ld"), c.says) {
				t.Fatalf("exit %d\n%s", code, said(p))
			}
			if got := h.read("Fill.ld"); got != want {
				t.Fatalf("Fill.ld:\n%s\nwant:\n%s", got, want)
			}
			tree := treeOf(t, h.dir)
			if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" || !pullSameTree(tree, treeOf(t, h.dir)) {
				t.Fatalf("the pull after it: exit %d\n%s", code, said(p))
			}
			h.f.seen = nil
			if out, errOut, code := deployOnline(t, h.url, h.dir, "--online"); (code != 0) != c.left || imported(h.f) {
				t.Fatalf("a deploy after it: exit %d, sent %v\n%s%s", code, imported(h.f), out, errOut)
			}
		})
	}
}

// Lines that end in CR LF keep doing so.
func TestLogixPullMergeKeepsLineEnds(t *testing.T) {
	h := newHandProject(t)
	src := strings.ReplaceAll(handLadder, "\n", "\r\n")
	h.download(src)
	h.f.controllerL5X = strings.Replace(h.built, stepRung, "XIC(Done)MOVE(2,Step)", 1)
	if p, code := h.pull(); code != 0 || h.read("Fill.ld") != strings.Replace(src, "Step := 1", "Step := 2", 1) {
		t.Fatalf("exit %d\n%s\n%q", code, said(p), h.read("Fill.ld"))
	}
}

// What cannot be put in stops the pull, says why, and writes nothing; --take
// still takes the file whole.
func TestLogixPullMergeStops(t *testing.T) {
	for _, c := range []struct {
		name, src, why string
		studio         func(t *testing.T, doc string) string
	}{
		{"a setting in the comment that changed", strings.Replace(handLadder, "Count each start", "Count each start @logix edge-rung begin", 1), "would be lost",
			func(t *testing.T, doc string) string {
				return strings.Replace(doc, "Count each start", "Starts today", 1)
			}},
		{"a comment inside the rung that changed", strings.Replace(handLadder, "Step := 1 }", "Step := 1 (* the pump *) }", 1), "the comment inside it here would be lost: (* the pump *)",
			func(t *testing.T, doc string) string {
				return strings.Replace(doc, stepRung, "XIC(Done)MOVE(2,Step)", 1)
			}},
		{"a tag of its program of another type", handLadder, "still does not compare the same",
			func(t *testing.T, doc string) string {
				doc = strings.Replace(doc, stepRung, "XIC(Done)MOVE(2,Step)", 1)
				i := strings.Index(doc, `<Tag Name="Step"`)
				j := i + strings.Index(doc[i:], "</Tag>")
				return doc[:i] + strings.ReplaceAll(doc[i:j], `"DINT"`, `"INT"`) + doc[j:]
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHandProject(t)
			h.download(c.src)
			h.f.controllerL5X = c.studio(t, h.built)
			if h.f.controllerL5X == h.built {
				t.Fatal("nothing changed in Studio")
			}
			tree := treeOf(t, h.dir)
			p, code := h.pull()
			if code != exitPullStopped || p.verdict("Fill.ld") != "STOPPED" || !strings.Contains(p.details("Fill.ld"), c.why) || !strings.Contains(p.details("Fill.ld"), "--take Fill.ld") || !pullSameTree(tree, treeOf(t, h.dir)) {
				t.Fatalf("exit %d\n%s\n%s", code, said(p), h.read("Fill.ld"))
			}
			if p, code := h.pull("--take", "Fill.ld"); code != 0 || p.verdict("Fill.ld") != "TAKEN" || strings.Contains(h.read("Fill.ld"), "RUNG speed") {
				t.Fatalf("--take: exit %d\n%s", code, said(p))
			}
		})
	}
}

// A tag of the program changed in Studio, its rungs as they were: no pull
// says both sides hold it.
func TestLogixPullProgramTagChanged(t *testing.T) {
	h := newHandProject(t)
	h.download(handLadder)
	i := strings.Index(h.built, `<Tag Name="Step"`)
	j := i + strings.Index(h.built[i:], "</Tag>")
	for _, ty := range []string{"INT", "LINT"} {
		h.f.controllerL5X = h.built[:i] + strings.ReplaceAll(h.built[i:j], `"DINT"`, `"`+ty+`"`) + h.built[j:]
		if p, code := h.pull(); code != exitPullStopped || p.verdict("Fill.ld") != "STOPPED" {
			t.Fatalf("%s: exit %d\n%s", ty, code, said(p))
		}
	}
}

// addTag puts studioTag, of type ty, into program Fill.
func addTag(t *testing.T, doc, ty string) string {
	t.Helper()
	i := strings.Index(doc, `<Tag Name="Step"`)
	if i < 0 {
		t.Fatal("no tag Step in the build")
	}
	return doc[:i] + strings.ReplaceAll(studioTag, "DINT", ty) + doc[i:]
}

// A tag added to the program in Studio. One nautilus cannot write stops the
// pull, named, until a deploy notes it; any that is known is said by every
// pull after.
func TestLogixPullProgramTagAdded(t *testing.T) {
	h := newHandProject(t)
	h.download(handLadder)
	built := h.built
	h.f.controllerL5X = addTag(t, built, "LINT")
	tree := treeOf(t, h.dir)
	for range 2 {
		p, code := h.pull()
		if code != exitPullStopped || p.verdict("Fill.ld") != "STOPPED" || !strings.Contains(p.details("Fill.ld"), "AddedInStudio") || !strings.Contains(p.details("Fill.ld"), "LINT") || !pullSameTree(tree, treeOf(t, h.dir)) {
			t.Fatalf("exit %d\n%s", code, said(p))
		}
	}
	// It does not hide behind a rung that changed too.
	h.f.controllerL5X = strings.Replace(h.f.controllerL5X, stepRung, "XIC(Done)MOVE(2,Step)", 1)
	if p, code := h.pull(); code != exitPullStopped || !strings.Contains(p.details("Fill.ld"), "AddedInStudio") || !strings.Contains(p.details("Fill.ld"), "file whole with --take") {
		t.Fatalf("with a rung: exit %d\n%s", code, said(p))
	}
	whole := *h
	whole.dir = t.TempDir()
	if err := os.CopyFS(whole.dir, os.DirFS(h.dir)); err != nil {
		t.Fatal(err)
	}
	if p, code := whole.pull("--take", "Fill.ld"); code != 0 || p.verdict("Fill.ld") != "TAKEN" || !strings.Contains(p.details("Fill.ld"), "AddedInStudio") || !strings.Contains(whole.read("Fill.ld"), "Step := 2") {
		t.Fatalf("with a rung, --take: exit %d\n%s", code, said(p))
	}
	h.f.controllerL5X = addTag(t, built, "LINT")
	// --take is a way out: the file is as it was, and the tag stays in sight.
	taken := *h
	taken.dir = t.TempDir()
	if err := os.CopyFS(taken.dir, os.DirFS(h.dir)); err != nil {
		t.Fatal(err)
	}
	for i, args := range [][]string{{"--take", "Fill.ld"}, nil, nil} {
		if p, code := taken.pull(args...); code != 0 || p.verdict("Fill.ld") != "SAME" || !strings.Contains(p.details("Fill.ld"), "AddedInStudio") || taken.read("Fill.ld") != handLadder {
			t.Fatalf("pull %d, %v: exit %d\n%s", i, args, code, said(p))
		}
	}
	newDeployRecord(h.dir).settle(&deploy.Report{Same: true, Held: []byte(h.f.controllerL5X)}, nil)
	for range 2 {
		if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" || !strings.Contains(p.details("Fill.ld"), "AddedInStudio") {
			t.Fatalf("after the deploy: exit %d\n%s", code, said(p))
		}
	}
	// One the project could declare is no reason to stop.
	h = newHandProject(t)
	h.download(handLadder)
	h.f.controllerL5X = addTag(t, h.built, "DINT")
	for range 3 {
		if p, code := h.pull(); code != 0 || p.verdict("Fill.ld") != "SAME" || !strings.Contains(p.details("Fill.ld"), "AddedInStudio") {
			t.Fatalf("a DINT: exit %d\n%s", code, said(p))
		}
	}
}

// A routine the import does not carry whole is not merged.
func TestLogixPullMergesNoPartOfARoutine(t *testing.T) {
	p := &importer.Project{Files: map[string][]byte{"Fill.ld": nil}, RoutineResults: []importer.RoutineResult{{Program: "Fill", Routine: "Main", File: "Fill.ld"}}}
	if _, _, err := mergePulledFile(t.TempDir(), "Fill.ld", p, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "does not carry all") {
		t.Fatalf("got %v", err)
	}
}

// Rungs are paired in order, as many as can be.
func TestPairRungs(t *testing.T) {
	rungs := func(keys string) (out []ladderRung) {
		for _, k := range keys {
			out = append(out, ladderRung{key: string(k)})
		}
		return out
	}
	for _, c := range []struct {
		a, b string
		n    int
	}{{"", "", 0}, {"abc", "", 0}, {"abc", "abc", 3}, {"abc", "bca", 2}, {"aabb", "ab", 2}, {"xaybz", "ab", 2}, {"ab", "xaybz", 2}} {
		a, b := rungs(c.a), rungs(c.b)
		got := pairRungs(a, b, func(x, y ladderRung) bool { return x.key == y.key })
		if len(got) != c.n {
			t.Errorf("%q and %q: %d pairs, want %d", c.a, c.b, len(got), c.n)
		}
		last := [2]int{-1, -1}
		for _, p := range got {
			if p[0] <= last[0] || p[1] <= last[1] || a[p[0]].key != b[p[1]].key {
				t.Errorf("%q and %q: pairs %v", c.a, c.b, got)
			}
			last = p
		}
	}
}
