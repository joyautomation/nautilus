package hmibuild

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

const leaveText = "left out: "

// leaveTree is an app with a page of its own beside the given files.
func leaveTree(t *testing.T, files map[string]string) Options {
	t.Helper()
	all := map[string]string{"proj/app/src/routes/+page.svelte": "<h1>HOME_RUNS</h1>"}
	for f, text := range files {
		all["proj/"+f] = text
	}
	box := ownTree(t, all)
	return Options{Project: box + "/proj", App: box + "/proj/app", Minify: true, Confined: true, LeaveOut: leaveText}
}

// Each way to need what a confined build does not judge leaves out the page
// that does and no other, says where and by which rule, and hands the browser
// nothing of what the file says.
func TestLeaveOutEachKind(t *testing.T) {
	t.Parallel()
	const page = "app/src/routes/x/+page.svelte"
	const (
		pattern = "import() or require() of something that is not a plain string (import.meta.glob finds files by a pattern)"
		unknown = "an import that names no file of the project, nothing in $lib and no package"
		byJSON  = "an import of a directory whose package.json says what it means"
	)
	for name, c := range map[string]struct {
		script string
		files  map[string]string
		reason string
		partly bool
	}{
		"a pattern in the page":   {script: `import("./SECRET/" + location.hash)`, reason: page + ": " + pattern},
		"a pattern in a script":   {script: `import { a } from "./x.js"; console.log(a)`, reason: "app/src/routes/x/x.js:2:8: " + pattern, files: map[string]string{"app/src/routes/x/x.js": "export const a = 1;\n       import('./SECRET/' + location.hash)"}},
		"a pattern in TypeScript": {script: `import { a } from "./x"; console.log(a)`, reason: "app/src/routes/x/x.ts:1:33: " + pattern, files: map[string]string{"app/src/routes/x/x.ts": "export const a: string = 'x';   import('./SECRET/' + location.hash)"}},
		"require of a pattern":    {script: `import * as x from "./x.cjs"; console.log(x.a)`, reason: "app/src/routes/x/x.cjs:1:1: " + pattern, files: map[string]string{"app/src/routes/x/x.cjs": "require('./SECRET/' + location.hash); exports.a = 1"}},
		"a rune module":           {script: `import { a } from "./x.svelte.js"; console.log(a)`, reason: "app/src/routes/x/x.svelte.js: " + pattern, files: map[string]string{"app/src/routes/x/x.svelte.js": "export const a = (n) => import('./SECRET/' + n)"}},
		"exported again":          {script: `import { a } from "./y.js"; console.log(a)`, reason: "app/src/routes/x/x.js:1:29: " + pattern, files: map[string]string{"app/src/routes/x/y.js": "export * from './x.js'", "app/src/routes/x/x.js": "export const a = 1; const b=import('./SECRET/' + location.hash)"}},
		"by a glob":               {script: `const m = import.meta.glob("./g/*.js", { eager: true }); console.log(m)`, reason: "app/src/routes/x/g/x.js:1:1: " + pattern, files: map[string]string{"app/src/routes/x/g/x.js": "import('./SECRET/' + location.hash)"}},
		"a name with a colon":     {script: `import x from "SECRET:y"; console.log(x)`, reason: page + ": " + unknown},
		"a # name in a script":    {script: `import "./x.js"`, reason: "app/src/routes/x/x.js:1:15: " + unknown, files: map[string]string{"app/src/routes/x/x.js": "import x from '#SECRET'; console.log(x)"}},
		"a data: module":          {script: `import "data:text/javascript,console.log('SECRET')"`, reason: page + ": " + unknown},
		"a directory":             {script: `import x from "./SECRET"; console.log(x)`, reason: page + ": " + byJSON, files: map[string]string{"app/src/routes/x/SECRET/package.json": `{"main": "a.js"}`}},
		"required":                {script: `import "./x.cjs"`, reason: "app/src/routes/x/x.cjs:1:9: " + unknown, files: map[string]string{"app/src/routes/x/x.cjs": "require('#SECRET')"}},
		"an import of nothing":    {script: `import ""; console.log("SECRET".length > 9)`, reason: page + ": " + unknown},
		"waited for at once":      {script: `import "./x.js"`, reason: "app/src/routes/x/x.js:1:14: " + unknown, partly: true, files: map[string]string{"app/src/routes/x/x.js": "await import('#SECRET')"}}, // partly says "may": this one does not open
		"imported later":          {script: `const f = () => import("#SECRET"); console.log(f)`, reason: page + ": " + unknown, partly: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{page: "<script>" + c.script + "</script><p>x</p>"}
			maps.Copy(files, c.files)
			o := leaveTree(t, files)
			r, err := Build(o)
			if err != nil {
				t.Fatal(err)
			}
			if want := []LeftOut{{"/x", c.reason, c.partly}}; !slices.Equal(r.LeftOut, want) {
				t.Errorf("left out %+v\nwant     %+v", r.LeftOut, want)
			}
			if !built(r, "HOME_RUNS") || !built(r, encodeSegment(c.reason)) || built(r, "SECRET") || len(r.NotJudged) != 1 {
				t.Errorf("home %v, reason %v, SECRET %v, not judged %q", built(r, "HOME_RUNS"), built(r, encodeSegment(c.reason)), built(r, "SECRET"), r.NotJudged)
			}
			// without the option it is refused as ever, in the same words
			o.LeaveOut = ""
			e := buildErr(t, o)
			if !slices.Equal(e.Messages, r.NotJudged) || e.Kind(0) != NotJudged {
				t.Errorf("without it: %q, with it: %q", e.Messages, r.NotJudged)
			}
		})
	}
}

