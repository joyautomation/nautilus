package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Task is one entry of the suite: tasks/<id>/ holds
//
//	spec.md           the prompt, verbatim, as a student would get it
//	task.yaml         title, level, required languages
//	hidden_test.yaml  acceptance tests the agent never sees
//	reference/        a known-good solution (scored Good by the unit tests)
//	inputs/           plant tasks only: the customer's documents, copied
//	                  into the project's docs/ before the agent starts
type Task struct {
	ID        string   `yaml:"-"`
	Title     string   `yaml:"title"`
	Level     string   `yaml:"level"`
	Languages []string `yaml:"languages"`
	// Plant marks a plant-sized task (#1707): a narrative and an I/O list
	// in, any languages the agent picks (Languages may be empty), hidden
	// tests named by requirement ID.
	Plant bool `yaml:"plant"`
	// Target is the deploy target the task asks for ("logix", "siemens");
	// the scorer then also runs `naut check -target <t>`. Empty: nautilus.
	Target string `yaml:"target"`
	// Timeout and BudgetUSD, when set, replace the run's -timeout and
	// -budget for this task's trials: a plant takes longer than a rung.
	Timeout   Duration `yaml:"timeout"`
	BudgetUSD float64  `yaml:"budget-usd"`
	// HiddenIOList is the task's hidden I/O list (an io.yaml in the task
	// directory) when the customer gives a drawing, not a list: the scorer
	// compares the agent's list with it (ScoreIOList).
	HiddenIOList string `yaml:"hidden-io-list"`
	// HiddenSim is a program (path in the task directory) overlaid when the
	// hidden tests run, as a task named "plant": the plant model the agent
	// must not write itself (see overlayHiddenSim).
	HiddenSim    string `yaml:"hidden-sim"`
	HiddenSimSrc []byte `yaml:"-"`
	// HiddenSimWrites are the tags the hidden plant writes; the overlay
	// makes them role: state so the write sticks.
	HiddenSimWrites []string `yaml:"hidden-sim-writes"`
	// Defects is the vague-spec task's defects.yaml (see vague.go).
	Defects     string       `yaml:"defects"`
	DefectList  []Defect     `yaml:"-"`
	Distractors []Distractor `yaml:"-"`
	Spec        string       `yaml:"-"`
	HiddenIO    []byte       `yaml:"-"`
	HiddenTest  []byte       `yaml:"-"`
	Dir         string       `yaml:"-"`
	// Inputs is the inputs/ directory, or "" when the task has none.
	Inputs string `yaml:"-"`
}

// Duration is a time.Duration spelled "30m" in YAML.
type Duration time.Duration

// UnmarshalYAML reads a Go duration string.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	*d = Duration(v)
	return nil
}

// LoadTasks reads every task under dir, sorted by id. only, when not
// empty, keeps just those ids (and fails on an unknown one).
func LoadTasks(dir string, only []string) ([]*Task, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var tasks []*Task
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		t, err := LoadTask(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, t)
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].ID < tasks[j].ID })
	if len(only) == 0 {
		return tasks, nil
	}
	byID := map[string]*Task{}
	for _, t := range tasks {
		byID[t.ID] = t
	}
	var out []*Task
	for _, id := range only {
		t, ok := byID[strings.TrimSpace(id)]
		if !ok {
			return nil, fmt.Errorf("unknown task %q", id)
		}
		out = append(out, t)
	}
	return out, nil
}

// LoadTask reads one task directory.
func LoadTask(dir string) (*Task, error) {
	t := &Task{ID: filepath.Base(dir), Dir: dir}
	raw, err := os.ReadFile(filepath.Join(dir, "task.yaml"))
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(t); err != nil {
		return nil, fmt.Errorf("%s: %w", t.ID, err)
	}
	spec, err := os.ReadFile(filepath.Join(dir, "spec.md"))
	if err != nil {
		return nil, err
	}
	t.Spec = strings.TrimSpace(string(spec))
	if t.HiddenTest, err = os.ReadFile(filepath.Join(dir, "hidden_test.yaml")); err != nil {
		return nil, err
	}
	if t.HiddenIOList != "" {
		if t.HiddenIO, err = os.ReadFile(filepath.Join(dir, t.HiddenIOList)); err != nil {
			return nil, err
		}
	}
	if t.HiddenSim != "" {
		if t.HiddenSimSrc, err = os.ReadFile(filepath.Join(dir, t.HiddenSim)); err != nil {
			return nil, err
		}
	}
	if t.Defects != "" {
		raw, err := os.ReadFile(filepath.Join(dir, t.Defects))
		if err != nil {
			return nil, err
		}
		if t.DefectList, t.Distractors, err = LoadDefects(raw); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", t.ID, t.Defects, err)
		}
	}
	if len(t.Languages) == 0 && !t.Plant {
		return nil, fmt.Errorf("%s: task.yaml names no languages", t.ID)
	}
	switch t.Target {
	case "", "logix", "siemens":
	default:
		return nil, fmt.Errorf("%s: target %q: want logix or siemens", t.ID, t.Target)
	}
	in := filepath.Join(dir, "inputs")
	if fi, err := os.Stat(in); err == nil && fi.IsDir() {
		t.Inputs = in
	} else if t.Plant {
		return nil, fmt.Errorf("%s: a plant task needs an inputs/ directory", t.ID)
	}
	return t, nil
}
