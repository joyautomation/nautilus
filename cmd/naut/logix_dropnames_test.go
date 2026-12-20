package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// leftOff is how the diff says that a write would drop a definition.
const leftOff = "a write of the whole project would leave it off the controller"

// A download of a project that does not carry the controller's unused
// definitions (an import before definitions.L5X, or one with its sources
// taken out) replaces the controller's project, and takes them away. The
// plan names every Add-On Instruction and every data type it drops, a
// string type and one only another dropped definition uses included, and the
// diff names each.

// withDefinitions is the unused-definitions export with only the named
// unused definitions left in it.
func withDefinitions(t *testing.T, keep ...string) string {
	t.Helper()
	raw := readText(t, defsUpload)
	for _, name := range []string{"BatchTotal", "LevelWatch", "BatchPlan", "ShortText", "StepData"} {
		keepIt := false
		for _, k := range keep {
			keepIt = keepIt || k == name
		}
		if keepIt {
			continue
		}
		re := regexp.MustCompile(`(?s)<(DataType|AddOnInstructionDefinition) Name="` + name + `".*?</(DataType|AddOnInstructionDefinition)>\n`)
		if !re.MatchString(raw) {
			t.Fatalf("no %s in the export", name)
		}
		raw = re.ReplaceAllString(raw, "")
	}
	return raw
}

// definitionless is the import of an export with the carried definitions
// taken off the project: what a download then leaves off the controller.
func definitionless(t *testing.T, export string) (proj, up string) {
	t.Helper()
	up = filepath.Join(t.TempDir(), "up.L5X")
	if err := os.WriteFile(up, []byte(export), 0o644); err != nil {
		t.Fatal(err)
	}
	proj = importOf(t, up)
	editFile(t, filepath.Join(proj, "nautilus.yaml"), func(s string) string {
		return regexp.MustCompile(`(?s)\n    definitions:.*?(\n  \S|\n\S|$)`).ReplaceAllString(s, "$1")
	})
	os.Remove(filepath.Join(proj, "definitions.L5X"))
	return proj, up
}

func downloadPlanText(t *testing.T, proj, up string) string {
	t.Helper()
	f, url, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = readText(t, up)
	var out string
	captureStdout(t, func() int {
		var errOut string
		var code int
		out2 := captureStdout(t, func() int {
			errOut, code = captureStderr(t, func() int {
				return runLogixDeploy([]string{"--agent", url, "--download", "--comm-path", `AB_ETH-1\192.0.2.10`, proj})
			})
			return code
		})
		if code != 2 || !strings.Contains(out2, "DOWNLOAD to ") {
			t.Fatalf("the plan: exit %d\n%s\n%s", code, out2, errOut)
		}
		out = out2
		return 0
	})
	return out
}

func TestLogixDownloadPlanNamesTheDefinitionsItDrops(t *testing.T) {
	for _, c := range []struct {
		name string
		keep []string
		want string // the plan's list, "" for no line
		diff []string
	}{
		{"none dropped", nil, "", nil},
		{"one data type", []string{"StepData"}, "data type StepData", []string{"udt StepData"}},
		{"a string type", []string{"ShortText"}, "data type ShortText", []string{"udt ShortText"}},
		{"a data type only another dropped one uses", []string{"BatchPlan", "StepData"}, "data type BatchPlan, StepData", []string{"udt BatchPlan", "udt StepData"}},
		{"a data type a dropped Add-On Instruction uses", []string{"BatchTotal", "BatchPlan", "StepData"}, "Add-On Instruction BatchTotal; data type BatchPlan, StepData", []string{"aoi BatchTotal", "udt BatchPlan", "udt StepData"}},
		{"both kinds", []string{"BatchTotal", "LevelWatch", "BatchPlan", "ShortText", "StepData"}, "Add-On Instruction BatchTotal, LevelWatch; data type BatchPlan, ShortText, StepData", []string{"aoi BatchTotal", "aoi LevelWatch", "udt BatchPlan", "udt ShortText", "udt StepData"}},
	} {
		c := c
		t.Run(c.name, func(t *testing.T) {
			proj, up := definitionless(t, withDefinitions(t, c.keep...))
			plan := downloadPlanText(t, proj, up)
			want := "  DROPPED from the controller by the download (the project does not send them): " + c.want + "\n"
			if c.want == "" {
				if strings.Contains(plan, "DROPPED") {
					t.Errorf("the plan drops something:\n%s", plan)
				}
			} else if !strings.Contains(plan, want) {
				t.Errorf("the plan lacks %q:\n%s", want, plan)
			}
			// The diff says the same of each, in the same words.
			out, _ := diffAll(t, proj, up)
			if n := strings.Count(out, leftOff); n != len(c.diff) {
				t.Errorf("the diff says %q %d times, want %d:\n%s", leftOff, n, len(c.diff), out)
			}
			for _, item := range c.diff {
				if !regexp.MustCompile(`(?m)^(NOT-CARRIED|CHANGED)\s+` + item + `\n(    .*\n)*    ` + regexp.QuoteMeta(leftOff)).MatchString(out) {
					t.Errorf("the diff does not leave %s off in those words:\n%s", item, out)
				}
			}
		})
	}
}

// A project that carries them (definitions.L5X, the import's default) drops
// none, and its plan says nothing of them.
func TestLogixDownloadPlanDropsNothingTheProjectCarries(t *testing.T) {
	proj, up := defsProject(t)
	if plan := downloadPlanText(t, proj, up); strings.Contains(plan, "DROPPED") {
		t.Errorf("the plan drops what the project carries:\n%s", plan)
	}
}

// One taken out of target.logix.definitions.sources is left off on purpose:
// the plan names it, and the diff gives the same words and the reason.
func TestLogixDownloadPlanNamesADefinitionLeftOffBySources(t *testing.T) {
	proj, up := defsProject(t)
	dropSource(t, proj, "BatchTotal")
	plan := downloadPlanText(t, proj, up)
	if want := "): Add-On Instruction BatchTotal\n"; !strings.Contains(plan, "DROPPED from the controller by the download (the project does not send them"+want) {
		t.Errorf("the plan does not drop BatchTotal alone:\n%s", plan)
	}
	out, _ := diffAll(t, proj, up)
	if want := leftOff + ": target.logix.definitions.sources does not list it"; !strings.Contains(out, want) {
		t.Errorf("the diff lacks %q:\n%s", want, out)
	}
}
