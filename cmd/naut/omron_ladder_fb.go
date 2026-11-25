package main

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/joyautomation/nautilus/lang/ld"
	"github.com/joyautomation/nautilus/omron/codec"
	"github.com/joyautomation/nautilus/omron/compiler"
	"github.com/joyautomation/nautilus/omron/cxp"
)

type omronFBPort struct {
	Name  string `json:"name"`
	Type  string `json:"type"`
	Usage int    `json:"usage"`
}

type omronLadderFBDefinition struct {
	Name      string        `json:"name"`
	Ports     []omronFBPort `json:"ports"`
	Instances []string      `json:"instances"`
}

type omronFBInventory struct {
	Definitions []omronLadderFBDefinition `json:"definitions"`
	Issue       string                    `json:"issue,omitempty"`
}

type omronFBEdit struct {
	Instance string   `json:"instance"`
	Enable   string   `json:"enable"`
	Inputs   []string `json:"inputs"`
	Outputs  []string `json:"outputs"`
}

func omronLadderFBInventory(doc *cxp.Document, resource string) *omronFBInventory {
	inventory := &omronFBInventory{Definitions: []omronLadderFBDefinition{}}
	defs, err := doc.SourceForFBDefinitions(resource)
	if err != nil {
		inventory.Issue = err.Error()
		return inventory
	}
	if len(defs) == 0 {
		return inventory
	}
	instances, err := doc.SourceForFBInstances(resource)
	if err != nil {
		inventory.Issue = err.Error()
	}
	for _, def := range defs {
		item := omronLadderFBDefinition{Name: def.Name, Ports: []omronFBPort{}, Instances: []string{}}
		for _, v := range def.Variables {
			if v.Usage == 1 || v.Usage == 2 || v.Usage == 4 {
				item.Ports = append(item.Ports, omronFBPort{v.Name, v.TypeName, v.Usage})
			}
		}
		if omronFBLayout(def.Variables) {
			for _, instance := range instances {
				if instance.DefinitionPath == def.Path {
					item.Instances = append(item.Instances, instance.Name)
				}
			}
		}
		inventory.Definitions = append(inventory.Definitions, item)
	}
	return inventory
}

// Only the observed 7-cell scalar, 5-cell BOOL pair and 4-cell In Out
// BOOL layouts are emitted. The compiler checks profile and operand types.
func omronFBLayout(vars []cxp.FBVariable) bool {
	if len(vars) == 1 {
		return vars[0].Usage == 4 && vars[0].TypeCode == 0
	}
	if len(vars) == 2 {
		return vars[0].Usage == 1 && vars[0].TypeCode == 0 &&
			vars[1].Usage == 2 && vars[1].TypeCode == 0
	}
	var in, out int
	for _, v := range vars {
		switch v.Usage {
		case 0:
		case 1:
			in++
		case 2:
			out++
		default:
			return false
		}
	}
	return in == 3 && out == 1
}

func omronFBValues(call *cxp.FBCallPlan) *omronFBEdit {
	fb := &omronFBEdit{Instance: call.Instance, Enable: call.Enable.Source, Inputs: []string{}, Outputs: []string{}}
	for _, pin := range call.Inputs {
		fb.Inputs = append(fb.Inputs, pin.Value.Source)
	}
	for _, pin := range call.Outputs {
		fb.Outputs = append(fb.Outputs, pin.Value.Source)
	}
	return fb
}

func omronFBCallEdit(doc *cxp.Document, request omronLadderEditRequest, program string, rung cxp.Rung) (ld.TextEdit, error) {
	var empty ld.TextEdit
	if request.FB == nil {
		return empty, errors.New("provide an Omron FB instance and pin bindings")
	}
	fb := *request.FB
	fb.Inputs, fb.Outputs = slices.Clone(fb.Inputs), slices.Clone(fb.Outputs)
	values := []*string{&fb.Instance, &fb.Enable}
	for i := range fb.Inputs {
		values = append(values, &fb.Inputs[i])
	}
	for i := range fb.Outputs {
		values = append(values, &fb.Outputs[i])
	}
	for _, value := range values {
		*value = strings.TrimSpace(*value)
		if *value == "" || len(*value) > 256 || strings.ContainsRune(*value, '"') || strings.ContainsFunc(*value, unicode.IsControl) {
			return empty, errors.New("each Omron FB pin requires a valid symbol, literal or address")
		}
	}
	resource, _, _ := strings.Cut(program, ".Programs.")
	if request.ProjectDir == "" || !filepath.IsAbs(request.ProjectDir) {
		return empty, errors.New("Omron FB editing requires the CXT project folder with cj1.json and settings.json")
	}
	project, err := readOmronProject(request.ProjectDir)
	if err != nil {
		return empty, fmt.Errorf("read Omron FB project: %w", err)
	}
	if project.Resource != resource || project.SourceFormat != "" || project.TimerMode != "bcd" {
		return empty, errors.New("Omron FB calls require a matching CXT resource in BCD timer/counter mode")
	}
	settingsData, err := readOmronFile(filepath.Join(request.ProjectDir, "settings.json"))
	if err != nil {
		return empty, err
	}
	settings, err := parseOmronImageSettings(settingsData)
	if err != nil {
		return empty, err
	}

	var edit ld.TextEdit
	if request.Op.Type == "insertFBCall" {
		body, err := omronFBCallFields(doc, resource, fb)
		if err != nil {
			return empty, err
		}
		edit, err = omronChangeRungCount(doc, request.Source, program, rung, true, body)
		if err != nil {
			return empty, err
		}
	} else {
		edit, err = omronRebindFBCall(doc, request.Source, program, rung, fb)
		if err != nil {
			return empty, err
		}
	}
	lines := strings.Split(request.Source, "\n")
	candidate := omronSourceWithEdit(lines, edit.Line, edit.EndLine, edit.NewText)
	checked, err := cxp.ReadEncoding([]byte(candidate), "utf-8")
	if err != nil {
		return empty, err
	}
	if err := checkOmronProjectSource(checked, resource, project.CheckVersion); err != nil {
		return empty, err
	}
	profile := codec.Profile{Model: project.Model, TimerCounterMode: codec.TimerModeBCD}
	if _, err := compiler.CompileCXPImage(profile, checked, resource, settings); err != nil {
		return empty, fmt.Errorf("Omron FB call does not compile: %w", err)
	}
	return edit, nil
}

