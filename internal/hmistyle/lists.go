package hmistyle

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
)

// The kit's option lists. The kit carries byte-identical copies beside its
// symbols (hmi/src/lib); TestKitCopiesMatch fails when they drift.
//
//go:embed lists/*.json
var lists embed.FS

// Kinds are the controls an option can ask for. The kit's resolver knows
// the same ones (hmi/src/lib/style.ts).
var Kinds = []string{"slider", "colour", "switch", "choice"}

// Option is one thing a symbol, or the whole project, lets a project change.
type Option struct {
	ID      string   `json:"id"`
	UI      string   `json:"ui"`
	Name    string   `json:"name,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Step    *float64 `json:"step,omitempty"`
	Of      []string `json:"of,omitempty"`
	Default any      `json:"default,omitempty"`
	// Look, when set, is the one look the option applies to.
	Look string `json:"look,omitempty"`
	// Files lets a choice name a font file in the project.
	Files bool `json:"files,omitempty"`
	// State marks a colour that carries meaning: only these may be set to a
	// state colour.
	State bool `json:"state,omitempty"`
}

// ParseList reads the `options` key of a {Name}.component.json. A file with
// no such key answers ok false: it says nothing about options.
func ParseList(raw []byte) (opts []Option, ok bool, err error) {
	var file struct {
		Options *[]Option `json:"options"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, false, err
	}
	if file.Options == nil {
		return nil, false, nil
	}
	seen := map[string]bool{}
	for _, o := range *file.Options {
		if o.ID == "" {
			return nil, false, fmt.Errorf("an option has no id")
		}
		if seen[o.ID] {
			return nil, false, fmt.Errorf("option %q is listed twice", o.ID)
		}
		seen[o.ID] = true
	}
	return *file.Options, true, nil
}

func shipped(name string) []Option {
	raw, err := lists.ReadFile("lists/" + name)
	if err != nil {
		return nil
	}
	opts, _, err := ParseList(raw)
	if err != nil {
		panic("hmistyle: " + name + ": " + err.Error())
	}
	return opts
}

func shippedRoles() map[string]map[string]string {
	raw, err := lists.ReadFile("lists/roles.json")
	var out map[string]map[string]string
	if err == nil {
		err = json.Unmarshal(raw, &out)
	}
	if err != nil {
		panic("hmistyle: roles.json: " + err.Error())
	}
	return out
}

// ProjectOptions is the whole project's list: fonts, sizes and colours.
func ProjectOptions() []Option { return shipped("project.options.json") }

// KitComponents is the kit symbols that ship an option list.
func KitComponents() map[string][]Option {
	out := map[string][]Option{}
	entries, _ := lists.ReadDir("lists")
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".component.json"); ok {
			out[name] = shipped(e.Name())
		}
	}
	return out
}
