package project

import (
	"fmt"
	"io/fs"
	"regexp"
	"strings"

	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/plant"
	"github.com/joyautomation/nautilus/iobind"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// IODisabled is the I/O list warnings check: disable: switches off
// project-wide (IO010, IO012), by upper-case ID. Structure refuses any
// other IO ID there.
func (c *CheckConfig) IODisabled() map[string]bool {
	out := map[string]bool{}
	if c == nil {
		return out
	}
	for _, id := range c.Disable {
		if u := strings.ToUpper(strings.TrimSpace(id)); slicesContains(iobind.Disableable, u) {
			out[u] = true
		}
	}
	return out
}

// ioRuleProblem is check.disable's word on an IO ID it does not take.
func ioRuleProblem(id string) string {
	u := strings.ToUpper(strings.TrimSpace(id))
	switch {
	case slicesContains(iobind.Disableable, u):
		return ""
	case u == "IO020":
		return fmt.Sprintf("check.disable: %s is silenced on its row, not project-wide: give the row allow: { IO020: \"<where the fail state is enforced>\" }", id)
	default:
		return fmt.Sprintf("check.disable: %s is not an I/O list warning that can be disabled (%s; IO020 is silenced on its row, and an error never is)", id, strings.Join(iobind.Disableable, ", "))
	}
}

func slicesContains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

var identToken = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// CheckIOList runs the I/O list's rules that need the whole project
// (docs/design/io-list.md §6): IO010, IO012, IO020 and IO021. defs are the
// alarm definitions (CheckAlarms). A tag counts as referenced when a
// program binds it, an alarm's tag is it, a mimic or scene names it, or an
// asset type's template expands to it.
func (p *Project) CheckIOList(fsys fs.FS, rt *runtime.Runtime, defs []alarm.Def) (errs, warns []iolist.Problem) {
	return p.CheckIOListAll(fsys, rt, defs, nil)
}

// CheckIOListAll is CheckIOList that also gives silenced the warnings
// switched off (iobind.Set.ChecksAll).
func (p *Project) CheckIOListAll(fsys fs.FS, rt *runtime.Runtime, defs []alarm.Def, silenced func(iolist.Problem, string)) (errs, warns []iolist.Problem) {
	set := p.ioList
	if set == nil {
		return nil, nil
	}
	refs := map[string]bool{}
	ref := func(name string) {
		root := strings.TrimPrefix(strings.TrimSpace(name), "!")
		if i := strings.IndexAny(root, ".["); i > 0 {
			root = root[:i]
		}
		if root != "" {
			refs[ir.NameKey(root)] = true
		}
	}
	if rt != nil {
		for name := range rt.Globals() {
			ref(name)
		}
	}
	for _, d := range defs {
		ref(d.Tag)
	}
	// A screen names a tag in a binding, a label or a control: every
	// identifier in the file counts, which may miss an unused input but
	// never warns on a used one.
	mimics, _, _ := scanScreens(fsys)
	scenes, _ := SceneFiles(fsys)
	for _, f := range append(mimics, scenes...) {
		if raw, err := fs.ReadFile(fsys, f); err == nil {
			for _, tok := range identToken.FindAll(raw, -1) {
				ref(string(tok))
			}
		}
	}
	if pl := p.Plant; pl != nil {
		for _, e := range pl.Equipment {
			t := pl.Type(e.Type)
			if t == nil {
				continue
			}
			for _, tpl := range t.Templates() {
				if e.Tag == "" && strings.Contains(tpl, "{tag}") {
					continue // signal-only equipment has no tag to expand
				}
				ref(plant.Expand(tpl, e.Tag))
			}
		}
	}
	return set.ChecksAll(func(tag string) bool { return refs[ir.NameKey(tag)] }, p.ioDisabled, silenced)
}

// DeclaredByIOList says whether the I/O list declares a tag (by
// ir.NameKey).
func (p *Project) DeclaredByIOList(name string) bool {
	if p.ioList == nil {
		return false
	}
	for _, t := range p.ioList.Tags {
		if ir.SameName(t.Name, name) {
			return true
		}
	}
	return false
}
