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

// A skipped acceptance test in `naut test -json` reads as skip, not fail.
func TestNautJSONSkippedReadsAsSkip(t *testing.T) {
	r := &Results{Naut: map[string]map[string]Status{}}
	in := `{"root":"p","name":"ok","passed":true,"status":"passed"}
{"root":"p","name":"off","passed":false,"skipped":true,"status":"skipped"}
{"root":"p","name":"bad","passed":false,"status":"failed"}
`
	if err := r.readNautJSON(strings.NewReader(in)); err != nil {
		t.Fatal(err)
	}
	got := r.Naut["p"]
	if got["ok"] != Pass || got["off"] != Skip || got["bad"] != Fail {
		t.Fatalf("statuses = %v, want ok=pass off=skip bad=fail", got)
	}
}
