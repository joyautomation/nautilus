package main

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// What naut logix write --onto must not undo, lose or leave unsaid: a
// deletion, a comment or a drawing made on the controller.

// saveUpload writes a document to a file of its own.
func saveUpload(t *testing.T, doc string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(p, []byte(doc), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// tagEl cuts a tag's element out of a document, and its line.
func tagEl(t *testing.T, doc, name string) (rest, el string) {
	t.Helper()
	a := strings.Index(doc, `<Tag Name="`+name+`"`)
	if a < 0 {
		t.Fatalf("no tag %s", name)
	}
	z := a + strings.Index(doc[a:], "</Tag>") + len("</Tag>\n")
	return doc[:a] + doc[z:], doc[a:z]
}

func dropBase(t *testing.T, proj string) {
	t.Helper()
	if err := os.Remove(filepath.Join(proj, deploy.BaseName)); err != nil {
		t.Fatal(err)
	}
}

// changeLogic makes a real change in the FBD routine of the project.
func changeLogic(t *testing.T, proj string) {
	t.Helper()
	editFile(t, filepath.Join(proj, "Line_Logic.fbd"), func(s string) string {
		out := strings.ReplaceAll(s, "Flag", "Lamp")
		if out == s {
			t.Fatalf("no Flag in:\n%s", s)
		}
		return out
	})
}

// A routine the upload lacks: without the base's word that the controller
// never had it, it may have been deleted there, so it is not put back unasked.
func TestLogixWriteOntoDeletedRoutineNeedsItsName(t *testing.T) {
	up := splitUpload(t)
	gone, _ := routineEl(t, []byte(readText(t, up)), "Manual")
	goneUp := saveUpload(t, gone)
	for name, spoil := range map[string]func(t *testing.T, proj string){
		"no base": dropBase,
		"another format": func(t *testing.T, proj string) {
			editProject(t, proj, deploy.BaseName, `"format": "1.1.st2"`, `"format": "0.9"`)
		},
		"its line lost in a merge": func(t *testing.T, proj string) {
			b, err := deploy.ReadBase(proj) // it still reads, and still lists the name
			if err != nil || b.Had == nil || !slices.Contains(b.Had.Routines, "Line/Manual") {
				t.Fatalf("the import's base: %+v, %v", b, err)
			}
			delete(b.Routines, "Line/Manual")
			if err := b.Write(proj); err != nil {
				t.Fatal(err)
			}
		},
		"a base without the controller's names": func(t *testing.T, proj string) {
			b, err := deploy.ReadBase(proj)
			if err != nil {
				t.Fatal(err)
			}
			b.Had = nil
			delete(b.Routines, "Line/Manual")
			if err := b.Write(proj); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			proj := importOf(t, up)
			was := readText(t, filepath.Join(proj, deploy.BaseName))
			spoil(t, proj)
			if now, err := os.ReadFile(filepath.Join(proj, deploy.BaseName)); err == nil && string(now) == was {
				t.Fatal("the base is as it was")
			}
			_, stderr, code := ontoRun(t, proj, goneUp)
			if code != 1 {
				t.Errorf("exit %d, want the routine refused:\n%s", code, stderr)
			}
			wantAll(t, stderr, "refused: routine Line/Manual is not on the controller", "--overwrite Line/Manual")
			doc, stderr, code := ontoRun(t, proj, goneUp, "--overwrite", "Line/Manual")
			if code != 0 || !strings.Contains(string(doc), `<Routine Name="Manual"`) {
				t.Errorf("exit %d: named, it goes:\n%s", code, stderr)
			}
		})
	}
}

// Deleted on the controller, changed in the project: both, so refused.
func TestLogixWriteOntoDeletedAndChangedRefuses(t *testing.T) {
	up := splitUpload(t)
	gone, _ := routineEl(t, []byte(readText(t, up)), "Manual")
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "Line_Manual.ld"), func(s string) string { return strings.Replace(s, "Run ( Lamp )", "/Run ( Lamp )", 1) })
	_, stderr, code := ontoRun(t, proj, saveUpload(t, gone))
	if code != 1 || !strings.Contains(stderr, "refused: routine Line/Manual is gone from the controller, and the project changed it") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
}

