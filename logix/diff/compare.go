package diff

import (
	"bytes"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/lang/l5x"
)

// compareFiles judges the project's document against the upload's. upload is
// what the controller (or the file in hand) has; project is what the
// writer would send in its place. An item on one side only is CHANGED
// (NOT-CARRIED where Options.NotCarried says the writer cannot carry it);
// an upload item the writer refused is REFUSED.
func compareFiles(upload, project *l5x.File, o Options) *Report {
	return compare(upload, project, o, nil, nil)
}

// CompareXML is the entry point: it compares two L5X documents' XML, with
// the raw backstop (raw.go): nothing the structured comparison does not examine
// reads SAME. project may be nil when the writer sent nothing (Options says
// why). An error is an upload or project that does not parse.
func CompareXML(upload, project []byte, o Options) (*Report, error) {
	if o.IgnoreValues {
		upload = withoutValues(upload)
		if project != nil {
			project = withoutValues(project)
		}
	}
	// A TIMER's timing state (its control word's bits 0-28) is masked on both sides (scanstate.go).
	// An Add-On Instruction instance's EnableIn/EnableOut are masked the same way, before
	// the structured read too, which compares initial values.
	uf, upload, err := parseAOIMasked(upload, nil)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	ur, err := rawOf(maskTimers(upload, typesOf(uf)))
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	var pf *l5x.File
	var pr *rawItems
	if project != nil {
		if pf, project, err = parseAOIMasked(project, nil); err != nil {
			return nil, fmt.Errorf("project: %w", err)
		}
		if pr, err = rawOf(maskTimers(project, typesOf(pf)), aoisOf(uf)...); err != nil {
			return nil, fmt.Errorf("project: %w", err)
		}
	}
	return compare(uf, pf, o, ur, pr), nil
}

// CompareRenders compares the upload with a project the writer rendered in
// pieces, one document per task. Controller-scope declarations (tags, UDTs,
// Add-On Instructions, modules) are judged once, against the union of the
// pieces: an item missing from one piece is one-sided only if it is missing
// from all of them. Whatever no piece carries is REFUSED with o.Partial,
// never CHANGED.
func CompareRenders(upload []byte, renders []Piece, o Options) (*Report, error) {
	// A TIMER's timing state (its control word's bits 0-28) is masked on both sides (scanstate.go). A
	// render's L5K follows the UDTs of every render: the pieces are one
	// project.
	aois := map[string]bool{}
	for _, r := range renders {
		if f, err := l5x.Parse(r.XML); err == nil {
			for k := range aoiNamesOf(f) {
				aois[k] = true
			}
		}
	}
	o.older = olderBlockTexts(renders)
	renders = append([]Piece(nil), renders...) // masked below; the caller's stay as they are
	if o.IgnoreValues {
		upload = withoutValues(upload)
		for i := range renders {
			renders[i].XML = withoutValues(renders[i].XML)
		}
	}
	uf, upload, err := parseAOIMasked(upload, aois)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	ur, err := rawOf(maskTimers(upload, typesOf(uf)))
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	var files []*l5x.File
	var raws []*rawItems
	var parts []string
	var types []*l5x.DataType
	for i, r := range renders {
		f, x, err := parseAOIMasked(r.XML, aois)
		if err != nil {
			return nil, fmt.Errorf("render %d: %w", i+1, err)
		}
		renders[i].XML = x
		files = append(files, f)
		types = append(types, typesOf(f)...)
	}
	for i, r := range renders {
		f := files[i]
		ri, err := rawOf(maskTimers(r.XML, types), aoisOf(uf)...)
		if err != nil {
			return nil, fmt.Errorf("render %d: %w", i+1, err)
		}
		if r.Part == PartProgram && f.Controller != nil {
			if o.stubs == nil {
				o.stubs = map[string]bool{}
			}
			for _, tg := range f.Controller.Tags {
				o.stubs[fold(tg.Name)] = true
			}
		}
		raws = append(raws, ri.only(r.Part))
		parts = append(parts, r.Part)
	}
	pf, pr, disagree := mergeRenders(files, raws, parts, o.Partial != "")
	o.disagree = map[string]bool{}
	for _, k := range disagree {
		if !strings.HasPrefix(k, "program ") { // a program's attributes are refused anyway
			o.disagree[k] = true
		}
	}
	rep := compare(uf, pf, o, ur, pr)
	refuseFBDDecls(rep, files, renders, parts)
	return rep, nil
}

const fbdDeclsCause = "an FBD routine write sends no AOI definition or controller-tag data (the controller keeps its own); a whole-project write WOULD differ: "