// What cannot be left out fails the build as it does without the option.
func TestLeaveOutIsNotForTheRest(t *testing.T) {
	t.Parallel()
	const pattern = "<script>import('./' + location.hash)</script>"
	for name, files := range map[string]map[string]string{
		"a style sheet": {"app/src/routes/x/+page.svelte": "<script>import './x.css'</script>", "app/src/routes/x/x.css": "@import '#x';"},
		"a mistake too": {"app/src/routes/x/+page.svelte": pattern, "app/src/routes/y/+page.svelte": "<script>import './nothere.js'</script>"},
		"a file outside too": {"app/src/routes/x/+page.svelte": pattern, "app/src/routes/y/+page.svelte": "<script>import '../../../../../out.js'</script>",
			"../out.js": "export default 1"},
		"a package's own": {"app/src/routes/x/+page.svelte": "<script>import '../../../node_modules/kit/x.js'</script>", "app/node_modules/kit/x.js": "import 'fs'"},
		"no page left": {"app/src/routes/+page.svelte": pattern, "app/src/lib/C.svelte": "<p>c</p>", // the components page would be left
			"app/src/lib/C.component.json": `{"examples": {"a": {}}}`},
		"the layout of all": {"app/src/routes/+layout.svelte": "<script>import '#x'; let { children } = $props();</script>{@render children()}",
			"app/src/routes/x/+page.svelte": "<p>x</p>"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := leaveTree(t, files)
			with := buildErr(t, o)
			o.LeaveOut = ""
			without := buildErr(t, o)
			slices.Sort(with.Messages)
			slices.Sort(without.Messages)
			if !slices.Equal(with.Messages, without.Messages) {
				t.Errorf("%q\nwithout the option %q", with.Messages, without.Messages)
			}
		})
	}
}

// A file's name is the project's to choose: in the page's script it is text.
func TestLeaveOutWithAHostileName(t *testing.T) {
	t.Parallel()
	const dir, file = "a<", "script>\"'`${alert(1)}&\u2028\\.js"
	o := leaveTree(t, map[string]string{
		"app/src/routes/x/+page.svelte":        "<script>const m = import.meta.glob('./*/*.js', { eager: true }); console.log(m)</script>",
		"app/src/routes/x/" + dir + "/" + file: "import('./' + location.hash)",
	})
	r, err := Build(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.LeftOut) != 1 || !strings.Contains(r.LeftOut[0].Reason, dir+"/"+file) {
		t.Fatalf("left out %+v", r.LeftOut)
	}
	n := 0
	for name, b := range r.Files {
		text := string(b)
		i := strings.Index(text, "decodeURIComponent(\"left%20out")
		if i < 0 {
			continue
		}
		n++
		lit := text[i+len("decodeURIComponent(\""):]
		lit = lit[:strings.Index(lit, `"`)]
		if strings.ContainsAny(lit, "<>&\\`$\u2028") || !strings.HasSuffix(lit, "pattern)") {
			t.Errorf("%s: %s", name, lit)
		}
	}
	if n != 1 {
		t.Errorf("the reason is in %d files", n)
	}
}

// The default app: a mimic's own component is one page's, and the components
// page's, which shows them all.
func TestLeaveOutOfTheDefaultApp(t *testing.T) {
	t.Parallel()
	box := ownTree(t, map[string]string{
		"proj/a.mimic.json": `{"name": "A", "equipment": [{"id": "a", "component": "Good", "x": 0, "y": 0}]}`,
		"proj/b.mimic.json": `{"name": "B", "equipment": [{"id": "b", "component": "Odd", "x": 0, "y": 0}]}`,
		"proj/Good.svelte":  "<p>good</p>", "proj/Odd.svelte": "<script>import('./' + location.hash)</script>",
	})
	r, err := Build(Options{Project: box + "/proj", Confined: true, LeaveOut: leaveText})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, l := range r.LeftOut {
		out = append(out, l.Page)
	}
	if slices.Sort(out); !slices.Equal(out, []string{"/b", "/components"}) || !slices.Contains(r.Pages, "/") {
		t.Errorf("left out %v of %v", out, r.Pages)
	}
}

// A page is as much its layouts and their loads, and its own load, as its
// component: whichever needs the module, that page is out and its neighbour is not.
func TestLeaveOutByEachPartOfAPage(t *testing.T) {
	t.Parallel()
	const (
		bad    = "import '#x';\n"
		layout = "let { children } = $props();</script>{@render children()}"
	)
	for name, files := range map[string]map[string]string{
		"its load":           {"x/+page.js": bad + "export const load = () => ({});"},
		"its layout":         {"x/+layout.svelte": "<script>" + bad + layout},
		"its layout's load":  {"x/+layout.svelte": "<script>" + layout, "x/+layout.js": bad + "export const load = () => ({});"},
		"a layout, no child": {"x/+layout.js": bad + "export const load = () => ({});"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			all := map[string]string{"app/src/routes/x/+page.svelte": "<p>x</p>", "app/src/routes/y/+page.svelte": "<script>import { page } from '$app/state';</script><p>{page.url}</p>"}
			for f, text := range files {
				all["app/src/routes/"+f] = text
			}
			r, err := Build(leaveTree(t, all))
			if err != nil {
				t.Fatal(err)
			}
			if len(r.LeftOut) != 1 || r.LeftOut[0].Page != "/x" || r.LeftOut[0].Partly {
				t.Errorf("left out %+v", r.LeftOut)
			}
		})
	}
}
