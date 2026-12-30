// Package eqtemplate is the equipment templates naut ships (#714,
// docs/design/plant-model.md): what `naut equipment add` copies into a
// project so that one piece of equipment works from the first run. A copy,
// not a link: the files are the project's from then on.
//
// Only the CLI imports it.
package eqtemplate

import (
	"bytes"
	"embed"
	"slices"
	"strings"
	"text/template"
)

//go:embed conveyor loop motor pump tank valve
var files embed.FS

// File is one file of a template, by its path in the project.
type File struct {
	Path string
	Data []byte
}

// Template is one kind of equipment.
type Template struct {
	Name string // the asset type and the data type: "Pump"
	// IDPrefix starts the ids it takes when none is given: P101, P102, ...
	IDPrefix string
	Class    string // the plant row's class:
}

var templates = []Template{
	{Name: "Pump", IDPrefix: "P", Class: "CentrifugalPump"},
	{Name: "Valve", IDPrefix: "XV", Class: "OnOffValve"},
	{Name: "Motor", IDPrefix: "M", Class: "VariableSpeedDrive"},
	{Name: "Conveyor", IDPrefix: "CV", Class: "BeltConveyor"},
	{Name: "Tank", IDPrefix: "TK", Class: "StorageTank"},
	{Name: "Loop", IDPrefix: "FIC", Class: "ControlLoop"},
}

// Names are the templates, by name.
func Names() []string {
	var out []string
	for _, t := range templates {
		out = append(out, t.Name)
	}
	slices.Sort(out)
	return out
}

// Names are what the template declares, which an equipment's id must not be.
func (t Template) Names() []string { return []string{t.Name, t.Name + "Control", t.Name + "Sim"} }

// Get is the template with the name, case aside.
func Get(name string) (Template, bool) {
	for _, t := range templates {
		if strings.EqualFold(t.Name, name) {
			return t, true
		}
	}
	return Template{}, false
}

func (t Template) dir() string { return strings.ToLower(t.Name) }

func (t Template) read(name string) []byte {
	b, err := files.ReadFile(t.dir() + "/" + name)
	if err != nil {
		panic(err) // embedded: a missing file fails the package's test
	}
	return b
}

// Library is the files every equipment of the kind shares: its data type and
// blocks, as project libraries.
func (t Template) Library() []File {
	return []File{
		{Path: "lib/" + t.Name + ".st", Data: t.read("control.st")},
		{Path: "lib/" + t.Name + "Sim.st", Data: t.read("sim.st")},
	}
}

// AssetType is the asset type's file name and content, for the asset-types
// folder beside the plant file.
func (t Template) AssetType() File {
	return File{Path: t.Name + ".asset.yaml", Data: t.read("asset.yaml")}
}

// Instance is the files of the equipment with id: the program that runs it,
// the bench program that simulates it and their acceptance test.
func (t Template) Instance(id string) []File {
	low := strings.ToLower(id)
	render := func(name string) []byte {
		var b bytes.Buffer
		tm := template.Must(template.New(name).Delims("[[", "]]").Parse(string(t.read(name))))
		if err := tm.Execute(&b, map[string]string{"ID": id}); err != nil {
			panic(err)
		}
		return b.Bytes()
	}
	return []File{
		{Path: low + ".st", Data: render("program.st.tmpl")},
		{Path: low + "_sim.st", Data: render("bench.st.tmpl")},
		{Path: low + "_test.yaml", Data: render("test.yaml.tmpl")},
	}
}
