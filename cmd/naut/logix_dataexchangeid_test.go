package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// An alias tag's DataExchangeId goes round: the tag file's logix:
// data-exchange-id is written on that alias tag, naut logix import of the
// export writes it back into the tag file, and a second write gives each
// alias tag its own again. So do target.logix.controller-attributes. logix
// diff pins a DataExchangeId's value, so each GUID is checked here by tag.
func TestLogixAliasTagDataExchangeIDRoundTrip(t *testing.T) {
	const (
		startID = "{0A1B2C3D-1111-4222-8333-444455556666}"
		stopID  = "{9F8E7D6C-7777-4888-9999-AAAABBBBCCCC}"
		ctrlID  = "{12345678-ABCD-4EF0-8123-456789ABCDEF}"
	)
	wantCtrl := map[string]string{"AutoDiagsEnabled": "false", "WebServerEnabled": "false", "InhibitAutomaticFirmwareUpdate": "1", "DataExchangeId": ctrlID}
	hw, err := os.ReadFile(filepath.Join("..", "..", "lang", "l5x", "testdata", "ioline.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	dir := writeFiles(t, map[string]string{
		"nautilus.yaml": `name: seal
tasks:
  - program: Seal.ld
    scan: 100ms
tags:
  - { name: StartPB, role: input, init: false, alias: "Local:1:I.Data.3", logix: { data-exchange-id: "` + startID + `" } }
  - { name: StopPB, role: input, init: false, alias: "Local:1:I.Data.4", logix: { data-exchange-id: "` + stopID + `" } }
  - { name: RunCmd, role: output, init: false, alias: "Local:2:O.Data.0" }
target:
  logix:
    controller: Line
    hardware: io/rack.L5X
    controller-attributes:
      AutoDiagsEnabled: "false"
      InhibitAutomaticFirmwareUpdate: "1"
      DataExchangeId: "` + ctrlID + `"
`,
		"io/rack.L5X": string(hw),
		"Seal.ld": `PROGRAM Seal
LD
  RUNG seal (* the start latches the run until the stop *) [ StartPB | RunCmd ] /StopPB ( RunCmd )
END_LD
END_PROGRAM
`,
	})
	write := func(src, out string) map[string]string {
		t.Helper()
		var c int
		e, _ := captureStderr(t, func() int {
			captureStdout(t, func() int {
				c = runLogixWrite([]string{src, "-o", out})
				return c
			})
			return c
		})
		if c != 0 {
			t.Fatalf("write %s: %d %s", src, c, e)
		}
		raw, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		f, err := l5x.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		ids := map[string]string{}
		for _, tg := range f.Controller.Tags {
			ids[tg.Name] = tg.DataExchangeID
		}
		for k, v := range wantCtrl {
			if f.Controller.Attrs[k] != v {
				t.Errorf("write %s: controller %s = %q, want %q", src, k, f.Controller.Attrs[k], v)
			}
		}
		return ids
	}
	up := filepath.Join(t.TempDir(), "up.L5X")
	want := map[string]string{"StartPB": startID, "StopPB": stopID, "RunCmd": ""}
	if got := write(filepath.Join(dir, "Seal.ld"), up); !sameIDs(got, want) {
		t.Fatalf("the first write: %v, want %v", got, want)
	}

	proj := importOf(t, up)
	tags, _ := os.ReadFile(filepath.Join(proj, "tags", "logix.yaml"))
	for name, id := range map[string]string{"StartPB": startID, "StopPB": stopID} {
		if !regexp.MustCompile(`name: ` + name + `\b[^\n]*data-exchange-id: "` + regexp.QuoteMeta(id) + `"`).Match(tags) {
			t.Errorf("the imported tag file lacks %s's %s:\n%s", name, id, tags)
		}
	}
	if regexp.MustCompile(`name: RunCmd\b[^\n]*data-exchange-id`).Match(tags) {
		t.Errorf("RunCmd has a data-exchange-id it never had:\n%s", tags)
	}

	man, _ := os.ReadFile(filepath.Join(proj, "nautilus.yaml"))
	ca := regexp.MustCompile(`(?m)^    controller-attributes:\n((?:      .*\n)*)`).FindSubmatch(man)
	if wantCA := "      AutoDiagsEnabled: \"false\"\n      DataExchangeId: \"" + ctrlID + "\"\n      InhibitAutomaticFirmwareUpdate: \"1\"\n"; ca == nil || string(ca[1]) != wantCA {
		t.Errorf("the imported manifest's controller-attributes:\n%s\nwant\n%s", man, wantCA)
	}

	out, code := diffAll(t, proj, up)
	if code != 0 {
		t.Errorf("diff exit %d:\n%s", code, out)
	}
	srcs, _ := filepath.Glob(filepath.Join(proj, "*.ld"))
	if len(srcs) != 1 {
		t.Fatalf("imported programs: %v", srcs)
	}
	if got := write(srcs[0], filepath.Join(t.TempDir(), "again.L5X")); !sameIDs(got, want) {
		t.Errorf("the write of the import: %v, want %v", got, want)
	}
}

func sameIDs(got, want map[string]string) bool {
	for k, v := range want {
		if got[k] != v {
			return false
		}
	}
	return true
}

// naut logix deploy sends target.logix.controller-attributes too: the
// deploy builds its own writer options from the manifest.
func TestLogixDeployCarriesControllerAttributes(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, url, stop := newFakeLogixd(t)
	defer stop()
	const id = "{12345678-ABCD-4EF0-8123-456789ABCDEF}"
	dir := writeFiles(t, map[string]string{
		"nautilus.yaml": fillManifest(url, "    controller-attributes: { WebServerEnabled: \"true\", InhibitAutomaticFirmwareUpdate: \"1\", DataExchangeId: \""+id+"\" }\n"),
		"Fill.ld":       fillLadder,
	})
	got := deployed(t, f, dir).Controller.Attrs
	for k, v := range map[string]string{"AutoDiagsEnabled": "true", "WebServerEnabled": "true", "InhibitAutomaticFirmwareUpdate": "1", "DataExchangeId": id} {
		if got[k] != v {
			t.Errorf("deployed controller %s = %q, want %q", k, got[k], v)
		}
	}
}

// naut check refuses a controller-attributes key the target processor's
// family has no attribute for, by name, as the write would.
func TestCheckRefusesControllerAttributesTheFamilyLacks(t *testing.T) {
	dir := writeFiles(t, map[string]string{
		"nautilus.yaml": fillManifest("", "    processor: 1769-L16ER-BB1B\n    controller-attributes: { WebServerEnabled: \"true\" }\n"),
		"Fill.ld":       fillLadder,
	})
	out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) })
	if code != 1 || !strings.Contains(out, "WebServerEnabled: a 1769-L16ER-BB1B's controller has no such attribute") {
		t.Fatalf("exit %d\n%s", code, out)
	}
	dir = writeFiles(t, map[string]string{
		"nautilus.yaml": fillManifest("", "    processor: 1756-L85E\n    controller-attributes: { WebServerEnabled: \"true\" }\n"),
		"Fill.ld":       fillLadder,
	})
	if out, code := capture(t, func() int { return runCheck([]string{"--target", "logix", dir}) }); strings.Contains(out, "controller-attributes") {
		t.Fatalf("an L85E's WebServerEnabled: exit %d\n%s", code, out)
	}
}
