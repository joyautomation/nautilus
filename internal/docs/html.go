package docs

import (
	"bytes"
	"fmt"
	"html/template"
	"sort"
	"strings"

	"github.com/joyautomation/nautilus/internal/reqs"
)

// The printable form of each document (#1705 part 5, slice 3a): one
// self-contained HTML page per document, made from the same Project the
// Markdown is. A customer prints it from a browser to get the PDF. Every value
// is project-file text and so untrusted: html/template escapes it, and the
// page loads nothing (inline CSS, no script, no font, no image). Like the
// Markdown, the output holds no date or run state.

// block is one thing on the page: a heading (h), a paragraph (p), a list (ul)
// or a table.
type block struct {
	Kind  string // "h", "p", "ul", "table"
	Level int    // heading level, 2 to 4 (the title is the page's h1)
	Text  string
	Class string
	Page  bool // a heading that starts a new printed page
	Items []string
	Head  []string
	Rows  [][]string
	// Write is how many trailing columns are left empty for a hand to fill.
	Write int
	// HTML is a block built by this package from escaped text.
	HTML template.HTML
}

type page struct {
	Title, Project string
	// Ref is the document number and revision, for the running head.
	Ref string
	// HasMeta: the page carries a header table or an introduction.
	HasMeta bool
	// Landscape prints the whole document sideways (the I/O list and a FAT
	// with an I/O checkout sheet have wide tables).
	Landscape bool
	Blocks    []block
}

func (d *page) h(level int, text string) {
	d.Blocks = append(d.Blocks, block{Kind: "h", Level: level, Text: text})
}

func (d *page) p(text, class string) {
	d.Blocks = append(d.Blocks, block{Kind: "p", Text: text, Class: class})
}

func (d *page) ul(items []string) { d.Blocks = append(d.Blocks, block{Kind: "ul", Items: items}) }

// front adds the project's header table and introduction under the title.
func (d *page) front(m Meta) {
	d.HasMeta = m.pairs() != nil || strings.TrimSpace(m.Intro) != ""
	if m.Number != "" || m.Revision != "" {
		d.Ref = strings.TrimSpace(oneLine(m.Number + " " + m.Revision))
		if m.Revision != "" && m.Number != "" {
			d.Ref = oneLine(m.Number) + " rev " + oneLine(m.Revision)
		} else if m.Revision != "" {
			d.Ref = "rev " + oneLine(m.Revision)
		}
	}
	if ps := m.pairs(); len(ps) > 0 {
		var rows [][]string
		for _, kv := range ps {
			rows = append(rows, []string{kv[0], kv[1]})
		}
		d.Blocks = append(d.Blocks, block{Kind: "kv", Rows: rows})
	}
	if h := introHTML(m.Intro); h != "" {
		d.Blocks = append(d.Blocks, block{Kind: "html", HTML: h})
	}
}

func (d *page) none() { d.p(none, "") }

func (d *page) table(class string, write int, head []string, rows [][]string) {
	d.Blocks = append(d.Blocks, block{Kind: "table", Class: class, Write: write, Head: head, Rows: rows})
}

func (d *page) render() (string, error) {
	var b bytes.Buffer
	if err := pageTmpl.Execute(&b, d); err != nil {
		return "", fmt.Errorf("docs: %w", err)
	}
	return b.String(), nil
}

func cells(cs ...string) []string { return cs }

// IOListHTML is IOList as a printable page.
func IOListHTML(p Project) (string, error) {
	d := &page{Title: "I/O list", Project: p.name(), Landscape: true}
	d.front(p.Meta)
	f := p.IOList
	if f == nil || (len(f.Modules) == 0 && len(f.Signals) == 0) {
		d.none()
		return d.render()
	}
	d.h(2, "Modules")
	if len(f.Modules) == 0 {
		d.none()
	} else {
		var rows [][]string
		for i := range f.Modules {
			m := &f.Modules[i]
			rows = append(rows, cells(m.ID, m.Driver, connection(m), channels(m), m.Desc))
		}
		d.table("", 0, cells("Module", "Driver", "Connection", "Channels", "Description"), rows)
	}
	d.h(2, "Signals")
	if len(f.Signals) == 0 {
		d.none()
		return d.render()
	}
	area := map[string]string{}
	if p.Plant != nil {
		for _, e := range p.Plant.Equipment {
			area[e.ID] = e.Area
		}
	}
	var rows [][]string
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
		rows = append(rows, cells(name, tag, area[s.Equipment()], s.At, f.EffectiveKind(s), s.Type,
			rng(s.Range), s.Unit, anyStr(s.Fail), s.Instrument, s.Desc))
	}
	d.table("wide", 0, cells("Signal", "Tag", "Area", "Address", "Kind", "Type", "Range", "Unit", "Fail state", "Instrument", "Description"), rows)
	d.p(fmt.Sprintf("%d signals, %d of them spare.", len(f.Signals), spares), "")
	return d.render()
}

