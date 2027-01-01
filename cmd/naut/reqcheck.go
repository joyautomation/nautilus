package main

import (
	"encoding/json"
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
	fsys := project.DirFS(dir)
	report := func(ps []reqs.Problem) {
		for _, p := range ps {
			sev := sevError
			if reqs.IsWarning(p.ID) {
				sev = sevWarning
				warns++
			} else {
				errs++
			}
			d := reqDiag(loc, dir, p)
			d.Sev = sev
			emit(d)
		}
	}
	raw, err := fs.ReadFile(fsys, proj.Requirements)
	if err != nil {
		report([]reqs.Problem{{ID: "REQ001", Msg: fmt.Sprintf("requirements: %s cannot be read: %v", proj.Requirements, err)}})
		chk.stopped()
		return errs, warns
	}
	f, shape := reqs.Decode(proj.Requirements, raw)
	if len(shape) > 0 {
		chk.stopped() // what has the wrong shape was not read
	}
	if f == nil {
		report(shape)
		return errs, warns
	}
	env := requirementsEnv(fsys, proj, rt, defs, today)
	env.Silenced = func(p reqs.Problem, why string) { off(reqDiag(loc, dir, p), why) }
	report(reqs.Check(f, shape, env))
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

// reqDiag is a requirements problem as a diagnostic, less its severity.
func reqDiag(loc manifestLoc, dir string, p reqs.Problem) Diag {
	d := Diag{File: loc.file, ID: p.ID, Msg: p.Msg, ShowID: true, Fix: reqs.FixOf(p.ID)}
	if p.File != "" {
		d.File = filepath.Join(dir, filepath.FromSlash(p.File))
		if p.Line > 0 {
			d.Line, d.Col = p.Line, 1
		}
	}
	return d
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

// testRequirements loads the requirements file for naut test. When it does
// not load cleanly, the block is not shown and note says so: naut check
// reports why.
func testRequirements(fsys fs.FS, name string) (*reqs.File, string) {
	raw, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, fmt.Sprintf("requirements: not shown, %s cannot be read (naut check reports REQ001)", name)
	}
	f, shape := reqs.Decode(name, raw)
	if f == nil || len(shape) > 0 {
		id := "REQ001"
		if len(shape) > 0 {
			id = shape[0].ID
		}
		return nil, fmt.Sprintf("requirements: not shown, naut check reports %s in %s", id, name)
	}
	return f, ""
}

// reportCoverage prints naut test's requirements block after the summary
// (§5), or with --json one event per leaf after the test events. Coverage
// never changes the exit code.
func reportCoverage(f *reqs.File, note string, all []reqs.TestRef, results []acceptance.Result, selected, asJSON bool) {
	if f == nil {
		if note != "" {
			if asJSON {
				fmt.Fprintln(os.Stderr, "naut test:", note)
			} else {
				fmt.Fprintln(os.Stdout, "\n"+note)
			}
		}
		return
	}
	var chosen []reqs.Outcome
	for _, r := range results {
		chosen = append(chosen, reqs.Outcome{Name: r.Name, Failed: !r.Passed && !r.Skipped, Skipped: r.Skipped})
	}
	cv := reqs.Cover(f, all, chosen, selected)
	if !asJSON {
		cv.Write(os.Stdout)
		return
	}
	enc := json.NewEncoder(os.Stdout)
	for _, ev := range cv.Events() {
		if enc.Encode(ev) != nil {
			return
		}
	}
}
