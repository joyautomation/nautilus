package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// #1758: a download confirmed by flags (--yes --confirm NAME: what a
// script, a pipeline or a shell history can type) goes only to a target
// whose manifest says target.logix.downloads: allowed. The default is
// refused, and allowed never weakens the download's own checks.

const flagPath = `AB_ETH-1\10.0.0.5\Backplane\0`

// flagProject is the Line project at flagPath, with downloads: as given
// ("" leaves the key out).
func flagProject(t *testing.T, agent, downloads string) string {
	t.Helper()
	return flagProjectAt(t, agent, flagPath, downloads)
}

// flagProjectAt is flagProject with the comm path given ("" leaves it
// out).
func flagProjectAt(t *testing.T, agent, path, downloads string) string {
	t.Helper()
	extra := ""
	if path != "" {
		extra += "    comm-path: " + path + "\n"
	}
	if downloads != "" {
		extra += "    downloads: " + downloads + "\n"
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(fillManifest(agent, extra)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Fill.ld"), []byte(fillLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// sent says whether the fake agent was asked to download or to change
// the controller's mode.
func sent(f *fakeLogixd) bool {
	for _, seen := range f.seen {
		if strings.HasSuffix(seen, "/download") || (strings.HasPrefix(seen, "POST") && strings.HasSuffix(seen, "/mode")) {
			return true
		}
	}
	return false
}

func TestLogixDeployFlagDownloadGate(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	loud := "DOWNLOAD CONFIRMED BY FLAGS of Line at " + flagPath + " (target.logix.downloads: allowed)"
	for _, c := range []struct {
		name, downloads, mode string
		args                  []string
		code                  int
		sends                 bool
		stdout, stderr        []string
		noAgent               bool // refused before the agent is asked anything
		noPath                bool // the manifest sets no comm-path
		holds                 string
	}{
		{
			// The opt-in decides first: no plan refusal makes it exit 1.
			name: "key absent, no --program-mode on a controller in Run: refused by the key", mode: "Run",
			args: []string{"--download", "--yes", "--confirm", "Line"}, code: 4,
			stdout: []string{"DOWNLOAD to Line at " + flagPath, "downloads confirmed by flags: refused (target.logix.downloads)"},
			stderr: []string{"refusing a download confirmed by flags of Line", "target.logix.downloads: allowed"},
		},
		{
			name: "key absent, a controller holding another project: refused by the key", mode: "Run",
			holds: strings.Replace(emptyLine, `Name="Line"`, `Name="Boiler"`, 1),
			args:  []string{"--download", "--yes", "--program-mode", "--confirm", "Boiler"}, code: 4,
			stdout: []string{"REFUSED: the controller holds project \"Boiler\""},
			stderr: []string{"refusing a download confirmed by flags of Boiler", "target.logix.downloads: allowed"},
		},
		{
			name: "allowed, no comm-path in the manifest, --comm-path given: refused before the agent", downloads: "allowed", mode: "Run", noPath: true,
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line", "--comm-path", flagPath}, code: 4, noAgent: true,
			stderr: []string{"refusing a download confirmed by flags at --comm-path", "nothing sent"},
		},
		{
			name: "key absent: refused after the plan", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line"}, code: 4,
			stdout: []string{"DOWNLOAD to Line at " + flagPath, "downloads confirmed by flags: refused (target.logix.downloads)"},
			stderr: []string{"refusing a download confirmed by flags of Line", "target.logix.downloads: allowed", "nothing sent"},
		},
		{
			name: "refused: refused after the plan", downloads: "refused", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line"}, code: 4,
			stdout: []string{"DOWNLOAD to Line at " + flagPath, "downloads confirmed by flags: refused (target.logix.downloads)"},
			stderr: []string{"refusing a download confirmed by flags of Line", "nothing sent"},
		},
		{
			// The controller never takes what the fake is sent, so the
			// verify fails after the download: it was sent.
			name: "allowed: sent, with the loud line", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line"}, code: 1, sends: true,
			stdout: []string{"downloads confirmed by flags: allowed (target.logix.downloads)", loud},
		},
		{
			// Typed at a prompt, a controller already stopped needs no
			// name; confirmed by flags, it always does.
			name: "allowed, controller in Program, no --confirm: refused", downloads: "allowed", mode: "Program",
			args: []string{"--download", "--yes"}, code: 1,
			stderr: []string{"a download confirmed by flags needs the controller's name typed: --confirm Line", "nothing sent"},
		},
		{
			name: "allowed, controller in Run, no --confirm: refused", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode"}, code: 1,
			stderr: []string{"--confirm Line", "nothing sent"},
		},
		{
			name: "allowed, wrong name: refused", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "line"}, code: 1,
			stderr: []string{`the confirmation "line" is not the controller's name "Line"`},
		},
		{
			name: "allowed, --comm-path elsewhere: refused before the agent", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line", "--comm-path", `AB_ETH-1\10.0.0.6\Backplane\0`}, code: 4, noAgent: true,
			stderr: []string{`refusing a download confirmed by flags at --comm-path AB_ETH-1\10.0.0.6\Backplane\0`, "nothing sent"},
		},
		{
			name: "allowed, --comm-path the target's: sent", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line", "--comm-path", strings.ToLower(flagPath)}, code: 1, sends: true,
		},
		{
			name: "a value neither allowed nor refused: refused before the agent", downloads: "yes", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line"}, code: 2, noAgent: true,
			stderr: []string{`target.logix.downloads: "yes" is neither allowed nor refused`},
		},
		{
			name: "no --yes: the plan says so, and the hint names the key", mode: "Run",
			args: []string{"--download"}, code: 2,
			stdout: []string{"downloads confirmed by flags: refused (target.logix.downloads)"},
			stderr: []string{"refusing a download without --yes", "set\n  target.logix.downloads: allowed"},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.mode = emptyLine, c.mode
			if c.holds != "" {
				f.controllerL5X = c.holds
			}
			path := flagPath
			if c.noPath {
				path = ""
			}
			dir := flagProjectAt(t, agent, path, c.downloads)
			var errOut string
			var code int
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int { return runLogixDeploy(append(c.args, dir)) })
				return code
			})
			if code != c.code {
				t.Fatalf("exit %d, want %d\nstdout: %s\nstderr: %s", code, c.code, out, errOut)
			}
			if sent(f) != c.sends {
				t.Errorf("sent = %v, want %v; calls %v", sent(f), c.sends, f.seen)
			}
			if c.noAgent && len(f.seen) > 0 {
				t.Errorf("the refusal reached the agent: %v", f.seen)
			}
			for _, w := range c.stdout {
				if !strings.Contains(out, w) {
					t.Errorf("stdout lacks %q:\n%s", w, out)
				}
			}
			for _, w := range c.stderr {
				if !strings.Contains(errOut, w) {
					t.Errorf("stderr lacks %q:\n%s", w, errOut)
				}
			}
			if !c.sends && strings.Contains(out, "DOWNLOAD CONFIRMED BY FLAGS") {
				t.Errorf("the loud line went out for a download not sent:\n%s", out)
			}
		})
	}
}

