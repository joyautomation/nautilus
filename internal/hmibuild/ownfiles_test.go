package hmibuild

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func everywhere(string) bool { return true }

// ownTree writes files into a new directory; "-> x" is a link.
func ownTree(t *testing.T, files map[string]string) string {
	t.Helper()
	box, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for f, text := range files {
		p := filepath.Join(box, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if to, ok := strings.CutPrefix(text, "-> "); ok {
			if err := os.Symlink(to, p); err != nil {
				t.Skip("no symlinks here:", err)
			}
		} else if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return box
}

func built(r *Result, want string) bool {
	for _, b := range r.Files {
		if strings.Contains(string(b), want) {
			return true
		}
	}
	return false
}

// What only a confined build leaves alone still builds, and comes out as it
// does without the rule, file for file.
func TestOwnFilesBuildsWhatAPlainBuildDoes(t *testing.T) {
	t.Parallel()
	box := ownTree(t, map[string]string{
		"proj/app/src/routes/+page.svelte": "<script>import d from './d'; import t from './t.txt' with { type: 'text' }; import b from './b.js'; import n from '#name';\n" +
			"import(`./p/${d}.js`).then((m) => console.log(m, t, b, n));</script>",
		"proj/app/src/routes/d/package.json": `{"main": "main.js"}`, "proj/app/src/routes/d/main.js": "export default 'IN_DIR'",
		"proj/app/src/routes/t.txt": "IN_TEXT", "proj/app/src/routes/p/a.js": "export default 'IN_PATTERN'",
		"proj/app/src/routes/b.js": "export default 'NOT_MAPPED'", "proj/app/src/routes/mapped.js": "export default 'IN_MAP'",
		"proj/shared/n.js":      "export default 'IN_NAME'",
		"proj/app/package.json": `{"browser": {"./src/routes/b.js": "./src/routes/mapped.js"}, "imports": {"#name": "./n.js"}}`,
		"proj/app/n.js":         "-> ../shared/n.js",
	})
	o := Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app"), Minify: true}
	plain, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	o.OwnFiles = true
	r, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"IN_DIR", "IN_TEXT", "IN_PATTERN", "IN_MAP", "IN_NAME"} {
		if !built(r, want) {
			t.Errorf("the build has no %s", want)
		}
	}
	if len(r.Files) != len(plain.Files) {
		t.Errorf("%d files, a plain build has %d", len(r.Files), len(plain.Files))
	}
	for n, b := range plain.Files {
		if !bytes.Equal(r.Files[n], b) {
			t.Errorf("%s is not what a plain build makes", n)
		}
	}
}

// A shared directory is one the person who starts naut names: its files are
// used, what they import too, its .git is not, and a confined build has none.
func TestOwnFilesWithASharedDirectory(t *testing.T) {
	t.Parallel()
	box := ownTree(t, map[string]string{
		"proj/app/src/routes/+page.svelte": "<script>import x from '../../../../shared/x.js'; import y from '$lib/y.js'; console.log(x, y)</script>",
		"proj/app/src/lib/y.js":            "-> ../../../../shared/y.js",
		"shared/x.js":                      "import z from './z.js'; export default z", "shared/z.js": "export default 'SHARED_Z'", "shared/y.js": "export default 'SHARED_Y'",
		"git/app/src/routes/+page.svelte": "<script>import x from '../../../../shared/.git/x.js'; console.log(x)</script>",
		"shared/.git/x.js":                "export default 1",
	})
	o := Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app"), OwnFiles: true}
	refused := func(what string, o Options) {
		t.Helper()
		var be *Error
		if _, err := Build(o); !errors.As(err, &be) || be.Kind(0) != Outside {
			t.Errorf("%s: %v", what, err)
		}
	}
	refused("not shared", o)
	o.Shared = []string{filepath.Join(box, "sha")}
	refused("another directory", o)
	o.Shared = []string{filepath.Join(box, "shared")}
	if r, err := Build(o); err != nil || !built(r, "SHARED_Z") || !built(r, "SHARED_Y") {
		t.Errorf("shared: %v", err)
	}
	confined := o
	confined.Confined = true
	refused("confined", confined)
	o.Project, o.App = filepath.Join(box, "git"), filepath.Join(box, "git", "app")
	refused("its .git", o)
}

// The app, a drawing and the icon are read by naut, not by the bundler.
func TestOwnFilesJudgesWhatNautReadsItself(t *testing.T) {
	t.Parallel()
	const page = "<b>x</b>"
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewGray(image.Rect(0, 0, 512, 512))); err != nil {
		t.Fatal(err)
	}
	box := ownTree(t, map[string]string{
		"out/app/src/routes/+page.svelte": page, "linked/app": "-> ../out/app",
		"out/m.mimic.json": `{"name": "M", "equipment": []}`, "drawing/m.mimic.json": "-> ../out/m.mimic.json",
		"out/text": "MARKER", "text/m.mimic.json": "-> ../out/text",
		"icon/app/src/routes/+page.svelte": page, "out/icon.png": icon.String(), "icon/icon.png": "-> ../out/icon.png", "icon/mine.png": icon.String(),
	})
	for _, c := range []struct {
		name, project, app, icon, says string
	}{
		{"the app", "linked", "app", "", `"app" is outside`},
		{"a drawing", "drawing", "", "", `"m.mimic.json" is outside`},
		{"what is no drawing", "text", "", "", `"m.mimic.json" is outside`}, // and says nothing of what it is
		{"the icon", "icon", "app", "icon.png", `"icon.png" is outside`},
		{"its own icon", "icon", "app", "mine.png", ""},
	} {
		o := Options{Project: filepath.Join(box, c.project)}
		if c.app != "" {
			o.App = filepath.Join(o.Project, c.app)
		}
		if c.icon != "" {
			o.PWA = &PWA{Icon: icon.Bytes(), IconFile: c.icon}
		}
		if _, err := Build(o); err != nil && c.project != "text" {
			t.Errorf("%s: a plain build: %v", c.name, err)
		}
		o.OwnFiles = true
		_, err := Build(o)
		var be *Error
		if c.says == "" {
			if err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		} else if !errors.As(err, &be) || be.Kind(0) != Outside || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

// The bundler opens a package.json above the project, and one that is a link:
// a broken one is named, and nothing of it is shown.
func TestOwnFilesQuotesNoPackageJSONFromOutside(t *testing.T) {
	t.Parallel()
	const marker = "MARKER_FROM_OUTSIDE"
	page := "<script>import x from './s/x.js'; console.log(x)</script>"
	for name, files := range map[string]map[string]string{
		"above":              {"package.json": marker},
		"the app's, a link":  {"out.txt": marker, "proj/app/package.json": "-> ../../out.txt"},
		"a folder's, a link": {"out.txt": marker, "proj/app/src/routes/s/package.json": "-> ../../../../../out.txt"},
	} {
		files["proj/app/src/routes/+page.svelte"], files["proj/app/src/routes/s/x.js"] = page, "export default 1"
		box := ownTree(t, files)
		o := Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app")}
		all := func() string {
			var be *Error
			if _, err := Build(o); !errors.As(err, &be) {
				t.Fatalf("%s: %v", name, err)
			}
			return strings.Join(be.Messages, "\n")
		}
		if got := all(); !strings.Contains(got, "MARKER") && !strings.Contains(got, "'M'") {
			t.Errorf("%s: a plain build does not quote it, so this shows nothing: %s", name, got)
		}
		o.OwnFiles = true
		if got := all(); strings.Contains(got, "MARKER") || strings.Contains(got, "'M'") || !strings.Contains(got, "package.json") {
			t.Errorf("%s: %s", name, got)
		}
	}
}
