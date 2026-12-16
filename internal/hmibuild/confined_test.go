package hmibuild

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A confined build takes nothing from outside the project, whichever way a
// page asks for it, names what asked, and never shows what is there. Each
// case first builds without Confined, so one cannot pass for being wrong.
func TestConfinedBuildStaysInTheProject(t *testing.T) {
	const marker = "MARKER_FROM_OUTSIDE"
	for name, c := range map[string]struct {
		script string            // the page's script
		files  map[string]string // more of the project; "-> x" is a link
		says   string            // the confined error names this; "" builds
	}{
		"its own files": {script: `import x from "./x.js"; import y from "$lib/y.js"; console.log(x, y);`,
			files: map[string]string{"app/src/routes/x.js": "export default 1", "app/src/lib/y.js": "export default 2"}},
		"a link inside": {script: `import x from "./x.js"; console.log(x);`,
			files: map[string]string{"shared/x.js": "export default 1", "app/src/routes/x.js": "-> ../../../shared/x.js"}},
		"naut's packages": {script: `import { onMount } from "svelte"; onMount(() => {});`},
		"up and out":      {script: `import x from "../../../../out/x.js"; console.log(x);`, says: "../../../../out/x.js"},
		"absolute":        {script: `import x from "OUT/x.js"; console.log(x);`, says: "/out/x.js"},
		"over $lib": {script: `import x from "$lib/../../../../out/x.js"; console.log(x);`,
			files: map[string]string{"app/src/lib/y.js": ""}, says: "$lib/../"},
		"json":    {script: `import x from "../../../../out/x.json"; console.log(x);`, says: "out/x.json"},
		"svelte":  {script: `import X from "../../../../out/X.svelte"; console.log(X);`, says: "out/X.svelte"},
		"dynamic": {script: `import("../../../../out/x.js").then(console.log);`, says: "out/x.js"},
		"a link to a file": {script: `import x from "./x.js"; console.log(x);`,
			files: map[string]string{"app/src/routes/x.js": "-> ../../../../out/x.js"}, says: "./x.js"},
		"a linked package": {script: `import x from "../../node_modules/kit/x.js"; console.log(x);`,
			files: map[string]string{"app/node_modules/kit": "-> ../../../out"}, says: "node_modules/kit/x.js"},
		"package.json's browser map": {script: `import x from "./x.js"; console.log(x);`,
			files: map[string]string{"app/src/routes/x.js": "export default 1", "app/package.json": `{"browser": {"./src/routes/x.js": "../../out/x.js"}}`}, says: "x.js"},
		"a style sheet": {script: `import "./x.css";`,
			files: map[string]string{"app/src/routes/x.css": `@import "../../../../out/x.css";`}, says: "out/x.css"},
		"a url()": {script: `import "./x.css";`,
			files: map[string]string{"app/src/routes/x.css": `a { background: url("../../../../out/x.svg") }`}, says: "out/x.svg"},
		"glob":                     {script: `console.log(import.meta.glob("../../../../out/*.js", { eager: true }));`, says: "import.meta.glob"},
		"glob from the app's root": {script: `console.log(import.meta.glob("/../../out/*.js", { eager: true }));`, says: "import.meta.glob"},
		"glob over a link": {script: `console.log(import.meta.glob("./d/*.js", { eager: true }));`,
			files: map[string]string{"app/src/routes/d": "-> ../../../../out"}, says: "import.meta.glob"},
		"static": {script: ``,
			files: map[string]string{"app/static/x.txt": "-> ../../../out/x.js"}, says: "static/x.txt"},
		"the project's .git": {script: `import x from "../../../.git/x.js"; console.log(x);`,
			files: map[string]string{".git/x.js": `export default "` + marker + `"`}, says: "../../../.git/x.js"},
		"a link into .git": {script: `import x from "./x.js"; console.log(x);`,
			files: map[string]string{"app/.git/x.js": `export default "` + marker + `"`, "app/src/routes/x.js": "-> ../../.git/x.js"}, says: "./x.js"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			box, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			put := func(rel, text string) {
				p := filepath.Join(box, filepath.FromSlash(rel))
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
			put("out/x.js", `export default "`+marker+`"`)
			put("out/x.json", `{"a": "`+marker+`"}`)
			put("out/X.svelte", `<p>`+marker+`</p>`)
			put("out/x.css", `a::after { content: "`+marker+`" }`)
			put("out/x.svg", `<svg><!--`+marker+`--></svg>`)
			put("proj/app/src/routes/+page.svelte", "<script>\n"+strings.ReplaceAll(c.script, "OUT", filepath.ToSlash(filepath.Join(box, "out")))+"\n</script>\n<p>hi</p>\n")
			for f, text := range c.files {
				put("proj/"+f, text)
			}
			o := Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app")}
			has := func(r *Result) bool {
				for _, b := range r.Files {
					if strings.Contains(string(b), marker) {
						return true
					}
				}
				return false
			}
			r, err := Build(o)
			if err != nil {
				t.Fatalf("not confined: %v", err)
			}
			if has(r) != (c.says != "") {
				t.Fatalf("not confined, the build has the outside file: %v", has(r))
			}

			o.Confined = true
			r, err = Build(o)
			if c.says == "" {
				if err != nil {
					t.Errorf("confined: %v", err)
				}
				return
			}
			var be *Error
			if !errors.As(err, &be) {
				t.Fatalf("confined: built, outside file in it: %v; error %v", err == nil && has(r), err)
			}
			all := strings.Join(be.Messages, "\n")
			if !strings.Contains(all, "outside the project") || !strings.Contains(all, c.says) {
				t.Errorf("error does not name %q: %s", c.says, all)
			}
			if strings.Contains(all, marker) {
				t.Errorf("the error shows the file: %s", all)
			}
		})
	}
}