// refuseFBDDecls turns a CHANGED item that only an FBD declarations piece
// speaks for into REFUSED by line, with both halves of the reason. Items
// another piece also carries (a ladder or ST routine uses the same Add-On
// Instruction, or declares the tag) stay as they are.
func refuseFBDDecls(rep *Report, files []*l5x.File, pieces []Piece, parts []string) {
	fa, ft, fu := map[string]bool{}, map[string]bool{}, map[string]bool{}
	oa, ot, ou := map[string]bool{}, map[string]bool{}, map[string]bool{}
	sole := true // no other piece declares the controller: the FBD piece is the only source
	any := false
	kept := map[string]bool{} // what a PartDefinitions piece holds: its own to say
	for i, f := range files {
		if f == nil || f.Controller == nil {
			continue
		}
		if parts[i] == PartDefinitions {
			for _, x := range f.Controller.AOIs {
				kept[fold(x.Name)] = true
			}
			for _, x := range f.Controller.DataTypes {
				kept[fold(x.Name)] = true
			}
			continue
		}
		stub := parts[i] == PartProgram || parts[i] == PartRoutine || parts[i] == PartSchedule
		a, t, u := oa, ot, ou
		if pieces[i].FBDDecls {
			a, t, u = fa, ft, fu
			any = true
		} else if !stub {
			sole = false
		}
		for _, x := range f.Controller.AOIs {
			a[fold(x.Name)] = true
		}
		for _, x := range f.Controller.DataTypes {
			u[fold(x.Name)] = true
		}
		if !stub {
			for _, x := range f.Controller.Tags {
				t[fold(x.Name)] = true
			}
		}
	}
	if !any {
		return
	}
	aoiOf := func(it Item) string {
		n := fold(it.Name)
		switch {
		case it.Kind == "aoi":
			return n
		case it.Kind == "aoi-param":
			n, _, _ = strings.Cut(n, ".")
			return n
		case (it.Kind == "routine" || it.Kind == "tag") && strings.HasPrefix(n, "aoi:"):
			n = n[len("aoi:"):]
			if j := strings.IndexAny(n, "./"); j >= 0 {
				n = n[:j]
			}
			return n
		}
		return ""
	}
	for i, it := range rep.Items {
		if it.Verdict != Changed {
			continue
		}
		own := false
		n := fold(it.Name)
		a := aoiOf(it)
		switch {
		case a != "":
			own = !kept[a] && (sole || fa[a] && !oa[a])
		case it.Kind == "udt":
			own = !kept[n] && (sole || fu[n] && !ou[n])
		case it.Kind == "udt-member":
			u, _, _ := strings.Cut(n, ".")
			own = !kept[u] && (sole || fu[u] && !ou[u])
		case it.Kind == "tag":
			// a program tag ("Prog.Tag") is the program piece's, not this one's
			own = ft[n] && !ot[n] || sole && !strings.Contains(n, ".")
		case it.Kind == "controller" || it.Kind == "module":
			own = sole // nothing but the FBD piece declares the controller
		}
		if !own {
			continue
		}
		rep.Items[i].Verdict = Refused
		rep.Items[i].Details = []string{fbdDeclsCause + strings.Join(it.Details, "; ")}
	}
}

// Piece is one document the writer rendered, and which part of the project
// it speaks for: PartAll, the controller-scope declarations (PartDecls: the
// skeleton, whose program is a placeholder), or the programs alone
// (PartProgram: a program partial, whose controller tags are context).
type Piece struct {
	XML  []byte
	Part string
	// FBDDecls marks a PartDecls piece rendered from an FBD routine's
	// declarations alone. An FBD routine write sends no Add-On Instruction
	// definition and no controller-tag data (the controller keeps its own),
	// so a difference only this piece shows is REFUSED, never CHANGED.
	FBDDecls bool
	// Older is the same render with every ST Add-On Instruction body as the
	// tree writes it, which is what a naut wrote before a body went out as
	// its own text (writer.Options.TreeSTBlocks); nil when no body differs.
	// An upload that holds that text for a body the project is now sending
	// as its own reads EQUIVALENT-TEXT, never SAME.
	Older []byte
}

const (
	PartAll     = ""
	PartDecls   = "decls"
	PartProgram = "program"
	// PartRoutine is a routine partial: only its routines count (its tags
	// are context stubs and its controller is a placeholder).
	PartRoutine = "routine"
	// PartSchedule is the schedule of a program made of several pieces
	// (writer.WriteSchedule): its task, its programs' attributes and a
	// generated main routine. With one, it is the only source of tasks and
	// of the programs' own attributes (main routine, disabled); the other
	// pieces give routines, tags and declarations.
	PartSchedule = "schedule"
	// PartDefinitions is the types and Add-On Instructions no routine uses
	// (writer.WriteDefinitions): nothing else in it counts. It does not
	// declare the controller, so what only such a piece leaves unsaid is
	// still unsaid.
	PartDefinitions = "definitions"
)

