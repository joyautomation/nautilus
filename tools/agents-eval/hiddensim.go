package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// hiddenSimName is the task name the scorer gives the hidden plant model.
// Hidden tests name it in `suspend: [plant]` to drive the process by hand.
const hiddenSimName = "plant"

// hiddenSimFile is where the overlay writes the hidden program in the
// scratch copy; the name is the scorer's, so no agent file is overwritten.
const hiddenSimFile = "zz_hidden_eval_plant.st"

// overlayHiddenSim adds the task's hidden plant model to the project in dir
// (a scratch copy): the program is written beside the agent's, and a task
// named hiddenSimName that runs it replaces any task of the agent's with
// that name or running a program of that name's file, so two models never
// fight over the same process tags.
func overlayHiddenSim(dir string, task *Task) error {
	if task.HiddenSim == "" {
		return nil
	}
	if err := os.WriteFile(filepath.Join(dir, hiddenSimFile), task.HiddenSimSrc, 0o644); err != nil {
		return err
	}
	path := filepath.Join(dir, "nautilus.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("nautilus.yaml: not a mapping")
	}
	root := doc.Content[0]
	var tasks *yaml.Node
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "tasks" {
			tasks = root.Content[i+1]
		}
	}
	if tasks == nil {
		tasks = &yaml.Node{Kind: yaml.SequenceNode}
		root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "tasks"}, tasks)
	}
	kept := tasks.Content[:0:0]
	for _, t := range tasks.Content {
		if t.Kind == yaml.MappingNode && taskIsNamed(t, hiddenSimName) {
			continue
		}
		kept = append(kept, t)
	}
	var entry yaml.Node
	if err := yaml.Unmarshal([]byte(fmt.Sprintf("name: %s\nprogram: %s\nscan: 100ms\n", hiddenSimName, hiddenSimFile)), &entry); err != nil {
		return err
	}
	tasks.Kind = yaml.SequenceNode
	tasks.Tag = ""
	tasks.Content = append(kept, entry.Content[0])
	setRoles(root, task.HiddenSimWrites)
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o644)
}

// taskIsNamed reports whether a manifest task entry is called name: its
// `name:`, or with none its program's file name without the extension.
func taskIsNamed(t *yaml.Node, name string) bool {
	var n, prog string
	for i := 0; i+1 < len(t.Content); i += 2 {
		switch t.Content[i].Value {
		case "name":
			n = t.Content[i+1].Value
		case "program":
			prog = t.Content[i+1].Value
		}
	}
	if n == "" && prog != "" {
		base := filepath.Base(prog)
		n = base[:len(base)-len(filepath.Ext(base))]
	}
	return n == name
}

// setRoles makes the named tags of the manifest's tags: list role: state.
// A tag with role input is held by its driver's input image, which undoes a
// program's write each scan; the hidden plant writes the process values, as
// a bench build's simulated plant does (examples/lift-station). Names match
// case-insensitively, as IEC identifiers do.
func setRoles(root *yaml.Node, names []string) {
	want := map[string]bool{}
	for _, n := range names {
		want[strings.ToLower(n)] = true
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "tags" {
			continue
		}
		for _, tag := range root.Content[i+1].Content {
			if tag.Kind != yaml.MappingNode {
				continue
			}
			var name string
			var role *yaml.Node
			for j := 0; j+1 < len(tag.Content); j += 2 {
				switch tag.Content[j].Value {
				case "name":
					name = tag.Content[j+1].Value
				case "role":
					role = tag.Content[j+1]
				}
			}
			if want[strings.ToLower(name)] && role != nil {
				role.Value = "state"
			}
		}
	}
}

// agentWritesPlantTags returns the tags in task.HiddenSimWrites that a
// structured-text program of the agent's own tasks assigns (`TAG :=` at the
// start of a statement). The overlay drops the agent's task named plant, so
// that one does not count; any other task writing them is a model of the
// tank that fights the hidden one.
func agentWritesPlantTags(dir string, task *Task) []string {
	if task.HiddenSim == "" || len(task.HiddenSimWrites) == 0 {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(dir, "nautilus.yaml"))
	if err != nil {
		return nil
	}
	var m struct {
		Tasks []yaml.Node `yaml:"tasks"`
	}
	if yaml.Unmarshal(raw, &m) != nil {
		return nil
	}
	found := map[string]bool{}
	for i := range m.Tasks {
		t := &m.Tasks[i]
		if taskIsNamed(t, hiddenSimName) {
			continue
		}
		var prog string
		for j := 0; j+1 < len(t.Content); j += 2 {
			if t.Content[j].Value == "program" {
				prog = t.Content[j+1].Value
			}
		}
		if !strings.EqualFold(filepath.Ext(prog), ".st") {
			continue
		}
		src, err := os.ReadFile(filepath.Join(dir, prog))
		if err != nil {
			continue
		}
		for _, tag := range task.HiddenSimWrites {
			if regexp.MustCompile(`(?im)(^|[;\s])` + regexp.QuoteMeta(tag) + `\s*:=`).Match(src) {
				found[tag] = true
			}
		}
	}
	var out []string
	for tag := range found {
		out = append(out, tag)
	}
	sort.Strings(out)
	return out
}
