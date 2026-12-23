package hmibuild

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/evanw/esbuild/pkg/api"
)

// Neither a confined build nor one of the project's own files takes anything
// from outside the project, whichever way a page asks for it; both name what
// asked, and never show what is there. Each case first builds without either,
// so one cannot pass for being wrong.
func TestConfinedBuildStaysInTheProject(t *testing.T) {
	const marker = "MARKER_FROM_OUTSIDE"
	for name, c := range map[string]struct {
		script string            // the page's script
		files  map[string]string // more of the project; "-> x" is a link
		says   string            // the confined error names this; "" builds
		unused bool              // and builds without the outside file, which the plain build has
		own    string            // the own-files error, where it is not says
	}{
		"as text":                {script: `import x from "../../../../out/x.txt" with { type: "text" }; console.log(x);`, says: `"../../../../out/x.txt" is outside`},
		"as bytes":               {script: `import x from "OUT/x.txt" with { type: "bytes" }; console.log(x);`, says: `/out/x.txt" is outside`},
		"as text, later":         {script: `import("../../../../out/x.txt", { with: { type: "text" } }).then(console.log);`, says: `"../../../../out/x.txt" is outside`},
		"as text, a link":        {script: `import x from "./x.txt" with { type: "text" }; console.log(x);`, files: map[string]string{"app/src/routes/x.txt": "-> ../../../../out/x.txt"}, says: `"./x.txt" is outside`},
		"over a system path":     {script: `import x from "/proc/self/rootOUT/x.txt" with { type: "text" }; console.log(x);`, says: `/out/x.txt" is outside`},
		"the page's html":        {files: map[string]string{"app/src/app.html": "-> ../../../out/x.txt"}, says: `"src/app.html" is outside`},
		"a component's sidecar":  {files: map[string]string{"X.component.json": "-> ../out/X.component.json", "X.svelte": "<b>x</b>"}, says: `"X.component.json" is outside`},
		"a page":                 {files: map[string]string{"app/src/routes/p/+page.svelte": "-> ../../../../../out/X.svelte"}, says: `app/src/routes/p/+page.svelte: "app/src/routes/p/+page.svelte" is outside`},
		"a glob's file, a link":  {script: `console.log(import.meta.glob("./d/*.js", { eager: true }));`, files: map[string]string{"app/src/routes/d/x.js": "-> ../../../../../out/x.js"}, says: `"app/src/routes/d/x.js" is outside`},
		"a pattern":              {script: "import(`../../../../out/only/${globalThis.n}.js`).then(console.log);", says: "not a plain string", own: "is outside"},
		"a directory's own file": {script: `import x from "./d"; console.log(x);`, files: map[string]string{"app/src/routes/d/package.json": `{"main": "../../../../../out/x.js"}`}, says: "package.json says", own: `"./d" is outside`},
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
		"a link by a shorter name": {script: `import x from "../../node_modules/l"; console.log(x);`,
			files: map[string]string{"app/node_modules/l.js": "-> ../../../out/x.js"}, says: `"../../node_modules/l" is outside`},
		"a linked package": {script: `import x from "../../node_modules/kit/x.js"; console.log(x);`,
			files: map[string]string{"app/node_modules/kit": "-> ../../../out"}, says: "node_modules/kit/x.js"},
		"a package that goes out": {script: `import x from "../../node_modules/kit/x.js"; console.log(x);`,
			files: map[string]string{"app/node_modules/kit/x.js": `import x from "../../../../out/x.js"; export default x`}, says: `"../../../../out/x.js" is outside`},
		"package.json's browser map": {script: `import x from "./x.js"; console.log(x);`,
			files: map[string]string{"app/src/routes/x.js": "export default 1", "app/package.json": `{"browser": {"./src/routes/x.js": "../../out/x.js"}}`}, unused: true, own: `"./x.js" is outside`},
		"a style sheet": {script: `import "./x.css";`,
			files: map[string]string{"app/src/routes/x.css": `@import "../../../../out/x.css";`}, says: "out/x.css"},
		"a url()": {script: `import "./x.css";`,
			files: map[string]string{"app/src/routes/x.css": `a { background: url("../../../../out/x.svg") }`}, says: "out/x.svg"},
		"glob":                     {script: `console.log(import.meta.glob("../../../../out/*.js", { eager: true }));`, says: "import.meta.glob"},
		"glob from the app's root": {script: `console.log(import.meta.glob("/../../out/*.js", { eager: true }));`, says: "import.meta.glob"},
		"glob over a link": {script: `console.log(import.meta.glob("./d/*.js", { eager: true }));`,
			files: map[string]string{"app/src/routes/d": "-> ../../../../out"}, says: "import.meta.glob"},
		"glob over .git": {script: `console.log(import.meta.glob("/../**/sec*.js", { eager: true }));`,
			files: map[string]string{".git/refs/secret.js": `export default "` + marker + `"`}, unused: true},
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
			put("out/only/y.js", `export default "`+marker+`"`)
			put("out/only/x.js", `export default "`+marker+`"`)
			put("out/x.txt", marker)
			put("out/X.component.json", `{"examples": {"a": {"b": "`+marker+`"}}}`)
			put("out/x.json", `{"a": "`+marker+`"}`)
			put("out/X.svelte", `<p>`+marker+`</p>`)
			put("out/x.css", `a::after { content: "`+marker+`" }`)
			put("out/x.svg", `<svg><!--`+marker+`--></svg>`)
			if strings.Contains(c.script, "/proc/") {
				if _, err := os.Stat("/proc/self/root" + box); err != nil {
					t.Skip("no such path here:", err)
				}
			}
			put("proj/app/src/routes/+page.svelte", "<script>\n"+strings.ReplaceAll(c.script, "OUT", filepath.ToSlash(filepath.Join(box, "out")))+"\n</script>\n<p>hi</p>\n")
			for f, text := range c.files {
				put("proj/"+f, text)
			}
			o := Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app")}
			has := func(r *Result) bool {
				for _, b := range r.Files {
					if strings.Contains(string(b), marker) || strings.Contains(string(b), base64.StdEncoding.EncodeToString([]byte(marker))[:20]) {
						return true
					}
				}
				return false
			}
			r, err := Build(o)
			if err != nil {
				t.Fatalf("not confined: %v", err)
			}
			if has(r) != (c.says != "" || c.unused) {
				t.Fatalf("not confined, the build has the outside file: %v", has(r))
			}

			refused := func(what string, o Options, says string, want Kind) {
				t.Helper()
				r, err := Build(o)
				if says == "" {
					if err != nil {
						t.Errorf("%s: %v", what, err)
					} else if has(r) {
						t.Errorf("%s: the build has the outside file", what)
					}
					return
				}
				var be *Error
				if !errors.As(err, &be) {
					t.Errorf("%s: built, outside file in it: %v; error %v", what, err == nil && has(r), err)
					return
				}
				for i, m := range be.Messages {
					if be.Kind(i) != want {
						t.Errorf("%s: message of kind %d, want %d: %s", what, be.Kind(i), want, m)
					}
				}
				if len(be.Messages) != 1 {
					t.Errorf("%s: %d messages for one import", what, len(be.Messages))
				}
				all := strings.Join(be.Messages, "\n")
				if want == Outside && !strings.Contains(all, "outside the project") || !strings.Contains(all, says) {
					t.Errorf("%s: error does not name %q: %s", what, says, all)
				}
				if strings.Contains(all, marker) {
					t.Errorf("%s: the error shows the file: %s", what, all)
				}
			}
			own := c.own
			if own == "" {
				own = c.says
			}
			ownFiles := o
			ownFiles.OwnFiles = true
			refused("own files", ownFiles, own, Outside)
			kind := Outside
			if c.own != "" && c.says != "" {
				kind = NotJudged
			}
			o.Confined = true
			refused("confined", o, c.says, kind)
		})
	}
}

