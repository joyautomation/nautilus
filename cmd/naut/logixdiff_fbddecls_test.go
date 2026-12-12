package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

// An FBD project's own program tags are rendered and compared, not only its
// routine: a clean round trip has every program tag SAME (none REFUSED), an
// upload whose program tag differs is CHANGED on that tag (exit 1), and an
// upload with a program tag the project lacks is not SAME.
func TestLogixDiffFBDComparesProgramTags(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "proj")
	write := func(s string) string {
		p := filepath.Join(t.TempDir(), "up.L5X")
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// The fixture lacks the block's own tag (GT_01); a real export has it.
	const gt = `<Tag Name="GT_01" TagType="Base" DataType="FBD_COMPARE" Constant="false" ExternalAccess="Read/Write"><Data Format="Decorated"><Structure DataType="FBD_COMPARE"><DataValueMember Name="EnableIn" DataType="BOOL" Value="1"/><DataValueMember Name="SourceA" DataType="REAL" Value="0.0"/><DataValueMember Name="SourceB" DataType="REAL" Value="0.0"/><DataValueMember Name="EnableOut" DataType="BOOL" Value="1"/><DataValueMember Name="Dest" DataType="BOOL" Value="0"/></Structure></Data></Tag>` + "\n"
	fix := strings.Replace(oneTaskFBD, "</Tags>\n<Routines>", gt+"</Tags>\n<Routines>", 1)
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, write(fix)}) })
	verdicts := func(rep diff.JSONReport) map[string]string {
		m := map[string]string{}
		for _, it := range rep.Items {
			if it.Kind == "tag" && strings.HasPrefix(it.Name, "Line.") {
				m[it.Name] = it.Verdict
			}
		}
		return m
	}

	rep, out, _ := diffJSON(t, dir, write(fix))
	got := verdicts(rep)
	if len(got) < 3 {
		t.Fatalf("want the program's 3 tags judged, got %v\n%s", got, out)
	}
	for name, v := range got {
		if v != "SAME" {
			t.Errorf("clean round trip: tag %s is %s, want SAME\n%s", name, v, out)
		}
	}

	changed := strings.Replace(fix, `ExternalAccess="Read Only"`, `ExternalAccess="None"`, 1)
	if changed == fix {
		t.Fatal("fixture has no Read Only tag to change")
	}
	rep, out, code := diffJSON(t, dir, write(changed))
	if v := verdicts(rep)["Line.Level"]; v != "CHANGED" || code == 0 {
		t.Errorf("a program tag changed in the upload: Line.Level is %q, exit %d, want CHANGED and a non-zero exit (3: the controller-scope declarations are still REFUSED, which outranks CHANGED)\n%s", v, code, out)
	}

	extra := fix
	extra = strings.Replace(extra, "</Tags>\n<Routines>", `<Tag Name="Extra" TagType="Base" DataType="BOOL" Radix="Decimal" Constant="false" ExternalAccess="Read/Write"/>`+"\n</Tags>\n<Routines>", 1)
	if extra == fix {
		t.Fatal("could not add a program tag to the fixture")
	}
	rep, out, _ = diffJSON(t, dir, write(extra))
	v, ok := verdicts(rep)["Line.Extra"]
	if !ok || v == "SAME" {
		t.Errorf("an upload program tag the project lacks: Line.Extra is %q (present %v), want not SAME\n%s", v, ok, out)
	}
	t.Logf("a program tag only in the upload is %s", v)
}
