//go:build js

package runtime

// The playground's wasm runs no redundant pair, so no takeover goes on
// from memory (selfload.go is the controller's): every takeover loads the
// store.

func (r *Runtime) soleWriterStore() bool { return false }

func (r *Runtime) ownSavedFailed() { r.strm.ownSaved.Store(false) }

func (r *Runtime) loadTakeover() error { return r.loadRetained() }
