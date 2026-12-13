package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/logix/facade"
	"github.com/joyautomation/nautilus/logix/logixd"
)

// The editor's download, like naut logix write and deploy, says nothing
// about the Local module of a project that has a hardware configuration:
// the configuration's own Local module is written, not the 1756-L85E's.
// Here a CompactLogix 5370 L1 at v36, for which nautilus has no row of
// its own (only v38), with its hardware configuration.
func TestLogixServeDownloadNoLocalModuleWarningWithHardware(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	f, agent, stop := newFakeLogixd(t)
	defer stop()
	f.controllerL5X = emptyLine
	raw, err := os.ReadFile(filepath.Join("..", "..", "logix", "writer", "testdata", "local", "1769-L16ER-BB1B.L5X"))
	if err != nil {
		t.Fatal(err)
	}
	hw := strings.Replace(string(raw), `Major="38" Minor="11" ParentModule="Local"`, `Major="36" Minor="11" ParentModule="Local"`, 1)
	dir := t.TempDir()
	extra := "    comm-path: AB_ETH-1\\10.0.0.5\\Backplane\\0\n    downloads: allowed\n    processor: 1769-L16ER-BB1B\n    revision: \"36.11\"\n    hardware: hw.L5X\n"
	for name, body := range map[string]string{"nautilus.yaml": fillManifest(agent, extra), "Fill.ld": fillLadder, "hw.L5X": hw} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p, err := loadLogixProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logs []string
	stderr, _ := captureStderr(t, func() int {
		plane, release := logixProgramPlane(dir, p, logixd.New(agent, ""))
		defer release()
		_, _ = plane.Download(context.Background(), fillLadder, facade.DownloadOptions{ProgramMode: true, Confirm: "Line"}, func(s string) {
			mu.Lock()
			logs = append(logs, s)
			mu.Unlock()
		})
		return 0
	})
	all := strings.Join(logs, "\n") + stderr
	if !strings.Contains(strings.Join(f.seen, " "), "/download") {
		t.Fatalf("no download reached the agent:\n%s", all)
	}
	if strings.Contains(all, "1756-L85E's") {
		t.Errorf("a Local module warning for a project with hardware:\n%s", all)
	}
}