// SpecHTML is Spec as a printable page.
func SpecHTML(p Project) (string, error) {
	d := &page{Title: "Functional specification", Project: p.name()}
	d.front(p.Meta)
	d.h(2, "Plant")
	if p.Plant == nil || len(p.Plant.Equipment) == 0 {
		d.none()
	} else {
		areas := map[string]string{}
		for _, a := range p.Plant.Areas {
			areas[a.ID] = a.Label
		}
		var rows [][]string
		for _, e := range p.Plant.Equipment {
			a := e.Area
			if l := areas[e.Area]; l != "" {
				a = l
			}
			rows = append(rows, cells(e.ID, e.Label, e.Class, a))
		}
		d.table("", 0, cells("Equipment", "Name", "Class", "Area"), rows)
		if len(p.Plant.Flows) > 0 {
			d.p("Flows:", "")
			var items []string
			for _, fl := range p.Plant.Flows {
				if fl.Medium != "" {
					items = append(items, fmt.Sprintf("%s to %s (%s)", fl.From, fl.To, fl.Medium))
				} else {
					items = append(items, fmt.Sprintf("%s to %s", fl.From, fl.To))
				}
			}
			d.ul(items)
		}
	}
	d.h(2, "Requirements")
	if p.Reqs == nil || len(p.Reqs.Reqs) == 0 {
		d.none()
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
			if r.Live() {
				specReqHTML(d, p.Reqs, r, tags, alarms)
			}
		}
	}
	d.h(2, "Alarms")
	if len(p.Alarms) == 0 {
		d.none()
	} else {
		al := append([]Alarm(nil), p.Alarms...)
		sort.SliceStable(al, func(i, j int) bool { return al[i].ID < al[j].ID })
		var rows [][]string
		for _, a := range al {
			rows = append(rows, cells(a.ID, a.Name, a.Tag, a.Priority, a.Class, a.Equipment, a.OnDelay))
		}
		d.table("", 0, cells("Alarm", "Name", "Tag", "Priority", "Class", "Equipment", "On delay"), rows)
	}
	if n := p.AlarmRules; n > 0 {
		noun := "rules generate"
		if n == 1 {
			noun = "rule generates"
		}
		d.p(fmt.Sprintf("%d alarm %s further alarms that are not listed here.", n, noun), "")
	}
	return d.render()
}

func specReqHTML(d *page, f *reqs.File, r *reqs.Req, tags map[string]Tag, alarms map[string]Alarm) {
	e := f.Effective(r)
	level := 3
	if reqs.Parent(r.ID) != "" {
		level = 4
	}
	d.h(level, r.ID+" "+r.Title)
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
		d.p(strings.Join(meta, ". ")+".", "meta")
	}
	if t := strings.TrimSpace(r.Text); t != "" {
		d.p(t, "text")
	}
	if len(r.Tags) > 0 {
		var rows [][]string
		for _, n := range r.Tags {
			t := tags[n]
			rows = append(rows, cells(n, t.Role, anyStr(t.Init), t.Unit, t.Desc))
		}
		d.table("", 0, cells("Tag", "Role", "Initial value", "Unit", "Description"), rows)
	}
	if len(r.Alarms) > 0 {
		var rows [][]string
		for _, id := range r.Alarms {
			a := alarms[id]
			rows = append(rows, cells(id, a.Name, a.Priority, a.OnDelay))
		}
		d.table("", 0, cells("Alarm", "Name", "Priority", "On delay"), rows)
	}
}

