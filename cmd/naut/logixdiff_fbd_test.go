package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fbdUpload is the importer's FBD export without the parts the diff does not
// compare yet (off-sheet connectors and feedback wires), which are known
// limits: such a routine is REFUSED.
func fbdUpload(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../logix/importer/testdata/fbd.L5X")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	conn := regexp.MustCompile(`<(OCon|ICon|FeedbackWire)\b|(To|From)ID="(13|60)"`)
	for _, ln := range strings.Split(string(raw), "\n") {
		if !conn.MatchString(ln) {
			out = append(out, ln)
		}
	}
	p := filepath.Join(t.TempDir(), "fbd.L5X")
	if err := os.WriteFile(p, []byte(strings.Join(out, "\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// An FBD routine is compared through the CLI (it is rendered as its routine
// partial, with the upload's names for the program tags the import promoted):
// the compare reaches blocks and wires, a rewired pin is named, and the
// declarations, which FBD does not render offline, are REFUSED.
func TestLogixDiffFBDThroughTheCLI(t *testing.T) {
	up := fbdUpload(t)
	dir := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
	raw, _ := os.ReadFile(up)
	s := string(raw)
	at := strings.Index(s, `<Wire FromID=`)
	if at < 0 {
		t.Fatal("no wire in the fixture")
	}
	m := regexp.MustCompile(`ToParam="([A-Za-z0-9_]+)"`).FindStringSubmatchIndex(s[at:])
	if m == nil {
		t.Fatal("no ToParam on the first wire")
	}
	bad := filepath.Join(t.TempDir(), "bad.L5X")
	os.WriteFile(bad, []byte(s[:at+m[2]]+"Zzz"+s[at+m[3]:]), 0o644)
	stdout, stderr, code := diffRun(t, dir, bad)
	if code != 3 || !strings.Contains(stdout, "FBD wire in the upload only") || !strings.Contains(stdout, ".zzz") {
		t.Fatalf("exit %d, want 3 naming the rewired pin:\n%s\n%s", code, stdout, stderr)
	}
	if strings.Contains(stdout, "CHANGED         routine Line/Logic") == false && strings.Contains(stdout, "REFUSED         routine Line/Logic") == false {
		t.Fatalf("the FBD routine has no verdict:\n%s", stdout)
	}
}

// An off-sheet connector is a known limit: the routine is REFUSED, not SAME.
func TestLogixDiffFBDConnectorIsRefused(t *testing.T) {
	up, _ := filepath.Abs("../../logix/importer/testdata/fbd.L5X")
	dir := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
	stdout, _, _ := diffRun(t, dir, up)
	if !strings.Contains(stdout, "REFUSED         routine Line/Logic\n    upload FBD: FBD element OCon is not compared") {
		t.Fatalf("lacks the connector refusal:\n%s", stdout)
	}
}

// Writer drift the importer's own fixture showed: a literal the upload
// spelled `3` (into a compare against a converted DINT) was written back as
// `3.0`, and a BNOT whose In had no wire got an IRef 0 wired to it. Neither
// is a difference now: the diff names no operand and no wire.
func TestLogixDiffFBDLiteralSpellingAndUnwiredBNOTRoundTrip(t *testing.T) {
	up := fbdUpload(t)
	dir := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, up}) })
	stdout, _, _ := diffRun(t, dir, up)
	for _, bad := range []string{"FBD operand reference", "FBD wire in"} {
		if strings.Contains(stdout, bad) {
			t.Fatalf("round trip drifted (%q):\n%s", bad, stdout)
		}
	}
}

// A BNOT whose In IS wired from a literal 0 (an IRef the upload drew) keeps
// that wire; only an In with no wire at all writes back unwired.
func TestLogixDiffFBDBNOTWiredFromLiteralZeroKeepsItsWire(t *testing.T) {
	up := fbdUpload(t)
	raw, _ := os.ReadFile(up)
	s := string(raw)
	at := strings.Index(s, `<Block Type="BNOT" ID="70"`)
	if at < 0 {
		t.Fatal("no BNOT 70 in the fixture")
	}
	s = s[:at] + `<IRef ID="900" X="60" Y="100" Operand="0" HideDesc="false"/>` + "\n" + `<Wire FromID="900" ToID="70" ToParam="In"/>` + "\n" + s[at:]
	wired := filepath.Join(t.TempDir(), "wired.L5X")
	os.WriteFile(wired, []byte(s), 0o644)
	dir := filepath.Join(t.TempDir(), "proj")
	captureStdout(t, func() int { return runLogixImport([]string{"--project", dir, wired}) })
	stdout, _, _ := diffRun(t, dir, wired)
	for _, bad := range []string{"FBD operand reference", "FBD wire in"} {
		if strings.Contains(stdout, bad) {
			t.Fatalf("the wired literal 0 was dropped or moved (%q):\n%s", bad, stdout)
		}
	}
}
