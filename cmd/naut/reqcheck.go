package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/joyautomation/nautilus/acceptance"
	"github.com/joyautomation/nautilus/alarm"
	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/internal/reqs"
	"github.com/joyautomation/nautilus/runtime"
)

// checkRequirements runs the requirements file's rules (requirements:,
// docs/design/requirements.md §4): its own shape, its plant scope, its tag
// and alarm references, and the trace from every acceptance test that
// cites it. defs are the project's alarm definitions. today decides which
// tests are skipped.
func checkRequirements(loc manifestLoc, dir string, proj *project.Project, rt *runtime.Runtime, defs []alarm.Def, today time.Time) (errs, warns int) {
	if proj.Requirements == "" {
		return 0, 0
	}
	fsys := os.DirFS(dir)
	report := func(ps []reqs.Problem) {
		for _, p := range ps {
			sev := sevError
			if reqs.IsWarning(p.ID) {
				sev = sevWarning
				warns++
			} else {
				errs++
			}
			d := Diag{File: loc.file, Sev: sev, ID: p.ID, Msg: p.Msg, ShowID: true, Fix: reqs.FixOf(p.ID)}
			if p.File != "" {
				d.File = filepath.Join(dir, filepath.FromSlash(p.File))
				if p.Line > 0 {
					d.Line, d.Col = p.Line, 1
				}
			}
			emit(d)
		}
	}
	raw, err := fs.ReadFile(fsys, proj.Requirements)
	if err != nil {
		report([]reqs.Problem{{ID: "REQ001", Msg: fmt.Sprintf("requirements: %s cannot be read: %v", proj.Requirements, err)}})
		return errs, warns
	}
	f, shape := reqs.Decode(proj.Requirements, raw)
	if f == nil {
		report(shape)
		return errs, warns
	}
	report(reqs.Check(f, shape, requirementsEnv(fsys, proj, rt, defs, today)))
	leaves, live := 0, 0
	for _, r := range f.Reqs {
		if r.Live() {
			live++
		}
		if f.Leaf(r) {
			leaves++
		}
	}
	say("%s: requirements: %s, %s\n", loc.file, plural(live, "requirement"), plural(leaves, "leaf"))
	return errs, warns
}

// requirementsEnv resolves what the requirements file names: the plant's
// ids, the tags, the alarms, and every test of every suite.
func requirementsEnv(fsys fs.FS, proj *project.Project, rt *runtime.Runtime, defs []alarm.Def, today time.Time) reqs.Env {
	env := reqs.Env{
		Tag:      func(name string) string { return proj.TagProblem(rt, name) },
		Disabled: proj.ReqDisabled,
	}
	if pl := proj.Plant; pl != nil {
		env.Plant = true
		for _, a := range pl.Areas {
			env.Areas = append(env.Areas, a.ID)
		}
		for _, e := range pl.Equipment {
			env.Equipment = append(env.Equipment, e.ID)
		}
	}
	for _, d := range defs {
		id := d.ID
		if id == "" {
			id = d.Tag
		}
		env.Alarms = append(env.Alarms, id)
	}
	paths, err := acceptance.DiscoverSuites(fsys)
	if err != nil {
		env.Broken = append(env.Broken, reqs.BrokenSuite{File: ".", Err: err.Error()})
		return env
	}
	for _, p := range paths {
		s, err := acceptance.LoadSuite(fsys, p)
		if err != nil {
			env.Broken = append(env.Broken, reqs.BrokenSuite{File: p, Err: err.Error()})
			continue
		}
		for _, t := range s.Tests {
			env.Tests = append(env.Tests, reqs.TestRef{File: p, Line: t.Line, Name: t.Name, Skipped: s.Skipped(t, today)})
		}
	}
	return env
}
