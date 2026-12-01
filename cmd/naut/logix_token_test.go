package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The logixd bearer token can come from a file (--token-file), which never
// puts it in argv, where any process list shows it; --token still works,
// and says so (#1568).
func TestLogixAgentTokenFile(t *testing.T) {
	const secret = "s3cret-token-value"
	file := filepath.Join(t.TempDir(), "logixd.token")
	if err := os.WriteFile(file, []byte(secret+"\r\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	parse := func(args ...string) (string, string, error) {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		var tok *string
		var err error
		msg, _ := stderrOf(t, func() int {
			_, tok = agentFlags(fs)
			err = fs.Parse(args)
			return 0
		})
		return *tok, msg, err
	}

	args := []string{"--token-file", file}
	tok, msg, err := parse(args...)
	if err != nil || tok != secret {
		t.Fatalf("--token-file: token %q, err %v; want the file's first line", tok, err)
	}
	if strings.Contains(strings.Join(args, " "), secret) || strings.Contains(msg, secret) {
		t.Errorf("--token-file: the token is in argv or on stderr: %q", msg)
	}
	if msg != "" {
		t.Errorf("--token-file: stderr %q, want nothing", msg)
	}

	tok, msg, err = parse("--token", secret)
	if err != nil || tok != secret {
		t.Fatalf("--token: token %q, err %v", tok, err)
	}
	if !strings.Contains(msg, "process list") || !strings.Contains(msg, "--token-file") || strings.Contains(msg, secret) {
		t.Errorf("--token: stderr %q, want a warning naming the process list and --token-file, without the token", msg)
	}

	if _, _, err = parse("--token-file", filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("--token-file with no such file: no error")
	}
	if err := os.WriteFile(file, []byte("\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = parse("--token-file", file); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("--token-file with an empty file: err %v, want a refusal", err)
	}
}
