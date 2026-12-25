package main

import (
	"strings"
	"testing"
)

// The --broker value may carry user:pass@; "no births heard" must not echo it.
func TestSparkplugNoBirthsHidesBrokerLogin(t *testing.T) {
	url := strings.Replace(spBroker(t), "://", "://edge:hunter2@", 1)
	for name, run := range map[string]func() int{
		"browse": func() int {
			return runSparkplugBrowse([]string{"--broker", url, "--group", "Plant", "--listen", "200ms"})
		},
		"import": func() int {
			return runSparkplugImport([]string{"--broker", url, "--group", "Plant", "--listen", "200ms", "--out", t.TempDir()})
		},
	} {
		stderr, code := captureStderr(t, run)
		if code != 1 || !strings.Contains(stderr, "no births heard on tcp://127.0.0.1:") || strings.Contains(stderr, "hunter2") {
			t.Errorf("%s: exit %d, stderr:\n%s", name, code, stderr)
		}
	}
}
