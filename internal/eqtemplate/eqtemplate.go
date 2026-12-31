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

//go:embed conveyor dolmotor grinderpump loop motor pdpump peristalticpump pump shared tank valve vfdpump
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
	// Kind is the --kind that picks this template under Of; both are empty
	// for a template picked by its own name.
	Kind, Of string
	// StartStop templates run on the shared block EquipmentStartStop.
	StartStop bool
	// Retained are the tags beside the equipment's own, {id}_{Name}, that
	// are kept across a restart. The equipment's own tag is not: a pump must
	// not come back running.
	Retained []Tag
	// Note is what add says of the equipment beyond its files: what to wire,
	// what it does by itself, what it does not do until set up. {id} is the id.
	Note string
}

// Tag is a tag's name suffix and type.
type Tag struct{ Name, Type, What string }

var templates = []Template{
	{Name: "Pump", IDPrefix: "P", Class: "CentrifugalPump", StartStop: true},
	{Name: "PeristalticPump", IDPrefix: "P", Class: "PeristalticPump", Kind: "peristaltic", Of: "Pump", StartStop: true,
		Retained: []Tag{{Name: "TubeRevs", Type: "DINT", What: "tube wear"}}},
	{Name: "GrinderPump", IDPrefix: "P", Class: "Grinder", Kind: "grinder", Of: "Pump", StartStop: true,
		Retained: []Tag{{Name: "JamCount", Type: "DINT", What: "jam count"}},
		Note: "{id}: after a jam it reverses and restarts by itself up to 3 times.\n" +
			"Wire {id}.RevCmd to the reverse contactor, interlocked in the starter too. " +
			"There is no jam protection until {id}.JamAmps is set (init: on its tag)."},
	{Name: "PDPump", IDPrefix: "P", Class: "PositiveDisplacementPump", Kind: "pd", Of: "Pump", StartStop: true,
		Note: "{id}: fit a relief valve. The high-pressure trip is not the protection against a shut valve.\n" +
			"There is no pressure trip until {id}.MaxPressure is set, and no dry-run protection until {id}.MinFlow is set (init: on its tag)."},
	{Name: "VFDPump", IDPrefix: "P", Class: "CentrifugalPump", Kind: "vfd", Of: "Pump", StartStop: true,
		Note: "Low-flow and high-pressure trips are off until MinFlow / MaxPressure are set, so this pump has no dry-run protection yet."},
	{Name: "Valve", IDPrefix: "XV", Class: "OnOffValve"},
	{Name: "Motor", IDPrefix: "M", Class: "VariableSpeedDrive", StartStop: true},
	{Name: "DOLMotor", IDPrefix: "M", Class: "Motor", Kind: "dol", Of: "Motor", StartStop: true},
	{Name: "Conveyor", IDPrefix: "CV", Class: "BeltConveyor"},
	{Name: "Tank", IDPrefix: "TK", Class: "StorageTank"},
	{Name: "Loop", IDPrefix: "FIC", Class: "ControlLoop"},
}

// All is every template, kinds included.
func All() []Template { return slices.Clone(templates) }

// Names are the templates picked by name, sorted; a kind is listed by Kinds.
func Names() []string {
	var out []string
	for _, t := range templates {
		if t.Of == "" {
			out = append(out, t.Name)
		}
	}
	slices.Sort(out)
	return out
}

// Kinds are the --kind values of the template named name, sorted.
func Kinds(name string) []string {
	var out []string
	for _, t := range templates {
		if strings.EqualFold(t.Of, name) {
			out = append(out, t.Kind)
		}
	}
	slices.Sort(out)
	return out
}

// Names are what the template declares, which an equipment's id must not be.
func (t Template) Names() []string {
	out := []string{t.Name, t.Name + "Control", t.Name + "Sim"}
	if t.StartStop {
		out = append(out, "EquipmentStartStop")
	}
	return out
}

// Get is the template with the name, case aside.
func Get(name string) (Template, bool) {
	for _, t := range templates {
		if t.Of == "" && strings.EqualFold(t.Name, name) {
			return t, true
		}
	}
	return Template{}, false
}

// GetKind is the kind of the template named name, case aside.
func GetKind(name, kind string) (Template, bool) {
	for _, t := range templates {
		if strings.EqualFold(t.Of, name) && strings.EqualFold(t.Kind, kind) {
			return t, true
		}
	}
	return Template{}, false
}

func (t Template) dir() string { return strings.ToLower(t.Name) }

func (t Template) read(name string) []byte { return read(t.dir() + "/" + name) }

func read(path string) []byte {
	b, err := files.ReadFile(path)
	if err != nil {
		panic(err) // embedded: a missing file fails the package's test
	}
	return b
}

// SharedStartStop is the library file of the shared start and stop block: a
// project needs it only if a block of its own calls EquipmentStartStop.
const SharedStartStop = "lib/EquipmentStartStop.st"

// Library is the files every equipment of the kind shares: its data type and
// blocks, as project libraries.
func (t Template) Library() []File {
	var out []File
	if t.StartStop {
		out = append(out, File{Path: SharedStartStop, Data: read("shared/startstop.st")})
	}
	return append(out, []File{
		{Path: "lib/" + t.Name + ".st", Data: t.read("control.st")},
		{Path: "lib/" + t.Name + "Sim.st", Data: t.read("sim.st")},
	}...)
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
