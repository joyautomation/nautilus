package writer

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

var varListTags = regexp.MustCompile(`<(Tag|Parameter|LocalTag|Member) Name="([^"]+)"[^>]*? DataType="([^"]+)"`)

// tagsOf lists what a written file declares, as kind:name:type, sorted.
func tagsOf(out []byte) string {
	var got []string
	for _, m := range varListTags.FindAllStringSubmatch(string(out), -1) {
		got = append(got, m[1]+":"+m[2]+":"+m[3])
	}
	sort.Strings(got)
	return strings.Join(got, " ")
}

// `VAR A, B : BOOL; END_VAR` names two variables in one declaration. Each is
// a tag of the same type; nothing is left out in silence.
func TestVariableListMakesATagPerName(t *testing.T) {
	ld := "LD\n  RUNG r Go ( Done )\nEND_LD\n"
	for _, c := range []struct {
		name, src string
		libs      []string
		want      []string
	}{
		{"program VAR and VAR_EXTERNAL", "PROGRAM P\nVAR_EXTERNAL Go, Done : BOOL; END_VAR\nVAR A, B : DINT := 7; Arr1, Arr2 : ARRAY [0..1] OF DINT; END_VAR\n" + ld + "END_PROGRAM\n", nil,
			[]string{"Tag:Go:BOOL", "Tag:Done:BOOL", "Tag:A:DINT", "Tag:B:DINT", "Tag:Arr1:DINT", "Tag:Arr2:DINT"}},
		{"a list over several lines", "PROGRAM P\nVAR_EXTERNAL Go, Done : BOOL; END_VAR\nVAR\n  A, (* the first *)\n  // then\n  B,\n\n  N : DINT := 7;\nEND_VAR\n" + ld + "END_PROGRAM\n", nil,
			[]string{"Tag:Go:BOOL", "Tag:Done:BOOL", "Tag:A:DINT", "Tag:B:DINT", "Tag:N:DINT"}},
		{"a declaration cut at its colon, its type and a comma", "PROGRAM P\nVAR_EXTERNAL Go, Done : BOOL; END_VAR\nVAR\n  A :\n    DINT;\n  B\n  , C\n  : DINT;\nEND_VAR\n" + ld + "END_PROGRAM\n", nil,
			[]string{"Tag:Go:BOOL", "Tag:Done:BOOL", "Tag:A:DINT", "Tag:B:DINT", "Tag:C:DINT"}},
		{"ladder block parameters and locals", "PROGRAM P\nVAR f : F; X : BOOL; END_VAR\nLD\n  RUNG r f:F(I1 := X, I2 := X) ( X )\nEND_LD\nEND_PROGRAM\n",
			[]string{"FUNCTION_BLOCK F\nVAR_INPUT I1, I2 : BOOL; END_VAR\nVAR_OUTPUT O1, O2 : BOOL; END_VAR\nVAR L1, L2 : DINT; END_VAR\nLD\n  RUNG r I1 I2 ( O1 )\nEND_LD\nEND_FUNCTION_BLOCK\n"},
			[]string{"Parameter:I1:BOOL", "Parameter:I2:BOOL", "Parameter:O1:BOOL", "Parameter:O2:BOOL", "LocalTag:L1:DINT", "LocalTag:L2:DINT"}},
		{"structure members", "PROGRAM P\nVAR_EXTERNAL V : S; END_VAR\nLD\n  RUNG r V.F ( V.G )\nEND_LD\nEND_PROGRAM\n",
			[]string{"TYPE S : STRUCT X, Y : DINT; F, G : BOOL; END_STRUCT END_TYPE\n"},
			[]string{"Member:X:DINT", "Member:Y:DINT", "Member:F:BOOL", "Member:G:BOOL"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, diags, err := Write(c.src, Options{Controller: "T", Libs: c.libs, ExportDate: "(pinned)"})
			if err != nil || len(diags) > 0 {
				t.Fatal(err, diags)
			}
			if c.name == "program VAR and VAR_EXTERNAL" && strings.Count(string(out), `Value="7"/>`) != 2 || c.name == "a list over several lines" && strings.Count(string(out), `Value="7"/>`) != 3 {
				t.Errorf("A and B should both start at 7:\n%s", out)
			}
			have := map[string]bool{}
			for _, s := range strings.Fields(tagsOf(out)) {
				have[s] = true
			}
			for _, w := range c.want {
				if !have[w] {
					t.Errorf("no %s among %s", w, tagsOf(out))
				}
			}
		})
	}
}
