//go:build js

package runtime

// The playground's wasm leaves out the read-before-write walk an online
// edit's pre-flight needs (swapreads.go is the controller's): there, an
// edit that reads no tag faults its scans, which the page shows.
func (r *Runtime) checkReadsAreTags([]groupEdit) error { return nil }
