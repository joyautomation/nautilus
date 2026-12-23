package hmibuild

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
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
		{"what is no drawing", "text", "", "", `"m.mimic.json" is outside`},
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

// A broken package.json that is not the project's is named, and no more.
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

// buildErr is the messages of a build that must fail.
func buildErr(t *testing.T, o Options) *Error {
	t.Helper()
	var be *Error
	if _, err := Build(o); !errors.As(err, &be) {
		t.Fatalf("the build says %v", err)
	}
	return be
}

// A data module that names a screen file is not a file of the project.
func TestOwnFilesWithADataModule(t *testing.T) {
	const marker = "MARKER_FROM_OUTSIDE"
	box := ownTree(t, map[string]string{
		"out.svelte": "<p>" + marker + "</p>", "out.json": `{"name": "` + marker + `", "equipment": []}`, "out.js": "export default '" + marker + "'",
		"proj/data:text/javascript,x.svelte":       "-> ../../out.svelte",
		"proj/data:text/javascript,x.svelte.js":    "-> ../../out.js",
		"proj/data:application/json,x.mimic.json":  "-> ../../out.json",
		"proj/data:text/javascript,/keep":          "",
		"proj/app/src/routes/+page.svelte":         "",
		"proj/app/src/routes/unused/x.svelte":      "",
		"proj/app/src/routes/unused/x.mimic.json":  "{}",
		"proj/app/src/routes/unused/x.svelte.js":   "",
		"proj/app/src/routes/unused/deep/x.svelte": "",
	})
	t.Chdir(filepath.Join(box, "proj"))
	for _, spec := range []string{"data:text/javascript,x.svelte", "data:text/javascript,x.svelte.js", "data:application/json,x.mimic.json", "data:text/javascript,/../../../out.svelte"} {
		if _, err := os.Stat(spec); err != nil {
			t.Fatal("no such file, so this shows nothing:", err)
		}
		page := "<script>import * as x from '" + spec + "'; console.log(x)</script>"
		if err := os.WriteFile("app/src/routes/+page.svelte", []byte(page), 0o644); err != nil {
			t.Fatal(err)
		}
		r, err := Build(Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app"), OwnFiles: true})
		if err == nil && built(r, marker) || err != nil && strings.Contains(err.Error(), marker) {
			t.Errorf("%s: the build has the file (error %v)", spec, err)
		}
	}
}

// An icon behind a link is refused, with an empty package.json too.
func TestOwnFilesJudgesALinkedIcon(t *testing.T) {
	t.Parallel()
	var icon bytes.Buffer
	if err := png.Encode(&icon, image.NewGray(image.Rect(0, 0, 512, 512))); err != nil {
		t.Fatal(err)
	}
	box := ownTree(t, map[string]string{"proj/m.mimic.json": `{"name": "M", "equipment": []}`, "proj/package.json": "",
		"out.png": icon.String(), "proj/icon.png": "-> ../out.png", "proj/mine.png": icon.String()})
	o := Options{Project: filepath.Join(box, "proj"), OwnFiles: true, PWA: &PWA{Icon: icon.Bytes(), IconFile: "icon.png"}}
	if be := buildErr(t, o); be.Kind(0) != Outside || !strings.Contains(be.Error(), `"icon.png" is outside`) {
		t.Errorf("%v", be)
	}
	o.PWA.IconFile = "mine.png"
	if _, err := Build(o); err != nil {
		t.Errorf("its own icon: %v", err)
	}
}

// A project reached over a link has its messages as one that is not: its
// files are its own, with their lines, and an import out of it is named.
func TestOwnFilesOfALinkedProject(t *testing.T) {
	t.Parallel()
	box := ownTree(t, map[string]string{
		"real/app/src/routes/+page.svelte": "<script>import './a.js'; import x from '../../../../out.js'; console.log(x)</script>",
		"real/app/src/routes/a.js":         "export default = = 'A'", "out.js": "export default 1", "link": "-> real",
		"plant/m.mimic.json": `{"name": "M", "equipment": []}`, "current": "-> plant",
	})
	of := func(dir string) string {
		return strings.Join(buildErr(t, Options{Project: filepath.Join(box, dir), App: filepath.Join(box, dir, "app"), OwnFiles: true}).Messages, "\n")
	}
	real, link := of("real"), of("link")
	if real != link {
		t.Errorf("over the link:\n%s\nand not:\n%s", link, real)
	}
	for _, want := range []string{`app/src/routes/a.js:1:16: Unexpected "="`, `"../../../../out.js" is outside`} {
		if !strings.Contains(link, want) {
			t.Errorf("no %q in:\n%s", want, link)
		}
	}
	// and without a title it goes by the name it was given
	r, err := Build(Options{Project: filepath.Join(box, "current"), OwnFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(r.Files["index.html"]); !strings.Contains(got, "<title>current</title>") {
		t.Errorf("its title: %s", got)
	}
}

// One broken package.json is read for every import, and said once.
func TestOneMistakeIsSaidOnce(t *testing.T) {
	t.Parallel()
	box := ownTree(t, map[string]string{"bad.json": "no", "proj/app/package.json": "-> ../../bad.json",
		"proj/app/src/routes/+page.svelte": "<script>import './a.js'; import './b.js'; import './c.js'</script>",
		"proj/app/src/routes/a.js":         "", "proj/app/src/routes/b.js": "", "proj/app/src/routes/c.js": ""})
	be := buildErr(t, Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app"), OwnFiles: true})
	if len(be.Messages) != 1 {
		t.Errorf("%d messages:\n%s", len(be.Messages), strings.Join(be.Messages, "\n"))
	}
}

// A pattern that starts outside the project is refused as it is written, also
// when it finds nothing.
func TestOwnFilesRefusesAPatternThatStartsOutside(t *testing.T) {
	t.Parallel()
	const out = `"../../../../" is outside`
	for name, c := range map[string]struct{ file, script, says string }{
		"a template":        {"", "import(`../../../../${location.hash}.nomatch`)", out},
		"added":             {"", `import("../../../../" + location.hash + ".nomatch")`, out},
		"a comment":         {"", `import /* ( */ ( /* @vite-ignore */ "\u002e./../../../" + location.hash + ".nomatch")`, out},
		"a choice":          {"", `import(location.port ? "svelte" : "../../../../" + location.hash + ".nomatch")`, out},
		"require":           {"", `console.log(r\u0065quire("../../../../" + location.hash + ".nomatch"))`, out},
		"in a script":       {"x.js", "import(`../../../../${location.hash}.nomatch`)", out},
		"in TypeScript":     {"x.ts", `import(("../../../../" as string) + location.hash + ".nomatch")`, out},
		"in a rune module":  {"x.svelte.ts", "import(`../../../../${location.hash as string}.nomatch`)", out},
		"over a link":       {"", "import(`./l/${location.hash}.nomatch`)", `"./l/" is outside`},
		"the second of two": {"", "import(`./d/${location.hash}.js`); import(`../../../../${location.hash}.nomatch`)", out},
		"a dollar":          {"", "import(`./$x/../../../../../${location.hash}.nomatch`)", `"./$x/../../../../../" is outside`},
		"a quote":           {"", `import("./d'/../../../../../" + location.hash + ".nomatch")`, `is outside`},
		"a backtick":        {"", "import('./d`/../../../../../' + location.hash + '.nomatch')", `is outside`},
		"an escape":         {"", "import(`./\\${x}\\`/../../../../../${location.hash}.nomatch`)", `is outside`},
		"added in brackets": {"x.js", `import("./" + ("../../../../" + location.hash + ".nomatch"))`, out[1:]},
		"in a template":     {"x.js", "import(`${'./'}${`../../../../${location.hash}`}`)", out[1:]},
		"a backslash":       {"", `import("./d\\..\\" + location.hash)`, `with a \ in it`},
		"not readable":      {"", "import(`./\\0/../../../../../${location.hash}`)", "cannot read"},
		"a part of a call":  {"x.js", `import("./d/" + "../../../../../".concat(location.hash))`, ""},
		"a last of two":     {"x.js", `import("./d/" + ("../../../../../", location.hash))`, ""},
		"an address":        {"", "import(`https://example.com/$x/../${location.hash}`)", ""},
		"quotes inside":     {"", "import(`./d/$'/../${location.hash}.js`)", ""},
		"inside":            {"", "import(`./d/${location.hash}.js`)", ""},
		"inside, up":        {"", "import(`../../../more/${location.hash}.js`)", ""},
		"only a text":       {"", "import(`./d/${location.hash}.js`); console.log(\"import(`../../../../${x}`)\")", ""},
	} {
		page, files := c.script, map[string]string{"proj/app/src/routes/d/a.js": "export default 1", "proj/more/a.js": "export default 1", "out/y": "", "proj/app/src/routes/l": "-> ../../../../out"}
		if c.file != "" {
			page, files["proj/app/src/routes/"+c.file] = "import './"+c.file+"'", c.script
		}
		files["proj/app/src/routes/+page.svelte"] = "<script>" + page + "</script>"
		box := ownTree(t, files)
		o := Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app"), OwnFiles: true, Minify: true}
		if c.says == "" {
			if _, err := Build(o); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		var be *Error
		if _, err := Build(o); !errors.As(err, &be) || (be.Kind(0) == Outside) != strings.Contains(c.says, "is outside") || !strings.Contains(be.Error(), c.says) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A pattern in a data module has no directory to start from.
func TestOwnFilesRefusesAPatternInADataModule(t *testing.T) {
	t.Parallel()
	js := "import('./'+location.hash+'.nomatch')"
	for spec, refused := range map[string]bool{
		"data:text/javascript," + js: true,
		"data:text/javascript;charset=utf-8," + strings.ReplaceAll(js, "(", "%28"):     true,
		"data:text/javascript;base64," + base64.StdEncoding.EncodeToString([]byte(js)): true,
		"data:text/javascript," + "console.log(r\\u0065quire('../'+location.hash))":    true,
		"data:text/javascript,import('svelte'); console.log(1)":                        false,
		"data:application/json," + `{"import('./'+x)": 1}`:                             false,
	} {
		box := ownTree(t, map[string]string{"proj/app/src/routes/+page.svelte": "<script>import * as x from " + strconv.Quote(spec) + "; console.log(x)</script>"})
		_, err := Build(Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app"), OwnFiles: true})
		if got := err != nil && strings.Contains(err.Error(), "in a data: module takes only a plain string"); got != refused || !refused && err != nil {
			t.Errorf("%s: %v", spec, err)
		}
	}
}

// With an empty package.json the build runs on a copy, and a link is judged
// there as it is without one.
func TestOwnFilesJudgesLinksBesideAnEmptyPackageJSON(t *testing.T) {
	t.Parallel()
	const drawing = `{"name": "M", "equipment": []}`
	for name, c := range map[string]struct {
		link    string
		refused bool
	}{"out": {"../out.mimic.json", true}, "gone": {"../gone", true}, "into the project": {"docs/other.json", false}} {
		files := map[string]string{"out.mimic.json": drawing, "proj/docs/other.json": drawing, "proj/m.mimic.json": drawing, "proj/s.mimic.json": "-> " + c.link}
		var said []string
		for _, empty := range []bool{false, true} {
			if empty {
				files["proj/package.json"] = ""
			}
			r, err := Build(Options{Project: filepath.Join(ownTree(t, files), "proj"), Title: "P", OwnFiles: true})
			if (err != nil) != c.refused {
				t.Errorf("%s, empty package.json %v: %v", name, empty, err)
			}
			if err != nil {
				said = append(said, err.Error())
			} else {
				said = append(said, strings.Join(r.Pages, " "))
			}
		}
		if said[0] != said[1] || !strings.Contains(said[0], "s") {
			t.Errorf("%s: %q without the empty package.json, %q with it", name, said[0], said[1])
		}
	}
}
