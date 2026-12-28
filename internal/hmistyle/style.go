// Package hmistyle is the style file (docs/design/context-map.md, "Symbol
// style"): style.yaml, what a project set for the things its symbols and its
// screens let it change, and the option lists that say what those are.
//
// A published language like plant: it reads and checks its own files and
// knows no plant, mimic or HMI. The caller hands it the ids, asset types and
// components to check against (Env). Which value wins is the kit's to say
// (hmi/src/lib/style.ts); nothing here resolves it.
package hmistyle

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"

	"gopkg.in/yaml.v3"
)

// Style is a style.yaml. A value is a number, a bool, a string (a role name
// for a colour) or a {dark, light} pair; whether it suits its option is
// Check's to say, so one bad value never hides the rest of the file.
type Style struct {
	Global    map[string]any            `yaml:"global" json:"global,omitempty"`
	Types     map[string]map[string]any `yaml:"types" json:"types,omitempty"`
	Equipment map[string]map[string]any `yaml:"equipment" json:"equipment,omitempty"`
}

// Parse reads a style.yaml: unknown keys, and a section that isn't a map of
// maps, are errors. An empty file is an empty style.
func Parse(data []byte, src string) (*Style, error) {
	var s Style
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil {
		if errors.Is(err, io.EOF) {
			return &s, nil
		}
		return nil, fmt.Errorf("%s: %w", src, err)
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: one YAML document only (remove the ---)", src)
	}
	return &s, nil
}

// Empty reports whether the file sets nothing.
func (s *Style) Empty() bool {
	return len(s.Global) == 0 && len(s.Types) == 0 && len(s.Equipment) == 0
}

// FontFiles are the font files the global values name, in option order.
func (s *Style) FontFiles() []string {
	var out []string
	seen := map[string]bool{}
	for _, o := range ProjectOptions() {
		v, ok := s.Global[o.ID].(string)
		if !o.Files || !ok || seen[v] || !isFontFile(v) {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func isFontFile(v string) bool {
	if isWebAddress(v) {
		return false
	}
	l := strings.ToLower(v)
	for _, ext := range []string{".woff2", ".woff", ".ttf", ".otf"} {
		if strings.HasSuffix(l, ext) {
			return true
		}
	}
	return false
}

func isWebAddress(v string) bool {
	return strings.Contains(v, "://") || strings.HasPrefix(v, "//") || strings.HasPrefix(strings.ToLower(v), "data:")
}