// The bundler's own search for a file opens what lies beside and above it. A
// confined build finds the project's files without it: what is in those files
// then neither counts nor shows, and everything else builds the same.
func TestConfinedBuildFindsTheFilesItself(t *testing.T) {
	t.Parallel()
	const marker = "MARKER_FROM_OUTSIDE"
	beside := []string{"package.json", ".pnp.data.json", ".pnp.cjs", "tsconfig.json", "jsconfig.json"}
	box, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	put := func(rel, text string) {
		t.Helper()
		p := filepath.Join(box, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if to, ok := strings.CutPrefix(text, "-> "); ok {
			err = os.Symlink(to, p)
		} else {
			err = os.WriteFile(p, []byte(text), 0o644)
		}
		if err != nil {
			t.Skip("cannot make the files here:", err)
		}
	}
	const app = "proj/app/"
	for f, text := range map[string]string{
		"src/routes/+page.svelte": `<script lang="ts">
import exact from "./exact.js"; import noExt from "./noext"; import { ts } from "./ts.js"; import { mts } from "./mts.mjs"; import dir from "./dir"; import both from "./both";
import json from "./data.json"; import jsonNoExt from "./data"; import lib from "$lib/deep/lib"; import kit from "../../node_modules/kit/kit.js"; import sub from "../../node_modules/kit/sub/sub";
import linked from "./linked.js"; import C from "./C.svelte"; import { count } from "./state.svelte.js"; import "./style.css"; import { onMount } from "svelte"; import icon from "./icon.svg";
const all = import.meta.glob("./dir/*.js", { eager: true });
const lazy = () => import("./lazy");
onMount(() => console.log(exact, noExt, ts, mts, dir, both, json, jsonNoExt, lib, kit, sub, linked, count, icon, all, lazy));
</script>
<C/>`,
		"src/routes/exact.js": "export default 'exact'", "src/routes/noext.ts": "export default 'noext' as string", "src/routes/ts.ts": "export const ts: string = 'ts'",
		"src/routes/mts.mts": "export const mts: string = 'mts'", "src/routes/dir/index.js": "export default 'dir'",
		"src/routes/both.js": "export default 'both.js'", "src/routes/both/index.js": "export default 'both/'", "src/routes/both/package.json": `{"main": "index.js"}`,
		"src/routes/data.json": `{"a": "json"}`, "src/lib/deep/lib.js": "import up from '../up'; export default up", "src/lib/up.ts": "export default 'up'",
		"node_modules/kit/kit.js": "export default 'kit'", "node_modules/kit/sub/sub.js": "export default 'sub'",
		"src/routes/linked.js": "-> ../../../shared/linked.js", "src/routes/C.svelte": "<b>c</b>", "src/routes/state.svelte.ts": "export const count = $state({ n: 1 as number });",
		"src/routes/style.css": `@import "https://example.com/x.css"; @font-face { font-family: F; src: url("./f.woff2?#iefix") } b { background: url("./icon.svg#part") } i { background: url(data:image/png;base64,iVBORw0KGgo=); fill: url(#grad); mask: url(//example.com/a.svg); cursor: url("http://example.com/b.svg") }`, "src/routes/f.woff2": "font", "src/routes/icon.svg": "<svg/>",
		"src/routes/lazy.js": "export default 'lazy'",
	} {
		put(app+f, text)
	}
	put("proj/shared/linked.js", "import next from './next.js'; export default next")
	put("proj/shared/next.js", "export default 'next'")
	o := Options{Project: filepath.Join(box, "proj"), App: filepath.Join(box, "proj", "app"), Minify: true}
	plain, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	confined := o
	confined.Confined = true
	// contents is each file without the hashes in names: they cover a file's
	// path from the bundler's working directory, which is another one here.
	hash := regexp.MustCompile(`-[A-Z0-9]{8}\b|\b[0-9a-f]{16}\b`)
	contents := func(r *Result) []string {
		var out []string
		for n, b := range r.Files {
			text := hash.ReplaceAllString(n+"\n"+string(b), "-")
			if n == "sw.js" {
				text = n // a list of the others' names, in their order
			}
			out = append(out, text)
		}
		slices.Sort(out)
		return out
	}
	same := func(what string, r *Result, err error) {
		t.Helper()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		got, want := contents(r), contents(plain)
		for i := range max(len(got), len(want)) {
			if i >= len(got) || i >= len(want) || got[i] != want[i] {
				t.Errorf("%s: %d files, the plain build has %d, and they differ, first:\n%.400s\n%.400s", what, len(got), len(want), got[min(i, len(got)-1)], want[min(i, len(want)-1)])
				return
			}
		}
	}
	r, err := Build(confined)
	same("confined", r, err)

	for _, n := range beside {
		put("out/"+n, "{ "+marker)
		put(n, "{ "+marker)
		put(app+"node_modules/kit/"+n, "-> ../../../../out/"+n)
		put(app+"node_modules/kit/sub/"+n, "-> ../../../../../out/"+n)
	}
	if _, err := Build(o); err == nil || !strings.Contains(strings.Join(err.(*Error).Messages, "\n"), marker) {
		t.Errorf("not confined, the files beside are not read: %v", err)
	}
	r, err = Build(confined)
	same("confined, broken files beside and above", r, err)

	// The project by another name is the same project.
	put("name", "-> proj")
	confined.Project, confined.App = filepath.Join(box, "name"), filepath.Join(box, "name", "app")
	r, err = Build(confined)
	same("confined, by a link", r, err)
	put(app+"src/routes/exact.js.gone", "")
	if err := os.Remove(filepath.Join(box, app+"src/routes/exact.js")); err != nil {
		t.Fatal(err)
	}
	if _, err = Build(confined); err == nil || !strings.HasPrefix(err.Error(), "app/src/routes/+page.svelte:") || !strings.Contains(err.Error(), `could not find "./exact.js"`) {
		t.Errorf("a missing file: %v", err)
	}
}

// What the bundler finds wrong above naut's packages is the user's, not the
// project's, and the check's output goes to whoever asked about the project.
func TestConfinedBuildDoesNotQuoteTheUsersFiles(t *testing.T) {
	home := t.TempDir()
	b := &builder{opts: Options{Project: filepath.Join(home, "proj"), Confined: true}, packs: filepath.Join(home, "cache", "packs"), app: &appSource{dir: filepath.Join(home, "proj", "app")}}
	msg := func(file string) string {
		return b.message(api.Message{Text: `Expected string in JSON but found "MARKER"`, Location: &api.Location{File: file, Line: 1, Column: 2}})
	}
	for _, f := range []string{"../../package.json", "../package.json", filepath.Join(home, "package.json")} {
		if got := msg(f); strings.Contains(got, "MARKER") || !strings.Contains(got, "package.json") {
			t.Errorf("%s: %s", f, got)
		}
	}
	for _, f := range []string{"../../proj/app/x.js", "node_modules/svelte/x.js", "nx:entry"} {
		if got := msg(f); !strings.Contains(got, "MARKER") {
			t.Errorf("%s: %s", f, got)
		}
	}
	b.opts.Confined = false
	if got := msg("../../../package.json"); !strings.Contains(got, "MARKER") {
		t.Errorf("a plain build says what is wrong: %s", got)
	}
}

// A link in node_modules that leads out says the same whether or not there is
// anything behind it, and a file the bundler has no loader for is named as the
// project wrote it, not by where naut's packages are.
func TestConfinedMessagesShowNothingOfTheMachine(t *testing.T) {
	t.Parallel()
	build := func(script string, links map[string]string) (string, Kind) {
		t.Helper()
		box, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		app := filepath.Join(box, "proj", "app")
		for f, text := range map[string]string{"proj/app/src/routes/+page.svelte": "<script>" + script + "</script>", "proj/app/src/routes/a.JS": "export default 1\n",
			"proj/app/node_modules/l.ts": "export default 1\n", "out/there.js": "export default 1\n", "out/dir/x": "x"} {
			p := filepath.Join(box, filepath.FromSlash(f))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		for at, to := range links {
			if err := os.Symlink(to, filepath.Join(app, "node_modules", at)); err != nil {
				t.Skip("cannot make a link here:", err)
			}
		}
		_, err = Build(Options{Project: filepath.Join(box, "proj"), App: app, Confined: true})
		var be *Error
		if !errors.As(err, &be) || len(be.Messages) != 1 {
			t.Fatalf("%s: %v", script, err)
		}
		return be.Messages[0], be.Kind(0)
	}
	want := ""
	for _, to := range []string{"there.js", "gone.js", "dir"} {
		msg, kind := build(`import "../../node_modules/l"`, map[string]string{"l.js": "../../../out/" + to})
		if want == "" {
			want = msg
		}
		if msg != want || kind != Outside || !strings.Contains(msg, "outside the project") {
			t.Errorf("a link to %s says %q (kind %d), another %q", to, msg, kind, want)
		}
	}
	msg, kind := build(`import "./a.JS"`, nil)
	if kind != Wrong || !strings.HasSuffix(msg, `No loader is configured for ".JS" files: "./a.JS"`) {
		t.Errorf("no loader (kind %d): %s", kind, msg)
	}
}