// mergeRenders is the union of the pieces by folded name, first piece
// first. A name two pieces carry differently is returned as "kind name".
func mergeRenders(files []*l5x.File, raws []*rawItems, parts []string, partial bool) (*l5x.File, *rawItems, []string) {
	out := &l5x.File{Controller: &l5x.Controller{}}
	pr := newRawItems()
	var disagree []string
	seenBad := map[string]bool{}
	// A schedule piece goes first, so the programs (and their canonical
	// form) take its attributes: another piece's are a disagreement on a
	// program, which is not reported (below).
	scheduled := false
	order := make([]int, 0, len(files))
	for i := range files {
		if parts[i] == PartSchedule {
			scheduled = true
			order = append(order, i)
		}
	}
	for i := range files {
		if parts[i] != PartSchedule {
			order = append(order, i)
		}
	}
	for _, i := range order {
		f := files[i]
		for k, v := range raws[i].canon {
			if scheduled && parts[i] != PartSchedule && strings.HasPrefix(k, "task ") {
				continue // the schedule's to say: a routine's piece schedules itself alone
			}
			if old, ok := pr.canon[k]; ok && old != v && !seenBad[k] {
				seenBad[k] = true
				disagree = append(disagree, k)
			} else if !ok {
				pr.canon[k] = v
				pr.take(raws[i], k)
				if raws[i].l5k[k] {
					pr.l5k[k] = true
				}
			}
		}
		pr.refuse = append(pr.refuse, raws[i].refuse...)
		if f == nil || f.Controller == nil {
			continue
		}
		c := f.Controller
		o := out.Controller
		if parts[i] == PartProgram || parts[i] == PartRoutine || parts[i] == PartSchedule {
			cc := *c
			cc.Modules, cc.DataTypes, cc.Tags, cc.AOIs = nil, nil, nil, nil
			c = &cc
		} else if parts[i] == PartDefinitions {
			c = &l5x.Controller{DataTypes: c.DataTypes, AOIs: c.AOIs}
		} else if o.Name == "" {
			cp := *c
			cp.Modules, cp.DataTypes, cp.Tags, cp.AOIs, cp.Programs, cp.Tasks = nil, nil, nil, nil, nil, nil
			cp.Programs = o.Programs // a program piece may have come first
			cp.Tasks = o.Tasks       // and the schedule's task
			*o = cp
			out.Controller = o
		}
		if parts[i] == PartDecls {
			cc := *c
			cc.Programs = nil
			c = &cc
		}
		if scheduled {
			if parts[i] == PartSchedule {
				o.Tasks = append(o.Tasks, f.Controller.Tasks...)
			}
		} else if !partial && parts[i] != PartProgram && parts[i] != PartRoutine {
			for _, t := range c.Tasks {
				if !hasName(len(o.Tasks), func(j int) string { return o.Tasks[j].Name }, t.Name) {
					o.Tasks = append(o.Tasks, t)
				}
			}
		}
		for _, m := range c.Modules {
			if !hasName(len(o.Modules), func(j int) string { return o.Modules[j].Name }, m.Name) {
				o.Modules = append(o.Modules, m)
			}
		}
		for _, d := range c.DataTypes {
			if !hasName(len(o.DataTypes), func(j int) string { return o.DataTypes[j].Name }, d.Name) {
				o.DataTypes = append(o.DataTypes, d)
			}
		}
		for _, t := range c.Tags {
			if !hasName(len(o.Tags), func(j int) string { return o.Tags[j].Name }, t.Name) {
				o.Tags = append(o.Tags, t)
			}
		}
		for _, a := range c.AOIs {
			if !hasName(len(o.AOIs), func(j int) string { return o.AOIs[j].Name }, a.Name) {
				o.AOIs = append(o.AOIs, a)
			}
		}
		for _, p := range c.Programs {
			var dst *l5x.Program
			for _, q := range o.Programs {
				if fold(q.Name) == fold(p.Name) {
					dst = q
				}
			}
			if dst == nil {
				cp := *p
				cp.Tags, cp.Routines = nil, nil
				dst = &cp
				o.Programs = append(o.Programs, dst)
			}
			for _, t := range p.Tags {
				if parts[i] == PartRoutine {
					break
				}
				if !hasName(len(dst.Tags), func(j int) string { return dst.Tags[j].Name }, t.Name) {
					dst.Tags = append(dst.Tags, t)
				}
			}
			for _, r := range p.Routines {
				if !hasName(len(dst.Routines), func(j int) string { return dst.Routines[j].Name }, r.Name) {
					dst.Routines = append(dst.Routines, r)
				} else {
					// Two pieces carry the routine: the code must be the same
					// in both, read as the structured pass reads it (the
					// canonical XML leaves the code out).
					for _, q := range dst.Routines {
						if fold(q.Name) == fold(r.Name) && !sameCode(q, r) && !seenBad["routine "+fold(p.Name+"/"+r.Name)] {
							seenBad["routine "+fold(p.Name+"/"+r.Name)] = true
							disagree = append(disagree, "routine "+fold(p.Name+"/"+r.Name))
						}
					}
				}
			}
		}
	}
	return out, pr, disagree
}

// sameCode: two renderings of one routine say the same code.
func sameCode(a, b *l5x.Routine) bool {
	if a.Type != b.Type || a.Text != b.Text || !bytes.Equal(a.Raw, b.Raw) || len(a.Rungs) != len(b.Rungs) {
		return false
	}
	for i := range a.Rungs {
		x, y := a.Rungs[i], b.Rungs[i]
		if x.Type != y.Type || x.Text != y.Text || x.Comment != y.Comment {
			return false
		}
	}
	return true
}

