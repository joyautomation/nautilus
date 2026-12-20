package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/joyautomation/nautilus/logix/deploy"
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
	// A download confirmed by flags records its audit entry here (#1784).
	extra += auditPathLine(dir)
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(fillManifest(agent, extra)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Fill.ld"), []byte(fillLadder), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// auditPathLine is a manifest's audit: section placing the journal in
// dir/journal: a download confirmed by flags records its entry there.
func auditPathLine(dir string) string {
	return "audit:\n  path: " + filepath.ToSlash(filepath.Join(dir, "journal")) + "\n"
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
	// loud stands for the loud line, which names the fake's URL.
	const loud = "<loud>"
	for _, c := range []struct {
		name, downloads, mode string
		args                  []string
		code                  int
		sends                 bool
		stdout, stderr        []string
		noAgent               bool // refused before the agent is asked anything
		noPath                bool // the manifest sets no comm-path
		holds                 string
		plan                  bool // confirms the plan printed first (--plan)
		never                 []string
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
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line"}, code: 1, sends: true, plan: true,
			stdout: []string{"downloads confirmed by flags: allowed (target.logix.downloads)", loud},
		},
		{
			// Typed at a prompt, a controller already stopped needs no
			// name; confirmed by flags, it always does.
			name: "allowed, controller in Program, no --confirm: refused", downloads: "allowed", mode: "Program",
			args: []string{"--download", "--yes"}, code: 1, plan: true,
			stderr: []string{"a download confirmed by flags needs the controller's name typed: --confirm Line", "nothing sent"},
		},
		{
			name: "allowed, controller in Run, no --confirm: refused", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode"}, code: 1, plan: true,
			stderr: []string{"--confirm Line", "nothing sent"},
		},
		{
			name: "allowed, wrong name: refused", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "line"}, code: 1, plan: true,
			stderr: []string{`the confirmation "line" is not the controller's name "Line"`},
		},
		{
			// One command, no plan anybody read: the plan and how to
			// confirm it, with the options asked for, and nothing sent.
			name: "allowed, no --plan: the plan and its command", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--confirm", "Line", "--run-after", "--reset-values"}, code: 1,
			stdout: []string{"DOWNLOAD to Line at " + flagPath, "THE CONTROLLER STOPS", "difference(s) from what the controller runs"},
			stderr: []string{"download refused, nothing sent: plan first", "naut logix deploy --download --yes --program-mode --reset-values --run-after --confirm Line --plan "},
		},
		{
			name: "allowed, no --plan, controller in Program: the same", downloads: "allowed", mode: "Program",
			args: []string{"--download", "--yes", "--confirm", "Line"}, code: 1,
			stderr: []string{"plan first", "naut logix deploy --download --yes --confirm Line --plan "},
		},
		{
			name: "allowed, no --plan, wrong name: refused by name, no command", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "line"}, code: 1,
			stdout: []string{"DOWNLOAD to Line at " + flagPath},
			stderr: []string{`the confirmation "line" is not the controller's name "Line"`}, never: []string{"--plan "},
		},
		{
			name: "allowed, no --plan, no name: refused by name, no command", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode"}, code: 1,
			stderr: []string{"--confirm Line", "nothing sent"}, never: []string{"--plan "},
		},
		{
			name: "allowed, no --plan, a plan that is refused: why, no command", downloads: "allowed", mode: "Run",
			holds: strings.Replace(emptyLine, `Name="Line"`, `Name="Boiler"`, 1),
			args:  []string{"--download", "--yes", "--program-mode", "--confirm", "Boiler"}, code: 1,
			stdout: []string{"REFUSED: the controller holds project \"Boiler\""},
			stderr: []string{"the controller holds project \"Boiler\""}, never: []string{"--plan "},
		},
		{
			name: "allowed, the token of no plan: refused", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line", "--plan", "0123456789abcdef"}, code: 1,
			stderr: []string{"the controller changed since the plan you confirmed (plan 0123456789abcdef"},
		},
		{
			name: "allowed, --comm-path elsewhere: refused before the agent", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line", "--comm-path", `AB_ETH-1\10.0.0.6\Backplane\0`}, code: 4, noAgent: true,
			stderr: []string{`refusing a download confirmed by flags at --comm-path AB_ETH-1\10.0.0.6\Backplane\0`, "nothing sent"},
		},
		{
			// The manifest's spelling, not the flag's.
			name: "allowed, --comm-path the target's: sent", downloads: "allowed", mode: "Run",
			args: []string{"--download", "--yes", "--program-mode", "--confirm", "Line", "--comm-path", strings.ToLower(flagPath)}, code: 1, sends: true, plan: true,
			stdout: []string{loud, "DOWNLOAD to Line at " + flagPath},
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
			args := c.args
			if c.plan {
				args = withPlan(t, dir, args...)
			}
			out, errOut, code := runFlagDeploy(t, dir, args...)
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
				if w == loud {
					w = deploy.LoudLine("Line", flagPath, agent)
				}
				if !strings.Contains(out, w) {
					t.Errorf("stdout lacks %q:\n%s", w, out)
				}
			}
			for _, w := range c.stderr {
				if !strings.Contains(errOut, w) {
					t.Errorf("stderr lacks %q:\n%s", w, errOut)
				}
			}
			for _, w := range c.never {
				if strings.Contains(errOut, w) {
					t.Errorf("stderr has %q:\n%s", w, errOut)
				}
			}
			if !c.sends && strings.Contains(out, "DOWNLOAD CONFIRMED BY FLAGS") {
				t.Errorf("the loud line went out for a download not sent:\n%s", out)
			}
		})
	}
}

