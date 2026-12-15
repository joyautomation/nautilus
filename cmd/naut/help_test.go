package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

// `naut <group> --help` (or -h, or help) prints the group's usage on stdout
// and exits 0, as `naut --help` and `naut siemens --help` do. #1568: these
// said "unknown subcommand" (or printed the flags) and exited 2.
func TestGroupHelpExitsZero(t *testing.T) {
	for _, g := range []struct {
		name string
		run  func([]string) int
		want string
	}{
		{"modbus", runModbus, "naut modbus"},
		{"eip", runEIP, "naut eip"},
		{"logix", runLogix, "naut logix"},
		{"opcua", runOPCUA, "naut opcua"},
		{"sfc", runSFC, "naut sfc"},
		{"fbd", runFBD, "naut fbd"},
		{"diagram", runDiagram, "naut diagram"},
		{"ld", runLD, "naut ld"},
		{"hmi", runHMI, "naut hmi build"},
		{"test", runTest, "naut test"},
		{"io", runIO, "naut io render"},
	} {
		helps := []string{"--help", "-h", "help"}
		if g.name == "test" {
			helps = helps[:2] // naut test help names a project directory
		}
		for _, h := range helps {
			code := -1
			out := stdoutWhile(t, func() { code = g.run([]string{h}) })
			if code != 0 || !strings.Contains(out, g.want) {
				t.Errorf("naut %s %s: exit %d, stdout %q; want exit 0 and the usage", g.name, h, code, firstLineOf(out))
			}
		}
	}
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// stdoutWhile runs fn with os.Stdout on a pipe it reads at the same time,
// so a usage longer than the pipe's buffer cannot block the write.
func stdoutWhile(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	got := make(chan string)
	go func() { b, _ := io.ReadAll(r); got <- string(b) }()
	fn()
	os.Stdout = old
	w.Close()
	out := <-got
	r.Close()
	return out
}
