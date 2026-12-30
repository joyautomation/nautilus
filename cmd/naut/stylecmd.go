package main

// The style file (style:, internal/hmistyle): read for naut check, and
// handed to the screen build as JSON. Which value wins is the kit's to say
// (hmi/src/lib/style.ts); nothing here resolves it.

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/hmibuild"
	"github.com/joyautomation/nautilus/internal/hmistyle"
	"github.com/joyautomation/nautilus/internal/mimicdoc"
	"github.com/joyautomation/nautilus/internal/project"
)

// maxFont bounds a project's font file, which is carried in every page.
const maxFont = 2 << 20

// projectStyle is what a project has to say about style: its file (empty
// when it names none), its own option lists, and what to check them against.
type projectStyle struct {
	style *hmistyle.Style
	env   hmistyle.Env
	// own is the project's option lists, each replacing the kit's.
	own map[string][]hmistyle.Option
	// bad are sidecar files whose options don't read.
	bad []string
}

// readStyle reads the style file and the project's option lists. An error
// means the style file can't be read.
func readStyle(proj *project.Project, dir string) (*projectStyle, error) {
	out := &projectStyle{style: &hmistyle.Style{}, own: map[string][]hmistyle.Option{}}
	if proj.Style != "" {
		file := path.Clean(proj.Style)
		if !fs.ValidPath(file) {
			return nil, fmt.Errorf("style: path %q is outside the project", proj.Style)
		}
		raw, err := fs.ReadFile(project.DirFS(dir), file)
		if err != nil {
			return nil, fmt.Errorf("style: %w", err)
		}
		if out.style, err = hmistyle.Parse(raw, proj.Style); err != nil {
			return nil, err
		}
	}
	out.env.Components = hmistyle.KitComponents()
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	// a bad variable is the build's to report
	shared, _ := hmiShared(runEnv(hmiSharedEnv))
	for name, raw := range hmibuild.Sidecars(hmibuild.Options{Project: abs, Shared: shared, Confined: project.SimOnly()}) {
		opts, ok, err := hmistyle.ParseList(raw)
		switch {
		case err != nil:
			out.bad = append(out.bad, fmt.Sprintf("%s.component.json: options: %v", name, err))
		case ok:
			// a list of its own replaces the kit's; a file with only ports
			// says nothing about options
			out.own[name], out.env.Components[name] = opts, opts
			for _, o := range opts {
				if o.UI == "colour" && !hmistyle.ColourDefaultDraws(o.Default) {
					out.bad = append(out.bad, fmt.Sprintf("%s.component.json: options: %s: default %v is not a colour role, a {dark, light} pair or \"#rrggbb\" (nothing is drawn for it)", name, o.ID, o.Default))
				}
			}
		}
	}
	slices.Sort(out.bad)
	out.env.Types = map[string]hmistyle.Type{}
	out.env.Equipment = map[string]hmistyle.Equipment{}
	if pl := proj.Plant; pl != nil {
		for key, t := range pl.Types {
			var comps []string
			if t.Component != "" {
				comps = []string{t.Component}
			}
			out.env.Types[key] = hmistyle.Type{Name: t.Type, Components: comps}
		}
		drawn := drawnAs(dir)
		for _, e := range pl.Equipment {
			eq := hmistyle.Equipment{ID: e.ID, Components: drawn[strings.ToLower(e.ID)]}
			if t := pl.Type(e.Type); t != nil {
				if t.Component != "" && !slices.Contains(eq.Components, t.Component) {
					eq.Components = append(eq.Components, t.Component)
				}
				// the kit applies a type's values to whatever draws its equipment
				for key, typ := range out.env.Types {
					if typ.Name != t.Type {
						continue
					}
					for _, c := range eq.Components {
						if !slices.Contains(typ.Components, c) {
							typ.Components = append(typ.Components, c)
						}
					}
					out.env.Types[key] = typ
				}
			}
			out.env.Equipment[strings.ToLower(e.ID)] = eq
		}
		// a base's values reach its kinds' drawings, with or without an
		// asset type file of its own
		for kind, base := range plantBases(proj) {
			key := strings.ToLower(base)
			typ, ok := out.env.Types[key]
			if !ok {
				typ = hmistyle.Type{Name: base}
			}
			typ.Components = slices.Clone(typ.Components)
			for _, c := range out.env.Types[strings.ToLower(kind)].Components {
				if !slices.Contains(typ.Components, c) {
					typ.Components = append(typ.Components, c)
				}
			}
			out.env.Types[key] = typ
		}
	}
	out.env.Font = func(p string) error {
		_, err := readFont(dir, p)
		return err
	}
	return out, nil
}

