package main

import "testing"

func TestCompileFileReportsEveryLoweringError(t *testing.T) {
	src := "PROGRAM P\nVAR x : INT; END_VAR\nx := ghost;\nx := ghost;\nx := other;\nEND_PROGRAM"
	res := compileFile(src, "", nil, nil)
	if !res.failed || len(res.more) != 1 {
		t.Fatalf("want first + 1 more, got failed=%v more=%d", res.failed, len(res.more))
	}
	if res.pos.Line != 3 || res.more[0].pos.Line != 5 {
		t.Fatalf("lines: %d, %d", res.pos.Line, res.more[0].pos.Line)
	}
}
