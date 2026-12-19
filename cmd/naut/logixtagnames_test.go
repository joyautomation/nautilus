package main

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The names Logix gets are the ones judged, not nautilus's for them.

// longTag is as long as a Logix name may be, so nautilus's name for it as
// program Line's tag, Line_<longTag>, is longer.
const longTag = "Conveyor_Discharge_Speed_Setpoint_Shift2"

// renamedUpload is splitUpload with its shared program tag, which a ladder
// and an ST routine use, under another name.
func renamedUpload(t *testing.T, name string) string {
	t.Helper()
	up := splitUpload(t)
	editFile(t, up, func(s string) string { return regexp.MustCompile(`\bShared\b`).ReplaceAllString(s, name) })
	return up
}

func TestLogixProgramTagNameIsJudgedAsTheControllerHasIt(t *testing.T) {
	if len(longTag) != 40 {
		t.Fatalf("longTag is %d characters, want 40", len(longTag))
	}
	// Line__Shared's underscores are no fault of the tag's, and neither is the
	// one after a keyword (Line_Retain_).
	for _, name := range []string{longTag, "_Shared", "Retain", "var"} {
		t.Run(name, func(t *testing.T) {
			up := renamedUpload(t, name)
			proj := importOf(t, up)
			if said, code := checkLogix(t, proj); code != 0 || strings.Contains(said, "logix/name") {
				t.Errorf("naut check: exit %d:\n%s", code, said)
			}
			out, code := diffAll(t, proj, up)
			for _, want := range []string{"SAME            tag Line." + name, "SAME            routine Line/Ladder", "SAME            routine Line/Calc"} {
				if code != 0 || !strings.Contains(out, want) {
					t.Errorf("exit %d, want %q:\n%s", code, want, out)
				}
			}
			editProject(t, proj, "Line_Ladder.ld", "3) ( Lamp )", "4) ( Lamp )")
			doc, said, code := ontoRun(t, proj, up)
			if code != 0 || !strings.Contains(string(doc), "GT("+name+",4)OTE(Lamp);") {
				t.Errorf("the write: exit %d:\n%s", code, said)
			}
		})
	}
}

// A name Logix would refuse is refused as Logix has it, by check and write,
// and so is one that is no program's tag.
func TestLogixNamesTooLongForLogix(t *testing.T) {
	const long = longTag + "x"
	for _, c := range []struct{ name, tag, attrs, want string }{
		{"a program's tag", "Line_" + long, `, logix: { program: "Line" }`, "Line_" + long + " (program Line's tag " + long + "): a Logix tag name is at most 40 characters, this one is 41"},
		{"underscores in a program's tag", "Line_A__B", `, logix: { program: "Line" }`, "Line_A__B (program Line's tag A__B): a Logix tag name cannot have consecutive or trailing underscores; rename it, e.g. Line_A_B"},
		{"a controller's tag", "Line_" + longTag, "", "Line_" + longTag + ": a Logix tag name is at most 40 characters, this one is 45"},
	} {
		t.Run(c.name, func(t *testing.T) {
			up := splitUpload(t)
			proj := importOf(t, up)
			editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
				return s + "- { name: " + c.tag + ", role: output, type: DINT, init: 0" + c.attrs + " }\n"
			})
			editProject(t, proj, "Line_Ladder.ld", "VAR_EXTERNAL\n", "VAR_EXTERNAL\n    "+c.tag+" : DINT;\n")
			if said, code := checkLogix(t, proj); code == 0 || !strings.Contains(said, c.want) {
				t.Errorf("naut check: exit %d, want %q:\n%s", code, c.want, said)
			}
			doc, said, code := ontoRun(t, proj, up)
			if code == 0 || doc != nil || !strings.Contains(said, c.want) {
				t.Errorf("the write: exit %d, want %q:\n%s", code, c.want, said)
			}
		})
	}
}

// A program called like a keyword: its files and tags are named after
// Return_ here, and nothing of that reaches the controller.
func TestLogixProgramNamedLikeAKeyword(t *testing.T) {
	up := renamedUpload(t, "Type")
	editFile(t, up, func(s string) string { return strings.ReplaceAll(s, `Name="Line"`, `Name="Return"`) })
	proj := importOf(t, up)
	if tags := readText(t, filepath.Join(proj, "tags", "logix.yaml")); !strings.Contains(tags, "name: Return__Type_,") {
		t.Fatalf("the import does not name the tag Return__Type_:\n%s", tags)
	}
	if said, code := checkLogix(t, proj); code != 0 {
		t.Errorf("naut check: exit %d:\n%s", code, said)
	}
	if out, code := diffAll(t, proj, up); code != 0 || !strings.Contains(out, "SAME            tag Return.Type") {
		t.Errorf("exit %d:\n%s", code, out)
	}
	editProject(t, proj, "Return__Ladder.ld", "3) ( Lamp )", "4) ( Lamp )")
	if doc, said, code := ontoRun(t, proj, up); code != 0 || !strings.Contains(string(doc), "GT(Type,4)OTE(Lamp);") {
		t.Errorf("the write: exit %d:\n%s", code, said)
	}
}