// What a replaced routine held beside its code: the description stays, and
// each piece the project does not have is named.
func TestLogixWriteOntoNamesTheDocumentationItDrops(t *testing.T) {
	s := readText(t, splitUpload(t))
	desc := func(of string) string { return "<Description>\n<![CDATA[About " + of + "]]>\n</Description>\n" }
	edit := func(from, to string) {
		t.Helper()
		if strings.Count(s, from) != 1 {
			t.Fatalf("%q is there %d times:\n%s", from, strings.Count(s, from), s)
		}
		s = strings.Replace(s, from, to, 1)
	}
	edit("<Routine Name=\"Ladder\" Type=\"RLL\">\n", "<Routine Name=\"Ladder\" Type=\"RLL\">\n"+desc("Ladder"))
	edit("<Routine Name=\"Calc\" Type=\"ST\">\n", "<Routine Name=\"Calc\" Type=\"ST\">\n"+desc("Calc"))
	edit("<Routine Name=\"Logic\" Type=\"FBD\">\n", "<Routine Name=\"Logic\" Type=\"FBD\">\n"+desc("Logic"))
	edit("<![CDATA[Count := Shared;]]>", "<![CDATA[Count := Shared; // bump it]]>")
	edit("<Wire FromID=\"0\" ToID=\"1\"/>\n", "<Wire FromID=\"0\" ToID=\"1\"/>\n<TextBox ID=\"2\" X=\"80\" Y=\"300\" Width=\"0\">\n<Text>\n<![CDATA[fbd note]]>\n</Text>\n</TextBox>\n")
	edit("<Routine Name=\"Manual\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n", "<Routine Name=\"Manual\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n<Comment>\n<![CDATA[jog only]]>\n</Comment>\n")
	up := saveUpload(t, s)
	proj := importOf(t, up)
	if doc, stderr, code := ontoRun(t, proj, up); code != 0 || string(doc) != s {
		t.Fatalf("unchanged, exit %d:\n%s", code, stderr)
	} else {
		wantAll(t, stderr, "nothing to send")
	}
	editProject(t, proj, "Line_Ladder.ld", "GT(", "GE(")
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	editProject(t, proj, "Line_Manual.ld", "jog only", "jog and test")
	changeLogic(t, proj)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routines to replace:",
		`the controller's goes, the project does not have it: text box "fbd note"`,
		`the controller's goes, the project does not have it: rung comment "jog only"`)
	// The import kept the routine's comment and the write sends it back:
	// it is not among what the replaced routine loses.
	if strings.Contains(stderr, "ST comment") || !strings.Contains(string(doc), "// bump it") {
		t.Errorf("the ST comment is dropped, or named as lost:\n%s", stderr)
	}
	if strings.Contains(stderr, "description differs") || strings.Contains(stderr, `: description "`) {
		t.Errorf("a description that stays is named as lost:\n%s", stderr)
	}
	for _, r := range []string{"Ladder", "Calc", "Logic"} {
		_, el := routineEl(t, doc, r)
		wantAll(t, el, strings.TrimSpace(desc(r)))
	}
	// The same project again: nothing is left to write.
	sent := saveUpload(t, string(doc))
	if again, stderr, code := ontoRun(t, proj, sent); code != 0 || !bytes.Equal(again, doc) {
		t.Errorf("exit %d, want the first write's result as it is:\n%s", code, stderr)
	} else {
		// The controller's descriptions are the one difference left, and
		// nobody changed them.
		wantAll(t, stderr, "nothing to send")
	}
}

// A difference in text alone is never passed over in silence.
func TestLogixWriteOntoTextAloneIsNamed(t *testing.T) {
	s := readText(t, splitUpload(t))
	at := "<Routine Name=\"Manual\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n"
	with := func(c string) string {
		return strings.Replace(s, at, at+"<Comment>\n<![CDATA["+c+"]]>\n</Comment>\n", 1)
	}
	up, theirs := saveUpload(t, with("as imported")), saveUpload(t, with("of the controller"))
	ours := func(t *testing.T, proj string) {
		editProject(t, proj, "Line_Manual.ld", "as imported", "of the project")
	}
	for _, c := range []struct {
		name   string
		noBase bool
		edit   bool
		upload string
		more   []string
		code   int
		has    string
		says   []string
	}{
		{name: "the project's", edit: true, upload: up, has: "of the project", says: []string{"routines to replace:\n  Line/Manual\n"}},
		{name: "no base", noBase: true, edit: true, upload: up, has: "as imported", says: []string{"NOT sent", "routine Line/Manual", "no record of who changed it (to send the project's: --overwrite Line/Manual)", "of the project"}},
		{name: "no base, named", noBase: true, edit: true, upload: up, more: []string{"--overwrite", "Line/Manual"}, has: "of the project"},
		{name: "both", edit: true, upload: theirs, code: 1, says: []string{"refused: routine Line/Manual was changed in the project and on the controller", "of the project", "of the controller"}},
		{name: "the controller's", upload: theirs, has: "of the controller", says: []string{"NOT sent", "routine Line/Manual", "changed on the controller since the import, only its text"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			proj := importOf(t, up)
			if c.noBase {
				dropBase(t, proj)
			}
			if c.edit {
				ours(t, proj)
			}
			doc, stderr, code := ontoRun(t, proj, c.upload, c.more...)
			if code != c.code {
				t.Fatalf("exit %d, want %d:\n%s", code, c.code, stderr)
			}
			wantAll(t, stderr, c.says...)
			if strings.Contains(stderr, "nothing to send") {
				t.Errorf("a difference is there, and the write says there is none:\n%s", stderr)
			}
			if c.has != "" {
				_, el := routineEl(t, doc, "Manual")
				wantAll(t, el, c.has)
			}
		})
	}
	// The same code on both sides, with a comment only the controller's has:
	// nothing of the project's is at stake, so it is named and not refused.
	t.Run("both, the same code", func(t *testing.T) {
		plain := splitUpload(t)
		proj := importOf(t, plain)
		editProject(t, proj, "Line_Calc.st", "1000", "3000")
		moved := editUpload(t, controllerEdit(t, plain, "3000"), "<![CDATA[Count := Shared;]]>", "<![CDATA[Count := Shared; // theirs]]>")
		doc, stderr, code := ontoRun(t, proj, moved)
		if code != 0 || string(doc) != readText(t, moved) {
			t.Errorf("exit %d:\n%s", code, stderr)
		}
		wantAll(t, stderr, "NOT sent", "changed in the project and on the controller, to the same code")
	})
	t.Run("a tag's description", func(t *testing.T) {
		proj := importOf(t, up)
		editProject(t, proj, filepath.Join("tags", "logix.yaml"), "Scan count", "Scans so far")
		doc, stderr, code := ontoRun(t, proj, up)
		if code != 0 || string(doc) != readText(t, up) {
			t.Errorf("exit %d:\n%s", code, stderr)
		}
		wantAll(t, stderr, "NOT sent", "tag Line.Shared", "only its text differs", "Scans so far")
		if strings.Contains(stderr, "nothing to send") {
			t.Errorf("says nothing differs:\n%s", stderr)
		}
	})
	// The code is one, so a preset the project changed goes past it.
	t.Run("a preset beside the controller's comment", func(t *testing.T) {
		proj := importOf(t, up)
		ladder := "<Routine Name=\"Ladder\" Type=\"RLL\">\n<RLLContent>\n<Rung Number=\"0\" Type=\"N\">\n"
		raw := readText(t, up)
		i := strings.Index(raw, ladder)
		if i < 0 {
			t.Fatalf("no such ladder routine:\n%s", raw)
		}
		i += len(ladder)
		if strings.HasPrefix(raw[i:], "<Comment>") {
			t.Fatal("the rung has a comment already")
		}
		commented := saveUpload(t, raw[:i]+"<Comment>\n<![CDATA[theirs]]>\n</Comment>\n"+raw[i:])
		editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := T#7S")
		doc, stderr, code := ontoRun(t, proj, commented)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		wantAll(t, stderr, "Line.T1.PRE", "5000 → 7000", "NOT sent", "routine Line/Ladder")
		wantAll(t, string(doc), "[0,7000,0]", "<![CDATA[theirs]]>")
	})
}

