package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// followProject is a new minimal project with a pump added: it has a plant
// to draw and no screens yet.
func followProject(t *testing.T) string {
	t.Helper()
	t.Chdir(t.TempDir())
	if code := quietly(func() int { return runNew([]string{"plant", "--template", "minimal", "--no-input"}) }); code != 0 {
		t.Fatalf("naut new: exit %d", code)
	}
	if code := runEquipmentAdd([]string{"Pump", "plant"}, io.Discard); code != 0 {
		t.Fatalf("naut equipment add: exit %d", code)
	}
	// an area to draw: equipment add leaves the plant without one
	pf := filepath.Join("plant", "plant.yaml")
	raw := readFile(t, "plant", "plant.yaml")
	raw = strings.Replace(raw, "equipment:\n", "areas: [{ id: Station }]\nequipment:\n", 1)
	raw = strings.Replace(raw, "{ id: P101,", "{ id: P101, area: Station,", 1)
	if err := os.WriteFile(pf, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	return "plant"
}

// The first screen a command writes changes what AGENTS.md covers: the
// command refreshes naut's block, leaving the notes around it, and the
// project still passes its check.
func TestHMISchemeRefreshesAgentsMD(t *testing.T) {
	dir := followProject(t)
	ap := filepath.Join(dir, "AGENTS.md")
	old := "# Ours\n\n" + readFile(t, dir, "AGENTS.md") + "\nOur own note.\n"
	if err := os.WriteFile(ap, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	claude := readFile(t, dir, "CLAUDE.md")
	out := captureStdout(t, func() int { return runHMIScheme([]string{dir}) })
	if !strings.Contains(out, "updated AGENTS.md: screens guidance\n") {
		t.Errorf("output lacks the refresh line:\n%s", out)
	}
	got := readFile(t, dir, "AGENTS.md")
	if !strings.HasPrefix(got, "# Ours\n\n") || !strings.HasSuffix(got, "\nOur own note.\n") {
		t.Errorf("text outside the block changed:\n%s", got)
	}
	if w := agentsWarnings(dir); len(w) != 0 {
		t.Errorf("warnings after the scheme: %v", w)
	}
	if readFile(t, dir, "CLAUDE.md") != claude {
		t.Error("CLAUDE.md changed")
	}
}

// An edited block is the person's: it stays byte for byte, and check says
// what it can tell about it.
func TestHMISchemeLeavesAnEditedAgentsMD(t *testing.T) {
	dir := followProject(t)
	ap := filepath.Join(dir, "AGENTS.md")
	edited := strings.Replace(readFile(t, dir, "AGENTS.md"), agentsEndMark, "Edited inside.\n"+agentsEndMark, 1)
	if err := os.WriteFile(ap, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	out := captureStdout(t, func() int { return runHMIScheme([]string{dir}) })
	if strings.Contains(out, "AGENTS.md") {
		t.Errorf("output mentions AGENTS.md:\n%s", out)
	}
	if readFile(t, dir, "AGENTS.md") != edited {
		t.Error("an edited AGENTS.md was rewritten")
	}
	w := strings.Join(agentsWarnings(dir), "\n")
	if !strings.Contains(w, "is not what this naut writes") || strings.Contains(w, "older than this naut") {
		t.Errorf("warning: %s", w)
	}
}

// A screen added by hand: the warning names what the guidance does not
// cover and does not call it old.
func TestAgentsWarningNamesWhatTheProjectGained(t *testing.T) {
	dir := followProject(t)
	if err := os.WriteFile(filepath.Join(dir, "main.mimic.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	w := agentsWarnings(dir)
	if len(w) != 1 || !strings.Contains(w[0], "does not cover screens, which the project now uses") {
		t.Errorf("warnings: %q", w)
	}
}

// devices add brings a profile, which the guidance has a section for.
func TestDevicesAddRefreshesAgentsMD(t *testing.T) {
	dir := followProject(t)
	var out strings.Builder
	if code := runDevicesAdd([]string{"abb-acs580-fmbt21", dir}, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "updated AGENTS.md: devices guidance\n") {
		t.Errorf("output: %s", out.String())
	}
	if w := agentsWarnings(dir); len(w) != 0 {
		t.Errorf("warnings: %v", w)
	}
}

// Line endings outside the block are the person's: a file that mixes them
// keeps every byte there.
func TestAgentsRefreshKeepsLineEndingsOutsideTheBlock(t *testing.T) {
	dir := followProject(t)
	ap := filepath.Join(dir, "AGENTS.md")
	block := readFile(t, dir, "AGENTS.md")
	for _, c := range []struct{ name, block string }{{"lf block", block}, {"crlf block", strings.ReplaceAll(block, "\n", "\r\n")}} {
		head, tail := "# Ours\r\nplain\n", "\nnote\r\nlast\n"
		if err := os.WriteFile(ap, []byte(head+c.block+tail), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(dir, "profiles")); err != nil {
			t.Fatal(err)
		}
		if code := runDevicesAdd([]string{"abb-acs580-fmbt21", dir}, io.Discard); code != 0 {
			t.Fatalf("%s: exit %d", c.name, code)
		}
		got := readFile(t, dir, "AGENTS.md")
		if !strings.HasPrefix(got, head+"<!-- nautilus:begin") || !strings.HasSuffix(got, agentsEndMark+c.block[strings.LastIndex(c.block, agentsEndMark)+len(agentsEndMark):]+tail) {
			t.Errorf("%s: text outside the block changed: %q ... %q", c.name, got[:60], got[len(got)-60:])
		}
		inside := strings.TrimSuffix(strings.TrimPrefix(got, head), tail)
		lines, crlfs := strings.Count(inside, "\n"), strings.Count(inside, "\r\n")
		if want := map[bool]int{true: lines, false: 0}[strings.Contains(c.block, "\r\n")]; crlfs != want {
			t.Errorf("%s: %d of the block's %d lines end in CRLF, want %d", c.name, crlfs, lines, want)
		}
		if w := agentsWarnings(dir); len(w) != 0 {
			t.Errorf("%s: %v", c.name, w)
		}
	}
}

// A symlinked AGENTS.md is not written through.
func TestAgentsRefreshLeavesASymlink(t *testing.T) {
	dir := followProject(t)
	ap := filepath.Join(dir, "AGENTS.md")
	target := filepath.Join(t.TempDir(), "shared.md")
	old := readFile(t, dir, "AGENTS.md")
	if err := os.WriteFile(target, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ap); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, ap); err != nil {
		t.Skip(err)
	}
	if code := runDevicesAdd([]string{"abb-acs580-fmbt21", dir}, io.Discard); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if readFile(t, filepath.Dir(target), "shared.md") != old {
		t.Error("written through the symlink")
	}
	if fi, err := os.Lstat(ap); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the symlink was replaced: %v", err)
	}
}

// equipment add brings ST into a ladder project, which refreshes too.
func TestEquipmentAddRefreshesAgentsMD(t *testing.T) {
	t.Chdir(t.TempDir())
	if code := quietly(func() int {
		return runNew([]string{"plant", "--template", "minimal", "--language", "ld", "--no-input"})
	}); code != 0 {
		t.Fatalf("naut new: exit %d", code)
	}
	var out strings.Builder
	if code := runEquipmentAdd([]string{"Pump", "plant"}, &out); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "updated AGENTS.md: ST guidance\n") {
		t.Errorf("output: %s", out.String())
	}
	if w := agentsWarnings("plant"); len(w) != 0 {
		t.Errorf("warnings: %v", w)
	}
}
