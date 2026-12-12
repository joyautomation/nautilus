package diff

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// Every verdict has a name and a summary field: a new Verdict fails here
// until the schema decision (a summary field, a doc line) is made.
func TestJSONCoversEveryVerdict(t *testing.T) {
	const last = NotCarried
	for v := Same; v <= last; v++ {
		if strings.HasPrefix(v.String(), "Verdict(") {
			t.Fatalf("verdict %d has no name", int(v))
		}
	}
	if !strings.HasPrefix((last + 1).String(), "Verdict(") {
		t.Fatalf("a verdict after NotCarried exists: add it to JSONSummary, the doc and this test")
	}
	r := &Report{}
	for v := Same; v <= last; v++ {
		r.Items = append(r.Items, Item{Kind: "tag", Name: v.String(), Verdict: v})
	}
	s := r.JSON("").Summary
	if s != (JSONSummary{1, 1, 1, 1, 1}) {
		t.Errorf("summary must count each verdict once: %+v", s)
	}
}

func TestJSONOkAndComplete(t *testing.T) {
	cases := []struct {
		v        Verdict
		ok, comp bool
	}{
		{Same, true, true}, {EquivalentText, true, true}, {Changed, false, true},
		{Refused, false, false}, {NotCarried, false, false},
	}
	for _, c := range cases {
		r := &Report{Items: []Item{{Kind: "tag", Name: "a", Verdict: Same}, {Kind: "tag", Name: "b", Verdict: c.v}}}
		j := r.JSON("")
		if j.OK != c.ok || j.Complete != c.comp {
			t.Errorf("%s: ok=%v complete=%v, want %v %v", c.v, j.OK, j.Complete, c.ok, c.comp)
		}
		if j.OK != (r.ExitCode() == 0) {
			t.Errorf("%s: ok disagrees with the exit code", c.v)
		}
	}
}

func TestJSONShape(t *testing.T) {
	r := &Report{Items: []Item{
		{Kind: "tag", Name: "Main.A", Verdict: Same},
		{Kind: "routine", Name: "Main/R", Verdict: Changed, Details: []string{"rung 2 differs"}},
	}}
	var buf bytes.Buffer
	if err := r.WriteJSON(&buf, "why"); err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"schema", "ok", "complete", "summary", "cause", "items"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %q", k)
		}
	}
	items := m["items"].([]any)
	if len(items) != 2 { // SAME is listed
		t.Fatalf("items = %d, want 2", len(items))
	}
	first := items[0].(map[string]any)
	if first["verdict"] != "SAME" || first["details"] == nil {
		t.Errorf("first item = %v", first)
	}
}