// FATHTML is FAT as a printable page. The Result, Initials and Date columns
// are blank and wide, and the sign-off starts a new page.
func FATHTML(p Project) (string, error) {
	d := &page{Title: "FAT procedure", Project: p.name(), Landscape: len(p.Checkout) > 0}
	d.front(p.Meta)
	d.p("In the test steps, the Do column sets inputs by simulation or by force on the test bench.", "")
	cites := map[string][]Test{}
	for _, t := range p.Tests {
		for _, id := range reqs.Cited(t.Name) {
			cites[id] = append(cites[id], t)
		}
	}
	d.h(2, "Requirements")
	if p.Reqs == nil || len(p.Reqs.Reqs) == 0 {
		d.none()
	} else {
		d.h(3, "Trace")
		var rows [][]string
		for _, r := range p.Reqs.Reqs {
			if !r.Live() || !p.Reqs.Leaf(r) {
				continue
			}
			by, n := "test", activeTests(cites[r.ID])
			switch {
			case r.Method() == reqs.FAT:
				by = "FAT, by hand"
			case n == 0 && r.Allow["REQ005"] != "":
				by = "covered through other requirements"
			case n == 0:
				by = "NOT COVERED"
			}
			rows = append(rows, cells(r.ID, r.Title, by, fmt.Sprint(n)))
		}
		d.table("", 0, cells("Requirement", "Title", "Verified by", "Tests"), rows)
		for _, r := range p.Reqs.Reqs {
			if r.Live() {
				fatReqHTML(d, p, r, cites[r.ID])
			}
		}
	}
	d.h(2, "I/O checkout")
	if len(p.Checkout) == 0 {
		d.none()
	} else {
		if p.CheckoutTitle != "" {
			d.p(p.CheckoutTitle, "")
		}
		var rows [][]string
		for _, pt := range p.Checkout {
			rows = append(rows, cells(pt.ID, pt.Tag, pt.Device, pt.Address, pt.Kind, pt.Method, pt.Expect, "", "", ""))
		}
		d.table("wide", 3, cells("Point", "Tag", "Device", "Address", "Kind", "Method", "Expected", "Result", "Initials", "Date"), rows)
	}
	d.Blocks = append(d.Blocks, block{Kind: "h", Level: 2, Text: "Sign-off", Page: true})
	d.table("sign", 3, cells("Role", "Name", "Signature", "Date"),
		[][]string{cells("Tested by", "", "", ""), cells("Witnessed by", "", "", ""), cells("Accepted by", "", "", "")})
	return d.render()
}

func fatReqHTML(d *page, p Project, r *reqs.Req, tests []Test) {
	if !p.Reqs.Leaf(r) {
		d.h(3, r.ID+" "+r.Title)
		return
	}
	d.h(4, r.ID+" "+r.Title)
	if t := strings.TrimSpace(r.Text); t != "" {
		d.p(t, "text")
	}
	resultRow := func() {
		d.table("result", 4, cells("Result", "Initials", "Date", "Notes"), [][]string{cells("", "", "", "")})
	}
	switch {
	case r.Method() == reqs.FAT:
		d.p("Verified by hand:", "")
		var items []string
		for _, line := range strings.Split(strings.TrimSpace(r.How), "\n") {
			items = append(items, strings.TrimSpace(line))
		}
		d.ul(items)
		resultRow()
	case activeTests(tests) == 0 && r.Allow["REQ005"] != "":
		d.p("Covered through other requirements: "+r.Allow["REQ005"], "")
	case activeTests(tests) == 0:
		d.p("NOT COVERED. No acceptance test cites this requirement. Verify it by hand and record the result.", "notcovered")
		resultRow()
	}
	for _, t := range tests {
		if t.Skipped {
			d.p(fmt.Sprintf("Test \"%s\" is skipped and does not cover this requirement.", t.Name), "")
			continue
		}
		d.p("Test: "+t.Name, "test")
		var rows [][]string
		for i, s := range t.Steps {
			rows = append(rows, cells(fmt.Sprint(i+1), strings.Join(s.Do, "; "), strings.Join(s.Expect, "; "), "", "", ""))
		}
		d.table("steps", 3, cells("Step", "Do", "Expected", "Result", "Initials", "Date"), rows)
	}
}

