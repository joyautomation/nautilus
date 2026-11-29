package main

import (
	"os"
	"strings"
	"testing"
)

// #1507: a claim that cites an acceptance test switched off by `skip:` is
// not backed by it; the check reports it as missing, and a live test is
// still accepted.
func TestClaimOnASkippedAcceptanceTestIsNotBacked(t *testing.T) {
	root := t.TempDir()
	dir := root + "/proj"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	suite := "tests:\n  - name: live one\n    scans: 1\n  - name: parked one\n    skip: waiting for the sensor\n    scans: 1\n"
	if err := os.WriteFile(dir+"/a_test.yaml", []byte(suite), 0o644); err != nil {
		t.Fatal(err)
	}
	c := &checker{root: root, funcs: map[string]map[string]bool{}, suite: map[string]map[string]bool{}}
	for _, name := range []string{"live one", "parked one"} {
		r, err := parseRef("naut proj " + name)
		if err != nil {
			t.Fatal(err)
		}
		c.checkRef("X-001", r)
	}
	if len(c.errs) != 1 || !strings.Contains(c.errs[0], `no test named "parked one"`) {
		t.Fatalf("errs = %v, want only the parked test refused", c.errs)
	}
}
