package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// What the import calls carried passes naut check and goes back the SAME: a
// negative constant as ladder, and a rung nautilus cannot run (a BOOL into a
// number) as its Logix text.
func TestLogixImportOfNegativeConstantsChecksAndDiffsClean(t *testing.T) {
	rungs := []string{"XIC(D.1)MOVE(-1,N);", "ADD(-1,N,N);", "SUB(N,-1,N);", "MUL(S,-3,N);", "DIV(N,-2,N);", "MOVE(-1.5,R1);",
		"LIMIT(0,-1,N)MOVE(3,Q);", "EQ(N,-1)MOVE(3,Q);", "XIC(D.1)MOVE(D.3,N);", "XIC(D.1)EQ(D.3,N)MOVE(3,Q);"}
	head, rest, _ := strings.Cut(storeConvL5X, "<RLLContent>")
	_, tail, _ := strings.Cut(rest, "</RLLContent>")
	var b strings.Builder
	for i, r := range rungs {
		fmt.Fprintf(&b, "<Rung Number=\"%d\" Type=\"N\"><Text><![CDATA[%s]]></Text></Rung>\n", i, r)
	}
	dir := t.TempDir()
	up, proj := filepath.Join(dir, "up.L5X"), filepath.Join(dir, "p")
	if err := os.WriteFile(up, []byte(head+"<RLLContent>\n"+b.String()+"</RLLContent>"+tail), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		name, want string
		code       int
		run        func() int
	}{
		{"import", "10 rungs, 10 carried", 0, func() int { return runLogixImport([]string{"--project", proj, up}) }},
		{"check", "0 with errors", 0, func() int { return runCheck([]string{proj}) }},
		// The small export itself is not all of a controller, so other items differ.
		{"diff", "SAME            routine Main/MainRoutine", 1, func() int { return runLogixDiff([]string{"--project", proj, "-v", up}) }},
	} {
		out, code := capture(t, func() int {
			errOut, code := captureStderr(t, step.run)
			os.Stdout.WriteString(errOut)
			return code
		})
		if code != step.code || !strings.Contains(out, step.want) {
			t.Fatalf("%s: exit %d, want %q:\n%s", step.name, code, step.want, out)
		}
	}
	src, err := os.ReadFile(filepath.Join(proj, "Main.ld"))
	if err != nil || strings.Count(string(src), "@logix verbatim text:") != 2 {
		t.Errorf("want two rungs as Logix text (%v):\n%s", err, src)
	}
}
