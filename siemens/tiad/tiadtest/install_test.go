package tiadtest_test

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// The task install-tiad.ps1 registers runs the agent's runner in a headless
// console: run directly, cmd.exe opens a window on the desktop, on top of
// TIA Portal's with -Ui (#2200). Windows alone can show that no window
// opens (tools/tiad/check-install.ps1 does, on a TIA machine); this keeps
// the registration from going back unnoticed.
func TestInstallTaskHasNoConsoleWindow(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "..", "tools", "tiad", "install-tiad.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	actions := regexp.MustCompile(`(?m)^[^#\n]*New-ScheduledTaskAction[^\r\n]*`).FindAllString(string(src), -1)
	if len(actions) != 1 {
		t.Fatalf("want one scheduled task action in install-tiad.ps1, got %d", len(actions))
	}
	want := regexp.MustCompile("-Execute \"\\$env:WINDIR\\\\System32\\\\conhost\\.exe\" -Argument \"--headless `\"\\$env:WINDIR\\\\System32\\\\cmd\\.exe`\" /c `\"\\$bat`\"\"")
	if !want.MatchString(actions[0]) {
		t.Errorf("the task must run the runner through conhost.exe --headless, or a console window opens on the desktop:\n%s", actions[0])
	}
	// With no window, the logs are all there is to read.
	logs := regexp.MustCompile(`(?m)^"\$exe" >> "\$CfgDir\\\$TaskName\.out\.log" 2>> "\$CfgDir\\\$TaskName\.err\.log"`)
	if !logs.Match(src) {
		t.Error("run-tiad.bat must append the agent's output to its two log files")
	}
	// Stopping the task ends only conhost.exe: without this the agent is
	// left running, and the next one cannot listen.
	if !regexp.MustCompile(`(?m)^set TIAD_EXIT_WITH_CONSOLE=1\r?$`).Match(src) {
		t.Error("run-tiad.bat must set TIAD_EXIT_WITH_CONSOLE=1, or stopping the task leaves the agent running")
	}
}