// A tag deleted on the controller is not put back unasked.
func TestLogixWriteOntoDeletedTag(t *testing.T) {
	up := splitUpload(t)
	raw := readText(t, up)
	gone, _ := tagEl(t, raw, "Spare")
	goneUp := saveUpload(t, gone)
	proj := importOf(t, up)
	doc, stderr, code := ontoRun(t, proj, goneUp)
	if code != 0 || string(doc) != gone {
		t.Errorf("exit %d: the tag came back:\n%s", code, stderr)
	}
	wantAll(t, stderr, "NOT sent", "tag Line.Spare", "gone from the controller since the import", "naut logix base --accept Line.Spare")

	// A routine that is sent uses it.
	uses := importOf(t, up)
	editProject(t, uses, "Line_Ladder.ld", "Run GT(Line_Shared, 3) ( Lamp )", "Line_Spare GT(Line_Shared, 3) ( Lamp )")
	editProject(t, uses, "Line_Ladder.ld", "Run         : BOOL;", "Run         : BOOL;\n    Line_Spare  : BOOL;")
	if _, stderr, code := ontoRun(t, uses, goneUp); code != 1 || !strings.Contains(stderr, "refused: routine Line/Ladder uses tag Line.Spare, which is gone from the controller") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	// Another routine is sent, which does not.
	other := importOf(t, up)
	editProject(t, other, "Line_Calc.st", "1000", "2000")
	if doc, stderr, code := ontoRun(t, other, goneUp); code != 0 || strings.Contains(string(doc), `"Spare"`) {
		t.Errorf("exit %d:\n%s", code, stderr)
	}

	// Accepted, it is the project's to add.
	if out, e, code := baseRun(t, "--accept", "Line.Spare", "--from", up, "--project", uses); code == 0 || !strings.Contains(e, "tag Line.Spare is on the controller") {
		t.Errorf("exit %d:\n%s%s", code, out, e)
	}
	if out, e, code := baseRun(t, "--accept", "line.spare", "--from", goneUp, "--project", uses); code != 0 || !strings.Contains(out, "is gone from the controller: accepted") {
		t.Fatalf("exit %d:\n%s%s", code, out, e)
	}
	doc, stderr, code = ontoRun(t, uses, goneUp)
	if code != 0 || !strings.Contains(string(doc), `<Tag Name="Spare"`) {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "tags to add:\n  Line.Spare\n")

	// Without a base it goes, as a new tag does, and the plan says what is
	// not known.
	none := importOf(t, up)
	dropBase(t, none)
	doc, stderr, code = ontoRun(t, none, goneUp)
	if code != 0 || !strings.Contains(string(doc), `<Tag Name="Spare"`) {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "tags to add:\n  Line.Spare\n", "it may have been deleted on the controller")
}

