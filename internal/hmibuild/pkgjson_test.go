package hmibuild

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackageJSONState(t *testing.T) {
	for _, c := range []struct{ body, state, msg string }{
		{"{ \"name\": \"x\" }", "", ""},
		{"", "empty", ""},
		{"\n \t\n", "empty", ""},
		{"{\n  \"name\": \"x\",\n  \"s\": {\n", "invalid", "package.json:4:1: not valid JSON"},
		{"{ \"a\": }", "invalid", "package.json:1:8: not valid JSON"},
	} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "package.json"), []byte(c.body), 0o644)
		st, msg := packageJSON(dir)
		if st != c.state || (c.msg != "" && !strings.HasPrefix(msg, c.msg)) {
			t.Errorf("%q: %q %q, want %q %q", c.body, st, msg, c.state, c.msg)
		}
	}
	if st, _ := packageJSON(t.TempDir()); st != "" {
		t.Errorf("no file: %q", st)
	}
}

// The shadow copy leaves the project alone, drops package.json, keeps the
// rest and skips .git, node_modules and big files.
func TestShadowProject(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		p := filepath.Join(dir, name)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(body), 0o644)
	}
	write("package.json", "")
	write("a/b.mimic.json", "{}")
	write(".git/config", "x")
	write("node_modules/x/index.js", "x")
	write("big.bin", strings.Repeat("x", maxShadowFile+1))
	sh, cleanup, err := shadowProject(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	for name, want := range map[string]bool{"package.json": false, "a/b.mimic.json": true, ".git/config": false, "node_modules/x/index.js": false, "big.bin": false} {
		_, err := os.Stat(filepath.Join(sh, name))
		if (err == nil) != want {
			t.Errorf("%s in the shadow: %v, want %v", name, err == nil, want)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "package.json")); err != nil {
		t.Error("the project's package.json is gone")
	}
}

// An app's own empty or broken package.json is one error, before the bundler.
func TestAppPackageJSONOneError(t *testing.T) {
	for body, want := range map[string]string{"": "the app's package.json is empty", "{": "not valid JSON"} {
		dir := t.TempDir()
		os.WriteFile(filepath.Join(dir, "package.json"), []byte(body), 0o644)
		_, err := withProjectPackageJSON(Options{App: dir}, func(Options) (*Result, error) { t.Error("built"); return nil, nil })
		e, ok := err.(*Error)
		if !ok || len(e.Messages) != 1 || !strings.Contains(e.Messages[0], want) {
			t.Errorf("%q: %v", body, err)
		}
	}
}
