package importer

import (
	"fmt"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
	"github.com/joyautomation/nautilus/logix/writer"
)

// withComments gives the rungs of an export their comments (by number).
func withComments(doc []byte, comments map[int]string) []byte {
	s := string(doc)
	for n, c := range comments {
		old := fmt.Sprintf("<Rung Number=\"%d\" Type=\"N\">\n<Text>", n)
		if !strings.Contains(s, old) {
			panic("no rung " + old)
		}
		s = strings.Replace(s, old, fmt.Sprintf("<Rung Number=\"%d\" Type=\"N\">\n<Comment><![CDATA[%s]]></Comment>\n<Text>", n, c), 1)
	}
	return []byte(s)
}

// localTag moves a controller tag of an export into its program's tags.
func localTag(doc []byte, name string) []byte {
	s := string(doc)
	i := strings.Index(s, fmt.Sprintf("<Tag Name=%q ", name))
	j := strings.Index(s[i:], "</Tag>\n") + len("</Tag>\n")
	tag := s[i : i+j]
	s = s[:i] + s[i+j:]
	return []byte(strings.Replace(s, "<Tags/>", "<Tags>\n"+tag+"</Tags>", 1))
}

// writeBack writes the import and returns the written file's rungs and tags.
func writeMiniBack(t *testing.T, p *Project) *l5x.File {
	t.Helper()
	doc, diags, err := writer.Write(string(p.Files["Main.ld"]), writer.Options{Controller: "Mini", Libs: libsOf(p)})
	if err != nil || len(diags) > 0 {
		t.Fatalf("write-back: %v %v\n%s", err, diags, p.Files["Main.ld"])
	}
	f, err := l5x.Parse(doc)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// MOVE(n,t.PRE) ahead of TON(t): n is a TIME only where it is a tag of the
// program (a controller tag keeps its DINT, which `naut check` holds the
// TIME declaration to; an Add-On Instruction has no TIME to write). Where
// it is not, the call runs on TO_TIME of the DINT, and the rungs come back
// as they were.
func TestMovePreVariableIsATimeOnlyForAProgramTag(t *testing.T) {
	rungs := []string{"MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);"}
	tags := []string{"a:BOOL", "n:DINT", "t:TIMER=0"}
	for _, c := range []struct {
		name string
		doc  []byte
		file string
		time bool // n is declared a TIME
	}{
		{"a program's own tag", localTag(miniL5X(tags, rungs...), "n"), "Main.ld", true},
		{"a controller tag", miniL5X(tags, rungs...), "Main.ld", false},
		{"an Add-On Instruction's local", []byte(strings.ReplaceAll(string(pulseAOI(rungs...)), `Value="1000"`, `Value="0"`)), "lib/Pulser.ld", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, c.doc)
			src := string(p.Files[c.file])
			if got := strings.Contains(src, "n : TIME"); got != c.time {
				t.Errorf("n declared a TIME = %v, want %v\n%s", got, c.time, src)
			}
			want := "t:TON(PT := TO_TIME(n))"
			if c.time {
				want = "t:TON(PT := n)"
			}
			if !strings.Contains(src, want) || strings.Contains(src, "not imported") {
				t.Errorf("want %s\n%s", want, src)
			}
			pl := pulsePlaces[0]
			if c.file != "Main.ld" {
				pl = pulsePlaces[1]
			}
			if _, back, _ := pl.back(t, p); strings.Join(back, "\n") != strings.Join(rungs, "\n") {
				t.Errorf("written back as\n%s\nwant\n%s", strings.Join(back, "\n"), strings.Join(rungs, "\n"))
			}
		})
	}
}

// A timer whose own PRE is not zero keeps it: the call takes PT from the
// MOVE's variable, so the call's literal is not there to carry the stored
// value, and the MOVE stays a rung that writes the preset variable the
// stored PRE starts.
func TestMovePreVariableKeepsTheTimersOwnPRE(t *testing.T) {
	rungs := []string{"MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);"}
	p := mustImport(t, localTag(miniL5X([]string{"a:BOOL", "n:DINT", "t:TIMER=1000"}, rungs...), "n"))
	src := string(p.Files["Main.ld"])
	if !strings.Contains(src, "t_PRE : DINT := 1000") || strings.Contains(src, "n : TIME") {
		t.Errorf("want the preset variable to start at 1000\n%s", src)
	}
	f := writeMiniBack(t, p)
	for _, tag := range append(f.Controller.Tags, f.Controller.Programs[0].Tags...) {
		if tag.Name == "t" {
			m, _ := tag.Value.(map[string]any)
			if m["PRE"] != int64(1000) {
				t.Errorf("t.PRE written back as %v, want 1000", m["PRE"])
			}
			return
		}
	}
	t.Error("no tag t written back")
}

// A rung's comment comes back on its own rung: a MOVE onto a preset and a
// continuation that carry one stay rungs of their own, and a RES that folds
// into its call says its comment is not carried.
func TestFoldedRungsKeepTheirComments(t *testing.T) {
	tags := []string{"a:BOOL", "b:BOOL", "x:BOOL", "n:DINT", "k:COUNTER=5", "t:TIMER=0", "t2:TIMER=500"}
	for _, c := range []struct {
		name     string
		rungs    []string
		comments map[int]string
		note     string // the instance of a RES whose comment is lost
	}{
		{"a MOVE onto a preset", []string{"MOVE(n,t.PRE);", "XIC(a)TON(t,?,?);"}, map[int]string{0: "move comment", 1: "timer comment"}, ""},
		{"a literal MOVE onto a preset", []string{"MOVE(500,t.PRE);", "XIC(a)TON(t,?,?);"}, map[int]string{0: "move comment"}, ""},
		{"a continuation", []string{"XIC(a)TOF(t2,?,?);", "XIC(t2.DN)CTU(k,?,?);", "XIC(k.DN)OTE(x);"}, map[int]string{0: "tof", 1: "continuation comment"}, ""},
		{"a RES", []string{"XIC(a)CTU(k,?,?);", "XIC(b)RES(k);"}, map[int]string{0: "count", 1: "reset comment"}, "k"},
		{"a RES ahead of its TON", []string{"XIC(b)RES(t);", "XIC(a)TON(t,?,?);"}, map[int]string{0: "reset comment"}, "t"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p := mustImport(t, withComments(miniL5X(tags, c.rungs...), c.comments))
			noted := false
			for _, n := range p.Notes {
				if n.Reason == "reset-comment" {
					noted = true
					for _, want := range []string{"rung ", "RES of " + c.note + ",", `"reset comment"`} {
						if !strings.Contains(n.Text, want) {
							t.Errorf("the note lacks %q: %s", want, n.Text)
						}
					}
				}
			}
			if noted != (c.note != "") {
				t.Errorf("reset-comment note = %v, want %v\n%s", noted, c.note != "", p.Files["Main.ld"])
			}
			if c.note != "" {
				return
			}
			f := writeMiniBack(t, p)
			var back []string
			for i, rg := range f.Controller.Programs[0].Routines[0].Rungs {
				if strings.TrimSpace(rg.Text) != c.rungs[i] {
					t.Errorf("rung %d written back as %s, want %s", i, rg.Text, c.rungs[i])
				}
				back = append(back, strings.TrimSpace(rg.Comment))
			}
			for i := range c.rungs {
				if back[i] != c.comments[i] {
					t.Errorf("rung %d comment %q, want %q\n%s", i, back[i], c.comments[i], p.Files["Main.ld"])
				}
			}
		})
	}
}
