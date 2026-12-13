package deploy

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/logix/writer"
)

// An alias retargeted in the manifest is a tag change on both online
// paths (#1700): refused, nothing imported, though no rung changed. An
// unchanged alias with a rung change goes through.
func TestOnlineEditRefusesAnAliasRetarget(t *testing.T) {
	src := `PROGRAM MainProgram
VAR_EXTERNAL Src1 : BOOL; Src2 : BOOL; In1 : BOOL; Out1 : BOOL; END_VAR
LD
  RUNG r0
    In1 /Src2 ( Out1 )
END_LD
END_PROGRAM
`
	tags := map[string]string{"Src1": "BOOL", "Src2": "BOOL", "In1": "BOOL", "Out1": "BOOL"}
	tgt := target()
	tgt.Tags, tgt.Aliases = tags, map[string]string{"In1": "Src1"}
	running, diags, err := writer.Write(src, writer.Options{Controller: "DemoLine", Tags: tags, Aliases: tgt.Aliases})
	if err != nil || len(diags) > 0 || !strings.Contains(string(running), `AliasFor="Src1"`) {
		t.Fatalf("%v %v; want In1 written as an alias of Src1", err, diags)
	}
	retarget := tgt
	retarget.Aliases = map[string]string{"In1": "Src2"}
	rungChange := strings.Replace(src, "In1 /Src2 ( Out1 )", "In1 Src2 ( Out1 )", 1)
	for _, c := range []struct {
		name   string
		tgt    Target
		src    string
		refuse bool
	}{
		{"retarget alone", retarget, src, true},
		{"unchanged alias, rung change", tgt, rungChange, false},
	} {
		check := func(path string, f *fakeAgent, err error) {
			imported := len(f.imports) > 0 || len(f.routineImports) > 0
			var nd *NeedsDownloadError
			if c.refuse {
				// The text names it too: the editor shows only the error.
				if !errors.As(err, &nd) || !strings.Contains(err.Error(), "tag In1: alias of Src1 vs alias of Src2") || imported {
					t.Errorf("%s, %s: err = %v (diffs %v), imported %v; want a refusal naming the retarget", c.name, path, err, nd, imported)
				}
				return
			}
			if err != nil || !imported {
				t.Errorf("%s, %s: err = %v, imported %v; want the edit to go through", c.name, path, err, imported)
			}
		}
		f, cl := newFakeAgent(t, running)
		_, err := Run(context.Background(), c.src, Options{Client: cl, Target: c.tgt, Mode: Online, Writes: WritesAllowed})
		check("Run online", f, err)

		f, cl = newFakeAgent(t, running)
		s, err := connect(context.Background(), f.checked(Options{Client: cl, Target: c.tgt}))
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.Edit(context.Background(), c.src)
		check("session", f, err)
		s.Close(context.Background())
	}
}

// The refusal's text names the tag differences, at most five of them,
// and leaves routine differences (rung text) to the report.
func TestNeedsDownloadErrorNamesTheTagDifferences(t *testing.T) {
	var diffs []string
	for _, n := range []string{"A", "B", "C", "D", "E", "F", "G"} {
		diffs = append(diffs, "tag "+n+": BOOL vs DINT")
	}
	diffs = append(diffs, "routine P/R rung 0:\n    XIC(A)OTE(B);\n    XIC(B)OTE(A);")
	got := (&NeedsDownloadError{Diffs: diffs}).Error()
	for _, want := range []string{"(8 difference(s): tag A: BOOL vs DINT; ", "tag E: BOOL vs DINT; and 2 more tag difference(s))"} {
		if !strings.Contains(got, want) {
			t.Errorf("text %q lacks %q", got, want)
		}
	}
	if strings.Contains(got, "tag F") || strings.Contains(got, "XIC(") {
		t.Errorf("text %q names more than five tags, or rung text", got)
	}
}
