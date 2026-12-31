package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// A tag of a program that becomes a tag of the project is named
// <Program>_<Tag>. It cannot be, where the program has a tag of that name
// (any type, any case) or the program is ST (its TON is an FBD_TIMER, which takes no init:).
// Each row imports, diffs and writes the project whole: the write must
// succeed, and the start value is carried or the import says it is not.

func addProgramTag(src, tag string) string {
	const open = "UseAsFolder=\"false\">\n<Tags>\n"
	return strings.Replace(src, open, open+tag, 1)
}

func asSTRoutine(src, text string) string {
	i := strings.Index(src, `<Routine Name="MainRoutine" Type="RLL">`)
	j := strings.Index(src, "</Routine>") + len("</Routine>")
	return src[:i] + `<Routine Name="MainRoutine" Type="ST"><STContent><Line Number="0"><![CDATA[` + text + `]]></Line></STContent></Routine>` + src[j:]
}

func TestLogixPromotedTagsSurviveAClashOrAnSTProgram(t *testing.T) {
	timer := func(rungs string) string { return lostL5X(true, lostPlain("Tp", "TIMER", 2000, 7), rungs) }
	type row struct {
		name    string
		src     string
		main    string // the program file
		carried bool   // the tag is a tag of the project, and the write gives its values back
		note    string // the import says this, or "" for none
	}
	rows := []row{
		{"timer, ladder, nothing names it", timer("XIC(Go)OTE(Out);"), "Main.ld", true, ""},
		{"timer, ST program, nothing names it", asSTRoutine(timer("XIC(Go)OTE(Out);"), "Out := Go;"), "Main.st", false, "Tp (TIMER): the export's PRE=2000"},
		{"timer, program tag Main_Tp", addProgramTag(timer("XIC(Go)OTE(Out);"), fmt.Sprintf(lostDint, "Main_Tp")), "Main.ld", false, "Tp (TIMER): the export's PRE=2000"},
		{"timer, program tag main_TP (BOOL)", addProgramTag(timer("XIC(Go)OTE(Out);"), fmt.Sprintf(lostBool, "main_TP")), "Main.ld", false, "Tp (TIMER): the export's PRE=2000"},
		{"timer, program tag Main_Tp, ST", asSTRoutine(addProgramTag(timer("XIC(Go)OTE(Out);"), fmt.Sprintf(lostDint, "Main_Tp")), "Out := Go;"), "Main.st", false, "Tp (TIMER): the export's PRE=2000"},
		{"structure, program tag Main_H", addProgramTag(progScopeStructL5X(t), fmt.Sprintf(lostDint, "Main_H")), "Main.ld", false, "H ("},
		{"structure, program tag main_h (BOOL)", addProgramTag(progScopeStructL5X(t), fmt.Sprintf(lostBool, "main_h")), "Main.ld", false, "H ("},
		{"array, program tag Main_Is", addProgramTag(progScopeArraysL5X(), fmt.Sprintf(lostDint, "Main_Is")), "Main.ld", false, ""},
		{"array, program tag main_IS (BOOL)", addProgramTag(progScopeArraysL5X(), fmt.Sprintf(lostBool, "main_IS")), "Main.ld", false, ""},
	}
	for _, r := range rows {
		r := r
		t.Run(r.name, func(t *testing.T) {
			proj, up, said := progScopeImport(t, r.src)
			tags := readText(t, filepath.Join(proj, "tags", "logix.yaml"))
			if got := strings.Contains(tags, "name: Main_Tp, role: state, type: TON"); got != r.carried {
				t.Errorf("Main_Tp is a tag of the project: %v, want %v\n%s", got, r.carried, tags)
			}
			if r.carried && strings.Contains(said, "Tp (TIMER)") {
				t.Errorf("a note where nothing is lost:\n%s", said)
			}
			if !r.carried && !strings.Contains(said, r.note) {
				t.Errorf("the import does not say %q:\n%s", r.note, said)
			}
			diffRun(t, proj, up)
			if strings.HasPrefix(r.name, "array") {
				// The array stays the program's VAR, with its values.
				if prog := readText(t, filepath.Join(proj, r.main)); !strings.Contains(prog, ":= [0, 300];") || strings.Contains(said, "Is (") {
					t.Errorf("Is's values are not in the VAR, or are noted lost:\n%s\n%s", prog, said)
				}
				wantSame(t, proj, up, "Main.Is")
			}
			out := filepath.Join(t.TempDir(), "back.L5X")
			if said, code := capture(t, func() int { return runLogix([]string{"write", "-o", out, filepath.Join(proj, r.main)}) }); code != 0 {
				t.Fatalf("write: exit %d\n%s", code, said)
			}
			if r.carried {
				f, err := l5x.ParseFile(out)
				if err != nil {
					t.Fatal(err)
				}
				v, _ := programTagValue(f, "Tp")
				if m, _ := v.(map[string]any); m["PRE"] != int64(2000) || m["ACC"] != int64(7) {
					t.Errorf("program tag Tp = %#v", v)
				}
			}
		})
	}
}

// wantSame: `naut logix diff -v` of the project against the export lists
// each tag as SAME.
func wantSame(t *testing.T, dir, upload string, tags ...string) {
	t.Helper()
	var out string
	errOut, _ := captureStderr(t, func() int {
		out = captureStdout(t, func() int { return runLogixDiff([]string{"-v", "--project", dir, upload}) })
		return 0
	})
	for _, tag := range tags {
		if !regexp.MustCompile(`(?m)^SAME +tag ` + regexp.QuoteMeta(tag) + `$`).MatchString(out) {
			t.Errorf("naut logix diff does not read %s as SAME:\n%s%s", tag, out, errOut)
		}
	}
}
