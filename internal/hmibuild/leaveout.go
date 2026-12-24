package hmibuild

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/evanw/esbuild/pkg/api"
)

// A build with Options.LeaveOut that fails, and only for modules it does not
// judge, is tried once more with a module of naut's own in the place of each.
// The bundler gets nothing of the file: what naut's module holds is the rule,
// and where. It throws when it is run, so the pages that need it do not open,
// and the router shows what was thrown.

// leaveAt is where an unjudged module is asked for: a file, whoever asks for
// it, or one import of a file, which names nothing the build knows.
type leaveAt struct {
	file string          // the module, or with name the importer
	name string          // what the import says; it may be ""
	kind api.ResolveKind // ResolveNone for a file
}

// LeftOut is a page that needs a module the build does not judge.
type LeftOut struct {
	Page   string // the route id
	Reason string // "file:line:col: the rule"
	// Partly: the page asks for the module only by import(), so it may open,
	// without what needs the module. Not when it waits for that at once, which
	// the bundler does not say.
	Partly bool
}

const (
	leftNamespace = "nx-left"
	routerNode    = "nx:nx:router" // the router in the metafile
)

// leaveOut is the OnResolve of a confined build: find, except that in the
// second try naut's own module is what an unjudged one resolves to.
func (b *builder) leaveOut(pb api.PluginBuild, find func(api.OnResolveArgs) (api.OnResolveResult, error)) {
	pb.OnResolve(api.OnResolveOptions{Filter: `.*`}, func(a api.OnResolveArgs) (api.OnResolveResult, error) {
		r, err := find(a)
		at := leaveAt{file: r.Path}
		if err != nil {
			k, ok := err.(*kinded)
			script := a.Kind == api.ResolveJSImportStatement || a.Kind == api.ResolveJSDynamicImport || a.Kind == api.ResolveJSRequireCall
			if !ok || k.kind != NotJudged || !script || a.Namespace != "file" {
				return r, err // a style sheet cannot throw
			}
			at = leaveAt{a.Importer, a.Path, a.Kind}
			k.site = &at
		}
		if i, ok := b.left[at]; ok {
			return api.OnResolveResult{Path: strconv.Itoa(i), Namespace: leftNamespace}, nil
		}
		return r, err
	})
	pb.OnLoad(api.OnLoadOptions{Filter: `.*`, Namespace: leftNamespace}, func(a api.OnLoadArgs) (api.OnLoadResult, error) {
		i, err := strconv.Atoi(a.Path)
		if err != nil || i >= len(b.leftTexts) {
			return api.OnLoadResult{}, fmt.Errorf("no module %q", a.Path)
		}
		return api.OnLoadResult{Contents: &b.leftTexts[i], Loader: api.LoaderJS}, nil
	})
}

// throwing is a module that throws text. It is CommonJS, so that an import of
// any name from it builds. The bundler prints a string its own way, which
// would undo an escape in it, so the text is in the form encodeURIComponent
// gives it: no <, >, &, quote or line end reaches the page's script.
func throwing(text string) string {
	return "throw new Error(decodeURIComponent(" + jsq(encodeSegment(strings.ToValidUTF8(text, "\uFFFD"))) + ")); module.exports = {};"
}

// reasonOf is the reason of a NotJudged refusal with its place. An import's is
// the message's; that of a .svelte is a line of what it compiles to, so it is left out.
func (b *builder) reasonOf(k *kinded, m api.Message) string {
	var file string
	switch {
	case k.site != nil && k.site.kind == api.ResolveNone:
		return k.reason // errorAt has put it there
	case k.site != nil:
		file = k.site.file
	case m.Location != nil: // in a style sheet
		file = b.abs(m.Location.File)
	default:
		return k.reason
	}
	at := b.rel(file)
	if m.Location != nil && !svelteFile.MatchString(file) {
		at += fmt.Sprintf(":%d:%d", m.Location.Line, m.Location.Column+1)
	}
	return at + ": " + k.reason
}

// withoutUnjudged is the second try. leftOut is nil when it fails too, or
// leaves no page of the app's: the first try's errors are then what to say.
func (b *builder) withoutUnjudged(opts api.BuildOptions, left map[leaveAt]string) (r api.BuildResult, leftOut []LeftOut) {
	b.left = map[leaveAt]int{}
	var reasons []string
	for at, why := range left {
		b.left[at] = len(reasons)
		reasons = append(reasons, why)
		b.leftTexts = append(b.leftTexts, throwing(b.opts.LeaveOut+why))
	}
	opts.Metafile = true
	if r = api.Build(opts); len(r.Errors) > 0 {
		return r, nil
	}
	leftOut, err := b.app.leftOut(r.Metafile, reasons)
	if err != nil {
		return r, nil
	}
	return r, leftOut
}

// leftOut is the pages that need one of naut's throwing modules, by the
// bundler's own account of what imports what (its metafile).
func (a *appSource) leftOut(metafile string, reasons []string) ([]LeftOut, error) {
	type edge struct{ Path, Kind, Original string }
	var g struct {
		Inputs map[string]struct{ Imports []edge }
	}
	if err := json.Unmarshal([]byte(metafile), &g); err != nil {
		return nil, err
	}
	// The router imports every module of a page, by the name generate gave it.
	in := map[string]string{}
	for _, e := range g.Inputs[routerNode].Imports {
		in[e.Original] = e.Path
	}
	// find is the reason of the first throwing module that node runs into, in
	// the order modules run; with late also what is asked for when it runs.
	find := func(node string, late bool) string {
		seen := map[string]bool{}
		var walk func(string) string
		walk = func(node string) string {
			if n, ok := strings.CutPrefix(node, leftNamespace+":"); ok {
				if i, err := strconv.Atoi(n); err == nil && i < len(reasons) {
					return reasons[i]
				}
			}
			if seen[node] {
				return ""
			}
			seen[node] = true
			if node == routerNode {
				return "" // $app/state and the like: the router asks for every page, when it is opened
			}
			for _, e := range g.Inputs[node].Imports {
				// The bundler does not say where a require() is; most run at once.
				if e.Kind == "import-statement" || e.Kind == "require-call" || late && e.Kind == "dynamic-import" {
					if why := walk(e.Path); why != "" {
						return why
					}
				}
			}
			return ""
		}
		return walk(node)
	}
	var out []LeftOut
	runs := false // a page that at least may open, and is more than naut's list of the components
	for _, r := range a.routes {
		var parts []string
		for _, i := range r.Layouts {
			parts = append(parts, a.layouts[i].Component)
		}
		parts = append(parts, r.Page) // the router asks for the components first, then for the loads
		for _, i := range r.Layouts {
			parts = append(parts, a.layouts[i].Load)
		}
		parts = slices.DeleteFunc(append(parts, r.PageLoad), func(p string) bool { return p == "" })
		page := LeftOut{Page: r.ID}
		for _, late := range []bool{false, true} {
			for _, p := range parts {
				node, ok := in[p]
				if !ok {
					return nil, fmt.Errorf("the bundler does not say what %s imports", p)
				}
				if page.Reason == "" {
					page.Reason, page.Partly = find(node, late), late
				}
			}
		}
		if page.Reason != "" {
			out = append(out, page)
		}
		if (page.Reason == "" || page.Partly) && r.Page != componentsPageMod {
			runs = true
		}
	}
	if !runs || len(out) == 0 {
		return nil, fmt.Errorf("no page is left")
	}
	return out, nil
}
