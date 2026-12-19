package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/eip/logixserver"
)

// naut test --target logix seeds, writes and reads a tag the controller has
// under an IEC keyword by the project's name for it: a controller tag
// (retain, the project's retain_), a program's own (of) and a member (to).
func TestLogixLiveTestNamesKeywordTags(t *testing.T) {
	host, port, em := emulateSpec(t, &logixserver.TagSurfaceSpec{
		ControllerName: "Mini",
		Templates: []logixserver.TemplateSpec{{Name: "Mail", Members: []logixserver.MemberSpec{
			{Name: "to", Datatype: "DINT"}, {Name: "Id", Datatype: "DINT"},
		}}},
		Symbols: []logixserver.SymbolSpec{
			{Name: "retain", Datatype: "DINT"},
			{Name: "Program:Line", Program: true},
			{Name: "of", Scope: "Program:Line", Datatype: "DINT"},
			{Name: "m1", Scope: "Program:Line", Datatype: "Mail"},
		},
		Tags: []logixserver.TagSpec{
			{Path: "retain", Datatype: "DINT"},
			{Path: "Program:Line.of", Datatype: "DINT"},
			{Path: "Program:Line.m1.to", Datatype: "DINT"},
			{Path: "Program:Line.m1.Id", Datatype: "DINT"},
		},
	})
	dir := t.TempDir()
	for name, text := range map[string]string{
		"lib/types.st": "TYPE\n  Mail : STRUCT\n    to_ : DINT;\n    Id : DINT;\n  END_STRUCT;\nEND_TYPE\n",
		"Line.st":      "PROGRAM Line\nVAR\n  of_ : DINT;\n  m1 : Mail;\nEND_VAR\nm1.Id := retain_;\nEND_PROGRAM\n",
		"nautilus.yaml": "name: mini\ntasks:\n  - { program: Line.st, scan: 100ms }\ntags:\n  - { name: retain_, role: input, type: DINT, init: 3 }\n" +
			"target:\n  logix:\n    controller: Mini\n    processor: 1756-L85E\n    revision: \"38.11\"\n    host: " + host + "\n    port: " + port + "\n    writes: allowed\n",
		"line_test.yaml": "tests:\n  - name: keyword names\n    steps:\n      - scans: 1\n        expect: { retain_: 3 }\n" +
			"      - given: { retain_: 4, of_: 5, m1.to_: 6 }\n        scans: 1\n        expect: { retain_: 4, of_: 5, m1.to_: 6 }\n",
	} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	liveTarget = nil
	t.Cleanup(func() {
		if liveStop != nil {
			liveStop()
		}
		liveTarget, liveStop = nil, nil
	})
	var said string
	code := 0
	out := captureStdout(t, func() int {
		said, code = captureStderr(t, func() int { return runTest([]string{"--target", "logix", dir}) })
		return code
	})
	if code != 0 || !strings.Contains(out+said, "1 passed") {
		t.Errorf("naut test --target logix = %d\n%s%s", code, out, said)
	}
	for path, want := range map[string]string{"retain": "4", "Program:Line.of": "5", "Program:Line.m1.to": "6", "Program:Line.m1.Id": "0"} {
		if _, v, _ := em.Store.Resolve(path); fmt.Sprint(v) != want {
			t.Errorf("the controller holds %s = %v, want %s", path, v, want)
		}
	}
}

// A scenario's name is the controller tag's, else the program's own; a
// program can be named by a keyword too (Retain, the project's Retain_).
func TestLiveNames(t *testing.T) {
	served := func(name string) (string, bool) {
		s, ok := map[string]string{"retain_": "retain", "Retain__Speed": "Retain_Speed", "Retain__retain_": "Retain_retain"}[name]
		return s, ok
	}
	other := func(name string) string { return "other " + name }
	for _, program := range []string{"Retain", "Retain_"} {
		resolve := liveNames(served, program, other)
		for name, want := range map[string]string{"retain_": "retain", "Speed": "Retain_Speed", "Nope": "other Nope"} {
			if got := resolve(name); got != want {
				t.Errorf("program %s: %s = %s, want %s", program, name, got, want)
			}
		}
	}
	if got := liveNames(served, "", other)("Speed"); got != "other Speed" {
		t.Errorf("no program: %s", got)
	}
}
