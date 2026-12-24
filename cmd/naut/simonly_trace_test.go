//go:build linux

package main

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// tracedOpens runs naut under strace. It returns each path it opened, as it
// asked for it and as the kernel found it, and each file or directory it made
// or opened to write. Under go test -cover the child is instrumented too and
// Go writes its counters on exit: they go to a directory of their own, and that
// one directory is left out.
func tracedOpens(t *testing.T, dir string, args ...string) (opened, written []string, out string) {
	t.Helper()
	trace := filepath.Join(t.TempDir(), "trace")
	raw, _ := json.Marshal(args)
	cmd := exec.Command("strace", "-f", "-y", "-qq", "-e", "trace=?open,openat,?openat2,?creat,?mkdir,mkdirat", "-o", trace,
		os.Args[0], "-test.run=^TestSimOnlyChild$")
	cmd.Dir = dir
	cover, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), simArgsEnv+"="+string(raw), "GOCOVERDIR="+cover)
	stop := time.AfterFunc(4*time.Minute, func() { _ = cmd.Process.Kill() })
	defer stop.Stop()
	b, _ := cmd.CombinedOutput() // the exit code is the check's
	log, err := os.ReadFile(trace)
	if err != nil {
		t.Fatalf("strace: %v\n%s", err, b)
	}
	for _, line := range strings.Split(string(log), "\n") {
		o, w, ok := straceLine(line, dir)
		if !ok {
			t.Fatalf("a line of strace this test cannot read: %s", line)
		}
		opened, written = append(opened, o...), append(written, w...)
	}
	ofCover := func(p string) bool { return p == cover || filepath.Dir(p) == cover }
	opened, written = slices.DeleteFunc(opened, ofCover), slices.DeleteFunc(written, ofCover)
	if len(opened) == 0 {
		t.Fatalf("strace saw nothing\n%s", b)
	}
	return opened, written, string(b)
}

var (
	straceCall   = regexp.MustCompile(`^\d+ +(\w+)\((?:(?:AT_FDCWD|\d+)<([^>]*)>, )?"((?:[^"\\]|\\.)*)"(.*)`)
	straceResult = regexp.MustCompile(`^\d+ .*\) = \d+<([^>]*)>$`)
	straceWrite  = regexp.MustCompile(`O_WRONLY|O_RDWR|O_CREAT`)
	// strace detached from a thread before it read which call the thread
	// was in: the line names no call and no path.
	straceDetached = regexp.MustCompile(`^\d+ +\?\?\?\( <detached \.\.\.>$`)
)

// straceLine reads one line of tracedOpens's trace: the paths it opened, as
// asked for (relative to dir, or to the directory it names) and as the kernel
// found them, and those it made or opened to write. ok is false for a line
// that looks like a call and that it cannot read: the caller fails on it, so
// that no open goes by unread.
func straceLine(line, dir string) (opened, written []string, ok bool) {
	if m := straceCall.FindStringSubmatch(line); m != nil {
		p := m[3]
		if !filepath.IsAbs(p) {
			at := m[2]
			if at == "" {
				at = dir
			}
			p = filepath.Join(at, p)
		}
		opened = append(opened, filepath.Clean(p))
		if strings.HasPrefix(m[1], "mkdir") || m[1] == "creat" || straceWrite.MatchString(m[4]) {
			written = append(written, filepath.Clean(p))
		}
	} else if strings.Contains(line, "(") && !strings.Contains(line, "resumed>") && !straceDetached.MatchString(line) {
		return nil, nil, false
	}
	if m := straceResult.FindStringSubmatch(line); m != nil {
		opened = append(opened, m[1])
	}
	return opened, written, true
}

