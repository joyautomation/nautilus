package main

import (
	"fmt"
	"slices"

	"github.com/joyautomation/nautilus/internal/project"
	"github.com/joyautomation/nautilus/lang/ir"
	"github.com/joyautomation/nautilus/runtime"
)

// globalInstanceGaps refuses a pair whose state image would leave out a
// global block instance (a state tag holding a function-block instance):
// a takeover would then go on without it. Every one the store declares a
// block type for is carried (#1661), so this is defense in depth: an
// instance whose type the store does not know would otherwise drop out of
// the image silently. naut run and naut check both ask, so check says it
// before a deploy does.
func globalInstanceGaps(proj *project.Project, rt *runtime.Runtime) error {
	if proj.Redundancy == nil {
		return nil
	}
	carried, _ := rt.CarriedTags()
	for _, name := range rt.GlobalInstances() {
		if !slices.Contains(carried, ir.NameKey(name)) {
			return fmt.Errorf("tag %s holds a block instance (a global instance) the pair's state image does not carry, so a takeover would lose it — "+
				"declare the tag's type: as the block, or use a local instance in the program and publish its values as tags", name)
		}
	}
	return nil
}
