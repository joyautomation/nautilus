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
		raw, err := fs.ReadFile(project.DirFS(dir), proj.Style)
		if err != nil {
			return nil, fmt.Errorf("style: %w", err)
		}
		if out.style, err = hmistyle.Parse(raw, proj.Style); err != nil {
			return nil, err
		}
	}
	out.env.Components = hmistyle.KitComponents()
	sidecars, err := hmibuild.Sidecars(dir)
	if err != nil {
		return nil, err
	}
	for name, raw := range sidecars {
		opts, ok, err := hmistyle.ParseList(raw)
		switch {
		case err != nil:
			out.bad = append(out.bad, fmt.Sprintf("%s.component.json: options: %v", name, err))
		case ok:
			// a list of its own replaces the kit's; a file with only ports
			// says nothing about options
			out.own[name], out.env.Components[name] = opts, opts
		}
	}
	slices.Sort(out.bad)
	out.env.Types = map[string]hmistyle.Type{}
	out.env.Equipment = map[string]hmistyle.Equipment{}
	if pl := proj.Plant; pl != nil {
		for key, t := range pl.Types {
			out.env.Types[key] = hmistyle.Type{Name: t.Type, Component: t.Component}
		}
		drawn := drawnAs(dir)
		for _, e := range pl.Equipment {
			eq := hmistyle.Equipment{ID: e.ID, Components: drawn[strings.ToLower(e.ID)]}
			if t := pl.Type(e.Type); t != nil && t.Component != "" && !slices.Contains(eq.Components, t.Component) {
				eq.Components = append(eq.Components, t.Component)
			}
			out.env.Equipment[strings.ToLower(e.ID)] = eq
		}
	}
	out.env.HasFont = func(p string) bool {
		_, err := readFont(dir, p)
		return err == nil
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
// refused.
func readFont(dir, name string) ([]byte, error) {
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
		return nil, fmt.Errorf("%s is over %d MB", name, maxFont>>20)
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
	data := struct {
		*hmistyle.Style
		Plant      map[string]string            `json:"plant,omitempty"`
		Components map[string][]hmistyle.Option `json:"components,omitempty"`
		Fonts      map[string]string            `json:"fonts,omitempty"`
	}{Style: ps.style, Plant: map[string]string{}, Components: ps.own, Fonts: map[string]string{}}
	if pl := proj.Plant; pl != nil {
		for _, e := range pl.Equipment {
			if t := pl.Type(e.Type); t != nil {
				data.Plant[strings.ToLower(e.ID)] = t.Type
			}
		}
	}
	for _, f := range ps.style.FontFiles() {
		raw, err := readFont(dir, f)
		if err != nil {
			return nil, fmt.Errorf("%s: font %s: %w", proj.Style, f, err)
		}
		mime := "font/" + strings.TrimPrefix(strings.ToLower(path.Ext(f)), ".")
		data.Fonts[f] = "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(raw)
	}
	return json.Marshal(data)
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
		switch m := proj.Style + ": " + p.Msg; p.Rule {
		case hmistyle.RuleContrast:
			dw(loc.file, "style/contrast", m)
		case hmistyle.RuleAlike:
			dw(loc.file, "style/look-alike", m)
		default:
			dw(loc.file, "style/warning", m)
		}
	}
	if proj.Style != "" {
		say("%s: style: %s\n", loc.file, proj.Style)
	}
	return errs, warns
}