// The command a plan ends with runs as printed, in a shell and from where
// the plan was asked for: it repeats the project directory, --agent and
// --token-file, quoted, and never the --token or a password in --agent.
func TestLogixDownloadConfirmingCommandRunsAsPrinted(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil || runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	const secret = "secret-token-1986"
	ask := map[string][]string{
		"--download alone":     {"--download"},
		"--yes without --plan": {"--download", "--yes", "--confirm", "Line"},
	}
	for name, args := range ask {
		t.Run(name, func(t *testing.T) {
			t.Setenv("NAUTILUS_LOGIXD_URL", "")
			t.Setenv("NAUTILUS_LOGIXD_TOKEN", "")
			f, agent, stop := newFakeLogixd(t)
			defer stop()
			f.controllerL5X, f.mode = emptyLine, "Run"
			takesTheDownload(f, nil)
			// The manifest names no logixd: without --agent it is another.
			t.Chdir(t.TempDir())
			dir := "it's line 1"
			if err := os.Rename(flagProject(t, "", "allowed"), dir); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile("my token", []byte(secret+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			printed := func(with ...string) (cmd, errOut string) {
				t.Helper()
				out, errOut, code := runFlagDeploy(t, dir, append(slices.Clone(args), with...)...)
				_, cmd, ok := strings.Cut(errOut, "type the controller's name:\n")
				if cmd, _, _ = strings.Cut(cmd, "\n"); !ok || code == 0 || sent(f) {
					t.Fatalf("exit %d, sent %v, no command:\n%s%s", code, sent(f), out, errOut)
				}
				return strings.TrimSpace(cmd), errOut
			}

			// A secret on the command line is said in words, not printed.
			cmd, errOut := printed("--token", secret, "--agent", strings.Replace(agent, "://", "://ci:"+secret+"@", 1))
			if strings.Contains(errOut, secret) || !strings.Contains(errOut, "Add the --token you gave again") || !strings.Contains(errOut, "Put the credentials back in --agent") {
				t.Errorf("the token or the password is printed, or not mentioned:\n%s", errOut)
			}
			if !strings.Contains(cmd, " --agent "+agent+" ") {
				t.Errorf("the command does not name the logixd: %s", cmd)
			}

			cmd, errOut = printed("--agent", agent, "--token-file", "my token")
			if strings.Contains(errOut, "Add the --token") || strings.Contains(errOut, "Put the credentials") {
				t.Errorf("asks for a secret the command needs no more:\n%s", errOut)
			}
			raw, err := exec.Command(sh, "-c", `naut() { printf '%s\0' "$@"; }; `+cmd).Output()
			if err != nil {
				t.Fatalf("the shell does not take %s: %v", cmd, err)
			}
			argv := strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00")
			if len(argv) < 3 || argv[0] != "logix" || argv[1] != "deploy" {
				t.Fatalf("argv = %q", argv)
			}
			f.auth = nil
			var code int
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int { return runLogixDeploy(argv[2:]) })
				return code
			})
			if code != 0 || !sent(f) {
				t.Fatalf("%s\nexit %d, sent %v\nstdout: %s\nstderr: %s", cmd, code, sent(f), out, errOut)
			}
			for _, a := range f.auth {
				if a != "Bearer "+secret {
					t.Fatalf("a request went without the token file's token: %q", f.auth)
				}
			}
		})
	}
}

