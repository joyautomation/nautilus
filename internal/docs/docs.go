// Package docs renders a project's documents from its files (#1705 part 5,
// docs/design/docs.md): the I/O list and the functional spec today, the
// FAT procedure next. Nothing here is a source: a document is a function of
// the plant model, the I/O list, the requirements file and the values they
// name, so it is never kept beside them. The CLI reads the project and
// hands the pieces in; the package knows no manifest, test runner or driver.
// Output is sorted or in file order and carries no clock, so the same files
// always give the same bytes.
package docs

import (
	"fmt"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/iolist"
	"github.com/joyautomation/nautilus/internal/plant"
	"github.com/joyautomation/nautilus/internal/reqs"
)

// Tag is a declared tag, as a requirement's tags: names it.
type Tag struct {
	Name, Role, Unit, Desc string
	Init                   any
}

// Alarm is an alarm definition, as a requirement's alarms: names it.
type Alarm struct {
	ID, Name, Tag, Priority, Class, Equipment, OnDelay string
}

// Project is everything a document is made from. Any piece may be nil or
// empty: the section then says so (it is not an error).
type Project struct {
	// Name is printed in each title.
	Name   string
	Plant  *plant.Plant
	IOList *iolist.File
	// SignalTags is the tag each I/O list row declares, by row index (a
	// row that names none gets the default <equipment>_<name>, which only
	// the resolved list knows). Short or nil: the row's own tag is used.
	SignalTags []string
	Reqs       *reqs.File
	Tags       []Tag
	Alarms     []Alarm
	// AlarmRules is how many alarm rules the project has. A rule expands to
	// alarms only against a running project, so they are not listed, and the
	// spec says so rather than leave them out silently.
	AlarmRules int
	// Tests are every acceptance test of every suite, for the FAT procedure.
	Tests []Test
	// Checkout is the I/O checkout sheet's points, with its title.
	Checkout      []Point
	CheckoutTitle string
	// Meta is the project's own header and introduction for this document.
	Meta Meta
}

// Test is an acceptance test as a procedure: its steps are already worded
// by the CLI, which knows the suite format. A test cites requirements by its
// name (reqs.Cited).
type Test struct {
	Name    string
	File    string
	Skipped bool
	Steps   []Step
}

// Step is one thing done and what is expected after it.
type Step struct {
	Do     []string
	Expect []string
}

// Point is one row of the I/O checkout sheet.
type Point struct {
	ID, Tag, Device, Address, Kind, Expect, Method, Desc string
}

const none = "None in this project."

// IOList renders the I/O list: its modules, then its signals.
func IOList(p Project) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# I/O list: %s\n\n", p.mdName())
	b.WriteString(mdFront(p.Meta))
	f := p.IOList
	if f == nil || (len(f.Modules) == 0 && len(f.Signals) == 0) {
		b.WriteString(none + "\n")
		return b.String()
	}
	b.WriteString("## Modules\n\n")
	if len(f.Modules) == 0 {
		b.WriteString(none + "\n\n")
	} else {
		row(&b, "Module", "Driver", "Connection", "Channels", "Description")
		sep(&b, 5)
		for i := range f.Modules {
			m := &f.Modules[i]
			row(&b, m.ID, m.Driver, connection(m), channels(m), m.Desc)
		}
		b.WriteString("\n")
	}
	b.WriteString("## Signals\n\n")
	if len(f.Signals) == 0 {
		b.WriteString(none + "\n")
		return b.String()
	}
	area := map[string]string{}
	if p.Plant != nil {
		for _, e := range p.Plant.Equipment {
			area[e.ID] = e.Area
		}
	}
	row(&b, "Signal", "Tag", "Area", "Address", "Kind", "Type", "Range", "Unit", "Fail state", "Instrument", "Description")
	sep(&b, 11)
	var spares int
	for i := range f.Signals {
		s := &f.Signals[i]
		if s.Spare {
			spares++
		}
		name := s.Signal
		if s.Spare {
			name = "(spare)"
		}
		tag := s.Tag
		if i < len(p.SignalTags) && p.SignalTags[i] != "" {
			tag = p.SignalTags[i]
		}
		row(&b, name, tag, area[s.Equipment()], s.At, f.EffectiveKind(s), s.Type,
			rng(s.Range), s.Unit, anyStr(s.Fail), s.Instrument, s.Desc)
	}
	fmt.Fprintf(&b, "\n%d signals, %d of them spare.\n", len(f.Signals), spares)
	return b.String()
}

