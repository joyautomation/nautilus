package diff

import (
	"bytes"
	"strings"
	"testing"
)

// A report whose only difference is a comment exits 0 but must not read as
// "nothing to send": the summary says so, and exit code and JSON stay as
// they were.
func TestWriteSaysTextOnlyIsStillSent(t *testing.T) {
	r := &Report{Items: []Item{
		{Kind: "routine", Name: "Line/Calc", Verdict: EquivalentText, Details: []string{"rung 0 comment differs"}},
		{Kind: "routine", Name: "Line/Other", Verdict: Same},
	}}
	var b bytes.Buffer
	r.Write(&b, false)
	out := b.String()
	for _, want := range []string{"EQUIVALENT-TEXT routine Line/Calc", "rung 0 comment differs", "1 item differs only in text", "naut logix deploy sends a changed comment"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if r.ExitCode() != ExitSame {
		t.Errorf("exit code %d, want 0", r.ExitCode())
	}
	var c bytes.Buffer
	(&Report{Items: []Item{{Kind: "routine", Name: "A", Verdict: Same}}}).Write(&c, false)
	if strings.Contains(c.String(), "only in text") {
		t.Errorf("a clean report carries the note:\n%s", c.String())
	}
}