// The controller holds this project's own last write: the next edit goes,
// and only a change made there since stands in its way.
func TestLogixWriteOntoTheSecondEdit(t *testing.T) {
	up := splitUpload(t)
	calc := func(t *testing.T, proj, from, to string) { editProject(t, proj, "Line_Calc.st", from, to) }
	first := func(t *testing.T) (proj, loaded string) {
		t.Helper()
		proj = importOf(t, up)
		calc(t, proj, "1000", "2000")
		doc, stderr, code := ontoRun(t, proj, up)
		if code != 0 {
			t.Fatalf("the first write: exit %d:\n%s", code, stderr)
		}
		wantAll(t, stderr, "wrote "+filepath.Join(proj, deploy.BaseName))
		return proj, saveUpload(t, string(doc))
	}
	holds := func(t *testing.T, doc []byte, want string) {
		t.Helper()
		_, el := routineEl(t, doc, "Calc")
		wantAll(t, el, want)
	}
	t.Run("edited again", func(t *testing.T) {
		proj, loaded := first(t)
		calc(t, proj, "2000", "4000")
		doc, stderr, code := ontoRun(t, proj, loaded)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		holds(t, doc, "4000")
		if strings.Contains(stderr, "the last write held it too") {
			t.Errorf("the controller holds the last write:\n%s", stderr)
		}
	})
	t.Run("put back to the import's", func(t *testing.T) {
		proj, loaded := first(t)
		calc(t, proj, "2000", "1000")
		doc, stderr, code := ontoRun(t, proj, loaded)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		holds(t, doc, "1000")
	})
	t.Run("never loaded", func(t *testing.T) {
		proj, _ := first(t)
		calc(t, proj, "2000", "4000")
		doc, stderr, code := ontoRun(t, proj, up)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		holds(t, doc, "4000")
		wantAll(t, stderr, "the last write held it too: if that was loaded, it was changed on the controller since")
	})
	t.Run("not in place, not recorded", func(t *testing.T) {
		proj := importOf(t, up)
		calc(t, proj, "1000", "2000")
		was := readText(t, filepath.Join(proj, deploy.BaseName))
		code := 0
		stderr, _ := captureStderr(t, func() int {
			code = runLogixWrite([]string{"--project", proj, "--onto", up, "-o", filepath.Join(t.TempDir(), "no such folder", "out.L5X")})
			return code
		})
		if code != 2 || readText(t, filepath.Join(proj, deploy.BaseName)) != was {
			t.Errorf("exit %d: a write that failed is recorded as sent:\n%s", code, stderr)
		}
	})
	t.Run("a new tag", func(t *testing.T) {
		raw := readText(t, up)
		gone, _ := tagEl(t, raw, "Spare")
		goneUp := saveUpload(t, gone)
		proj := importOf(t, up)
		if _, e, code := baseRun(t, "--accept", "Line.Spare", "--from", goneUp, "--project", proj); code != 0 {
			t.Fatalf("exit %d:\n%s", code, e)
		}
		const note = "tags to add:\n  Line.Spare\n      BOOL\n      the last write held it too: if that was loaded, it was deleted on the controller since\n"
		if _, stderr, code := ontoRun(t, proj, goneUp); code != 0 || !strings.Contains(stderr, "tags to add:\n  Line.Spare\n") || strings.Contains(stderr, "the last write") {
			t.Errorf("the first write, exit %d:\n%s", code, stderr)
		}
		if _, stderr, code := ontoRun(t, proj, goneUp); code != 0 || !strings.Contains(stderr, note) {
			t.Errorf("the second, exit %d:\n%s", code, stderr)
		}
	})
	t.Run("the first write without a base", func(t *testing.T) {
		proj := importOf(t, up)
		dropBase(t, proj)
		calc(t, proj, "1000", "2000")
		doc, stderr, code := ontoRun(t, proj, up, "--overwrite", "Line/Calc")
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		calc(t, proj, "2000", "4000")
		doc, stderr, code = ontoRun(t, proj, saveUpload(t, string(doc)))
		if code != 0 {
			t.Fatalf("the second edit, not named, exit %d:\n%s", code, stderr)
		}
		holds(t, doc, "4000")
	})
	t.Run("a new tag alone, without a base", func(t *testing.T) {
		gone, _ := tagEl(t, readText(t, up), "Spare")
		proj := importOf(t, up)
		dropBase(t, proj)
		_, stderr, code := ontoRun(t, proj, saveUpload(t, gone))
		if _, err := os.Stat(filepath.Join(proj, deploy.BaseName)); code != 0 || err == nil || strings.Contains(stderr, "what was sent") {
			t.Errorf("exit %d, and a base that says nothing (%v):\n%s", code, err, stderr)
		}
	})
	t.Run("changed on the controller since", func(t *testing.T) {
		proj, loaded := first(t)
		theirs := editUpload(t, loaded, strings.Replace(upCalcText(t, loaded), "1000", "2000", 1), strings.Replace(upCalcText(t, loaded), "1000", "5000", 1))
		doc, stderr, code := ontoRun(t, proj, theirs)
		if code != 1 || doc != nil {
			t.Errorf("exit %d: somebody's change after the write must refuse:\n%s", code, stderr)
		}
		calc(t, proj, "2000", "4000")
		if _, stderr, code := ontoRun(t, proj, theirs, "--overwrite", "Line/Calc"); code != 1 || !strings.Contains(stderr, "refused: overwrite Line/Calc: it changed on the controller") {
			t.Errorf("exit %d: what was sent allows no overwrite:\n%s", code, stderr)
		}
	})
	t.Run("a new routine", func(t *testing.T) {
		proj := importOf(t, up)
		spot := filepath.Join(proj, "Line_Spot.st")
		if err := os.WriteFile(spot, []byte("PROGRAM Line_Spot\nVAR_EXTERNAL Count : DINT; END_VAR\nCount := 7;\nEND_PROGRAM\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		editProject(t, proj, "nautilus.yaml", `- { name: Manual, file: "Line_Manual.ld", unscheduled: true }`, `- { name: Manual, file: "Line_Manual.ld", unscheduled: true }
          - { name: Spot, file: "Line_Spot.st", unscheduled: true }`)
		doc, stderr, code := ontoRun(t, proj, up)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		editProject(t, proj, "Line_Spot.st", "Count := 7", "Count := 8")
		if _, stderr, code := ontoRun(t, proj, up); code != 0 || !strings.Contains(stderr, "the last write held it too") {
			t.Errorf("not loaded, exit %d:\n%s", code, stderr)
		}
		editProject(t, proj, "Line_Spot.st", "Count := 8", "Count := 7")
		if _, stderr, code := ontoRun(t, proj, up); code != 0 {
			t.Errorf("exit %d:\n%s", code, stderr)
		}
		editProject(t, proj, "Line_Spot.st", "Count := 7", "Count := 9")
		again, stderr, code := ontoRun(t, proj, saveUpload(t, string(doc)))
		if code != 0 || !strings.Contains(string(again), "Count := 9") {
			t.Errorf("loaded, exit %d:\n%s", code, stderr)
		}
	})
	t.Run("a preset", func(t *testing.T) {
		set := func(t *testing.T, proj, from, to string) {
			t.Helper()
			editProject(t, proj, "Line_Ladder.ld", "PT := "+from, "PT := "+to)
		}
		tune := func(t *testing.T, up, from, to string) string {
			t.Helper()
			pre := func(v string) string { return `Name="PRE" DataType="DINT" Radix="Decimal" Value="` + v + `"` }
			return editUpload(t, editUpload(t, up, "[0,"+from+",0]", "[0,"+to+",0]"), pre(from), pre(to))
		}
		first := func(t *testing.T) (proj, loaded string) {
			t.Helper()
			proj = importOf(t, up)
			set(t, proj, "T#5S", "T#7S")
			doc, stderr, code := ontoRun(t, proj, up)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, stderr)
			}
			return proj, saveUpload(t, string(doc))
		}
		for _, to := range []string{"T#8S", "T#5S"} { // on, or back to the import's
			proj, loaded := first(t)
			set(t, proj, "T#7S", to)
			doc, stderr, code := ontoRun(t, proj, loaded)
			if code != 0 || !strings.Contains(string(doc), "[0,"+to[2:3]+"000,0]") || strings.Contains(stderr, "the last write held it too") {
				t.Errorf("%s: exit %d:\n%s", to, code, stderr)
			}
		}
		// Never loaded, or put back to the import's: it goes, and that is said.
		proj, loaded := first(t)
		_, stderr, code := ontoRun(t, proj, up)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		wantAll(t, stderr, "Line.T1.PRE\n      5000 → 7000\n      the last write held it too: if that was loaded, it was changed on the controller since")
		// Tuned before any write saw the load: who changed what is not known.
		if _, stderr, code := ontoRun(t, proj, tune(t, loaded, "7000", "9000")); code != 1 || !strings.Contains(stderr, "refused: Line.T1.PRE was changed on both sides") {
			t.Errorf("tuned after the write, exit %d:\n%s", code, stderr)
		}
		// Seen loaded: from there on it is the controller's to tune, whatever
		// to, and holds nothing else up.
		_, stderr, code = ontoRun(t, proj, loaded)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		wantAll(t, stderr, "nothing to send", deploy.BaseName+": the controller holds the last write; commit it")
		if _, stderr, code := ontoRun(t, proj, loaded); code != 0 || strings.Contains(stderr, deploy.BaseName) {
			t.Errorf("seen again, exit %d: the base has nothing new to say:\n%s", code, stderr)
		}
		calc(t, proj, "1000", "2000")
		for _, to := range []string{"9000", "5000"} {
			doc, stderr, code := ontoRun(t, proj, tune(t, loaded, "7000", to))
			if code != 0 {
				t.Fatalf("tuned to %s, exit %d:\n%s", to, code, stderr)
			}
			holds(t, doc, "2000")
			wantAll(t, string(doc), "[0,"+to+",0]")
			wantAll(t, stderr, "routines to replace:\n  Line/Calc\n", "Line.T1.PRE\n      tuned on the controller, from 7000 to "+to)
		}
		// Two writes, only the first loaded.
		proj, loaded = first(t)
		set(t, proj, "T#7S", "T#8S")
		for n := range 2 {
			if doc, stderr, code := ontoRun(t, proj, loaded); code != 0 || !strings.Contains(string(doc), "[0,8000,0]") {
				t.Errorf("write %d, exit %d:\n%s", n+2, code, stderr)
			}
		}
	})
	t.Run("the preset of a new timer", func(t *testing.T) {
		proj := importOf(t, up)
		editProject(t, proj, "Line_Ladder.ld", "T1 : TON;\n", "T1 : TON;\n  T9 : TON;\n")
		editProject(t, proj, "Line_Ladder.ld", "END_LD", "  RUNG r9\n    Run T9:TON(PT := T#3S)\nEND_LD")
		doc, stderr, code := ontoRun(t, proj, up)
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		loaded := saveUpload(t, string(doc))
		if _, stderr, code := ontoRun(t, proj, loaded); code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		b, err := deploy.ReadBase(proj)
		if err != nil || b.Settings["Line.T9.PRE"] != "3000" || !slices.Contains(b.Had.Tags, "Line.T9") || len(b.SentTags)+len(b.SentSettings) != 0 {
			t.Errorf("the base after the load: %+v, %v", b, err)
		}
	})
	t.Run("loaded, seen, then put back", func(t *testing.T) {
		proj, loaded := first(t)
		if _, stderr, code := ontoRun(t, proj, loaded); code != 0 {
			t.Fatalf("exit %d:\n%s", code, stderr)
		}
		doc, stderr, code := ontoRun(t, proj, up)
		if code != 0 || string(doc) != readText(t, up) {
			t.Errorf("exit %d: the controller's change was undone:\n%s", code, stderr)
		}
		wantAll(t, stderr, "NOT sent", "routine Line/Calc\n      changed on the controller since the import")
	})
	t.Run("a base that does not read stays", func(t *testing.T) {
		proj := importOf(t, up)
		calc(t, proj, "1000", "2000")
		path := filepath.Join(proj, deploy.BaseName)
		bad := "<<<<<<< ours\n" + readText(t, path)
		if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		_, stderr, code := ontoRun(t, proj, up, "--overwrite", "Line/Calc")
		if code != 0 || readText(t, path) != bad {
			t.Errorf("exit %d, and the base:\n%s", code, readText(t, path))
		}
		wantAll(t, stderr, "does not say what was written")
	})
	t.Run("nothing written, and a base that does not read", func(t *testing.T) {
		proj := importOf(t, up)
		path := filepath.Join(proj, deploy.BaseName)
		if err := os.WriteFile(path, []byte("<<<<<<< ours\n"+readText(t, path)), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, stderr, code := ontoRun(t, proj, up); code != 0 || strings.Contains(stderr, "does not say what was written") {
			t.Errorf("exit %d: nothing was written, and a warning says it is not recorded:\n%s", code, stderr)
		}
	})
	t.Run("to standard output", func(t *testing.T) {
		proj := importOf(t, up)
		calc(t, proj, "1000", "2000")
		was := readText(t, filepath.Join(proj, deploy.BaseName))
		captureStderr(t, func() int {
			captureStdout(t, func() int { return runLogixWrite([]string{"--project", proj, "--onto", up}) })
			return 0
		})
		if readText(t, filepath.Join(proj, deploy.BaseName)) != was {
			t.Error("a result nobody knows is kept was recorded as sent")
		}
	})
}

// An Add-On Instruction instance a ladder routine calls stays the program's:
// an untouched project has nothing to add, and the edited routine calls the
// instance it called.
func TestLogixWriteOntoKeepsAnAOIInstance(t *testing.T) {
	up := splitAOIUpload(t)
	proj := importOf(t, up)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || string(doc) != readText(t, up) {
		t.Errorf("exit %d, want the upload back:\n%s", code, stderr)
	}
	editProject(t, proj, "Line_Manual.ld", "Beat.Q", "/Beat.Q")
	doc, stderr, code = ontoRun(t, proj, up)
	want := strings.Replace(readText(t, up), "XIC(Beat.Q)", "XIO(Beat.Q)", 1)
	if code != 0 || string(doc) != want {
		t.Errorf("exit %d, want the one contact changed:\n%s\n%s", code, stderr, doc)
	}

	// A new instance of the same block is a new tag like any other.
	more := importOf(t, up)
	editFile(t, filepath.Join(more, "Line_Manual.ld"), func(s string) string {
		return strings.Replace(strings.Replace(s, "Beat  : Pulse;", "Line_Other : Pulse;\n    Beat  : Pulse;", 1), " Beat:Pulse(", " Line_Other:Pulse(Go := Run) Beat:Pulse(", 1)
	})
	if _, stderr, code := ontoRun(t, more, up); code != 0 || !strings.Contains(stderr, "tags to add:\n  Line.Line_Other\n") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
}

// The same for an instance an FBD routine calls.
func TestLogixWriteOntoKeepsAnAOIInstanceInFBD(t *testing.T) {
	up := splitFBDAOIUpload(t)
	proj := importOf(t, up)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || string(doc) != readText(t, up) {
		t.Errorf("exit %d, want the upload back:\n%s", code, stderr)
	}
	editProject(t, proj, "Line_Logic.fbd", "Flag := Beat.Q", "Lamp := Beat.Q")
	editProject(t, proj, "Line_Logic.fbd", "c:Flag", "c:Lamp") // its place on the sheet
	doc, stderr, code = ontoRun(t, proj, up)
	want := strings.Replace(readText(t, up), `Operand="Flag"`, `Operand="Lamp"`, 1)
	if code != 0 || string(doc) != want {
		t.Errorf("exit %d, want the one output changed:\n%s\n%s", code, stderr, doc)
	}
	// The instance's ENO is the instruction's EnableOut, no parameter.
	editProject(t, proj, "Line_Logic.fbd", "Lamp := Beat.Q", "Lamp := Beat.ENO")
	if doc, stderr, code = ontoRun(t, proj, up); code == 0 || doc != nil || !strings.Contains(stderr, "Beat.ENO: Pulse has no parameter ENO (parameters: Go, Q)") {
		t.Errorf("exit %d, want Beat.ENO refused:\n%s\n%s", code, stderr, doc)
	}
}

// A routine that calls a block the import did not carry whole stays too, and
// the plan names the block: by itself, and one that only a type needs.
func TestLogixWriteOntoNamesTheBlockThatIsNotWhole(t *testing.T) {
	up := splitUpload(t)
	proj, _ := importWithAOI(t, up, "Bad", true)
	editFile(t, filepath.Join(proj, "Line_Ladder.ld"), func(s string) string {
		return strings.Replace(strings.Replace(s, "END_LD", "  RUNG r9\n    Run b1:Bad() ( Lamp )\nEND_LD", 1), "LD\n", "VAR b1 : Bad; END_VAR\nLD\n", 1)
	})
	const why = ": it needs Bad, which the import did not carry whole, so it is never written"
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || string(doc) != readText(t, up) {
		t.Errorf("exit %d, want the upload back:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routine Line/Ladder\n      it needs Bad, which the import did not carry whole, so a change in the project is not sent either: ")
	if _, stderr, code := ontoRun(t, proj, up, "--overwrite", "Line/Ladder"); code != 1 || !strings.Contains(stderr, "refused: overwrite Line/Ladder"+why) {
		t.Errorf("named, exit %d:\n%s", code, stderr)
	}

	rec := "TYPE Rec :\nSTRUCT\n  x : BOOL;\nEND_STRUCT;\nEND_TYPE\n// not imported (COP: x): COP(a, b, 1);\n"
	up = splitUpload(t)
	proj, lib := importWithAOI(t, up, "Bad", false)
	if err := os.WriteFile(filepath.Join(filepath.Dir(lib), "Rec.st"), []byte(rec), 0o644); err != nil {
		t.Fatal(err)
	}
	_, stderr, _ = ontoRun(t, proj, up)
	wantAll(t, stderr, "routine Line/Ladder\n      it needs Rec, which the import did not carry whole")
}

// Where the result goes: never over the upload, whatever it is called, nor
// over a file that is no export; and a run that fails leaves what is there.
func TestLogixWriteOntoTheOutputFile(t *testing.T) {
	up := splitUpload(t)
	run := func(args ...string) (string, int) {
		return captureStderr(t, func() int {
			code := 0
			captureStdout(t, func() int { code = runLogixWrite(args); return code })
			return code
		})
	}
	proj := importOf(t, up)
	raw := readText(t, up)
	dir := t.TempDir()
	link, hard := filepath.Join(dir, "link.L5X"), filepath.Join(dir, "hard.L5X")
	if err := os.Symlink(up, link); err != nil {
		t.Skip("no symlinks here:", err)
	}
	if err := os.Link(up, hard); err != nil {
		hard = link
	}
	for _, o := range []string{link, hard} {
		if stderr, code := run("--project", proj, "--onto", up, "-o", o); code != 2 || !strings.Contains(stderr, "-o is the upload itself") {
			t.Errorf("%s: exit %d:\n%s", o, code, stderr)
		}
	}
	manifest := filepath.Join(proj, "nautilus.yaml")
	was := readText(t, manifest)
	if stderr, code := run("--project", proj, "--onto", up, "-o", manifest); code != 2 || !strings.Contains(stderr, "is not an L5X export") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	if readText(t, manifest) != was || readText(t, up) != raw {
		t.Fatal("a file was written over")
	}

	// A first write, then one that is refused, then one that goes.
	out := filepath.Join(dir, "out.L5X")
	if stderr, code := run("--project", proj, "--onto", up, "-o", out); code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	stderr, code := run("--project", proj, "--onto", controllerEdit(t, up, "3000"), "-o", out)
	if code != 1 || readText(t, out) != raw {
		t.Errorf("exit %d, and the older file is changed: %v\n%s", code, readText(t, out) != raw, stderr)
	}
	wantAll(t, stderr, "out.L5X is from an earlier run, not this one")
	stderr, code = run("--project", proj, "--onto", up, "-o", out)
	if code != 0 || !strings.Contains(readText(t, out), "2000") || strings.Contains(stderr, "earlier run") {
		t.Errorf("exit %d:\n%s", code, stderr)
	}
	left, _ := filepath.Glob(filepath.Join(dir, ".out*"))
	if fi, err := os.Stat(out); err != nil || fi.Mode().Perm() != 0o644 || len(left) > 0 {
		t.Errorf("the file: %v, %v; left behind: %v", fi.Mode(), err, left)
	}
}

// Studio's exports have CRLF and a byte order mark: the result has no line
// of another kind, and every byte outside the plan is the upload's.
func TestLogixWriteOntoKeepsTheLineEnding(t *testing.T) {
	crlf := func(s string) string { return "\ufeff" + strings.ReplaceAll(s, "\n", "\r\n") }
	lf := splitUpload(t)
	s := strings.Replace(readText(t, lf), "<Routine Name=\"Calc\" Type=\"ST\">\n", "<Routine Name=\"Calc\" Type=\"ST\">\n<Description>\n<![CDATA[About\nCalc]]>\n</Description>\n", 1)
	up := saveUpload(t, crlf(s))
	proj := importOf(t, up)
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	editProject(t, proj, "Line_Ladder.ld", "PT := T#5S", "PT := T#7S")
	editProject(t, proj, "Line_Ladder.ld", "T1 : TON;\n", "T1 : TON;\n  Extra : DINT := 4;\n")
	editProject(t, proj, "Line_Ladder.ld", "GT(Line_Shared, 3)", "GE(Line_Shared, Extra)")
	changeLogic(t, proj)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "Line/Calc", "Line/Ladder", "Line/Logic", "Line.Extra", "5000 → 7000")
	if n := strings.Count(strings.ReplaceAll(string(doc), "\r\n", ""), "\n"); n != 0 {
		t.Errorf("%d lines end in LF alone", n)
	}
	if strings.Contains(string(doc), "\r\r") {
		t.Error("a carriage return is doubled")
	}
	if !strings.HasPrefix(string(doc), "\ufeff") {
		t.Error("the byte order mark is gone")
	}
	// The timer's element but for its preset.
	_, was := tagEl(t, readText(t, up), "T1")
	_, now := tagEl(t, string(doc), "T1")
	if want := strings.ReplaceAll(was, "5000", "7000"); now != want {
		t.Errorf("more than the preset changed:\n%q\n%q", now, want)
	}
}

// A block moved in Studio is not seen as a change of the routine, so a
// replace says that it puts the project's drawing back.
func TestLogixWriteOntoNamesADrawingItReplaces(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	theirs := editUpload(t, up, `<IRef ID="0" X="100" Y="100" Operand="Run"`, `<IRef ID="0" X="100" Y="400" Operand="Run"`)
	changeLogic(t, proj)
	if _, stderr, code := ontoRun(t, proj, up); code != 0 || strings.Contains(stderr, "drawn differently") {
		t.Errorf("nothing moved, exit %d:\n%s", code, stderr)
	}
	_, stderr, code := ontoRun(t, proj, theirs)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routines to replace:\n  Line/Logic\n", "drawn differently on the controller", "IRef Run from sheet 1 (100, 400) to sheet 1 (100, 100)")
}

// withConnector takes the FBD routine's wire over a connector to a second
// sheet: the import carries that, and the comparison does not judge it.
func withConnector(t *testing.T, up string) string {
	t.Helper()
	up = editUpload(t, up, `<Tag Name="Spare"`, `<Tag Name="GT_01" TagType="Base" DataType="FBD_COMPARE" Constant="false" ExternalAccess="Read/Write">
</Tag>
<Tag Name="BNOT_02" TagType="Base" DataType="FBD_BOOLEAN_NOT" Constant="false" ExternalAccess="Read/Write">
</Tag>
<Tag Name="Spare"`)
	return editUpload(t, up, `<IRef ID="0" X="100" Y="100" Operand="Run" HideDesc="false"/>
<ORef ID="1" X="300" Y="100" Operand="Flag" HideDesc="false"/>
<Wire FromID="0" ToID="1"/>
</Sheet>`, `<IRef ID="0" X="100" Y="100" Operand="Count" HideDesc="false"/>
<IRef ID="6" X="100" Y="200" Operand="Count" HideDesc="false"/>
<OCon ID="1" X="500" Y="100" Name="Link"/>
<Block Type="GT" ID="4" X="300" Y="100" Operand="GT_01" VisiblePins="SourceA SourceB Dest" HideDesc="false"/>
<Wire FromID="0" ToID="4" ToParam="SourceA"/>
<Wire FromID="6" ToID="4" ToParam="SourceB"/>
<Wire FromID="4" FromParam="Dest" ToID="1"/>
</Sheet>
<Sheet Number="2">
<ORef ID="2" X="500" Y="100" Operand="Flag" HideDesc="false"/>
<ICon ID="3" X="100" Y="100" Name="Link"/>
<Block Type="BNOT" ID="5" X="300" Y="100" Operand="BNOT_02" VisiblePins="In Out" HideDesc="false"/>
<Wire FromID="3" ToID="5" ToParam="In"/>
<Wire FromID="5" FromParam="Out" ToID="2"/>
</Sheet>`)
}

// A routine the comparison cannot judge (connectors) stays the
// controller's and holds nothing else up.
func TestLogixWriteOntoLeavesWhatItCannotCompare(t *testing.T) {
	up := withConnector(t, splitUpload(t))
	raw := readText(t, up)
	proj := importOf(t, up)
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 || string(doc) != raw {
		t.Fatalf("unchanged, exit %d:\n%s\n%s", code, stderr, readText(t, filepath.Join(proj, "Line_Logic.fbd")))
	}
	wantAll(t, stderr, "NOT sent", "routine Line/Logic", "cannot be compared, so a change in the project is not sent either")
	editProject(t, proj, "Line_Calc.st", "1000", "2000")
	changeLogic(t, proj)
	doc, stderr, code = ontoRun(t, proj, up)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routines to replace:\n  Line/Calc\n", "routine Line/Logic", "cannot be compared")
	rest, _ := routineEl(t, doc, "Calc")
	was, _ := routineEl(t, []byte(raw), "Calc")
	if rest != was {
		t.Errorf("something besides routine Calc changed:\n%s", doc)
	}
	if _, stderr, code := ontoRun(t, proj, up, "--overwrite", "Line/Logic"); code != 1 || !strings.Contains(stderr, "refused: overwrite Line/Logic: it cannot be compared") {
		t.Errorf("named, exit %d:\n%s", code, stderr)
	}
}

// One that could be compared at the import and cannot now: the controller
// changed it.
func TestLogixWriteOntoNoLongerComparable(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	changeLogic(t, proj)
	theirs := withConnector(t, up)
	doc, stderr, code := ontoRun(t, proj, theirs)
	if code != 0 || string(doc) != readText(t, theirs) {
		t.Errorf("exit %d: the controller's routine was written over:\n%s", code, stderr)
	}
	wantAll(t, stderr, "NOT sent", "routine Line/Logic", "cannot be compared")
}

// A routine the import did not carry whole stays the controller's, under any
// name it is asked for, and holds nothing else up. A comment in its place
// says so, or the header alone.
func TestLogixWriteOntoLeavesAnIncompleteImport(t *testing.T) {
	up := splitUpload(t)
	const why = ": the import did not carry it whole, so it is never written"
	for routine, c := range map[string]struct{ file, from, to string }{
		"Manual": {"Line_Manual.ld", "END_LD", "  // not imported (TND: x): TND();\nEND_LD"},
		"Ladder": {"Line_Ladder.ld", "PROGRAM Line_Ladder", "// This program is NOT deployable until it is rewritten.\nPROGRAM Line_Ladder"},
		"Logic":  {"Line_Logic.fbd", "PROGRAM Line_Logic", "// This program is NOT deployable until it is rewritten.\nPROGRAM Line_Logic"},
		"Calc":   {"Line_Calc.st", "PROGRAM Line_Calc", "(* This program is NOT deployable until it is rewritten. *)\nPROGRAM Line_Calc"},
	} {
		t.Run(routine, func(t *testing.T) {
			proj := importOf(t, up)
			editProject(t, proj, c.file, c.from, c.to)
			other, file, from, to := "Calc", "Line_Calc.st", "1000", "2000"
			if routine == "Calc" {
				editProject(t, proj, file, from, to) // changed, and not sent
				other, file, from, to = "Ladder", "Line_Ladder.ld", "GT(", "GE("
			}
			editProject(t, proj, file, from, to)
			doc, stderr, code := ontoRun(t, proj, up)
			if code != 0 {
				t.Fatalf("exit %d:\n%s", code, stderr)
			}
			wantAll(t, stderr, "routines to replace:\n  Line/"+other+"\n", "routine Line/"+routine+"\n      the import did not carry it whole, so a change in the project is not sent either: ")
			rest, _ := routineEl(t, doc, other)
			if was, _ := routineEl(t, []byte(readText(t, up)), other); rest != was {
				t.Errorf("something besides routine %s changed:\n%s", other, doc)
			}
			if _, stderr, code := ontoRun(t, proj, up, "--overwrite", "Line/"+routine); code != 1 || !strings.Contains(stderr, "refused: overwrite Line/"+routine+why) {
				t.Errorf("named, exit %d:\n%s", code, stderr)
			}
		})
	}
}

// A comment alone is never a change in logic (logix-st-comments): an ST
// routine whose project differs from the controller's only in a comment is
// EQUIVALENT-TEXT, as a ladder rung's comment is. The project's edit goes;
// the controller's own comment, if the project lacks it, is named and not
// a refusal.
func TestLogixWriteOntoSTCommentAloneIsNoLogicChange(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editProject(t, proj, "Line_Calc.st", "Count := Line_Shared;", "Count := Line_Shared; // said in the project")
	doc, stderr, code := ontoRun(t, proj, up)
	if code != 0 {
		t.Fatalf("exit %d:\n%s", code, stderr)
	}
	wantAll(t, stderr, "routines to replace:", "Line/Calc", "comments differ")
	if strings.Contains(stderr, "CHANGED") || strings.Contains(stderr, "refused") {
		t.Errorf("a comment was judged a change in logic:\n%s", stderr)
	}
	_, el := routineEl(t, doc, "Calc")
	wantAll(t, el, "// said in the project")
}
