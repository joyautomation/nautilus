package main

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"testing"

	"github.com/joyautomation/nautilus/logix/diff"
)

// docSamples reads the ```json blocks of the machine-output page, in order.
func docSamples(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile("../../website/src/content/docs/guides/machine-output.md")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range regexp.MustCompile("(?s)```json\n(.*?)```").FindAllStringSubmatch(string(raw), -1) {
		out = append(out, m[1])
	}
	if len(out) != 4 {
		t.Fatalf("want 4 json samples (check, check --sim-only, logix diff, activate refusal), got %d", len(out))
	}
	return out
}

func sameJSON(t *testing.T, name, doc string, got any) {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	_ = enc.Encode(got)
	if b.String() != doc {
		t.Errorf("%s: the doc sample is not what the tool prints.\ndoc:\n%s\ntool:\n%s", name, doc, b.String())
	}
}

// The doc's samples are the real output shape: a change to a field name, its
// type or its order shows up here and forces a schema decision.
func TestMachineOutputDocSamples(t *testing.T) {
	s := docSamples(t)

	sink := &checkSink{diags: []checkDiag{{File: "main.st", Line: 3, Col: 6, Severity: "error", ID: "st/compile",
		Message: `undeclared identifier "y" (declare in VAR_* or VAR_GLOBAL block)`}}}
	sameJSON(t, "naut check --json", s[0], sink.report("", 1))

	rep := &diff.Report{Items: []diff.Item{
		{Kind: "tag", Name: "Main.Count", Verdict: diff.Same},
		{Kind: "routine", Name: "Main/Run", Verdict: diff.Changed, Details: []string{"rung 2 differs"}},
	}}
	// s[1] is a process of its own: TestSimOnlyDocSample.
	sameJSON(t, "naut logix diff --json", s[2], rep.JSON(""))
}