// drawnAs is the components the project's mimics draw each plant id with.
func drawnAs(dir string) map[string][]string {
	out := map[string][]string{}
	for _, m := range hmibuild.Mimics(dir) {
		raw, err := fs.ReadFile(project.DirFS(dir), m)
		if err != nil {
			continue // naut check's mimic pass says so
		}
		if x, _, err := mimicdoc.ExpandUnits(raw); err == nil {
			raw = x
		}
		var doc struct {
			Equipment []struct{ Component, Plant string } `json:"equipment"`
		}
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		for _, e := range doc.Equipment {
			id := strings.ToLower(e.Plant)
			if id != "" && !slices.Contains(out[id], e.Component) {
				out[id] = append(out[id], e.Component)
			}
		}
	}
	return out
}

// readFont reads a font file inside the project: a link that leaves it is
// refused, as is what sim-only does not read.
func readFont(dir, name string) ([]byte, error) {
	if err := project.SimPath(dir, name); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	info, err := root.Stat(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	if info.Size() > maxFont {
		return nil, fmt.Errorf("it is over %d MB", maxFont>>20)
	}
	return root.ReadFile(filepath.FromSlash(name))
}

// styleData is the JSON the built screen hands the kit (StyleData in
// hmi/src/lib/style.ts), nil when the project says nothing about style.
func styleData(proj *project.Project, dir string) (json.RawMessage, error) {
	ps, err := readStyle(proj, dir)
	if err != nil {
		return nil, err
	}
	if ps.style.Empty() && len(ps.own) == 0 {
		return nil, nil
	}
	// a value JSON has no form for (.nan, a map with a number for a key) is
	// set aside, as check says
	for _, sec := range []map[string]map[string]any{{"": ps.style.Global}, ps.style.Types, ps.style.Equipment} {
		for _, values := range sec {
			for k, v := range values {
				if _, err := json.Marshal(v); err != nil {
					delete(values, k)
				}
			}
		}
	}
	data := struct {
		*hmistyle.Style
		Plant      map[string]string            `json:"plant,omitempty"`
		Bases      map[string]string            `json:"bases,omitempty"`
		Components map[string][]hmistyle.Option `json:"components,omitempty"`
		Fonts      map[string]string            `json:"fonts,omitempty"`
	}{Style: ps.style, Plant: plantTypes(proj), Bases: plantBases(proj), Components: ps.own, Fonts: map[string]string{}}
	for _, f := range ps.style.FontFiles() {
		url, err := fontURL(dir, f)
		if err != nil {
			return nil, fmt.Errorf("%s: font %s: %w", proj.Style, f, err)
		}
		data.Fonts[f] = url
	}
	return json.Marshal(data)
}

// plantBases is each asset type's base:, for those that have one.
func plantBases(proj *project.Project) map[string]string {
	out := map[string]string{}
	if pl := proj.Plant; pl != nil {
		for _, t := range pl.Types {
			if base, _ := pl.Base(t); base != "" {
				out[t.Type] = base
			}
		}
	}
	return out
}

// plantTypes is each plant id's asset type, by the id in lower case.
func plantTypes(proj *project.Project) map[string]string {
	out := map[string]string{}
	if pl := proj.Plant; pl != nil {
		for _, e := range pl.Equipment {
			if t := pl.Type(e.Type); t != nil {
				out[strings.ToLower(e.ID)] = t.Type
			}
		}
	}
	return out
}

// fontURL is a project's font file as the data URL a page carries.
func fontURL(dir, f string) (string, error) {
	raw, err := readFont(dir, f)
	if err != nil {
		return "", err
	}
	mime := "font/" + strings.TrimPrefix(strings.ToLower(path.Ext(f)), ".")
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw), nil
}

// styleRuleID is the warning ID a style rule reports under.
func styleRuleID(rule string) string {
	id := "style/warning"
	switch rule {
	case hmistyle.RuleContrast:
		id = "style/contrast"
	case hmistyle.RuleAlike:
		id = "style/look-alike"
	}
	return id
}

// checkStyle is naut check's pass over the style file and the option lists.
func checkStyle(loc manifestLoc, dir string, proj *project.Project) (errs, warns int) {
	ps, err := readStyle(proj, dir)
	if err != nil {
		de(loc.file, "style/error", err.Error())
		return 1, 0
	}
	for _, m := range ps.bad {
		warns++
		dw(loc.file, "style/warning", m)
	}
	es, ws := hmistyle.Check(ps.style, ps.env)
	for _, p := range es {
		errs++
		de(loc.file, "style/error", proj.Style+": "+p.Msg)
	}
	for _, p := range ws {
		warns++
		dw(loc.file, styleRuleID(p.Rule), proj.Style+": "+p.Msg)
	}
	if proj.Style != "" {
		say("%s: style: %s\n", loc.file, proj.Style)
	}
	return errs, warns
}