func hasName(n int, at func(int) string, name string) bool {
	for i := 0; i < n; i++ {
		if fold(at(i)) == fold(name) {
			return true
		}
	}
	return false
}

func compare(upload, project *l5x.File, o Options, ur, pr *rawItems) *Report {
	c := &cmp{o: o, uf: upload, pf: project}
	c.run()
	c.items = append(c.items, o.Extra...)
	if ur != nil {
		c.backstop(ur, pr)
		sides(c.items, ur, pr)
		if o.IgnoreValues && pr != nil {
			c.itemSums(ur, pr)
		}
	}
	sortItems(c.items)
	return &Report{Items: c.items}
}

// sides says which side holds each item.
func sides(items []Item, up, pr *rawItems) {
	encoded := map[string]bool{} // source-protected: in the upload, with no canonical form
	for _, r := range up.refuse {
		encoded[r.Kind+" "+fold(r.Name)] = true
	}
	for i, it := range items {
		key := it.Kind + " " + fold(it.Name)
		_, u := up.canon[key]
		items[i].InUpload = u || encoded[key]
		if pr != nil {
			_, items[i].InProject = pr.canon[key]
		}
	}
}

type cmp struct {
	o      Options
	uf, pf *l5x.File
	items  []Item
}

func ctrl(f *l5x.File) *l5x.Controller {
	if f == nil || f.Controller == nil {
		return &l5x.Controller{}
	}
	return f.Controller
}

// emit adds a finished item, applying what the caller said about the writer.
func (c *cmp) emit(kind, name string, a *acc) {
	c.items = append(c.items, a.item(kind, name))
}

// onlyUpload is an item the project lacks.
func (c *cmp) onlyUpload(kind, name string) {
	key := kind + " " + name
	if why, ok := c.o.Refuse[key]; ok {
		c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: Refused, Details: []string{reasonOr(why)}})
		return
	}
	if c.o.UnrenderedTypes != "" && (kind == "aoi" || kind == "udt" || kind == "tag" && c.o.stubs[fold(name)]) {
		c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: Refused, Details: []string{c.o.UnrenderedTypes}})
		return
	}
	if c.o.NotCarried != nil && c.o.Partial == "" && c.o.Unrendered == "" {
		if why := c.o.NotCarried(kind, name); why != "" {
			c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: NotCarried, Details: []string{why}})
			return
		}
	}
	if c.o.Partial != "" {
		c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: Refused, Details: []string{c.o.Partial}})
		return
	}
	if c.o.Unrendered != "" {
		c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: Refused, Details: []string{c.o.Unrendered}})
		return
	}
	c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: Changed, Details: []string{"in the upload, not in the project"}})
}

func reasonOr(why string) string {
	if why == "" {
		return "refused by the writer (no reason given)"
	}
	return why
}

func (c *cmp) onlyProject(kind, name string) {
	c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: Changed, Details: []string{"in the project, not in the upload"}})
}

// refused reports whether the writer refused this upload item, and says so.
func (c *cmp) refused(kind, name string) bool {
	why, refusedAll := c.o.RefuseAll, c.o.RefuseAll != ""
	if w, ok := c.o.Refuse[kind+" "+name]; ok {
		why, refusedAll = w, true
	} else if c.o.disagree[kind+" "+fold(name)] {
		why, refusedAll = "the pieces the writer rendered disagree on it, so nothing is claimed", true
	}
	if !refusedAll {
		return false
	}
	why = reasonOr(why)
	c.items = append(c.items, Item{Kind: kind, Name: name, Verdict: Refused, Details: []string{why}})
	return true
}

func (c *cmp) run() {
	u, p := ctrl(c.uf), ctrl(c.pf)

	c.controller(u, p)
	c.modules(u, p)
	c.tasks(u, p)
	c.udts(u, p)
	c.tags("", u.Tags, p.Tags)
	c.aois(u, p)
	c.programs(u, p)
}

func (c *cmp) controller(u, p *l5x.Controller) {
	if c.refused("controller", u.Name) {
		return
	}
	if c.o.Partial != "" && p.Name == "" {
		c.items = append(c.items, Item{Kind: "controller", Name: u.Name, Verdict: Refused, Details: []string{c.o.Partial}})
		return
	}
	if c.o.Unrendered != "" && p.Name == "" {
		c.items = append(c.items, Item{Kind: "controller", Name: u.Name, Verdict: Refused, Details: []string{c.o.Unrendered}})
		return
	}
	a := &acc{}
	a.field("processor", u.ProcessorType, p.ProcessorType)
	a.field("major revision", u.MajorRev, p.MajorRev)
	a.field("minor revision", u.MinorRev, p.MinorRev)
	if fold(u.Name) != fold(p.Name) {
		a.add(Changed, "name: upload %q, project %q", u.Name, p.Name)
	} else {
		a.nameCase("controller name", u.Name, p.Name)
	}
	a.text("description", u.Description, p.Description)
	c.emit("controller", u.Name, a)
}