// Windows has no single quotes in cmd.exe, and a backslash is a plain
// character there.
func TestCommandArgQuotesForTheShell(t *testing.T) {
	for _, c := range []struct{ goos, in, want string }{
		{"linux", "line", "line"},
		{"linux", "my line", "'my line'"},
		{"linux", `a\b`, `'a\b'`},
		{"windows", `C:\line`, `C:\line`},
		{"windows", `C:\my line\`, `"C:\my line"`},
		{"windows", "it's", `"it's"`},
	} {
		if got := commandArg(c.goos, c.in); got != c.want {
			t.Errorf("%s %q = %s, want %s", c.goos, c.in, got, c.want)
		}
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
	m += auditPathLine(dir)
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
	if err := os.WriteFile(filepath.Join(other, "nautilus.yaml"), []byte("name: boiler\ntarget:\n  logix:\n    controller: Boiler\n    comm-path: EmulateEthernet\\10.0.0.9\n    downloads: allowed\n"+auditPathLine(other)), 0o644); err != nil {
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
			args = append(args, writeTemp(t, "Skid.ACD", "x"))
			if c.code == 0 {
				args = withACDPlan(t, args...)
			}
			var code int
			errOut := ""
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int { return runLogixDownload(args) })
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
			if loud := strings.Contains(out, deploy.LoudLine("Skid", `EmulateEthernet\10.0.0.9`, url)); loud != (c.code == 0) {
				t.Errorf("the loud line: %v:\n%s", loud, out)
			}
		})
	}
}

// A manifest that names its logixd (target.logix.agent) is the only one
// a download confirmed by flags goes through: the same controller name
// and private address can sit behind another site's logixd, and
// --agent or $NAUTILUS_LOGIXD_URL pointing there is refused before
// either agent is asked anything.
func TestLogixDeployFlagDownloadStaysOnTheProjectsAgent(t *testing.T) {
	for _, c := range []struct {
		name   string
		flag   string // --agent: "A", "A/" (trailing slash), "B" or ""
		env    string // $NAUTILUS_LOGIXD_URL: "B" or ""
		code   int
		viaA   bool // sent through the manifest's logixd
		stderr string
	}{
		{name: "the environment names another logixd", env: "B", code: 4, stderr: "refusing a download confirmed by flags through the logixd at "},
		{name: "--agent names another logixd", flag: "B", code: 4, stderr: "target.logix.agent is "},
		{name: "--agent the project's, with a slash", flag: "A/", code: 1, viaA: true},
		{name: "no flag, no environment: the project's", code: 1, viaA: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			fa, a, stopA := newFakeLogixd(t)
			defer stopA()
			fb, b, stopB := newFakeLogixd(t)
			defer stopB()
			fa.controllerL5X, fa.mode = emptyLine, "Run"
			fb.controllerL5X, fb.mode = emptyLine, "Run"
			pick := map[string]string{"": "", "A": a, "A/": a + "/", "B": b}
			t.Setenv("NAUTILUS_LOGIXD_URL", pick[c.env])
			dir := flagProject(t, a, "allowed")
			args := []string{"--download", "--yes", "--program-mode", "--confirm", "Line"}
			if c.flag != "" {
				args = append(args, "--agent", pick[c.flag])
			}
			if c.viaA {
				args = withPlan(t, dir, args...)
			}
			out, errOut, code := runFlagDeploy(t, dir, args...)
			if code != c.code || !strings.Contains(errOut, c.stderr) {
				t.Fatalf("exit %d, want %d %q\nstdout: %s\nstderr: %s", code, c.code, c.stderr, out, errOut)
			}
			if len(fb.seen) > 0 {
				t.Errorf("the other logixd was asked: %v", fb.seen)
			}
			if sent(fa) != c.viaA {
				t.Errorf("sent through the project's logixd = %v; calls %v", sent(fa), fa.seen)
			}
			if !c.viaA && len(fa.seen) > 0 {
				t.Errorf("a refused download reached the project's logixd: %v", fa.seen)
			}
			if loud := strings.Contains(out, deploy.LoudLine("Line", flagPath, a)); loud != c.viaA {
				t.Errorf("the loud line naming the project's logixd: %v:\n%s", loud, out)
			}
		})
	}
}

// writeSkid writes a project manifest of the lines given under
// target.logix (each "key: value"), named skid.
func writeSkid(t *testing.T, lines ...string) string {
	t.Helper()
	m := "name: skid\ntarget:\n  logix:\n"
	for _, l := range lines {
		m += "    " + l + "\n"
	}
	dir := t.TempDir()
	m += auditPathLine(dir)
	if err := os.WriteFile(filepath.Join(dir, "nautilus.yaml"), []byte(m), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// naut logix download --project: the manifest must name the controller
// and its comm path; without --comm-path the download goes to the
// manifest's path; through the project's logixd by default, and only
// that one when it names one; and a target.logix.serial pin is checked
// against the unit, an unread serial refused.
func TestLogixDownloadBindsToTheProjectsTarget(t *testing.T) {
	const skid = `<?xml version="1.0"?><RSLogix5000Content TargetType="Controller"><Controller Name="Skid" ProcessorType="5069-L310ER"/></RSLogix5000Content>`
	const path = `EmulateEthernet\10.0.0.9`
	for _, c := range []struct {
		name    string
		lines   []string // target.logix, past the opt-in; "A" in a line is the fake's URL
		flag    string   // --agent: "A" or "B" ("" none)
		env     string   // $NAUTILUS_LOGIXD_URL: "B" or ""
		serial  uint32   // the controller's serial (0: it does not answer)
		code    int
		want    string
		noAgent bool // neither logixd is asked anything
	}{
		{name: "no comm-path in the manifest", lines: []string{"controller: Skid"}, flag: "A", code: 4, want: "sets no target.logix.comm-path", noAgent: true},
		{name: "no controller in the manifest", lines: []string{"comm-path: " + path}, flag: "A", code: 4, want: "sets no target.logix.controller", noAgent: true},
		{name: "no --comm-path: the manifest's path", lines: []string{"controller: Skid", "comm-path: " + path}, flag: "A"},
		{name: "no --agent: the project's logixd", lines: []string{"controller: Skid", "comm-path: " + path, "agent: A"}},
		{name: "the project's logixd spelled with a slash", lines: []string{"controller: Skid", "comm-path: " + path, "agent: A/"}},
		{name: "--agent another logixd", lines: []string{"controller: Skid", "comm-path: " + path, "agent: A"}, flag: "B", code: 4, want: "target.logix.agent is ", noAgent: true},
		{name: "the environment another logixd", lines: []string{"controller: Skid", "comm-path: " + path, "agent: A"}, env: "B", code: 4, want: "target.logix.agent is ", noAgent: true},
		{name: "the pinned serial", lines: []string{"controller: Skid", "comm-path: " + path, "serial: 16#0000_0007"}, flag: "A", serial: 7},
		{name: "another serial", lines: []string{"controller: Skid", "comm-path: " + path, "serial: 16#0000_0007"}, flag: "A", serial: 8, code: 1, want: "this is another controller"},
		{name: "a serial that cannot be read", lines: []string{"controller: Skid", "comm-path: " + path, "serial: 16#0000_0007"}, flag: "A", code: 1, want: "could not be read"},
	} {
		t.Run(c.name, func(t *testing.T) {
			fa, a, stopA := newFakeLogixd(t)
			defer stopA()
			fb, b, stopB := newFakeLogixd(t)
			defer stopB()
			fa.controllerL5X, fa.projectL5X = skid, skid
			if c.serial != 0 {
				fa.identity = map[string][]byte{"10.0.0.9": listIdentityReply(288, c.serial, "Emulate 5580 Controller")}
			}
			var mu sync.Mutex
			var paths []string
			fa.hook = func(r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/comm-path") {
					var body struct{ Path string }
					raw, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(raw, &body)
					mu.Lock()
					paths = append(paths, body.Path)
					mu.Unlock()
				}
			}
			pick := map[string]string{"": "", "A": a, "B": b}
			t.Setenv("NAUTILUS_LOGIXD_URL", pick[c.env])
			lines := append([]string{"downloads: allowed"}, c.lines...)
			for i, l := range lines {
				lines[i] = strings.ReplaceAll(l, "agent: A", "agent: "+a)
			}
			args := []string{"--yes", "--confirm", "Skid", "--project", writeSkid(t, lines...)}
			if c.flag != "" {
				args = append(args, "--agent", pick[c.flag])
			}
			args = append(args, writeTemp(t, "Skid.ACD", "x"))
			if c.code == 0 {
				args = withACDPlan(t, args...)
			}
			var code int
			errOut := ""
			out := captureStdout(t, func() int {
				errOut, code = captureStderr(t, func() int { return runLogixDownload(args) })
				return code
			})
			if code != c.code || !strings.Contains(errOut, c.want) {
				t.Fatalf("exit %d, want %d %q:\n%s\n%s", code, c.code, c.want, out, errOut)
			}
			downloaded := false
			for _, seen := range fa.seen {
				downloaded = downloaded || strings.HasSuffix(seen, "/download")
			}
			if downloaded != (c.code == 0) {
				t.Errorf("downloaded = %v; calls %v", downloaded, fa.seen)
			}
			if len(fb.seen) > 0 || c.noAgent && len(fa.seen) > 0 {
				t.Errorf("asked: project's %v, other %v", fa.seen, fb.seen)
			}
			if c.code != 0 {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if len(paths) == 0 {
				t.Fatal("no comm path was set")
			}
			for _, p := range paths {
				if p != path {
					t.Errorf("comm path %q set, want the manifest's %q", p, path)
				}
			}
			if !strings.Contains(out, deploy.LoudLine("Skid", path, a)) {
				t.Errorf("no loud line naming the logixd:\n%s", out)
			}
		})
	}
}
