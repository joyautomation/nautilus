//go:build !js

package runtime

import (
	"fmt"
	"maps"
	"slices"

	"github.com/joyautomation/nautilus/lang/ir"
)

// checkReadsAreTags refuses an edit whose program reads a global, before it
// writes it, that is no tag of this controller: the tags do not declare
// it, the store holds no value for it, and no other program of the set as
// it will run writes it (a driver's input or output counts as declared). Installed, that program would fault every scan
// with "undefined tag" (its own later write never comes: the read faults
// first). A new tag comes with a deploy of its tag file, not with an
// online edit.
func (r *Runtime) checkReadsAreTags(edits []groupEdit) error {
	edited := map[*Program]*ir.Program{}
	for _, e := range edits {
		edited[e.p] = e.prog
	}
	writers := map[string]map[*Program]bool{} // NameKey -> the programs that write it
	for _, np := range r.namedPrograms() {
		prog, ok := edited[np.prog]
		if !ok {
			prog = np.prog.installed().prog
		}
		if prog == nil {
			continue
		}
		for name := range prog.GlobalUses().Written {
			k := ir.NameKey(name)
			if writers[k] == nil {
				writers[k] = map[*Program]bool{}
			}
			writers[k][np.prog] = true
		}
	}
	io := map[string]bool{} // the driver's points: declared as tags are
	for _, name := range append(slices.Clone(r.inputs), r.outputs...) {
		io[ir.NameKey(name)] = true
	}
	for _, e := range edits {
		reads := e.prog.ReadBeforeWrite()
		for _, name := range slices.Sorted(maps.Keys(reads)) {
			if !reads[name].Sure {
				continue
			}
			if w := writers[ir.NameKey(name)]; len(w) > 1 || len(w) == 1 && !w[e.p] {
				continue // another program writes it
			}
			if _, _, declared := ir.Lookup(e.p.opts.ImplicitGlobals, name); declared || io[ir.NameKey(name)] {
				continue
			}
			if _, held := r.tags.Canonical(name); held {
				continue
			}
			return &TaskError{Task: e.task, Err: fmt.Errorf("%s is not a tag of this controller, and the program "+
				"reads it before it writes it, so every scan would fault with \"undefined tag %s\": a new tag comes "+
				"with its tag file, so deploy the project that declares it", name, name)}
		}
	}
	return nil
}