func moduleKey(m *l5x.Module) string {
	return fmt.Sprintf("%s|%s|%s|%s|%s.%s|%s|%s|%s|%v", m.CatalogNumber, m.Vendor, m.ProductType, m.ProductCode,
		m.Major, m.Minor, m.ParentModule, m.ParentModPortID, m.Slot(), m.Inhibited)
}

func (c *cmp) modules(u, p *l5x.Controller) {
	pm := map[string]*l5x.Module{}
	for _, m := range p.Modules {
		pm[fold(m.Name)] = m
	}
	seen := map[string]bool{}
	for _, m := range u.Modules {
		k := fold(m.Name)
		seen[k] = true
		if c.refused("module", m.Name) {
			continue
		}
		q := pm[k]
		if q == nil {
			c.onlyUpload("module", m.Name)
			continue
		}
		a := &acc{}
		if moduleKey(m) != moduleKey(q) {
			a.add(Changed, "identity or placement differs: upload %s, project %s", moduleKey(m), moduleKey(q))
		}
		a.nameCase("module name", m.Name, q.Name)
		c.emit("module", m.Name, a)
	}
	for _, m := range p.Modules {
		if !seen[fold(m.Name)] {
			c.onlyProject("module", m.Name)
		}
	}
}

func (c *cmp) tasks(u, p *l5x.Controller) {
	if c.o.Partial != "" {
		// Scheduling is never built from separate pieces.
		for _, t := range u.Tasks {
			if !c.refused("task", t.Name) {
				c.items = append(c.items, Item{Kind: "task", Name: t.Name, Verdict: Refused, Details: []string{c.o.Partial}})
			}
		}
		return
	}
	pt := map[string]*l5x.Task{}
	for _, t := range p.Tasks {
		pt[fold(t.Name)] = t
	}
	seen := map[string]bool{}
	for _, t := range u.Tasks {
		k := fold(t.Name)
		seen[k] = true
		if c.refused("task", t.Name) {
			continue
		}
		q := pt[k]
		if q == nil {
			c.onlyUpload("task", t.Name)
			continue
		}
		a := &acc{}
		a.field("type", t.Type, q.Type)
		if t.RateMs != q.RateMs {
			a.add(Changed, "rate: upload %gms, project %gms", t.RateMs, q.RateMs)
		}
		if !sameFolded(t.Programs, q.Programs) {
			a.add(Changed, "scheduled programs, in order: upload %v, project %v", t.Programs, q.Programs)
		}
		a.nameCase("task name", t.Name, q.Name)
		c.emit("task", t.Name, a)
	}
	for _, t := range p.Tasks {
		if !seen[fold(t.Name)] {
			c.onlyProject("task", t.Name)
		}
	}
}

func sameFolded(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if fold(a[i]) != fold(b[i]) {
			return false
		}
	}
	return true
}

func (c *cmp) udts(u, p *l5x.Controller) {
	pd := map[string]*l5x.DataType{}
	for _, d := range p.DataTypes {
		pd[fold(d.Name)] = d
	}
	seen := map[string]bool{}
	for _, d := range u.DataTypes {
		k := fold(d.Name)
		seen[k] = true
		if c.refused("udt", d.Name) {
			continue
		}
		q := pd[k]
		if q == nil {
			c.onlyUpload("udt", d.Name)
			continue
		}
		a := &acc{}
		a.field("family", d.Family, q.Family)
		a.field("class", d.Class, q.Class)
		a.text("description", d.Description, q.Description)
		a.nameCase("name", d.Name, q.Name)
		// Layout is behaviour: the members, in order.
		var un, pn []string
		for _, m := range d.Members {
			un = append(un, fold(m.Name))
		}
		for _, m := range q.Members {
			pn = append(pn, fold(m.Name))
		}
		both := intersectOrder(un, pn)
		if !equalStrings(filterIn(un, both), filterIn(pn, both)) {
			a.add(Changed, "members are in a different order")
		}
		c.emit("udt", d.Name, a)

		qm := map[string]l5x.Member{}
		for _, m := range q.Members {
			qm[fold(m.Name)] = m
		}
		mseen := map[string]bool{}
		for _, m := range d.Members {
			full := d.Name + "." + m.Name
			mseen[fold(m.Name)] = true
			if c.refused("udt-member", full) {
				continue
			}
			y, ok := qm[fold(m.Name)]
			if !ok {
				c.onlyUpload("udt-member", full)
				continue
			}
			ma := &acc{}
			ma.field("data type", m.DataType, y.DataType)
			if m.Dimension != y.Dimension {
				ma.add(Changed, "dimension: upload %d, project %d", m.Dimension, y.Dimension)
			}
			if m.Hidden != y.Hidden {
				ma.add(Changed, "hidden: upload %v, project %v", m.Hidden, y.Hidden)
			}
			if fold(m.Target) != fold(y.Target) || m.BitNumber != y.BitNumber {
				ma.add(Changed, "bit overlay: upload %s.%d, project %s.%d", m.Target, m.BitNumber, y.Target, y.BitNumber)
			}
			ma.radix(m.DataType, m.Radix, y.Radix)
			ma.text("description", m.Description, y.Description)
			ma.nameCase("name", m.Name, y.Name)
			c.emit("udt-member", full, ma)
		}
		for _, m := range q.Members {
			if !mseen[fold(m.Name)] {
				c.onlyProject("udt-member", d.Name+"."+m.Name)
			}
		}
	}
	for _, d := range p.DataTypes {
		if !seen[fold(d.Name)] {
			c.onlyProject("udt", d.Name)
		}
	}
}