// pageCSS is the page's whole style: black on white, A4 or Letter by the
// printer's paper, rows that do not split across pages, and write-in columns
// wide enough for a hand.
const pageCSS = `
*{box-sizing:border-box}
body{font:11pt/1.4 Georgia,"Times New Roman",serif;color:#000;background:#fff;margin:0 auto;max-width:190mm;padding:12mm 8mm}
h1{font-size:18pt;margin:0 0 4mm}
h2{font-size:14pt;margin:8mm 0 3mm;border-bottom:1px solid #000}
h3{font-size:12pt;margin:6mm 0 2mm}
h4{font-size:11pt;margin:5mm 0 2mm}
h2,h3,h4{break-after:avoid;page-break-after:avoid}
h2.page{break-before:page;page-break-before:always}
p{margin:0 0 3mm}
p.text,td,th{white-space:pre-line}
p.meta{font-style:italic}
p.test{font-weight:700;margin-bottom:1mm;break-after:avoid;page-break-after:avoid}
p.notcovered{font-weight:700}
ul{margin:0 0 3mm;padding-left:6mm}
table{border-collapse:collapse;width:100%;margin:0 0 4mm;font-size:9.5pt}
table.wide{font-size:9pt}
th,td{border:1px solid #000;padding:1.5mm 2mm;text-align:left;vertical-align:top;overflow-wrap:anywhere}
th{background:#fff;font-weight:700;border-bottom:2px solid #000;overflow-wrap:normal}
thead{display:table-header-group}
tr{break-inside:avoid;page-break-inside:avoid}
td.w{height:11mm}
table.steps th:nth-last-child(3),table.steps td.w:nth-last-child(3){width:30mm}
table.steps th:nth-last-child(2),table.steps td.w:nth-last-child(2){width:18mm}
table.steps th:nth-last-child(1),table.steps td.w:nth-last-child(1){width:22mm}
table.wide th:nth-last-child(3),table.wide td.w:nth-last-child(3){width:26mm}
table.wide th:nth-last-child(2),table.wide td.w:nth-last-child(2){width:16mm}
table.wide th:nth-last-child(1),table.wide td.w:nth-last-child(1){width:20mm}
table.result td.w{height:16mm}
table.sign td{height:22mm}
table.steps th:first-child,table.steps td:first-child{width:14mm}
table.wide th:first-child{min-width:16mm}
table.frame{font-size:inherit;margin:0}
table.frame>thead>tr>td,table.frame>tbody>tr>td{border:0;padding:0;white-space:normal;overflow-wrap:normal}
table.frame>tbody>tr>td{padding-top:4mm}
table.frame>tbody>tr{break-inside:auto;page-break-inside:auto}
table.frame td.runhead{font-size:9pt;padding-bottom:1mm;margin-bottom:4mm;border-bottom:1px solid #000}
.runhead span+span{float:right}
@page{margin:16mm 12mm 16mm}
@media print{
body{max-width:none;padding:0;font-size:10.5pt}
}
`

var pageTmpl = template.Must(template.New("doc").Funcs(template.FuncMap{
	"css": func() template.CSS { return template.CSS(pageCSS) },
	"sub": func(a, b int) int { return a - b },
}).Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.Title}}: {{.Project}}</title>
<style>{{css}}</style>{{if .HasMeta}}<style>table.meta{width:auto;margin:0 0 4mm}table.meta th{text-align:left;font-weight:bold;padding-right:6mm}pre{white-space:pre-wrap}</style>{{end}}{{if .Landscape}}<style>@page{size:landscape}</style>{{end}}</head><body>
<table class="frame"><thead><tr><td class="runhead"><span>{{.Title}}</span><span>{{.Project}}{{if .Ref}} · {{.Ref}}{{end}}</span></td></tr></thead><tbody><tr><td>
<h1>{{.Title}}: {{.Project}}</h1>
{{range .Blocks}}{{if eq .Kind "h"}}{{if eq .Level 2}}<h2{{if .Page}} class="page"{{end}}>{{.Text}}</h2>{{else if eq .Level 3}}<h3>{{.Text}}</h3>{{else}}<h4>{{.Text}}</h4>{{end}}
{{else if eq .Kind "p"}}<p{{if .Class}} class="{{.Class}}"{{end}}>{{.Text}}</p>
{{else if eq .Kind "html"}}{{.HTML}}
{{else if eq .Kind "kv"}}<table class="meta">{{range .Rows}}<tr><th>{{index . 0}}</th><td>{{index . 1}}</td></tr>{{end}}</table>
{{else if eq .Kind "ul"}}<ul>{{range .Items}}<li>{{.}}</li>{{end}}</ul>
{{else}}{{$w := .Write}}{{$n := len .Head}}<table{{if .Class}} class="{{.Class}}"{{end}}><thead><tr>{{range .Head}}<th>{{.}}</th>{{end}}</tr></thead><tbody>
{{range .Rows}}<tr>{{range $i, $c := .}}<td{{if ge $i (sub $n $w)}} class="w"{{end}}>{{$c}}</td>{{end}}</tr>
{{end}}</tbody></table>
{{end}}{{end}}</td></tr></tbody></table></body></html>
`))
