package logixd_test

// The installer's DOTNET_ROOT guard (tools/logixd/install.ps1). It reads
// the Machine and User scopes, which only Windows has, and it runs after
// the elevation check, so this needs an elevated Windows session — and it
// sets DOTNET_ROOT at User scope for the length of the run, so it is
// opt-in: NAUTILUS_LOGIXD_INSTALLER_TEST=1. It refuses to touch a User
// DOTNET_ROOT that is already set.

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// LGX-032: the installer refuses to run while plain DOTNET_ROOT is set and
// prints the two commands that fix it, before it builds or registers
// anything.
func TestInstallerRefusesPlainDOTNET_ROOT(t *testing.T) {
	if runtime.GOOS != "windows" || os.Getenv("NAUTILUS_LOGIXD_INSTALLER_TEST") != "1" {
		t.Skip("set NAUTILUS_LOGIXD_INSTALLER_TEST=1 in an elevated PowerShell session on Windows; it sets DOTNET_ROOT at User scope while it runs")
	}
	pwsh := func(script string) (string, error) {
		out, err := exec.Command("powershell", "-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", script).CombinedOutput()
		return string(out), err
	}
	if v, _ := pwsh(`[Environment]::GetEnvironmentVariable('DOTNET_ROOT','User')`); strings.TrimSpace(v) != "" {
		t.Skipf("DOTNET_ROOT is already set at User scope (%s); not touching it", strings.TrimSpace(v))
	}
	installDir := filepath.Join(t.TempDir(), "logixd")
	script, err := filepath.Abs(filepath.Join("..", "..", "tools", "logixd", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := pwsh(`[Environment]::SetEnvironmentVariable('DOTNET_ROOT','C:\fake-x64-dotnet','User'); ` +
		`try { & '` + script + `' -TaskName logixd-installer-test -InstallDir '` + installDir + `' -WorkDir '` + t.TempDir() + `'; exit $LASTEXITCODE } ` +
		`finally { [Environment]::SetEnvironmentVariable('DOTNET_ROOT',$null,'User') }`)
	if err == nil {
		t.Fatalf("the installer ran to the end with DOTNET_ROOT set:\n%s", out)
	}
	for _, want := range []string{
		"DOTNET_ROOT is set at User scope",
		"[Environment]::SetEnvironmentVariable('DOTNET_ROOT', $null, 'User')",
		"[Environment]::SetEnvironmentVariable('DOTNET_ROOT_X64', 'C:\\fake-x64-dotnet', 'User')",
		"refusing to install",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("installer output missing %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(installDir); err == nil {
		t.Errorf("the installer wrote %s before refusing", installDir)
	}
}

// The installer's verify step must probe the address logixd listens on. With
// -Listen <ip> the agent does not answer on loopback, so a hard-coded
// 127.0.0.1 makes a correct non-loopback install fail its own check. The
// real run needs an elevated Windows session with the Logix SDK, so CI checks
// the script text: no verify URL may be hard-wired to loopback.
func TestInstallerVerifyProbesListenAddress(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "tools", "logixd", "install.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if !strings.Contains(src, "$probeHost = if ($Listen -eq '0.0.0.0') { '127.0.0.1' } else { $Listen }") {
		t.Error("install.ps1 must derive the verify host from -Listen (0.0.0.0 probes loopback, any other address probes itself)")
	}
	for i, line := range strings.Split(src, "\n") {
		if strings.Contains(line, "http://127.0.0.1:$Port") {
			t.Errorf("install.ps1 line %d hard-wires the verify URL to loopback: %s", i+1, strings.TrimSpace(line))
		}
	}
	if n := strings.Count(src, "http://${probeHost}:$Port/v1/"); n != 2 {
		t.Errorf("want health and probe URLs on $probeHost, found %d", n)
	}
}
