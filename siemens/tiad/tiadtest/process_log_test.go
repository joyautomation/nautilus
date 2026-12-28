package tiadtest

import (
	"os"
	"testing"
)

// The agent's stderr is the log file itself. Through a pipe copied by this
// process, a line written before a reply could still be on its way when the
// test read the log (#1569).
func TestAgentStderrIsAFile(t *testing.T) {
	bin := os.Getenv("TIAD_FAKE_BIN")
	if bin == "" {
		t.Skip("TIAD_FAKE_BIN is not set (tools/tiad/build-fake.sh builds tiad-fake)")
	}
	p := StartProcess(t, bin, Config{Targets: []string{"192.0.2.10"}})
	if f, ok := p.cmd.Stderr.(*os.File); !ok || f != p.log {
		t.Fatalf("the agent's stderr is %T, not the log file", p.cmd.Stderr)
	}
}