func intersectOrder(a, b []string) map[string]bool {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	out := map[string]bool{}
	for _, x := range a {
		if in[x] {
			out[x] = true
		}
	}
	return out
}

func filterIn(s []string, keep map[string]bool) []string {
	var out []string
	for _, x := range s {
		if keep[x] {
			out = append(out, x)
		}
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// scopeName is how a tag is named in the report.
func scopeName(scope, name string) string {
	if scope == "" {
		return name
	}
	return scope + "." + name
}

func (c *cmp) tags(scope string, u, p []*l5x.Tag) {
	pt := map[string]*l5x.Tag{}
	for _, t := range p {
		pt[fold(t.Name)] = t
	}
	seen := map[string]bool{}
	for _, t := range u {
		k := fold(t.Name)
		seen[k] = true
		name := scopeName(scope, t.Name)
		if c.refused("tag", name) {
			continue
		}
		q := pt[k]
		if q == nil {
			c.onlyUpload("tag", name)
			continue
		}
		a := &acc{}
		a.field("tag type", t.TagType, q.TagType)
		a.field("data type", t.DataType, q.DataType)
		a.field("dimensions", strings.Join(strings.Fields(t.Dimensions), " "), strings.Join(strings.Fields(q.Dimensions), " "))
		if fold(strings.Join(strings.Fields(t.AliasFor), "")) != fold(strings.Join(strings.Fields(q.AliasFor), "")) {
			a.add(Changed, "alias target: upload %q, project %q", t.AliasFor, q.AliasFor)
		}
		if t.Constant != q.Constant {
			a.add(Changed, "constant: upload %v, project %v", t.Constant, q.Constant)
		}
		a.field("external access", t.ExternalAccess, q.ExternalAccess)
		// An empty string and no value are one (#1842).
		if !sameValue(emptyStringIsNone(t.Value), emptyStringIsNone(q.Value)) {
			a.add(Changed, "initial value differs: upload %s, project %s", valueText(t.Value), valueText(q.Value))
		}
		if !reflect.DeepEqual(attrs(t), attrs(q)) {
			a.add(Changed, "message parameters differ")
		}
		a.radix(t.DataType, t.Radix, q.Radix)
		a.text("description", t.Description, q.Description)
		if !reflect.DeepEqual(nilEmpty(t.Comments), nilEmpty(q.Comments)) {
			a.add(EquivalentText, "operand comments differ")
		}
		a.nameCase("name", t.Name, q.Name)
		c.emit("tag", name, a)
	}
	for _, t := range p {
		if !seen[fold(t.Name)] {
			c.onlyProject("tag", scopeName(scope, t.Name))
		}
	}
}

// sameValue is reflect.DeepEqual over decoded values, except that a REAL's
// sign bit counts: -0.0 == 0.0, but they are not the same value.
func sameValue(a, b any) bool {
	switch x := a.(type) {
	case float64:
		y, ok := b.(float64)
		return ok && x == y && math.Signbit(x) == math.Signbit(y)
	case []any:
		y, ok := b.([]any)
		return ok && slices.EqualFunc(x, y, sameValue)
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			w, ok := y[k]
			if !ok || !sameValue(v, w) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

// emptyStringIsNone reads an empty string value as no value, and so does a
// scalar's zero: a tag with no Data imports as zero, and the FBD routine
// partial leaves the Data off a tag whose value is the default.
func emptyStringIsNone(v any) any {
	switch x := v.(type) {
	case string:
		if x == "" {
			return nil
		}
	case bool:
		if !x {
			return nil
		}
	case int64:
		if x == 0 {
			return nil
		}
	case float64:
		if x == 0 && !math.Signbit(x) {
			return nil
		}
	}
	return v
}

func nilEmpty(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	return m
}

func attrs(t *l5x.Tag) map[string]string {
	if len(t.Message) == 0 {
		return nil
	}
	m := map[string]string{}
	for _, a := range t.Message {
		m[a.Name.Local] = a.Value
	}
	return m
}

func (c *cmp) aois(u, p *l5x.Controller) {
	pa := map[string]*l5x.AddOnInstruction{}
	for _, a := range p.AOIs {
		pa[fold(a.Name)] = a
	}
	seen := map[string]bool{}
	for _, x := range u.AOIs {
		k := fold(x.Name)
		seen[k] = true
		if c.refused("aoi", x.Name) {
			continue
		}
		y := pa[k]
		if y == nil {
			c.onlyUpload("aoi", x.Name)
			continue
		}
		a := &acc{}
		a.field("revision", x.Revision, y.Revision)
		a.text("description", x.Description, y.Description)
		a.nameCase("name", x.Name, y.Name)
		c.emit("aoi", x.Name, a)
		c.params(x, y)
		c.tags("AOI:"+x.Name, x.LocalTags, y.LocalTags)
		c.routines("AOI:"+x.Name, x.Routines, y.Routines, "aoi")
	}
	for _, x := range p.AOIs {
		if !seen[fold(x.Name)] {
			c.onlyProject("aoi", x.Name)
		}
	}
}

func (c *cmp) params(u, p *l5x.AddOnInstruction) {
	pp := map[string]l5x.Parameter{}
	for _, x := range p.Parameters {
		pp[fold(x.Name)] = x
	}
	seen := map[string]bool{}
	for _, x := range u.Parameters {
		seen[fold(x.Name)] = true
		name := u.Name + "." + x.Name
		if c.refused("aoi-param", name) {
			continue
		}
		y, ok := pp[fold(x.Name)]
		if !ok {
			c.onlyUpload("aoi-param", name)
			continue
		}
		a := &acc{}
		a.field("data type", x.DataType, y.DataType)
		if x.Dimension != y.Dimension {
			a.add(Changed, "dimension: upload %d, project %d", x.Dimension, y.Dimension)
		}
		a.field("usage", x.Usage, y.Usage)
		a.field("tag type", x.TagType, y.TagType)
		if x.Required != y.Required || x.Visible != y.Visible {
			a.add(Changed, "required/visible: upload %v/%v, project %v/%v", x.Required, x.Visible, y.Required, y.Visible)
		}
		if !sameValue(x.Default, y.Default) {
			a.add(Changed, "default differs: upload %s, project %s", clip(fmt.Sprint(x.Default)), clip(fmt.Sprint(y.Default)))
		}
		a.text("description", x.Description, y.Description)
		a.nameCase("name", x.Name, y.Name)
		c.emit("aoi-param", name, a)
	}
	for _, y := range p.Parameters {
		if !seen[fold(y.Name)] {
			c.onlyProject("aoi-param", p.Name+"."+y.Name)
		}
	}
}

func (c *cmp) programs(u, p *l5x.Controller) {
	pp := map[string]*l5x.Program{}
	for _, x := range p.Programs {
		pp[fold(x.Name)] = x
	}
	seen := map[string]bool{}
	for _, x := range u.Programs {
		seen[fold(x.Name)] = true
		if c.refused("program", x.Name) {
			// Its tags and routines are refused too, item by item.
			c.refuseInside(x)
			continue
		}
		y := pp[fold(x.Name)]
		if y == nil {
			c.onlyUpload("program", x.Name)
			c.onlyUploadInside(x)
			continue
		}
		if c.o.Partial != "" {
			// The program's own attributes (main routine, disabled) are
			// scheduling; its tags and routines are still compared.
			c.items = append(c.items, Item{Kind: "program", Name: x.Name, Verdict: Refused, Details: []string{c.o.Partial}})
			c.tags(x.Name, x.Tags, y.Tags)
			c.routines(x.Name, x.Routines, y.Routines, "routine")
			continue
		}
		a := &acc{}
		if fold(x.MainRoutineName) != fold(y.MainRoutineName) {
			a.add(Changed, "main routine: upload %q, project %q", x.MainRoutineName, y.MainRoutineName)
		}
		if x.Disabled != y.Disabled {
			a.add(Changed, "disabled: upload %v, project %v", x.Disabled, y.Disabled)
		}
		a.text("description", x.Description, y.Description)
		a.nameCase("name", x.Name, y.Name)
		c.emit("program", x.Name, a)
		c.tags(x.Name, x.Tags, y.Tags)
		c.routines(x.Name, x.Routines, y.Routines, "routine")
	}
	for _, y := range p.Programs {
		if !seen[fold(y.Name)] {
			c.onlyProject("program", y.Name)
		}
	}
}

func (c *cmp) refuseInside(x *l5x.Program) {
	for _, t := range x.Tags {
		c.refused("tag", scopeName(x.Name, t.Name))
	}
	for _, r := range x.Routines {
		c.refused("routine", x.Name+"/"+r.Name)
	}
}

func (c *cmp) onlyUploadInside(x *l5x.Program) {
	for _, t := range x.Tags {
		c.onlyUpload("tag", scopeName(x.Name, t.Name))
	}
	for _, r := range x.Routines {
		c.onlyUpload("routine", x.Name+"/"+r.Name)
	}
}

// routines compares the routines of one program (or AOI).
func (c *cmp) routines(owner string, u, p []*l5x.Routine, kind string) {
	pr := map[string]*l5x.Routine{}
	for _, r := range p {
		pr[fold(r.Name)] = r
	}
	seen := map[string]bool{}
	for _, r := range u {
		seen[fold(r.Name)] = true
		name := owner + "/" + r.Name
		if c.refused("routine", name) {
			continue
		}
		q := pr[fold(r.Name)]
		if q == nil {
			c.onlyUpload("routine", name)
			continue
		}
		a := &acc{}
		c.routine(owner, r, q, a)
		c.emit("routine", name, a)
	}
	for _, r := range p {
		if !seen[fold(r.Name)] {
			c.onlyProject("routine", owner+"/"+r.Name)
		}
	}
}

func (c *cmp) routine(owner string, u, p *l5x.Routine, a *acc) {
	a.nameCase("name", u.Name, p.Name)
	a.text("description", u.Description, p.Description)
	if u.Type != p.Type {
		a.add(Changed, "type: upload %s, project %s", u.Type, p.Type)
		return
	}
	switch u.Type {
	case "RLL":
		c.rungs(u, p, a)
	case "ST":
		compareST(u.Text, p.Text, a)
		c.olderBlockText(owner, u, a)
	case "FBD":
		compareFBD(u.Raw, p.Raw, a, !strings.HasPrefix(owner, "AOI:"))
	default:
		if !bytes.Equal(u.Raw, p.Raw) {
			a.add(Changed, "%s routine body differs", u.Type)
		}
	}
}

// rungCount is "1 rung" or "n rungs".
func rungCount(n int) string {
	if n == 1 {
		return "1 rung"
	}
	return fmt.Sprintf("%d rungs", n)
}

func (c *cmp) rungs(u, p *l5x.Routine, a *acc) {
	if len(u.Rungs) != len(p.Rungs) {
		a.add(Changed, "%s in the upload, %s in the project", rungCount(len(u.Rungs)), rungCount(len(p.Rungs)))
	}
	n := len(u.Rungs)
	if len(p.Rungs) < n {
		n = len(p.Rungs)
	}
	for i := 0; i < n; i++ {
		x, y := u.Rungs[i], p.Rungs[i]
		at := fmt.Sprintf("rung %d", i)
		if x.Type != y.Type {
			a.add(Changed, "%s type: upload %q, project %q", at, x.Type, y.Type)
		}
		if x.Comment != y.Comment {
			a.add(EquivalentText, "%s comment differs: upload %q, project %q", at, clip(x.Comment), clip(y.Comment))
		}
		if x.Text == y.Text {
			continue
		}
		xs, okx := parseRung(x.Text)
		ys, oky := parseRung(y.Text)
		if !okx || !oky {
			a.add(Refused, "%s: text not understood, so not compared: %q vs %q", at, clip(x.Text), clip(y.Text))
			continue
		}
		before := len(a.details)
		compareTop(xs, ys, at, a)
		if len(a.details) == before {
			a.add(EquivalentText, "%s differs only in spacing", at)
		}
	}
}

// olderBlockTexts is the ST body of each Add-On Instruction routine of the
// pieces' Older renders, by "AOI:Block/Routine" folded.
func olderBlockTexts(pieces []Piece) map[string]string {
	var out map[string]string
	for _, pc := range pieces {
		if len(pc.Older) == 0 {
			continue
		}
		f, err := l5x.Parse(pc.Older)
		if err != nil || f.Controller == nil {
			continue
		}
		for _, a := range f.Controller.AOIs {
			for _, r := range a.Routines {
				if r.Type != "ST" {
					continue
				}
				if out == nil {
					out = map[string]string{}
				}
				if k := fold("AOI:" + a.Name + "/" + r.Name); out[k] == "" {
					out[k] = r.Text
				}
			}
		}
	}
	return out
}

// olderBlockText turns a CHANGED body into EQUIVALENT-TEXT when the upload
// holds, token for token, the text the tree writes for the project's body:
// what an older naut sent. Nothing else is read into the upload's text; a
// body the project has edited since has another tree text and stays CHANGED.
func (c *cmp) olderBlockText(owner string, u *l5x.Routine, a *acc) {
	if a.v != Changed || !strings.HasPrefix(owner, "AOI:") {
		return
	}
	old, ok := c.o.older[fold(owner+"/"+u.Name)]
	if !ok {
		return
	}
	var t acc
	compareST(u.Text, old, &t)
	if t.v == Changed {
		// The upload is nearer the older text when it differs from it in one
		// token or literal while against the project's own text only the
		// tokens are counted: say what that token is.
		if len(a.details) == 1 && len(t.details) == 1 && strings.HasPrefix(a.details[0], "ST has ") &&
			(strings.HasPrefix(t.details[0], "ST token ") || strings.HasPrefix(t.details[0], "ST number ")) {
			a.details = []string{t.details[0] + "; against the text an older naut wrote for this body"}
		}
		return
	}
	// Only a verdict of an earlier detail is kept apart: a routine's own
	// differences in its description or name case are still said.
	keep := a.details
	*a = acc{}
	a.details = keep[:0:0]
	for _, d := range keep {
		if !strings.HasPrefix(d, "ST ") {
			a.details = append(a.details, d)
		}
	}
	a.v = EquivalentText
	a.add(EquivalentText, "the controller holds the text an older naut wrote for this body (every operation in parentheses, no comments)")
}
