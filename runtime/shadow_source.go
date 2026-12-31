//go:build !js

package runtime

import (
	"encoding/json"
)

// sourceDiffers names the tasks that a takeover on img would find running
// another source than the image's (hot_install.go), so that the standby
// does not call itself in sync with a leader it could only take over cold.
// What would run is what the retain load leaves: an online edit the image
// carries, made on this build, swaps in (applyRetained), so it is no
// difference.
func (r *Runtime) sourceDiffers(progs []namedProgram, img *Image) map[string]bool {
	ran := make(map[string]string, len(img.Tasks))
	for _, t := range img.Tasks {
		ran[t.Task] = t.Source
	}
	var out map[string]bool
	// Only the two fields that decide: the section is decoded on every
	// image for as long as an edit is live.
	var lead struct {
		Programs     map[string]string `json:"programs"`
		ProgramBases map[string]string `json:"programBases"`
	}
	read := false
	for _, np := range progs {
		src, ok := ran[np.name]
		// An image with no source (format 1, an older leader) says
		// nothing about it: TagsMissing is what to report.
		if !ok || src == "" || np.prog.Hash() == src || mutRuntime("shadow_source_unchecked") {
			continue
		}
		// Read only when a source differs: an image comes ten times a
		// second. Without a store the image's edits are never loaded.
		if !read && r.retainStore != nil && img.Retain != nil {
			read = true
			if err := json.Unmarshal(img.Retain, &lead); err != nil {
				lead.Programs = nil
			}
		}
		build := np.prog.BootHash()
		if edit, ok := lead.Programs[np.name]; ok && lead.ProgramBases[np.name] == build &&
			sourceHash(edit) != build && sourceHash(edit) == src {
			continue
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[np.name] = true
	}
	return out
}