// naut check refuses a target.logix.downloads that is neither allowed
// nor refused: a typo is never read as either.
func TestCheckLogixDownloadsValue(t *testing.T) {
	t.Setenv("NAUTILUS_LOGIXD_URL", "")
	for _, c := range []struct {
		value string
		bad   bool
	}{{"", false}, {"allowed", false}, {"refused", false}, {"Allowed", true}, {"true", true}} {
		dir := flagProject(t, "http://127.0.0.1:1", c.value)
		out, _ := capture(t, func() int { return runCheck([]string{dir}) })
		if got := strings.Contains(out, "error: target.logix.downloads:"); got != c.bad {
			t.Errorf("downloads: %q: reported %v, want %v:\n%s", c.value, got, c.bad, out)
		}
	}
}

// skidProject is a project naming the controller Skid at
// EmulateEthernet\10.0.0.9, with downloads: as given ("" leaves it out).
func skidProject(t *testing.T, downloads string) string {
	t.Helper()
	m := "name: skid\ntarget:\n  logix:\n    controller: Skid\n    comm-path: EmulateEthernet\\10.0.0.9\n"
	if downloads != "" {
		m += "    downloads: " + downloads + "\n"
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// naut logix download <acd> confirmed by flags needs a project that names
// the controller and allows it: no manifest is no opt-in.
func TestLogixDownloadNeedsTheProjectsOptIn(t *testing.T) {
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	other := skidProject(t, "allowed")
	if err := os.WriteFile(filepath.Join(other, "nautilus.yaml"), []byte("name: boiler\ntarget:\n  logix:\n    controller: Boiler\n    comm-path: EmulateEthernet\\10.0.0.9\n    downloads: allowed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		project string
		path    string
		code    int
		want    string
		noAgent bool
	}{
		{"no --project", "", `EmulateEthernet\10.0.0.9`, 4, "pass --project <dir>", true},
		{"key absent", skidProject(t, ""), "", 4, "target.logix.downloads is not allowed", true},
		{"refused", skidProject(t, "refused"), "", 4, "target.logix.downloads is not allowed", true},
		{"a bad value", skidProject(t, "always"), "", 2, `"always" is neither allowed nor refused`, true},
		{"another comm path", skidProject(t, "allowed"), `EmulateEthernet\10.0.0.8`, 4, "is not", true},
		{"a project for another controller", other, "", 4, `the target.logix.downloads opt-in in`, false},
		{"allowed, the target's path", skidProject(t, "allowed"), "", 0, "", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, url, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.projectL5X = skid, skid
			args := []string{"--agent", url, "--yes", "--confirm", "Skid"}
			if c.path != "" {
				args = append(args, "--comm-path", c.path)
			}
			if c.project != "" {
				args = append(args, "--project", c.project)
			}
			var code int
			errOut := ""
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int { return runLogixDownload(append(args, writeTemp(t, "Skid.ACD", "x"))) })
				return code
			})
			if code != c.code || !strings.Contains(errOut, c.want) {
				t.Fatalf("exit %d, want %d %q:\n%s", code, c.code, c.want, errOut)
			}
			downloaded := false
			for _, seen := range f.seen {
				downloaded = downloaded || strings.HasSuffix(seen, "/download")
			}
			if downloaded != (c.code == 0) {
				t.Errorf("downloaded = %v; calls %v", downloaded, f.seen)
			}
			if c.noAgent && len(f.seen) > 0 {
				t.Errorf("the refusal reached the agent: %v", f.seen)
			}
			if loud := strings.Contains(out, `DOWNLOAD CONFIRMED BY FLAGS of Skid at EmulateEthernet\10.0.0.9 (target.logix.downloads: allowed)`); loud != (c.code == 0) {
				t.Errorf("the loud line: %v:\n%s", loud, out)
			}
		})
	}
}