// Every route out of the project that a screen has, at once, and the kernel's
// word for what is opened: only the project, naut's own packages, and what any
// program opens. In CI this must run: NAUT_NEED_STRACE is set there.
func TestSimOnlyOpensOnlyTheProject(t *testing.T) {
	if _, err := exec.LookPath("strace"); err != nil {
		if os.Getenv("NAUT_NEED_STRACE") != "" {
			t.Fatal(err)
		}
		t.Skip("needs strace")
	}
	t.Parallel()
	box, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(box, "up")
	proj := filepath.Join(up, "proj")
	pkg := `{"name": "pkg", "version": "1.0.0", "main": "x.js", "exports": {".": "./x.js", "./sub": "./x.js"}}`
	simTree(t, up, map[string]string{
		"out/package.json": "{}", "out/x.js": "export default 1\n", "out/x.js.map": "{}", "out/deep/y.js": "export default 1\n", "out/x.css": "a{}", "out/x.svg": "<svg/>",
		"out/tsconfig.json": "{}", "out/.pnp.cjs": "", "out/X.svelte": "<p>x</p>",
		"package.json": "{}", "tsconfig.json": "{}", ".pnp.cjs": "", ".pnp.data.json": "{}", "nautilus.yaml": simYAML,
		"node_modules/pkg/package.json": pkg, "node_modules/pkg/x.js": "export default 1\n", "node_modules/pkg:y/package.json": "{}",
	})
	// Each route is a script of its own, so that one refused hides no other.
	routes := map[string]string{
		"relative.js":   `import "../../../../out/x.js"`,
		"absolute.js":   `import "` + up + `/out/x.js"`,
		"lib.js":        `import "$lib/../../../../out/x.js"`,
		"beside.js":     `import "../../node_modules/d/x.js"`,
		"map.js":        `import "./mapped.js"`,
		"mapped.js":     `export default 1`,
		"main.js":       `import "./d"`,
		"short.js":      `import "../../node_modules/l"`,
		"query.js":      `import "../../node_modules/l.js?v=1"`,
		"hash.js":       `import "#x"`,
		"hashfile.js":   `import "#y"`,
		"colon.js":      `import "pkg:y"`,
		"bare.js":       `import "pkg"`,
		"exports.js":    `import "pkg/sub"`,
		"self.js":       `import "app/sub"`,
		"dots.js":       `import "three/../../../../../../../../../../..` + up + `/out/x.js"`,
		"pattern.js":    `import("../../../../out/" + location.hash)`,
		"template.js":   "import(`../../../../out/${location.hash}`)",
		"require.js":    `console.log(require("../../../../out/" + location.hash))`,
		"typed.ts":      `import(("../../../../out/" as string) + location.hash)`,
		"data.js":       `import "data:text/javascript,import('../out/'+location.hash)"`,
		"datastyle.js":  `import "./data.css"`,
		"data.css":      `@import "data:text/css,@import '../out/x.css';";`,
		"style.js":      `import "./style.css"`,
		"style.css":     `@import "../../../../out/x.css"; a { background: url("../../../../out/x.svg") }`,
		"sourcemap.js":  "export default 1\n//# sourceMappingURL=../../../../out/x.js.map\n",
		"Comp.js":       `import "../../../../out/X.svelte"`,
		"globs.js":      `import "./Glob.svelte"`,
		"globsgit.js":   `import "./GlobGit.svelte"`,
		"markup.js":     `import "./Markup.svelte"`,
		"svelterune.js": `import "./r.svelte.js"`,
	}
	page := ""
	for name, text := range routes {
		simTree(t, proj, map[string]string{"hmi/src/routes/" + name: text + "\n"})
		if !strings.HasSuffix(name, ".css") {
			page += "import './" + name + "';\n"
		}
	}
	simTree(t, proj, map[string]string{
		"nautilus.yaml": simYAML + "server: {hmi: hmi}\n", "p.st": simST,
		"hmi/package.json":                 `{"name": "app", "exports": {"./sub": "./../../out/x.js"}, "imports": {"#x": "pkg", "#y": "./../../out/x.js"}, "browser": {"./src/routes/mapped.js": "../../out/x.js"}}`,
		"hmi/tsconfig.json":                `{"extends": "../../out/tsconfig.json", "compilerOptions": {"paths": {"*": ["../../out/*"]}}}`,
		"hmi/.pnp.data.json":               `{"packageRegistryData": [[null, [[null, {"packageLocation": "../../out/", "packageDependencies": []}]]]]}`,
		"hmi/src/lib/a.js":                 "",
		"hmi/src/routes/d/package.json":    `{"main": "../../../../../out/nothere.js"}`,
		"hmi/src/routes/+page.svelte":      "<script>\n" + page + "</script>\n",
		"hmi/src/routes/Glob.svelte":       `<script>console.log(import.meta.glob("/../../out/*.js", { eager: true }))</script>`,
		"hmi/src/routes/GlobGit.svelte":    `<script>console.log(import.meta.glob("/../**/sec*", { eager: true }))</script>`,
		"hmi/src/routes/Markup.svelte":     `<button onclick={() => import("../../../../out/" + location.hash)}>x</button>`,
		"hmi/src/routes/r.svelte.js":       `export const f = () => import("../../../../out/" + location.hash)`,
		"hmi/node_modules/d/x.js":          "export default 1\n",
		"hmi/node_modules/d/package.json":  "-> ../../../../out/package.json",
		"hmi/node_modules/d/tsconfig.json": "-> ../../../../out/tsconfig.json",
		"hmi/node_modules/l.js":            "-> ../../../out/x.js",
		"hmi/node_modules/all":             "-> ../../../out",
		".git/refs/heads/secret-branch":    "0000\n",
	})

	packs, err := os.UserCacheDir()
	if err != nil {
		t.Fatal(err)
	}
	packs = filepath.Join(packs, "nautilus", "hmi-packs")
	if d := os.Getenv("NAUT_HMI_PACKS"); d != "" {
		packs = d
	}
	if packs, err = filepath.EvalSymlinks(packs); err != nil {
		t.Fatal(err) // TestMain's or an earlier check's build unpacks it
	}
	below := func(dir, p string) bool { return p == dir || strings.HasPrefix(p, strings.TrimSuffix(dir, "/")+"/") }
	foreign := func(opened []string) (out []string) {
		for _, p := range opened {
			switch {
			case below(proj, p), below(packs, p):
			case below(filepath.Dir(p), packs) && slices.Contains([]string{"package.json", ".pnp.cjs", ".pnp.js", ".pnp.data.json"}, filepath.Base(p)), below(p, packs): // the docs name these
			case regexp.MustCompile(`^/proc/(self|\d+)/(maps|cgroup|mountinfo|cpuset)$`).MatchString(p), below("/sys/fs/cgroup", p), below("/sys/kernel/mm", p),
				below("/sys/devices/system/cpu", p), p == os.Args[0]: // Go's runtime
			case p == "/etc/machine-id": // a library of this test binary, and not of naut
			// The race detector's own startup, before any of naut: an empty
			// program built with -race opens these, and without it neither.
			case raceEnabled && regexp.MustCompile(`^/proc/(self|\d+)/(cmdline|environ)$`).MatchString(p):
			case below("/usr/share/zoneinfo", p), p == "/dev/null", p == "/etc/localtime", p == "/etc/ld.so.cache", regexp.MustCompile(`^(/usr)?/lib(64)?/.*\.so[.0-9]*$`).MatchString(p):
			default:
				if !slices.Contains(out, p) {
					out = append(out, p)
				}
			}
		}
		slices.Sort(out)
		return out
	}

	opened, written, out := tracedOpens(t, box, "check", "--json", "--sim-only", proj)
	if f := foreign(opened); len(f) > 0 {
		t.Errorf("opened, and is neither the project nor naut's:\n%s", strings.Join(f, "\n"))
	}
	for _, p := range written {
		if p != "/dev/null" && !below(packs, p) {
			t.Errorf("written: %s", p)
		}
	}
	if strings.Contains(out, "secret-branch") {
		t.Errorf("a name in .git is in the output:\n%s", out)
	}
	// The screen was built at all: each route is in the output, by its file.
	for name := range routes {
		if slices.Contains([]string{"mapped.js", "map.js", "sourcemap.js", "beside.js", "globsgit.js", "style.js", "datastyle.js", "globs.js", "markup.js", "svelterune.js"}, name) {
			continue // builds, or the error is in the file it imports
		}
		if !strings.Contains(out, "hmi/src/routes/"+name+":") {
			t.Errorf("no word about %s", name)
		}
	}
	for _, name := range []string{"Glob.svelte", "Markup.svelte", "r.svelte.js"} {
		if !strings.Contains(out, "hmi/src/routes/"+name) {
			t.Errorf("no word about %s", name)
		}
	}
	if t.Failed() {
		t.Log(out)
	}

	// The plain check does go to each of these on the bundler's way to a file, so
	// the trace would show it.
	opened, _, _ = tracedOpens(t, box, "check", "--json", "--render=false", proj)
	f := foreign(opened)
	for _, want := range []string{"out", "out/package.json", "package.json", "node_modules/pkg/package.json"} {
		if !slices.Contains(f, filepath.Join(up, want)) {
			t.Errorf("the plain check did not open %s: %v", want, f)
		}
	}
	// But it opens no file there that a screen would show, and lists no more.
	for _, no := range []string{"out/deep", "out/x.js", "out/x.js.map", "out/deep/y.js", "out/x.css", "out/x.svg", "out/X.svelte"} {
		if slices.Contains(f, filepath.Join(up, no)) {
			t.Errorf("the plain check opened %s", no)
		}
	}

	// naut run leaves out what is not judged and builds the rest: a page for
	// each such route, and one that needs none.
	mixed := []string{"main.js", "hash.js", "hashfile.js", "colon.js", "dots.js", "pattern.js", "template.js", "require.js", "typed.ts", "data.js", "markup.js", "svelterune.js"}
	for name := range routes {
		if !slices.Contains(mixed, name) {
			if err := os.Remove(filepath.Join(proj, "hmi/src/routes", name)); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, name := range mixed {
		simTree(t, proj, map[string]string{"hmi/src/routes/p-" + name + "/+page.svelte": "<script>import '../" + name + "';</script>\n"})
	}
	simTree(t, proj, map[string]string{"hmi/src/routes/+page.svelte": "<p>home</p>\n"})
	for _, name := range []string{"Glob.svelte", "GlobGit.svelte"} { // the page of all components would need them
		if err := os.Remove(filepath.Join(proj, "hmi/src/routes", name)); err != nil {
			t.Fatal(err)
		}
	}
	opened, written, out = tracedOpens(t, box, "screens", proj)
	if f := foreign(opened); len(f) > 0 {
		t.Errorf("the build that leaves pages out opened, and is neither the project nor naut's:\n%s", strings.Join(f, "\n"))
	}
	for _, p := range written {
		if p != "/dev/null" && !below(packs, p) {
			t.Errorf("the build that leaves pages out wrote: %s", p)
		}
	}
	if !strings.Contains(out, "13 pages, 12 not shown") { // each of mixed, and not the home page
		t.Errorf("not every route is left out, and no more:\n%s", out)
	}
	for _, name := range mixed {
		if !strings.Contains(out, "  page /p-"+name+": ") {
			t.Errorf("no page left out for %s", name)
		}
	}
}

// What check opens of a project comes through project.DirFS, which in
// sim-only opens nothing else. This follows the calls from check, by name, so
// it looks at more functions than check can reach and at none fewer.
func TestCheckOpensProjectsThroughDirFS(t *testing.T) {
	pkgs, err := parser.ParseDir(token.NewFileSet(), ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	funcs := map[string][]ast.Node{}
	for _, f := range pkgs["main"].Files {
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Body != nil {
					funcs[d.Name.Name] = append(funcs[d.Name.Name], d.Body)
				}
			case *ast.GenDecl:
				for _, s := range d.Specs {
					if v, ok := s.(*ast.ValueSpec); ok {
						for _, n := range v.Names {
							funcs[n.Name] = append(funcs[n.Name], v)
						}
					}
				}
			}
		}
	}
	// Reached by a name that means something else there, or only outside
	// sim-only. Each with why.
	notCheck := map[string]string{}
	seen := map[string]string{"runCheck": ""}
	for queue := []string{"runCheck"}; len(queue) > 0; queue = queue[1:] {
		name := queue[0]
		for _, body := range funcs[name] {
			ast.Inspect(body, func(n ast.Node) bool {
				if s, ok := n.(*ast.SelectorExpr); ok {
					if x, ok := s.X.(*ast.Ident); ok && x.Name == "os" && s.Sel.Name == "DirFS" && notCheck[name] == "" {
						way := name
						for at := seen[name]; at != ""; at = seen[at] {
							way = at + " > " + way
						}
						t.Errorf("os.DirFS on check's way: %s", way)
					}
				}
				if id, ok := n.(*ast.Ident); ok && funcs[id.Name] != nil {
					if _, ok := seen[id.Name]; !ok {
						seen[id.Name] = name
						queue = append(queue, id.Name)
					}
				}
				return true
			})
		}
	}
	if len(seen) < 100 {
		t.Errorf("only %d functions reached from runCheck", len(seen))
	}
}

// The lines strace writes for tracedOpens, and what straceLine makes of
// each. A line that looks like a call and is none of these is unreadable,
// and TestSimOnlyOpensOnlyTheProject fails on it.
func TestStraceLine(t *testing.T) {
	for _, c := range []struct {
		name, line      string
		opened, written []string
		ok              bool
	}{
		{"an open", `22546 openat(AT_FDCWD</box>, "p/x", O_RDONLY|O_CLOEXEC) = 3</box/p/x>`, []string{"/box/p/x", "/box/p/x"}, nil, true},
		{"an open to write", `22546 openat(AT_FDCWD</box>, "o", O_WRONLY|O_CREAT|O_TRUNC, 0666) = 3</box/o>`, []string{"/box/o", "/box/o"}, []string{"/box/o"}, true},
		{"an open from the working directory", `22546 open("x", O_RDONLY) = 3</run/x>`, []string{"/run/x", "/run/x"}, nil, true},
		{"an open resumed", `22546 <... openat resumed>) = 5</box/z>`, []string{"/box/z"}, nil, true},
		{"an open strace detached from", `22546 openat(AT_FDCWD</box>, "y", O_RDONLY <detached ...>`, []string{"/box/y"}, nil, true},
		{"a call strace detached from before it read it", `22546 ???( <detached ...>`, nil, nil, true},
		{"a call strace read no name of, with arguments", `22546 ???(0x7f, 0x1 <detached ...>`, nil, nil, false},
		{"a call this test does not know", `22546 open_by_handle_at(3, 0x1, O_RDONLY) = 4`, nil, nil, false},
		{"the end of a process", `22546 +++ exited with 0 +++`, nil, nil, true},
	} {
		opened, written, ok := straceLine(c.line, "/run")
		if ok != c.ok || !slices.Equal(opened, c.opened) || !slices.Equal(written, c.written) {
			t.Errorf("%s: %q gives %q, %q, %v; want %q, %q, %v", c.name, c.line, opened, written, ok, c.opened, c.written, c.ok)
		}
	}
}