func omronFBCallFields(doc *cxp.Document, resource string, fb omronFBEdit) ([]string, error) {
	instances, err := doc.SourceForFBInstances(resource)
	if err != nil {
		return nil, err
	}
	for _, instance := range instances {
		if instance.Name != fb.Instance {
			continue
		}
		def, err := doc.SourceForFBDefinition(instance.DefinitionPath)
		if err != nil {
			return nil, err
		}
		if !omronFBLayout(def.Variables) {
			return nil, errors.New("this CXT definition has no supported graphical call layout")
		}
		inputs, outputs := 0, 0
		for _, port := range def.Variables {
			switch port.Usage {
			case 1, 4:
				inputs++
			case 2:
				outputs++
			}
		}
		if len(fb.Inputs) != inputs || len(fb.Outputs) != outputs {
			return nil, errors.New("bind every declared Omron FB input and output in declaration order")
		}
		cell := func(parts ...string) string { return strings.Join(parts, "\x11") }
		cells := []string{
			cell("0", "1", "1", "1", "1", "LD", fb.Enable, "1"),
			cell("1", "1", "3"),
			cell("2", "0", "7", "1", "1", "FBCALL", fb.Instance, "9"),
		}
		for i, value := range fb.Inputs {
			cells = append(cells, cell("1", fmt.Sprint(2+i), "8", "1", "1", "FB_INPUT", value, "10"))
		}
		for i, value := range fb.Outputs {
			cells = append(cells, cell("4", fmt.Sprint(2+i), "8", "1", "1", "FB_OUTPUT", value, "11"))
		}
		body := []string{fmt.Sprintf("TotEl:=%d;", len(cells)), `Flags:="0,0";`, "FBversion:=" + omronFBQuote(def.Version) + ";"}
		for i, value := range cells {
			body = append(body, fmt.Sprintf("[%d]:=%s;", i, omronFBQuote(value)))
		}
		return body, nil
	}
	return nil, errors.New("choose an allocated global Omron FB instance from this resource")
}

func omronFBQuote(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}

func omronRebindFBCall(doc *cxp.Document, text, program string, rung cxp.Rung, fb omronFBEdit) (ld.TextEdit, error) {
	plan, err := doc.PlanFBCall(program, rung.Path)
	if err != nil {
		return ld.TextEdit{}, err
	}
	if fb.Instance != plan.Instance || len(fb.Inputs) != len(plan.Inputs) || len(fb.Outputs) != len(plan.Outputs) {
		return ld.TextEdit{}, errors.New("rebinding requires the same Omron FB instance and declared pins")
	}
	values := map[int]string{plan.Enable.Line: fb.Enable}
	for i, pin := range plan.Inputs {
		values[pin.Value.Line] = fb.Inputs[i]
	}
	for i, pin := range plan.Outputs {
		values[pin.Value.Line] = fb.Outputs[i]
	}
	lines := strings.Split(text, "\n")
	start, end := len(lines), 0
	for line := range values {
		start, end = min(start, line), max(end, line)
	}
	updated := slices.Clone(lines[start-1 : end])
	for _, field := range rung.Graphic {
		value, ok := values[field.Line]
		if !ok {
			continue
		}
		cells := strings.Split(field.Text(), "\x11")
		if cells[6] != value {
			cells[6] = value
			i := field.Line - start
			if !strings.Contains(updated[i], field.Value) {
				return ld.TextEdit{}, errors.New("the CXT pin cell could not be located for editing")
			}
			updated[i] = strings.Replace(updated[i], field.Value, omronFBQuote(strings.Join(cells, "\x11")), 1)
		}
	}
	return ld.TextEdit{Line: start, Col: 1, EndLine: end + 1, EndCol: 1, NewText: strings.Join(updated, "\n") + "\n"}, nil
}
