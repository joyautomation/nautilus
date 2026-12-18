package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
)

// The plan's "kept, not compared" list says a shared reason once, over
// every name that has it; a name with a reason of its own keeps its line.
func TestOntoPlanGroupsKeptByReason(t *testing.T) {
	same := []string{"only in the upload"}
	p := &deploy.OntoPlan{Kept: []deploy.OntoItem{
		{Name: "aoi A", Details: same},
		{Name: "aoi B", Details: same},
		{Name: "udt C", Details: same},
		{Name: "tag D", Details: []string{"not comparable"}},
		{Name: "tag E"},
	}}
	var b bytes.Buffer
	printOntoPlan(&b, p)
	out := b.String()
	if n := strings.Count(out, "only in the upload"); n != 1 {
		t.Errorf("the shared reason appears %d times, want 1:\n%s", n, out)
	}
	for _, want := range []string{"aoi A, aoi B, udt C\n", "tag D\n", "not comparable", "  tag E\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("plan lacks %q:\n%s", want, out)
		}
	}
}
