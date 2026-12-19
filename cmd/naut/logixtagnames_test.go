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
	for _, name := range []string{longTag, "_Shared"} { // Line__Shared: the underscores are no fault of the tag's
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