// Two tags that are one on the controller are refused by check and by every
// write, at controller scope and inside one program's tags, whether or not a
// program names them.
func TestLogixTwoTagsOfOneControllerName(t *testing.T) {
	for _, c := range []struct{ name, tags, want string }{
		{"the controller's", "- { name: retain_, role: output, type: DINT, init: 0 }\n- { name: Retain, role: output, type: DINT, init: 7 }\n",
			"tags Retain and retain_ are both the controller's Retain: rename one of them, or remove it"},
		{"a program's", "- { name: Line_retain_, role: output, type: DINT, init: 0, logix: { program: \"Line\" } }\n- { name: Line_retain, role: output, type: DINT, init: 7, logix: { program: \"Line\" } }\n",
			"tags Line_retain and Line_retain_ are both the controller's program Line's tag retain"},
		{"two scopes, two tags", "- { name: retain_, role: output, type: DINT, init: 0 }\n- { name: Line_retain_, role: output, type: DINT, init: 7, logix: { program: \"Line\" } }\n", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			up := splitUpload(t)
			proj := importOf(t, up)
			editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string { return s + c.tags })
			said, code := checkLogix(t, proj)
			if (code != 0) != (c.want != "") || !strings.Contains(said, c.want) {
				t.Errorf("naut check: exit %d, want %q:\n%s", code, c.want, said)
			}
			editProject(t, proj, "Line_Ladder.ld", "3) ( Lamp )", "4) ( Lamp )")
			doc, said, code := ontoRun(t, proj, up)
			if (code != 0) != (c.want != "") || (doc == nil) != (c.want != "") || !strings.Contains(said, c.want) {
				t.Errorf("the write: exit %d, want %q:\n%s", code, c.want, said)
			}
		})
	}
}

// A VAR named like a keyword is the program's tag without the underscore, so
// it meets the program's own tag of that name.
func TestLogixVarMeetsTheProgramsTag(t *testing.T) {
	up := splitUpload(t)
	proj := importOf(t, up)
	editFile(t, filepath.Join(proj, "tags", "logix.yaml"), func(s string) string {
		return s + "- { name: Line_retain_, role: output, type: DINT, init: 0, logix: { program: \"Line\" } }\n"
	})
	editProject(t, proj, "Line_Ladder.ld", "VAR_EXTERNAL\n", "VAR\n    retain_ : DINT;\nEND_VAR\nVAR_EXTERNAL\n")
	const want = "Line_Ladder.ld declares VAR retain_, which tag Line_retain_ already gives the program"
	if said, code := checkLogix(t, proj); code == 0 || !strings.Contains(said, want) {
		t.Errorf("naut check: exit %d, want %q:\n%s", code, want, said)
	}
}

// A tag no program names that cannot be written is named by the write, not
// left out without a word, and the project can switch that off.
func TestLogixTagNotWritten(t *testing.T) {
	proj, _ := defsVariant(t, "<Tags/>\n<Programs>", "<Tags/>\n<Programs>")
	tags := "tags:\n  - { name: mod_, role: output, type: DINT, init: 0 }\n  - { name: Big, role: output, type: LINT, init: 0 }\n"
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + tags })
	doc, said, code := writeLine(t, proj)
	if code != 0 || doc == "" {
		t.Fatalf("exit %d:\n%s", code, said)
	}
	for _, want := range []string{"2 of the tag file's tags, named by no program, cannot be written", "Big: type LINT", "mod_: on the controller this would be called MOD", "[logix/tag-not-written]"} {
		if strings.Count(said, want) != 1 {
			t.Errorf("the write says %q %d times, want once:\n%s", want, strings.Count(said, want), said)
		}
	}
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string { return s + "check:\n  disable: [logix/tag-not-written]\n" })
	if _, said, code := writeLine(t, proj); code != 0 || strings.Contains(said, "Big") {
		t.Errorf("switched off, the write still says it (exit %d):\n%s", code, said)
	}
}
