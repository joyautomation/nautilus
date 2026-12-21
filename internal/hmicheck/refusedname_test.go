package hmicheck

import "testing"

func TestRefusedNameIsHostOrScheme(t *testing.T) {
	for raw, want := range map[string]string{
		"http://cdn.example.com/a/b?q=1": "cdn.example.com",
		"ws://127.0.0.1:9000/live":       "127.0.0.1:9000",
		"file:///etc/hostname":           "file:",
		"ftp:foo":                        "ftp:",
		"%zz":                            "(an unreadable URL)",
	} {
		if got := refusedName(raw); got != want {
			t.Errorf("refusedName(%q) = %q, want %q", raw, got, want)
		}
	}
}
