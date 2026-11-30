//go:build !js

package project

import (
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/sparkplug"
	"github.com/joyautomation/nautilus/wirebind"
)

// templateMeta is what the wirings add to the Sparkplug Template
// definitions and instances (design §11.1): each wired type's explicit
// version and published params, and each instance's param values.
func templateMeta(set *wirebind.Set) sparkplug.TemplateMeta {
	meta := sparkplug.TemplateMeta{
		Types:     map[string]sparkplug.TypeMeta{},
		Instances: map[string]map[string]any{},
	}
	for key, t := range set.Types {
		tm := sparkplug.TypeMeta{Version: t.Version}
		for _, p := range t.Params {
			tm.Params = append(tm.Params, sparkplug.TemplateParam{Name: p.Name, Default: p.Default})
		}
		meta.Types[key] = tm
	}
	for _, in := range set.Instances {
		if len(in.Params) > 0 {
			meta.Instances[ir.NameKey(in.Name)] = in.Params
		}
	}
	return meta
}
