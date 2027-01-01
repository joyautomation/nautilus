package main

import (
	"flag"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/internal/hmicheck"
	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/reqs"
	"github.com/joyautomation/nautilus/lang/lint"
	"github.com/joyautomation/nautilus/logix/writer"
)

var updateIDs = flag.Bool("update-ids", false, "rewrite testdata/check-ids.golden")

// ioCodes are the I/O list's IDs (design §6), from its one table.
var ioCodes = func() []string {
	var out []string
	for _, r := range iolist.Rules {
		out = append(out, r.ID)
	}
	return out
}()

func allCheckIDs() []string {
	var out []string
	for _, c := range checkIDs {
		out = append(out, c.ID)
	}
	for _, r := range writer.Rules {
		out = append(out, r.ID)
	}
	for _, r := range lint.Rules {
		out = append(out, r.ID)
	}
	out = append(out, ioCodes...)
	for _, r := range reqs.Rules {
		out = append(out, r.ID)
	}
	sort.Strings(out)
	return out
}

// Every ID is pinned: renaming or dropping one is a diff in the golden
// file, because @allow lines and agents key on them. Regenerate with
// go test ./cmd/naut -run CheckIDs -update-ids and read the diff.
func TestCheckIDsGolden(t *testing.T) {
	got := strings.Join(allCheckIDs(), "\n") + "\n"
	if *updateIDs {
		if err := os.WriteFile("testdata/check-ids.golden", []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("testdata/check-ids.golden")
	if err != nil {
		t.Fatal(err)
	}
	if string(want) != got {
		t.Errorf("the set of diagnostic IDs changed (an ID is never renamed or dropped; a new one is added with -update-ids):\n got:\n%s\nwant:\n%s", got, want)
	}
}

// Every ID literal at a site that reports is in the table, and every ID in
// the table is used: no site invents an ID the golden file misses.
func TestCheckIDsAreRegistered(t *testing.T) {
	re := regexp.MustCompile(`"([a-z0-9-]+/[a-z0-9-]+)"`)
	site := regexp.MustCompile(`\b(?:dw|de|dwf|def|dbare|dposf|dbarepos|hmiDiag)\(|ID:|\bid :?= `)
	known := map[string]bool{}
	for _, c := range checkIDs {
		known[c.ID] = true
	}
	// A project.SimError brings its ID along.
	used := map[string]bool{project.SimOutsideProject: true, project.SimUndecidedKey: true, project.SimUndecidedDriver: true}
	for _, f := range []string{"check.go", "hmi.go", "checkjson.go", "check_manifestfiles.go", "stylecmd.go", "renderallow.go", "retaincheck.go", "retaininstance.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(b), "\n") {
			if !site.MatchString(line) {
				continue
			}
			for _, m := range re.FindAllStringSubmatch(line, -1) {
				if strings.Contains(m[1], ".") {
					continue
				}
				used[m[1]] = true
				if !known[m[1]] {
					t.Errorf("%s: %q is not in checkIDs", f, m[1])
				}
			}
		}
	}
	// A screen's warnings bring their rule along (hmicheck), and
	// hmi/render-warning is what switches them all off.
	used[renderWarningRule] = true
	used[allowUnusedRule], used[lint.NoReasonRule], used[substituteAckRule] = true, true, true
	for _, r := range hmicheck.WarningRules {
		used[r] = true
	}
	for id := range known {
		if !used[id] {
			t.Errorf("checkIDs lists %q, which no site reports", id)
		}
	}
}
