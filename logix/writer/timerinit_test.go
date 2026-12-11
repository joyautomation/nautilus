package writer

import (
	"strings"
	"testing"
)

// #1844: a global TON's init: is its PRE, ACC and EN/TT/DN, written in
// both the L5K and the Decorated form; refused by name when it is not
// one a TON shows.
func TestGlobalTimerInit(t *testing.T) {
	// No rung preset: the init's PT is the PRE.
	src := "PROGRAM Main\nVAR_EXTERNAL T1 : TON; Go : BOOL; END_VAR\nLD\n  RUNG r0\n    Go ( Go )\nEND_LD\nEND_PROGRAM\n"
	out, diags, err := WriteProgram("main.ld", src, Options{Controller: "C", Inits: map[string]any{"T1": map[string]any{"PT": "T#2S", "ET": 700, "IN": true}}})
	if err != nil || len(diags) > 0 {
		t.Fatal(err, diags)
	}
	got := tagXML(string(out), "T1")
	for _, want := range []string{
		"[-1073741824,2000,700]", // EN and TT: bits 31 and 30
		`Name="PRE" DataType="DINT" Radix="Decimal" Value="2000"`,
		`Name="ACC" DataType="DINT" Radix="Decimal" Value="700"`,
		`Name="EN" DataType="BOOL" Value="1"`, `Name="TT" DataType="BOOL" Value="1"`, `Name="DN" DataType="BOOL" Value="0"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("T1 lacks %s:\n%s", want, got)
		}
	}
	out, _, _ = WriteProgram("main.ld", src, Options{Controller: "C", Inits: map[string]any{"T1": map[string]any{"Q": true}}})
	if got := tagXML(string(out), "T1"); !strings.Contains(got, "[536870912,0,0]") || !strings.Contains(got, `Name="DN" DataType="BOOL" Value="1"`) {
		t.Errorf("done timer:\n%s", got)
	}
	for _, c := range []struct {
		init map[string]any
		want string
	}{
		{map[string]any{"Nope": 1}, "Nope is not one of them"},
		{map[string]any{"PT": -5}, "PT is -5 ms"},
		{map[string]any{"ET": int64(1) << 31}, "ET is 2147483648 ms"},
		{map[string]any{"PT": 1.5}, "whole number of milliseconds"},
		{map[string]any{"IN": 1}, "IN is 1, not TRUE or FALSE"},
	} {
		_, diags, err := WriteProgram("main.ld", src, Options{Controller: "C", Inits: map[string]any{"T1": c.init}})
		if err != nil || len(diags) != 1 || !strings.Contains(diags[0].Message, c.want) || !strings.Contains(diags[0].Message, "T1:") {
			t.Errorf("%v: %v %v, want one diagnostic naming T1 with %q", c.init, err, diags, c.want)
		}
	}
	// A counter still takes none.
	_, diags, _ = WriteProgram("main.ld", strings.ReplaceAll(src, "TON", "CTU"), Options{Controller: "C", Inits: map[string]any{"T1": map[string]any{"PT": 1}}})
	if len(diags) != 1 || !strings.Contains(diags[0].Message, "takes no init:") {
		t.Errorf("counter init: %v", diags)
	}
}
