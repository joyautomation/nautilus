package diff

import (
	"bytes"
	"fmt"
	"reflect"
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
	uf, err := l5x.Parse(upload)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	ur, err := rawOf(upload)
	if err != nil {
		return nil, fmt.Errorf("upload: %w", err)
	}
	var pf *l5x.File
	var pr *rawItems
	if project != nil {
		if pf, err = l5x.Parse(project); err != nil {
			return nil, fmt.Errorf("project: %w", err)
		}
		if pr, err = rawOf(project); err != nil {
			return nil, fmt.Errorf("project: %w", err)
		}
	}
	return compare(uf, pf, o, ur, pr), nil
}

func compare(upload, project *l5x.File, o Options, ur, pr *rawItems) *Report {
	c := &cmp{o: o, uf: upload, pf: project}
	c.run()
	if ur != nil {
		c.backstop(ur, pr)
	}
	sortItems(c.items)
	return &Report{Items: c.items}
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
		c.items = append(c.items, Item{kind, name, Refused, []string{reasonOr(why)}})
		return
	}
	if c.o.NotCarried != nil {
		if why := c.o.NotCarried(kind, name); why != "" {
			c.items = append(c.items, Item{kind, name, NotCarried, []string{why}})
			return
		}
	}
	c.items = append(c.items, Item{kind, name, Changed, []string{"in the upload, not in the project"}})
}

func reasonOr(why string) string {
	if why == "" {
		return "refused by the writer (no reason given)"
	}
	return why
}

func (c *cmp) onlyProject(kind, name string) {
	c.items = append(c.items, Item{kind, name, Changed, []string{"in the project, not in the upload"}})
}

// refused reports whether the writer refused this upload item, and says so.
func (c *cmp) refused(kind, name string) bool {
	why, refusedAll := c.o.RefuseAll, c.o.RefuseAll != ""
	if w, ok := c.o.Refuse[kind+" "+name]; ok {
		why, refusedAll = w, true
	}
	if !refusedAll {
		return false
	}
	why = reasonOr(why)
	c.items = append(c.items, Item{kind, name, Refused, []string{why}})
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
			ma.field("radix", m.Radix, y.Radix)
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
		if !reflect.DeepEqual(t.Value, q.Value) {
			a.add(Changed, "initial value differs: upload %s, project %s", clip(fmt.Sprint(t.Value)), clip(fmt.Sprint(q.Value)))
		}
		if !reflect.DeepEqual(attrs(t), attrs(q)) {
			a.add(Changed, "message parameters differ")
		}
		a.field("radix", t.Radix, q.Radix)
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
		if !reflect.DeepEqual(x.Default, y.Default) {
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
	case "FBD":
		// Blocks and wires are compared in PR2; until then any difference,
		// layout included, is CHANGED rather than guessed at.
		if !bytes.Equal(u.Raw, p.Raw) {
			a.add(Changed, "FBD body differs (blocks and wires are not compared yet)")
		}
	default:
		if !bytes.Equal(u.Raw, p.Raw) {
			a.add(Changed, "%s routine body differs", u.Type)
		}
	}
}

func (c *cmp) rungs(u, p *l5x.Routine, a *acc) {
	if len(u.Rungs) != len(p.Rungs) {
		a.add(Changed, "%d rungs in the upload, %d in the project", len(u.Rungs), len(p.Rungs))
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