// Spec renders the functional specification: the plant, then the
// requirements in the file's order, each with the values it names read from
// the tags and alarms, then the alarm table.
func Spec(p Project) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Functional specification: %s\n\n", p.mdName())
	b.WriteString(mdFront(p.Meta))
	b.WriteString("## Plant\n\n")
	if p.Plant == nil || len(p.Plant.Equipment) == 0 {
		b.WriteString(none + "\n\n")
	} else {
		areas := map[string]string{}
		for _, a := range p.Plant.Areas {
			areas[a.ID] = a.Label
		}
		row(&b, "Equipment", "Name", "Class", "Area")
		sep(&b, 4)
		for _, e := range p.Plant.Equipment {
			a := e.Area
			if l := areas[e.Area]; l != "" {
				a = l
			}
			row(&b, e.ID, e.Label, e.Class, a)
		}
		b.WriteString("\n")
		if len(p.Plant.Flows) > 0 {
			b.WriteString("Flows:\n\n")
			for _, fl := range p.Plant.Flows {
				if fl.Medium != "" {
					fmt.Fprintf(&b, "- %s to %s (%s)\n", fl.From, fl.To, fl.Medium)
				} else {
					fmt.Fprintf(&b, "- %s to %s\n", fl.From, fl.To)
				}
			}
			b.WriteString("\n")
		}
	}
	b.WriteString("## Requirements\n\n")
	if p.Reqs == nil || len(p.Reqs.Reqs) == 0 {
		b.WriteString(none + "\n\n")
	} else {
		tags := map[string]Tag{}
		for _, t := range p.Tags {
			tags[t.Name] = t
		}
		alarms := map[string]Alarm{}
		for _, a := range p.Alarms {
			alarms[a.ID] = a
		}
		for _, r := range p.Reqs.Reqs {
			if !r.Live() {
				continue
			}
			writeReq(&b, p.Reqs, r, tags, alarms)
		}
	}
	b.WriteString("## Alarms\n\n")
	if len(p.Alarms) == 0 {
		b.WriteString(none + "\n")
		writeRules(&b, p.AlarmRules)
		return b.String()
	}
	al := append([]Alarm(nil), p.Alarms...)
	sort.SliceStable(al, func(i, j int) bool { return al[i].ID < al[j].ID })
	row(&b, "Alarm", "Name", "Tag", "Priority", "Class", "Equipment", "On delay")
	sep(&b, 7)
	for _, a := range al {
		row(&b, a.ID, a.Name, a.Tag, a.Priority, a.Class, a.Equipment, a.OnDelay)
	}
	writeRules(&b, p.AlarmRules)
	return b.String()
}

func writeRules(b *strings.Builder, n int) {
	if n == 0 {
		return
	}
	noun := "rules generate"
	if n == 1 {
		noun = "rule generates"
	}
	fmt.Fprintf(b, "\n%d alarm %s further alarms that are not listed here.\n", n, noun)
}

func writeReq(b *strings.Builder, f *reqs.File, r *reqs.Req, tags map[string]Tag, alarms map[string]Alarm) {
	e := f.Effective(r)
	level := "###"
	if reqs.Parent(r.ID) != "" {
		level = "####"
	}
	fmt.Fprintf(b, "%s %s %s\n\n", level, r.ID, r.Title)
	var meta []string
	if e.Kind != "" && e.Kind != "general" {
		meta = append(meta, "Kind: "+e.Kind)
	}
	if len(e.Area) > 0 {
		meta = append(meta, "Area: "+strings.Join(e.Area, ", "))
	}
	if len(e.Equipment) > 0 {
		meta = append(meta, "Equipment: "+strings.Join(e.Equipment, ", "))
	}
	if e.Doc != "" {
		meta = append(meta, "Source: "+e.Doc)
	}
	if r.Method() == reqs.FAT {
		meta = append(meta, "Verified at FAT")
	}
	if len(meta) > 0 {
		b.WriteString("*" + strings.Join(meta, ". ") + ".*\n\n")
	}
	if t := strings.TrimSpace(r.Text); t != "" {
		b.WriteString(t + "\n\n")
	}
	if len(r.Tags) > 0 {
		row(b, "Tag", "Role", "Initial value", "Unit", "Description")
		sep(b, 5)
		for _, n := range r.Tags {
			t := tags[n]
			row(b, n, t.Role, anyStr(t.Init), t.Unit, t.Desc)
		}
		b.WriteString("\n")
	}
	if len(r.Alarms) > 0 {
		row(b, "Alarm", "Name", "Priority", "On delay")
		sep(b, 4)
		for _, id := range r.Alarms {
			a := alarms[id]
			row(b, id, a.Name, a.Priority, a.OnDelay)
		}
		b.WriteString("\n")
	}
}

func connection(m *iolist.Module) string {
	keys := make([]string, 0, len(m.Keys))
	for k := range m.Keys {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %v", k, m.Keys[k]))
	}
	if m.Rack() {
		parts = append(parts, fmt.Sprintf("slot %d", m.Slot))
		if m.Part != "" {
			parts = append(parts, m.Part)
		}
	}
	return strings.Join(parts, ", ")
}

func channels(m *iolist.Module) string {
	if m.Rack() {
		return fmt.Sprintf("%d %s", m.Channels, m.Kind)
	}
	var parts []string
	for _, g := range m.Groups {
		parts = append(parts, fmt.Sprintf("%d %s", g.Channels, g.Kind))
	}
	return strings.Join(parts, ", ")
}

func rng(r *iolist.Range) string {
	if r == nil {
		return ""
	}
	return fmt.Sprintf("%v to %v", r.Lo, r.Hi)
}

func anyStr(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func row(b *strings.Builder, cells ...string) {
	b.WriteString("|")
	for _, c := range cells {
		c = strings.NewReplacer("|", `\|`, "\r", "", "\n", " ").Replace(strings.TrimSpace(c))
		b.WriteString(" " + c + " |")
	}
	b.WriteString("\n")
}

func sep(b *strings.Builder, n int) {
	b.WriteString("|" + strings.Repeat(" --- |", n) + "\n")
}
