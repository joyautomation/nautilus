//go:build js

package runtime

// The playground's wasm keeps no retain store, so no tag is restored and nothing is refused there
// (retainrefuse_store.go is the controller's).

func (r *Runtime) restoreTag(string, any) *refusedValue { return nil }

func (r *Runtime) noteRefusedTags([]*refusedValue, bool) {}

func (r *Runtime) warnRefused(string, string, []error) {}

func dropNulls(raw any) any { return raw }
