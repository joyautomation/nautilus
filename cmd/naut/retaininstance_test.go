package main

import (
	"strings"
	"testing"
)

// A global instance that is not retained loses what its block declares VAR
// RETAIN (runtime/globalinst_unretained_test.go), so naut check says so.
func TestCheckRetainGlobalInstance(t *testing.T) {
	const id = "retain/global-instance-unkept"
	const hours = "FUNCTION_BLOCK Hours\nVAR_INPUT IN : BOOL; END_VAR\nVAR RETAIN\n  total : DINT;\nEND_VAR\nIF IN THEN total := total + 1; END_IF;\nEND_FUNCTION_BLOCK\n"
	const nest = "FUNCTION_BLOCK Pump\nVAR_INPUT IN : BOOL; END_VAR\nVAR\n  h : Hours;\nEND_VAR\nh(IN := IN);\nEND_FUNCTION_BLOCK\n"
	const plain = "FUNCTION_BLOCK Plain\nVAR_INPUT IN : BOOL; END_VAR\nVAR\n  t : TON;\n  c : CTU;\nEND_VAR\nt(IN := IN, PT := T#1s);\nc(CU := IN);\nEND_FUNCTION_BLOCK\n"
	// a TON under VAR RETAIN is not kept either way
	const timer = "FUNCTION_BLOCK Timer\nVAR_INPUT IN : BOOL; END_VAR\nVAR RETAIN\n  t : TON;\nEND_VAR\nt(IN := IN, PT := T#1s);\nEND_FUNCTION_BLOCK\n"
	const allowed = "FUNCTION_BLOCK Hours\nVAR_INPUT IN : BOOL; END_VAR\n(* @allow retain/global-instance-unkept: counted from zero on purpose *)\nVAR RETAIN\n  total : DINT;\nEND_VAR\nIF IN THEN total := total + 1; END_IF;\nEND_FUNCTION_BLOCK\n"

	const timers = "FUNCTION_BLOCK Timers\nVAR_INPUT IN : BOOL; END_VAR\nVAR RETAIN\n  ts : ARRAY[1..2] OF TON;\n  cs : ARRAY[1..2] OF CTU;\nEND_VAR\nts[1](IN := IN, PT := T#1s);\ncs[1](CU := IN);\nEND_FUNCTION_BLOCK\n"
	const constant = "FUNCTION_BLOCK Fixed\nVAR_INPUT IN : BOOL; END_VAR\nVAR CONSTANT RETAIN\n  k : DINT := 1;\nEND_VAR\nVAR RETAIN\n  total : DINT;\nEND_VAR\ntotal := total + k;\nEND_FUNCTION_BLOCK\n"

	project := func(manifest, lib, typ, tag, gvl string) map[string]string {
		tags := "tags:\n  - { name: Go, role: state, type: BOOL }\n"
		if tag != "-" {
			tags += "  - { name: H1, role: state, type: " + typ + tag + " }\n"
		}
		files := map[string]string{
			"nautilus.yaml": "name: r\n" + manifest + "tasks:\n  - program: main.st\n    scan: 100ms\n" + tags,
			"main.st":       "PROGRAM main\nVAR_EXTERNAL Go : BOOL; H1 : " + typ + "; END_VAR\nH1(IN := Go);\nEND_PROGRAM\n",
			"lib/b.st":      lib,
		}
		if gvl != "" {
			files["gvl.st"] = gvl
		}
		return files
	}
	const store = "retain: {}\n"
	for name, c := range map[string]struct {
		files  map[string]string
		target string
		want   []string
		silent bool
	}{
		"not retained":      {files: project(store, hours, "Hours", "", ""), want: []string{"b.st:3:", id, "(H1)", "add `retain: true` to the tag"}},
		"a block it holds":  {files: project(store, hours+nest, "Pump", "", ""), want: []string{"b.st:3:", id, "(H1)"}},
		"past a constant":   {files: project(store, constant, "Fixed", "", ""), want: []string{"b.st:6:"}},
		"arrays of blocks":  {files: project(store, timers, "Timers", "", ""), silent: true},
		"retained tag":      {files: project(store, hours, "Hours", ", retain: true", ""), silent: true},
		"VAR_GLOBAL RETAIN": {files: project(store, hours, "Hours", "-", "VAR_GLOBAL RETAIN\n  H1 : Hours;\nEND_VAR\n"), silent: true},
		"no VAR RETAIN":     {files: project(store, plain, "Plain", "", ""), silent: true},
		"only a timer":      {files: project(store, timer, "Timer", "", ""), silent: true},
		"no retain section": {files: project("", hours, "Hours", "", ""), silent: true},
		"allowed":           {files: project(store, allowed, "Hours", "", ""), silent: true},
		"disabled":          {files: project(store+"check: { disable: ["+id+"] }\n", hours, "Hours", "", ""), silent: true},
		"logix":             {files: project(store, hours, "Hours", "", ""), target: "logix", silent: true},
		"siemens":           {files: project(store, hours, "Hours", "", ""), target: "siemens", silent: true},
	} {
		t.Run(name, func(t *testing.T) {
			var args []string
			if c.target != "" {
				args = []string{"--target", c.target}
			}
			out, code := checkRetainIn(t, c.files, args...)
			if c.target == "" && code != 0 {
				t.Errorf("exit %d\n%s", code, out)
			}
			// the disabled list in the summary names the id too: look for the line
			if c.silent && strings.Contains(out, "warning: VAR RETAIN is kept by nothing for") {
				t.Errorf("warns\n%s", out)
			}
			for _, w := range c.want {
				if !strings.Contains(out, w) {
					t.Errorf("no %q\n%s", w, out)
				}
			}
		})
	}
}
