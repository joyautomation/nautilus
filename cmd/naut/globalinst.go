package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/runtime"
)

// globalInstanceGaps refuses what a global block instance (a state tag
// holding a function-block instance) does not have yet (#1661): a pair does
// not carry one to the standby, and retain does not keep one. naut run and
// naut check both ask, so check says it before a deploy does.
func globalInstanceGaps(proj *project.Project, rt *runtime.Runtime) error {
	inst := rt.GlobalInstances()
	if len(inst) == 0 {
		return nil
	}
	if proj.Redundancy != nil {
		return fmt.Errorf("tag %s holds a block instance (a global instance): redundancy does not carry one to the standby yet (#1661) — "+
			"run this project without redundancy:, or use a local instance in the program and publish its values as tags", strings.Join(inst, ", "))
	}
	if proj.Retain == nil {
		return nil
	}
	for _, d := range proj.Runtime.Tags {
		if (d.Retain || slices.Contains(proj.Runtime.RetainTags, d.Name)) && slices.Contains(inst, d.Name) {
			return fmt.Errorf("tag %s holds a block instance (a global instance): retain does not keep one yet (#1661) — "+
				"take it out of retain:, or keep the values that must survive in tags of their own", d.Name)
		}
	}
	return nil
}
