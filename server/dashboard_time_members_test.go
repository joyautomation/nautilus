package server

import (
	"reflect"
	"strings"
	"testing"

	nio "github.com/joyautomation/nautilus/io"
	"github.com/joyautomation/nautilus/runtime"
)

// A TIME inside a struct, a nested struct or an array reads on the dashboard
// as the IEC literal and is set by one, as a TIME tag is. Without the member
// types in /api/meta it showed 10000 and refused T#90s.
func TestDashboardTimeMembersReadAndWriteAsLiterals(t *testing.T) {
	rt, err := runtime.New(runtime.Options{
		Program: `PROGRAM Main
VAR_EXTERNAL V : Valve; Hold : TIME; END_VAR
V.Count := V.Count;
END_PROGRAM`,
		Libraries: []string{`
TYPE Stage : STRUCT Soak : TIME := T#2s; END_STRUCT; END_TYPE
TYPE Valve : STRUCT Travel : TIME := T#10s; Count : DINT; Step : Stage; Waits : ARRAY [0..1] OF TIME; END_STRUCT; END_TYPE
`},
		Driver: nio.NewMemory(),
		Tags: []runtime.TagDef{
			runtime.Typed("V", runtime.RoleState, "Valve"),
			runtime.Typed("Hold", runtime.RoleSetpoint, "TIME"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	tags := map[string]any{
		"V":    map[string]any{"Travel": 10000.0, "Count": 7.0, "Step": map[string]any{"Soak": 2000.0}, "Waits": []any{90000.0, 0.0}},
		"Hold": 1500.0,
	}
	// edit opens the cell's editor, types raw over what it shows and presses
	// Enter: what the editor showed, then each write or refusal.
	edit := func(name, raw string) string {
		return `(() => {
  const got = [], on = {};
  writeTag = (n, v) => got.push(n + "=" + JSON.stringify(v));
  failWrite = (n, m) => got.push(m);
  renderTable = () => {};
  const input = { value: "", addEventListener: (t, f) => (on[t] = f), focus() {}, select() {} };
  document = { createElement: () => input };
  editing = null;
  startEdit({ classList: { add() {}, remove() {} }, appendChild() {} }, "` + name + `");
  got.unshift(input.value);
  ` + raw + `
  on.keydown({ key: "Enter", stopPropagation() {} });
  return got;
})()`
	}
	typed := func(s string) string { return `input.value = "` + s + `";` }
	cases := []struct {
		name, do string
		want     []any
	}{
		{"V.Travel", typed("T#90s"), []any{"T#10s", `V.Travel="T#90s"`}},
		{"V.Travel", "", []any{"T#10s"}}, // left as shown: no write
		{"V.Travel", typed("45000"), []any{"T#10s", `V.Travel=45000`}},
		{"V.Travel", typed("10000"), []any{"T#10s"}},
		{"V.Travel", typed("soon"), []any{"T#10s", `"soon" is not a time: write T#90s, T#1m30s or milliseconds`}},
		{"V.Step.Soak", typed("time#1m"), []any{"T#2s", `V.Step.Soak="time#1m"`}},
		{"Hold", typed("T#3s"), []any{"T#1s500ms", `Hold="T#3s"`}},
		{"V.Count", typed("T#3s"), []any{"7", `"T#3s" is not a number`}},
	}
	var evals []string
	for _, c := range cases {
		evals = append(evals, edit(c.name, c.do))
	}
	rows, _, got := dashboardEval(t, rt, tags, []string{"V", "V.Step", "V.Waits"}, nil, evals)
	for path, want := range map[string]string{"V.Travel": "T#10s", "V.Step.Soak": "T#2s", "V.Waits[0]": "T#1m30s", "Hold": "T#1s500ms", "V.Count": "7"} {
		if cell := rows[path].Cell; !strings.Contains(cell, `<span class="tv">`+want+`</span>`) {
			t.Errorf("%s cell = %q, want %s", path, cell, want)
		}
	}
	for i, c := range cases {
		if !reflect.DeepEqual(got[i], any(c.want)) {
			t.Errorf("edit %s %s = %q, want %q", c.name, c.do, got[i], c.want)
		}
	}
}
