package diagram

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The VS Code layout test (diagram-layout.test.mjs) renders committed
// `naut <ld|fbd|sfc> graph` output. Its own check compares file names only,
// so a fixture from an older example passed until regen.sh ran again
// (#1568). This one regenerates each fixture the way regen.sh does and
// compares the bytes.
func TestLayoutFixturesMatchTheirSources(t *testing.T) {
	const dir = "tools/vscode-iec/webview-ui/gesture-harness/layout-fixtures"
	t.Chdir("../..") // regen.sh runs from the repository root, relative paths
	fixtures, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(fixtures) == 0 {
		t.Fatalf("no fixtures in %s (%v)", dir, err)
	}
	for _, f := range fixtures {
		name := strings.TrimSuffix(filepath.Base(f), ".json")
		ext := name[strings.LastIndex(name, ".")+1:]
		// regen.sh's naming, backwards: examples/a/b.ld is a__b.ld,
		// layout-fixtures/x.sfc is repro__x.sfc.
		src := "examples/" + strings.ReplaceAll(name, "__", "/")
		if rest, ok := strings.CutPrefix(name, "repro__"); ok {
			src = dir + "/" + rest
		}
		text, err := os.ReadFile(src)
		if err != nil {
			t.Errorf("%s: its source %s does not read (%v): run regen.sh", f, src, err)
			continue
		}
		model, err := Graph(ext, string(text), src)
		if err != nil {
			t.Errorf("%s: %v", src, err)
			continue
		}
		var want bytes.Buffer
		if err := json.NewEncoder(&want).Encode(model); err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want.Bytes()) {
			t.Errorf("%s is not what `naut %s graph %s` writes now: run %s/regen.sh and commit the JSON", f, ext, src, dir)
		}
	}
}
